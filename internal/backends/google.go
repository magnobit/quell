// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/magnobit/quell/internal/config"
)

const (
	googleTokenURL    = "https://oauth2.googleapis.com/token"
	googleQuantumBase = "https://quantum.googleapis.com/v1alpha1"
	googleScope       = "https://www.googleapis.com/auth/cloud-platform"
)

// RunGoogle submits a circuit to the Google Quantum Computing Service
// (Quantum Engine). Requires a service account key file set via
// google.key_file in quell.config.yml.
func RunGoogle(cfg *config.GCPConfig, qasm3 string) (*RunResult, error) {
	if cfg.Project == "" {
		return nil, fmt.Errorf("google: project is required (google.project in config)")
	}
	if cfg.Processor == "" {
		return nil, fmt.Errorf("google: processor is required (e.g. rainbow, weber)")
	}
	if cfg.KeyFile == "" {
		return nil, fmt.Errorf("google: key_file path is required (service account JSON, google.key_file in config)")
	}
	shots := cfg.Shots
	if shots == 0 {
		shots = 1000
	}
	base := googleQuantumBase
	if cfg.BaseURL != "" {
		base = cfg.BaseURL
	}

	layout, extra := googleLayout(cfg)
	// Refuse what no Google processor can run before any network call.
	if _, _, _, _, err := googleProgram(qasm3, nil, nil); err != nil {
		return nil, fmt.Errorf("google: %w", err)
	}
	if len(layout) > 0 {
		if _, err := gridDevice(layout); err != nil {
			return nil, fmt.Errorf("google: %w", err)
		}
	}

	// Load service account and get OAuth2 bearer token
	token, email, err := googleAccessToken(cfg.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("google: auth: %w", err)
	}
	login := &bearer{token: token, renew: func() (string, error) {
		t, _, err := googleAccessToken(cfg.KeyFile)
		return t, err
	}}
	fmt.Printf("  Google auth OK (service account: %s)\n", email)

	// Place and route the circuit on the processor's own qubit graph.
	dev, devErr := googleFetchDevice(base, token, cfg.Project, cfg.Processor)
	if devErr != nil {
		if len(layout) == 0 {
			return nil, fmt.Errorf("google: reading processor %s's device specification (needed to place the circuit on its qubits; set google.qubits to choose them yourself): %w", cfg.Processor, devErr)
		}
		fmt.Printf("  Google device spec unavailable (%v); routing inside google.qubits\n", devErr)
	}
	program, meas, width, ids, err := googleProgram(qasm3, dev, layout)
	if err != nil {
		return nil, fmt.Errorf("google: %w", err)
	}

	// Upload program (circuit definition)
	programName, err := googleCreateProgram(base, token, cfg.Project, program)
	if err != nil {
		return nil, fmt.Errorf("google: create program: %w", err)
	}

	// Create and run a job on the program
	jobName, err := googleCreateJob(base, token, cfg.Project, programName, cfg.Processor, shots, extra)
	if err != nil {
		return nil, fmt.Errorf("google: create job: %w", err)
	}
	notifySubmitted(cfg.OnSubmitted, jobName)
	fmt.Printf("  Google Quantum job created: %s\n", jobName)

	// Poll until done, then fetch the result
	if err := googlePoll(base, login, jobName); err != nil {
		return nil, fmt.Errorf("google: poll: %w", err)
	}
	resultRaw, err := googleFetchResult(base, login, jobName)
	if err != nil {
		return nil, fmt.Errorf("google: result: %w", err)
	}

	// Parse measurement results
	counts, err := googleParseResult(resultRaw, ids, meas, width, shots)
	if err != nil {
		return nil, fmt.Errorf("google: parse results: %w", err)
	}

	return &RunResult{
		JobID:   jobName,
		Backend: "Google Quantum / " + cfg.Processor,
		Shots:   shots,
		Counts:  counts,
	}, nil
}

// --- service account auth ---

