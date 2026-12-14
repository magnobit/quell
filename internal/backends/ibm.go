// Copyright 2026 Magnobit, Inc. All rights reserved.

// Package backends implements hardware submission for IBM Quantum, AWS
// Braket, Google Quantum Engine, IonQ Cloud, Rigetti QCS, and Azure Quantum.
// RunDWave is also implemented here for interface completeness, but it
// always returns an error: D-Wave's annealers have no gate-model execution
// path (see dwave.go).
package backends

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/magnobit/quell/internal/config"
	"github.com/magnobit/quell/internal/ibmauth"
)

// ibmClient talks to the IBM Quantum Platform REST API for one instance:
// every call carries an IAM bearer token and the instance CRN.
type ibmClient struct {
	api    string // host + "/api/v1"
	crn    string
	tokens *ibmauth.TokenSource
}

func newIBMClient(cfg *config.IBMConfig) (*ibmClient, error) {
	if cfg.Token == "" {
		return nil, fmt.Errorf("ibm: API key is required (set ibm.token in quell.config.yml or IBM_QUANTUM_TOKEN env var)")
	}
	if !ibmauth.IsCRN(cfg.Instance) {
		return nil, fmt.Errorf("ibm: instance must be the instance CRN from quantum.cloud.ibm.com/instances (set ibm.instance or IBM_QUANTUM_INSTANCE)")
	}
	host := strings.TrimRight(cfg.BaseURL, "/")
	iamURL := ""
	if host != "" {
		iamURL = host + "/identity/token"
	} else {
		h, err := ibmauth.HostForCRN(cfg.Instance)
		if err != nil {
			return nil, fmt.Errorf("ibm: %w", err)
		}
		host = h
	}
	return &ibmClient{
		api:    host + "/api/v1",
		crn:    cfg.Instance,
		tokens: &ibmauth.TokenSource{APIKey: cfg.Token, URL: iamURL, Client: providerHTTPClient},
	}, nil
}

func (c *ibmClient) do(method, path string, body []byte) (*http.Response, error) {
	bearer, err := c.tokens.Token(context.Background())
	if err != nil {
		var iamErr *ibmauth.Error
		if errors.As(err, &iamErr) {
			return nil, &ProviderError{Provider: "ibm", Class: classifyHTTP(iamErr.Status), Status: iamErr.Status, Message: iamErr.Message}
		}
		return nil, &ProviderError{Provider: "ibm", Class: ClassProviderUnavailable, Message: err.Error()}
	}
	h := http.Header{}
	h.Set("Service-CRN", c.crn)
	h.Set("IBM-API-Version", ibmauth.APIVersion)
	return doJSON("ibm", method, c.api+path, "Bearer "+bearer, h, body)
}

// RunIBM submits a circuit to IBM Quantum Platform (Sampler V2 primitive).
// cfg.Token is the API key from the dashboard, cfg.Instance the instance
// CRN, and cfg.Device a backend that instance can use (e.g. "ibm_fez").
func RunIBM(cfg *config.IBMConfig, qasm3 string, numQubits int) (*RunResult, error) {
	if cfg.Device == "" {
		return nil, fmt.Errorf("ibm: device is required (e.g. ibm_fez)")
	}
	client, err := newIBMClient(cfg)
	if err != nil {
		return nil, err
	}
	shots := cfg.Shots
	if shots == 0 {
		shots = 1024
	}

	target, err := client.target(cfg.Device)
	if err != nil {
		return nil, fmt.Errorf("ibm: backend configuration: %w", err)
	}
	isa, err := toIBMISARouted(qasm3, target)
	if err != nil {
		return nil, &ProviderError{Provider: "ibm", Class: ClassInvalidRequest, Message: "circuit cannot run on " + cfg.Device + ": " + err.Error()}
	}

	jobID, err := client.submit(cfg.Device, isa, shots, cfg.Extra)
	if err != nil {
		return nil, fmt.Errorf("ibm: submit: %w", err)
	}
	notifySubmitted(cfg.OnSubmitted, jobID)
	fmt.Printf("  IBM job submitted: %s\n", jobID)

	if err := client.poll(jobID); err != nil {
		return nil, fmt.Errorf("ibm: %w", err)
	}

	counts, err := client.results(jobID, numQubits)
	if err != nil {
		return nil, fmt.Errorf("ibm: results: %w", err)
	}

	return &RunResult{
		JobID:   jobID,
		Backend: "IBM Quantum / " + cfg.Device,
		Shots:   shots,
		Counts:  counts,
	}, nil
}