type serviceAccountKey struct {
	Type        string `json:"type"`
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

// googleAccessToken accepts either a path to a service account JSON file
// (the CLI's normal usage) or the raw JSON key content itself — a hosted
// caller storing per-org credentials in a database has no per-org local
// file to point at, so it passes the key content directly instead.
func googleAccessToken(keyFileOrJSON string) (token, email string, err error) {
	data := []byte(keyFileOrJSON)
	if !strings.HasPrefix(strings.TrimSpace(keyFileOrJSON), "{") {
		data, err = os.ReadFile(keyFileOrJSON)
		if err != nil {
			return "", "", fmt.Errorf("read key file %s: %w", keyFileOrJSON, err)
		}
	}

	var sa serviceAccountKey
	if err := json.Unmarshal(data, &sa); err != nil {
		return "", "", fmt.Errorf("parse service account JSON: %w", err)
	}
	if sa.Type != "service_account" {
		return "", "", fmt.Errorf("key file type is %q, expected service_account", sa.Type)
	}

	tokenURI := sa.TokenURI
	if tokenURI == "" {
		tokenURI = googleTokenURL
	}

	jwt, err := makeServiceAccountJWT(sa.ClientEmail, tokenURI, googleScope, sa.PrivateKey)
	if err != nil {
		return "", "", fmt.Errorf("create JWT: %w", err)
	}

	// Exchange JWT for access token
	payload := "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Ajwt-bearer&assertion=" + jwt
	resp, err := http.Post(tokenURI, "application/x-www-form-urlencoded", strings.NewReader(payload))
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()

	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		ErrorDesc   string `json:"error_description"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)
	if tok.Error != "" {
		return "", "", fmt.Errorf("%s: %s", tok.Error, tok.ErrorDesc)
	}
	return tok.AccessToken, sa.ClientEmail, nil
}

func makeServiceAccountJWT(email, audience, scope, privateKeyPEM string) (string, error) {
	// Parse RSA private key (PKCS#8, as Google service accounts use)
	block, _ := pem.Decode([]byte(privateKeyPEM))
	if block == nil {
		return "", fmt.Errorf("no PEM block found in private key")
	}

	var rsaKey *rsa.PrivateKey
	// Try PKCS#8 first (standard for Google service accounts)
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		// Fall back to PKCS#1
		rsaKey, err = x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("parse private key: %w", err)
		}
	} else {
		var ok bool
		rsaKey, ok = key.(*rsa.PrivateKey)
		if !ok {
			return "", fmt.Errorf("private key is not RSA")
		}
	}

	now := time.Now().Unix()
	header := base64.RawURLEncoding.EncodeToString(mustJSON(map[string]string{
		"alg": "RS256",
		"typ": "JWT",
	}))
	claims := base64.RawURLEncoding.EncodeToString(mustJSON(map[string]any{
		"iss":   email,
		"sub":   email,
		"aud":   audience,
		"scope": scope,
		"iat":   now,
		"exp":   now + 3600,
	}))

	unsigned := header + "." + claims

	h := crypto.SHA256.New()
	h.Write([]byte(unsigned))
	digest := h.Sum(nil)

	sig, err := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, digest)
	if err != nil {
		return "", err
	}

	return unsigned + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// --- Google Quantum Engine API ---
//
// The REST mapping of the quantum.v1alpha1 QuantumEngineService, as
// cirq-google's REST transport lists it: programs and jobs are created with
// client-chosen ids, a job's result is a separate resource, and program code
// and run contexts are protobuf Any values in proto3 JSON form ("@type" plus
// the message's fields). No live Google run backs this: Quantum Engine
// access is partner-only.

// googleLayout returns the physical qubit for each circuit qubit, from
// google.qubits or else extra "qubits" (comma separated), and the extra
// fields left to merge into the job.
func googleLayout(cfg *config.GCPConfig) ([]string, map[string]string) {
	extra := map[string]string{}
	var fromExtra []string
	for k, v := range cfg.Extra {
		if k == "qubits" {
			for _, q := range strings.Split(v, ",") {
				if q = strings.TrimSpace(q); q != "" {
					fromExtra = append(fromExtra, q)
				}
			}
			continue
		}
		extra[k] = v
	}
	if len(cfg.Qubits) > 0 {
		return cfg.Qubits, extra
	}
	return fromExtra, extra
}

// googleFetchDevice reads GET /projects/{p}/processors/{id}, a
// QuantumProcessor whose deviceSpec is a cirq.google.api.v2
// DeviceSpecification packed in an Any (what cirq's
// EngineProcessor.get_device_specification unpacks).
func googleFetchDevice(base, token, project, processor string) (*googleDevice, error) {
	resp, err := googleDo("GET", fmt.Sprintf("%s/projects/%s/processors/%s", base, project, processor), token, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var r struct {
		DeviceSpec json.RawMessage `json:"deviceSpec"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil || len(r.DeviceSpec) == 0 {
		return nil, fmt.Errorf("the processor has no device specification")
	}
	var typ struct {
		Type string `json:"@type"`
	}
	json.Unmarshal(r.DeviceSpec, &typ)
	if typ.Type != "" && typ.Type != "type.googleapis.com/cirq.google.api.v2.DeviceSpecification" {
		return nil, fmt.Errorf("device specification type %s is not supported", typ.Type)
	}
	return parseGoogleDeviceSpec(r.DeviceSpec)
}

// googleEngineID is a resource id in the form cirq-google generates.
func googleEngineID(prefix string) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 16)
	rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return prefix + string(b) + time.Now().UTC().Format("060102-150405")
}

func googleCreateProgram(base, token, project string, program map[string]any) (string, error) {
	// POST /projects/{project}/programs, body: QuantumProgram
	url := fmt.Sprintf("%s/projects/%s/programs", base, project)
	code := map[string]any{"@type": "type.googleapis.com/cirq.google.api.v2.Program"}
	for k, v := range program {
		code[k] = v
	}
	body, _ := json.Marshal(map[string]any{
		"name": fmt.Sprintf("projects/%s/programs/%s", project, googleEngineID("prog-")),
		"code": code,
	})

	resp, err := googleDo("POST", url, token, body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var r struct {
		Name string `json:"name"`
	}
	json.NewDecoder(resp.Body).Decode(&r)
	if r.Name == "" {
		return "", fmt.Errorf("no program name in response")
	}
	return r.Name, nil
}

// googleJobBody is the QuantumJob: the processor goes in the scheduling
// config and the repetitions in a cirq.google.api.v2.RunContext with one
// sweep and no parameters (cirq's run_context_to_proto for UnitSweep).
func googleJobBody(project, programName, processor string, shots int, extra map[string]string) map[string]any {
	job := map[string]any{
		"name": programName + "/jobs/" + googleEngineID("job-"),
		"schedulingConfig": map[string]any{
			"processorSelector": map[string]any{
				"processor": fmt.Sprintf("projects/%s/processors/%s", project, processor),
			},
		},
		"runContext": map[string]any{
			"@type":           "type.googleapis.com/cirq.google.api.v2.RunContext",
			"parameterSweeps": []map[string]any{{"repetitions": shots}},
		},
	}
	mergeExtra(job, extra)
	return job
}

func googleCreateJob(base, token, project, programName, processor string, shots int, extra map[string]string) (string, error) {
	url := fmt.Sprintf("%s/projects/%s/programs/%s/jobs",
		base, project, lastSegment(programName))
	body, _ := json.Marshal(googleJobBody(project, programName, processor, shots, extra))

	resp, err := googleDo("POST", url, token, body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var r struct {
		Name string `json:"name"`
	}
	json.NewDecoder(resp.Body).Decode(&r)
	if r.Name == "" {
		return "", fmt.Errorf("no job name in response")
	}
	return r.Name, nil
}

func googlePoll(base string, login *bearer, jobName string) error {
	url := fmt.Sprintf("%s/%s", base, jobName)
	return pollUntil("google", jobName, func() (pollTick, error) {
		resp, err := login.do(func(token string) (*http.Response, error) { return googleDo("GET", url, token, nil) })
		if err != nil {
			return pollTick{}, err
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		var r struct {
			ExecutionStatus struct {
				State   string `json:"state"`
				Failure struct {
					ErrorCode    string `json:"errorCode"`
					ErrorMessage string `json:"errorMessage"`
				} `json:"failure"`
			} `json:"executionStatus"`
		}
		if json.Unmarshal(raw, &r) != nil {
			return pollTick{}, &ProviderError{Provider: "google", Class: ClassInvalidRequest, Message: "malformed job status"}
		}
		st := r.ExecutionStatus
		switch st.State {
		case "SUCCESS":
			return pollTick{Done: true, Status: st.State}, nil
		case "FAILURE", "CANCELLED":
			msg := strings.TrimSpace(st.Failure.ErrorCode + ": " + st.Failure.ErrorMessage)
			return pollTick{Failed: true, Status: st.State, Message: strings.Trim(msg, ": ")}, nil
		default:
			return pollTick{Status: st.State}, nil
		}
	})
}

// googleFetchResult reads GET {job}/result, a QuantumResult whose result is
// a cirq.google.api.v2.Result packed in an Any.
func googleFetchResult(base string, login *bearer, jobName string) (json.RawMessage, error) {
	resp, err := login.do(func(token string) (*http.Response, error) {
		return googleDo("GET", fmt.Sprintf("%s/%s/result", base, jobName), token, nil)
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var r struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil || len(r.Result) == 0 {
		return nil, fmt.Errorf("no result in response")
	}
	return r.Result, nil
}

// googleParseResult reads a cirq.google.api.v2.Result (see googleCounts).
func googleParseResult(raw json.RawMessage, ids []string, meas []ionqMeasure, width, shots int) (map[string]int, error) {
	var typ struct {
		Type string `json:"@type"`
	}
	json.Unmarshal(raw, &typ)
	if typ.Type != "" && typ.Type != "type.googleapis.com/cirq.google.api.v2.Result" {
		return nil, fmt.Errorf("result type %s is not supported", typ.Type)
	}
	return googleCounts(raw, ids, meas, width, shots)
}

func googleDo(method, url, token string, body []byte) (*http.Response, error) {
	return doJSON("google", method, url, "Bearer "+token, nil, body)
}

func lastSegment(name string) string {
	parts := strings.Split(name, "/")
	return parts[len(parts)-1]
}

// CancelGoogle asks Google Quantum Engine to cancel an in-flight job.
func CancelGoogle(cfg *config.GCPConfig, providerJobID string) error {
	if cfg == nil || cfg.KeyFile == "" {
		return fmt.Errorf("google: key_file is required to cancel")
	}
	if providerJobID == "" {
		return fmt.Errorf("google: provider job id is required to cancel")
	}
	base := googleQuantumBase
	if cfg.BaseURL != "" {
		base = cfg.BaseURL
	}
	token, _, err := googleAccessToken(cfg.KeyFile)
	if err != nil {
		return fmt.Errorf("google: auth: %w", err)
	}
	resp, err := googleDo("POST", base+"/"+strings.TrimPrefix(providerJobID, "/")+":cancel", token, nil)
	if err != nil {
		return fmt.Errorf("google: cancel: %w", err)
	}
	resp.Body.Close()
	return nil
}