// target reads the backend's basis gates and coupling map. A backend that
// publishes no configuration gets the Heron default with coupling unchecked.
func (c *ibmClient) target(backend string) (ibmTarget, error) {
	resp, err := c.do("GET", "/backends/"+url.PathEscape(backend)+"/configuration", nil)
	if err != nil {
		var pe *ProviderError
		if errors.As(err, &pe) && pe.Status == http.StatusNotFound {
			return defaultIBMTarget, nil
		}
		return ibmTarget{}, err
	}
	defer resp.Body.Close()
	var conf struct {
		NQubits     int      `json:"n_qubits"`
		BasisGates  []string `json:"basis_gates"`
		CouplingMap [][]int  `json:"coupling_map"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&conf); err != nil || len(conf.BasisGates) == 0 {
		return defaultIBMTarget, nil
	}
	t := ibmTarget{NumQubits: conf.NQubits, Basis: map[string]bool{}, Coupling: map[[2]int]bool{}}
	for _, g := range conf.BasisGates {
		t.Basis[g] = true
	}
	for _, e := range conf.CouplingMap {
		if len(e) == 2 {
			t.Coupling[[2]int{e[0], e[1]}] = true
		}
	}
	return t, nil
}

func (c *ibmClient) submit(backend, qasm3 string, shots int, extra map[string]string) (string, error) {
	params := map[string]any{
		"pubs":    []any{[]any{qasm3, nil, shots}},
		"version": 2,
	}
	mergeExtra(params, extra)

	body, _ := json.Marshal(map[string]any{
		"program_id": "sampler",
		"backend":    backend,
		"params":     params,
	})

	resp, err := c.do("POST", "/jobs", body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var r struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}
	if r.ID == "" {
		return "", fmt.Errorf("no job id returned")
	}
	return r.ID, nil
}

func (c *ibmClient) poll(jobID string) error {
	path := "/jobs/" + url.PathEscape(jobID)
	return pollUntil("ibm", jobID, func() (pollTick, error) {
		resp, err := c.do("GET", path, nil)
		if err != nil {
			return pollTick{}, err
		}
		var r struct {
			Status string `json:"status"`
			State  struct {
				Status string `json:"status"`
				Reason string `json:"reason"`
			} `json:"state"`
		}
		decErr := json.NewDecoder(resp.Body).Decode(&r)
		resp.Body.Close()
		if decErr != nil {
			return pollTick{}, &ProviderError{Provider: "ibm", Class: ClassInvalidRequest, Message: "malformed job status"}
		}
		status := r.Status
		if status == "" {
			status = r.State.Status
		}
		switch {
		case status == "Completed":
			return pollTick{Done: true, Status: status}, nil
		case status == "Failed" || strings.HasPrefix(status, "Cancelled"):
			return pollTick{Failed: true, Status: status, Message: r.State.Reason}, nil
		default:
			return pollTick{Status: status}, nil
		}
	})
}

func (c *ibmClient) results(jobID string, numQubits int) (map[string]int, error) {
	resp, err := c.do("GET", "/jobs/"+url.PathEscape(jobID)+"/results", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)

	if counts, ok, err := parseSamplerV2Result(raw); ok {
		return counts, err
	}

	// Format 1: circuit-runner — {"results": [{"data": {"counts": {"0x0": 512}}}]}
	var crFmt struct {
		Results []struct {
			Data struct {
				Counts map[string]int `json:"counts"`
			} `json:"data"`
		} `json:"results"`
	}
	if json.Unmarshal(raw, &crFmt) == nil && len(crFmt.Results) > 0 && crFmt.Results[0].Data.Counts != nil {
		return hexCountsToStr(crFmt.Results[0].Data.Counts, numQubits), nil
	}

	// Format 2: Sampler V2 — {"results": [{"data": {"<reg>": {"__class__": "BitArray", "array": ..., "shape": [...]}}}]}
	var samplerFmt struct {
		Results []struct {
			Data     map[string]json.RawMessage `json:"data"`
			Metadata struct {
				NumQubits int `json:"num_qubits"`
			} `json:"metadata"`
		} `json:"results"`
	}
	if json.Unmarshal(raw, &samplerFmt) == nil && len(samplerFmt.Results) > 0 {
		nq := numQubits
		if samplerFmt.Results[0].Metadata.NumQubits > 0 {
			nq = samplerFmt.Results[0].Metadata.NumQubits
		}
		for _, regRaw := range samplerFmt.Results[0].Data {
			// Sampler pubs on the current platform return one hex sample per shot:
			// {"samples": ["0x0", "0x3"], "num_bits": 2}.
			var samples struct {
				Samples []string `json:"samples"`
				NumBits int      `json:"num_bits"`
			}
			if json.Unmarshal(regRaw, &samples) == nil && len(samples.Samples) > 0 {
				width := samples.NumBits
				if width <= 0 {
					width = nq
				}
				hexCounts := make(map[string]int, len(samples.Samples))
				for _, s := range samples.Samples {
					hexCounts[s]++
				}
				return hexCountsToStr(hexCounts, width), nil
			}
			// Try BitArray with "array" field
			var ba struct {
				Array string `json:"array"`
				Shape []int  `json:"shape"`
			}
			if json.Unmarshal(regRaw, &ba) == nil && ba.Array != "" {
				return decodeBitArray(ba.Array, ba.Shape, nq)
			}
			// Try ndarray format with "ndarray" field
			var nd struct {
				Ndarray string `json:"ndarray"`
				Shape   []int  `json:"shape"`
			}
			if json.Unmarshal(regRaw, &nd) == nil && nd.Ndarray != "" {
				return decodeBitArray(nd.Ndarray, nd.Shape, nq)
			}
		}
	}

	return nil, fmt.Errorf("unrecognised result format: %s", string(raw))
}

// decodeBitArray decodes IBM's packed or unpacked BitArray.
// shape[0] = num_shots, shape[1] = bytes_per_shot (packed, MSB-first) or bits (if unpacked).
func decodeBitArray(b64 string, shape []int, numQubits int) (map[string]int, error) {
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(b64)
		if err != nil {
			return nil, fmt.Errorf("base64: %w", err)
		}
	}

	if len(shape) < 1 {
		return nil, fmt.Errorf("empty shape")
	}
	numShots := shape[0]
	if numShots == 0 {
		return nil, fmt.Errorf("zero shots in shape")
	}

	// Unpacked: one byte per bit — len == numShots * numQubits
	if len(data) == numShots*numQubits {
		counts := make(map[string]int, 1<<numQubits)
		bits := make([]byte, numQubits)
		for i := 0; i < numShots; i++ {
			for j := 0; j < numQubits; j++ {
				if data[i*numQubits+j] != 0 {
					bits[j] = '1'
				} else {
					bits[j] = '0'
				}
			}
			counts[string(bits)]++
		}
		return counts, nil
	}

	// Packed: ceil(numQubits/8) bytes per shot, MSB = qubit 0
	bytesPerShot := (numQubits + 7) / 8
	if len(shape) >= 2 {
		bytesPerShot = shape[1]
	}
	if len(data) != numShots*bytesPerShot {
		return nil, fmt.Errorf("data length %d doesn't match shots=%d × bytes=%d", len(data), numShots, bytesPerShot)
	}

	counts := make(map[string]int, 1<<numQubits)
	bits := make([]byte, numQubits)
	for i := 0; i < numShots; i++ {
		row := data[i*bytesPerShot : (i+1)*bytesPerShot]
		for j := 0; j < numQubits; j++ {
			byteIdx := j / 8
			bitIdx := 7 - (j % 8) // MSB first
			if row[byteIdx]&(1<<uint(bitIdx)) != 0 {
				bits[j] = '1'
			} else {
				bits[j] = '0'
			}
		}
		counts[string(bits)]++
	}
	return counts, nil
}

// hexCountsToStr converts IBM hex counts {"0x0": 512} → {"00": 512}.
func hexCountsToStr(hexCounts map[string]int, numQubits int) map[string]int {
	width := numQubits
	if width < 1 {
		// Infer from max value
		maxVal := 0
		for k := range hexCounts {
			n, _ := strconv.ParseInt(strings.TrimPrefix(k, "0x"), 16, 64)
			if int(n) > maxVal {
				maxVal = int(n)
			}
		}
		if maxVal > 0 {
			width = int(math.Ceil(math.Log2(float64(maxVal + 1))))
		}
		if width < 1 {
			width = 1
		}
	}

	counts := make(map[string]int, len(hexCounts))
	for k, v := range hexCounts {
		n, _ := strconv.ParseInt(strings.TrimPrefix(k, "0x"), 16, 64)
		counts[fmt.Sprintf("%0*b", width, n)] = v
	}
	return counts
}

// CancelIBM asks IBM Quantum Platform to cancel an in-flight job.
func CancelIBM(cfg *config.IBMConfig, providerJobID string) error {
	if cfg == nil || cfg.Token == "" {
		return fmt.Errorf("ibm: API key is required to cancel")
	}
	if providerJobID == "" {
		return fmt.Errorf("ibm: provider job id is required to cancel")
	}
	client, err := newIBMClient(cfg)
	if err != nil {
		return err
	}
	resp, err := client.do("POST", "/jobs/"+url.PathEscape(providerJobID)+"/cancel", nil)
	if err != nil {
		return fmt.Errorf("ibm: cancel: %w", err)
	}
	resp.Body.Close()
	return nil
}
