// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math"
	"math/cmplx"
	mrand "math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/config"
)

// serviceAccountJSON builds a fake-but-structurally-valid Google service
// account key whose token_uri points at tokenURL — this is what lets tests
// exercise RunGoogle's real JWT-signing auth path (googleAccessToken /
// makeServiceAccountJWT) without a live Google credential: the mock OAuth
// endpoint below never verifies the JWT, only decodes the request.
func serviceAccountJSON(t *testing.T, tokenURL string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal PKCS8 key: %v", err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})

	sa := map[string]string{
		"type":         "service_account",
		"project_id":   "test-project",
		"client_email": "quell-test@test-project.iam.gserviceaccount.com",
		"private_key":  string(pemKey),
		"token_uri":    tokenURL,
	}
	b, err := json.Marshal(sa)
	if err != nil {
		t.Fatalf("marshal service account JSON: %v", err)
	}
	return string(b)
}

func TestRunGoogle_MissingProjectRejectedBeforeHTTP(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := &config.GCPConfig{Processor: "weber", KeyFile: "{}", BaseURL: srv.URL}
	_, err := RunGoogle(cfg, "OPENQASM 3;")
	if err == nil {
		t.Fatal("expected an error for missing project")
	}
	if called {
		t.Error("no HTTP call should have been made before validating project")
	}
}

func TestRunGoogle_MissingProcessorRejectedBeforeHTTP(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := &config.GCPConfig{Project: "proj", KeyFile: "{}", BaseURL: srv.URL}
	_, err := RunGoogle(cfg, "OPENQASM 3;")
	if err == nil {
		t.Fatal("expected an error for missing processor")
	}
	if called {
		t.Error("no HTTP call should have been made before validating processor")
	}
}

func TestRunGoogle_MissingKeyFileRejectedBeforeHTTP(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := &config.GCPConfig{Project: "proj", Processor: "weber", BaseURL: srv.URL}
	_, err := RunGoogle(cfg, "OPENQASM 3;")
	if err == nil {
		t.Fatal("expected an error for missing key_file")
	}
	if called {
		t.Error("no HTTP call should have been made before validating key_file")
	}
}

const googleBellQASM = `OPENQASM 3.0;
include "stdgates.inc";
qubit[2] q;
bit[2] c;
h q[0];
cx q[0], q[1];
c[1] = measure q[0];
c[0] = measure q[1];
`

// googleCirqResult is a cirq.google.api.v2.Result written by cirq-google
// 1.7.0 itself (results_to_proto, then json_format.MessageToJson) for nine
// repetitions of measurement key "c" on qubits 4_6 and 4_5, whose records
// per repetition are (4_6, 4_5) = (1,0), (0,1), (1,1), three times over.
// The bits are packed little-endian: 4_6 = 1,0,1,1,0,1,1,0,1 is "bQE=".
const googleCirqResult = `{
  "@type": "type.googleapis.com/cirq.google.api.v2.Result",
  "sweepResults": [{
    "repetitions": 9,
    "parameterizedResults": [{
      "measurementResults": [{
        "key": "c",
        "qubitMeasurementResults": [
          {"qubit": {"id": "4_6"}, "results": "bQE="},
          {"qubit": {"id": "4_5"}, "results": "tgE="}
        ],
        "instances": 1
      }]
    }]
  }]
}`

// googleEngine is an httptest Quantum Engine speaking the REST mapping
// cirq-google's transport lists. It records the program and job bodies.
type googleEngine struct {
	srv           *httptest.Server
	program, job  map[string]any
	finalState    string
	failure       string
	resultFetched bool
	deviceSpec    string // "" answers the processor GET with 404
	result        string // "" serves googleCirqResult
}

// googleTestSpec is a 2x3 patch of a grid device in DeviceSpecification
// JSON, with the cz/phased_xz/measurement gates current processors list.
const googleTestSpec = `{
  "@type": "type.googleapis.com/cirq.google.api.v2.DeviceSpecification",
  "validQubits": ["4_5", "4_6", "4_7", "5_5", "5_6", "5_7"],
  "validTargets": [{"name": "2_qubit_targets", "targetOrdering": "SYMMETRIC", "targets": [
    {"ids": ["4_5", "4_6"]}, {"ids": ["4_6", "4_7"]}, {"ids": ["5_5", "5_6"]},
    {"ids": ["5_6", "5_7"]}, {"ids": ["4_5", "5_5"]}, {"ids": ["4_6", "5_6"]}, {"ids": ["4_7", "5_7"]}]}],
  "validGates": [{"cz": {}}, {"phasedXz": {}}, {"meas": {}}, {"virtualZpow": {}}]
}`

func newGoogleEngine(t *testing.T, project string) *googleEngine {
	t.Helper()
	e := &googleEngine{finalState: "SUCCESS", deviceSpec: googleTestSpec}
	mux := http.NewServeMux()
	e.srv = httptest.NewServer(mux)
	t.Cleanup(e.srv.Close)
	mux.HandleFunc("/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"access_token": "gcp-token-1"}`))
	})
	var progName, jobName string
	mux.HandleFunc("/projects/"+project+"/processors/", func(w http.ResponseWriter, r *http.Request) {
		if e.deviceSpec == "" || r.Method != "GET" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write([]byte(`{"name": "` + strings.TrimPrefix(r.URL.Path, "/") + `", "deviceSpec": ` + e.deviceSpec + `}`))
	})
	mux.HandleFunc("/projects/"+project+"/programs", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer gcp-token-1" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		json.NewDecoder(r.Body).Decode(&e.program)
		progName, _ = e.program["name"].(string)
		json.NewEncoder(w).Encode(map[string]any{"name": progName})
	})
	mux.HandleFunc("/projects/"+project+"/programs/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		switch {
		case r.Method == "POST" && progName != "" && path == progName+"/jobs":
			json.NewDecoder(r.Body).Decode(&e.job)
			jobName, _ = e.job["name"].(string)
			json.NewEncoder(w).Encode(map[string]any{"name": jobName})
		case r.Method == "GET" && jobName != "" && path == jobName:
			status := map[string]any{"state": e.finalState}
			if e.failure != "" {
				status["failure"] = map[string]any{"errorCode": "SYSTEM_ERROR", "errorMessage": e.failure}
			}
			json.NewEncoder(w).Encode(map[string]any{"name": jobName, "executionStatus": status})
		case r.Method == "GET" && jobName != "" && path == jobName+"/result":
			e.resultFetched = true
			res := e.result
			if res == "" {
				res = googleCirqResult
			}
			w.Write([]byte(`{"parent": "` + jobName + `", "result": ` + res + `}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	return e
}

func (e *googleEngine) config(t *testing.T, project string) *config.GCPConfig {
	return &config.GCPConfig{
		Project:   project,
		Processor: "willow_pink",
		KeyFile:   serviceAccountJSON(t, e.srv.URL+"/oauth/token"),
		BaseURL:   e.srv.URL,
		Shots:     9,
		Extra:     map[string]string{"qubits": "4_5, 4_6", "description": "bell"},
	}
}

func TestRunGoogle_CirqProgramAndResult(t *testing.T) {
	e := newGoogleEngine(t, "test-project")
	got, err := RunGoogle(e.config(t, "test-project"), googleBellQASM)
	if err != nil {
		t.Fatalf("RunGoogle: %v", err)
	}

	// The program is a cirq.google.api.v2.Program in cirq's v2_5 form.
	if name, _ := e.program["name"].(string); !strings.HasPrefix(name, "projects/test-project/programs/prog-") {
		t.Errorf("program name = %q", name)
	}
	code, _ := e.program["code"].(map[string]any)
	if code["@type"] != "type.googleapis.com/cirq.google.api.v2.Program" {
		t.Errorf("code @type = %v", code["@type"])
	}
	if lang, _ := code["language"].(map[string]any); lang["gateSet"] != "v2_5" {
		t.Errorf("language = %v", code["language"])
	}
	raw, _ := json.Marshal(code)
	for _, want := range []string{`"id":"4_5"`, `"id":"4_6"`, `"czpowgate"`, `"phasedxzgate"`, `"measurementgate"`, `"stringValue":"c"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("program lacks %s: %s", want, raw)
		}
	}
	if strings.Contains(string(raw), "OPENQASM") {
		t.Error("program still carries OpenQASM text")
	}

	// The job names its processor in the scheduling config and asks for
	// the shots in a v2 RunContext; the layout is not sent as a job field.
	sel, _ := e.job["schedulingConfig"].(map[string]any)["processorSelector"].(map[string]any)
	if sel["processor"] != "projects/test-project/processors/willow_pink" {
		t.Errorf("processor selector = %v", sel)
	}
	rc, _ := e.job["runContext"].(map[string]any)
	sweeps, _ := rc["parameterSweeps"].([]any)
	if rc["@type"] != "type.googleapis.com/cirq.google.api.v2.RunContext" || len(sweeps) != 1 ||
		sweeps[0].(map[string]any)["repetitions"] != float64(9) {
		t.Errorf("runContext = %v", rc)
	}
	if _, ok := e.job["qubits"]; ok {
		t.Error("the qubit layout leaked into the job body")
	}
	if e.job["description"] != "bell" {
		t.Errorf("extra description not merged: %v", e.job["description"])
	}

	// Results come from GET {job}/result and are keyed by the classical
	// register: q[0] (4_5) -> c[1], q[1] (4_6) -> c[0], bit 0 rightmost.
	if !e.resultFetched {
		t.Error("the result resource was never fetched")
	}
	if !strings.HasPrefix(got.JobID, "projects/test-project/programs/prog-") || !strings.Contains(got.JobID, "/jobs/job-") {
		t.Errorf("JobID = %q", got.JobID)
	}
	want := map[string]int{"01": 3, "10": 3, "11": 3}
	if len(got.Counts) != len(want) {
		t.Fatalf("Counts = %v, want %v", got.Counts, want)
	}
	for k, n := range want {
		if got.Counts[k] != n {
			t.Errorf("Counts = %v, want %v", got.Counts, want)
		}
	}
}

func TestRunGoogle_JobFailureSurfacesError(t *testing.T) {
	e := newGoogleEngine(t, "p")
	e.finalState, e.failure = "FAILURE", "processor offline"
	_, err := RunGoogle(e.config(t, "p"), googleBellQASM)
	if err == nil || !strings.Contains(err.Error(), "processor offline") {
		t.Fatalf("err = %v, want the job's failure message", err)
	}
	if e.resultFetched {
		t.Error("a failed job's result should not be fetched")
	}
}

func TestRunGoogle_JobCancelledSurfacesError(t *testing.T) {
	e := newGoogleEngine(t, "p")
	e.finalState = "CANCELLED"
	if _, err := RunGoogle(e.config(t, "p"), googleBellQASM); err == nil {
		t.Fatal("expected an error when the job reaches CANCELLED state")
	}
}

func TestRunGoogle_CreateProgramHTTPErrorSurfaces(t *testing.T) {
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()

	mux.HandleFunc("/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"access_token": "gcp-token-1"}`))
	})
	mux.HandleFunc("/projects/p/programs", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"error": "permission denied"}`))
	})

	cfg := &config.GCPConfig{
		Project:   "p",
		Processor: "weber",
		KeyFile:   serviceAccountJSON(t, srv.URL+"/oauth/token"),
		BaseURL:   srv.URL,
		Qubits:    []string{"4_5", "4_6"},
	}
	if _, err := RunGoogle(cfg, googleBellQASM); err == nil {
		t.Fatal("expected an error for a non-2xx create-program response")
	}
}

func TestRunGoogle_AuthFailureSurfacesError(t *testing.T) {
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()

	mux.HandleFunc("/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error": "invalid_grant", "error_description": "bad JWT"}`))
	})

	cfg := &config.GCPConfig{
		Project:   "p",
		Processor: "weber",
		KeyFile:   serviceAccountJSON(t, srv.URL+"/oauth/token"),
		BaseURL:   srv.URL,
		Qubits:    []string{"4_5", "4_6"},
	}
	if _, err := RunGoogle(cfg, googleBellQASM); err == nil {
		t.Fatal("expected an error when the OAuth2 token exchange fails")
	}
}

// Circuits Quantum Engine cannot run are refused before any HTTP call.
func TestRunGoogle_RefusedBeforeHTTP(t *testing.T) {
	midCircuit := `OPENQASM 3.0;
include "stdgates.inc";
qubit[2] q;
bit[2] c;
h q[0];
c[0] = measure q[0];
x q[0];
c[1] = measure q[1];
`
	controlFlow := strings.Replace(midCircuit, "x q[0];", "if (c[0] == 1) x q[0];", 1)
	cases := []struct {
		name, qasm string
		qubits     []string
		want       string
	}{
		{"bad id", googleBellQASM, []string{"4_5", "q7"}, "not a GridQubit"},
		{"same qubit twice", googleBellQASM, []string{"4_5", "4_5"}, "twice"},
		{"classical control flow", controlFlow, nil, "control flow"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
			defer srv.Close()
			cfg := &config.GCPConfig{Project: "p", Processor: "weber", KeyFile: "{}", BaseURL: srv.URL, Qubits: tc.qubits}
			_, err := RunGoogle(cfg, tc.qasm)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
			if called {
				t.Error("no HTTP call should be made for a circuit that cannot run")
			}
		})
	}
}

// googleAllOnes answers any program with every measured qubit reading 1 in
// all nine repetitions, so the counts do not depend on where qubits landed.
func googleAllOnes(t *testing.T, program map[string]any) string {
	t.Helper()
	code := program["code"].(map[string]any)
	consts := code["constants"].([]any)
	var recs []string
	for _, c := range consts {
		op, ok := c.(map[string]any)["operationValue"].(map[string]any)
		if !ok || op["measurementgate"] == nil {
			continue
		}
		for _, qi := range op["qubitConstantIndex"].([]any) {
			id := consts[int(qi.(float64))].(map[string]any)["qubit"].(map[string]any)["id"].(string)
			recs = append(recs, `{"qubit": {"id": "`+id+`"}, "results": "/wE="}`)
		}
	}
	return `{"sweepResults": [{"repetitions": 9, "parameterizedResults": [{"measurementResults": [{"key": "c", "qubitMeasurementResults": [` +
		strings.Join(recs, ",") + `]}]}]}]}`
}

// With no layout the circuit is placed and routed on the processor's own
// device specification: a CNOT ladder over three qubits on a 2x3 patch.
func TestRunGoogle_AutoPlacementFromDeviceSpec(t *testing.T) {
	e := newGoogleEngine(t, "p")
	cfg := e.config(t, "p")
	cfg.Extra = nil
	src := "OPENQASM 3.0;\ninclude \"stdgates.inc\";\nqubit[3] q;\nbit[3] c;\nx q[0];\ncx q[0], q[1];\ncx q[0], q[2];\ncx q[1], q[2];\nx q[2];\nc = measure q;\n"
	got, err := runGoogleWithResult(t, e, cfg, src)
	if err != nil {
		t.Fatalf("RunGoogle: %v", err)
	}
	if got.Counts["111"] != 9 || len(got.Counts) != 1 {
		t.Errorf("Counts = %v, want {111: 9}", got.Counts)
	}
	dev, _ := parseGoogleDeviceSpec([]byte(googleTestSpec))
	raw, _ := json.Marshal(e.program["code"])
	var code struct {
		Constants []struct {
			Qubit          *struct{ ID string } `json:"qubit"`
			OperationValue *struct {
				QubitConstantIndex []int           `json:"qubitConstantIndex"`
				CZ                 json.RawMessage `json:"czpowgate"`
			} `json:"operationValue"`
		} `json:"constants"`
	}
	json.Unmarshal(raw, &code)
	czs := 0
	for _, c := range code.Constants {
		if op := c.OperationValue; op != nil && op.CZ != nil {
			a := dev.index(code.Constants[op.QubitConstantIndex[0]].Qubit.ID)
			b := dev.index(code.Constants[op.QubitConstantIndex[1]].Qubit.ID)
			if a < 0 || b < 0 || !dev.coupled(a, b) {
				t.Errorf("CZ on uncoupled qubits %d, %d", a, b)
			}
			czs++
		}
	}
	// Three mutually interacting qubits form a triangle, which a grid does
	// not contain: the best SWAP routing is one SWAP (3 CZ) plus 3 CNOTs.
	if czs != 6 {
		t.Errorf("%d CZs, want 6", czs)
	}
}

// runGoogleWithResult runs RunGoogle with the engine answering the result
// GET with googleAllOnes of the uploaded program.
func runGoogleWithResult(t *testing.T, e *googleEngine, cfg *config.GCPConfig, src string) (*RunResult, error) {
	t.Helper()
	inner := e.srv.Config.Handler
	e.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/result") && e.program != nil {
			e.result = googleAllOnes(t, e.program)
		}
		inner.ServeHTTP(w, r)
	})
	return RunGoogle(cfg, src)
}

func TestRunGoogle_DeviceSpecUnavailable(t *testing.T) {
	e := newGoogleEngine(t, "p")
	e.deviceSpec = ""
	cfg := e.config(t, "p")
	cfg.Extra = nil
	if _, err := RunGoogle(cfg, googleBellQASM); err == nil || !strings.Contains(err.Error(), "device specification") {
		t.Fatalf("err = %v, want a device specification error when there is no layout either", err)
	}
	if e.program != nil {
		t.Error("no program should be uploaded")
	}
	// With a layout it routes inside the layout's grid instead.
	cfg.Qubits = []string{"4_5", "4_6"}
	got, err := RunGoogle(cfg, googleBellQASM)
	if err != nil {
		t.Fatalf("RunGoogle with layout: %v", err)
	}
	if got.Counts["01"] != 3 {
		t.Errorf("Counts = %v", got.Counts)
	}
}

func TestParseGoogleDeviceSpec_RefusesOtherGatesets(t *testing.T) {
	spec := strings.Replace(googleTestSpec, `{"cz": {}}, `, `{"sqrtIswap": {}}, `, 1)
	if _, err := parseGoogleDeviceSpec([]byte(spec)); err == nil || !strings.Contains(err.Error(), "no cz") {
		t.Errorf("err = %v, want a refusal for a gateset without cz", err)
	}
	if _, err := parseGoogleDeviceSpec([]byte(`{}`)); err == nil {
		t.Error("a spec with no qubits should be refused")
	}
}

// Routing: a CNOT between the ends of a 5-qubit line needs SWAPs, every CZ
// lands on a coupler, and measurements follow their qubits.
func TestGoogleRoute_Line(t *testing.T) {
	ids := []string{"0_0", "0_1", "0_2", "0_3", "0_4"}
	dev, err := gridDevice(ids)
	if err != nil {
		t.Fatal(err)
	}
	src := "OPENQASM 3.0;\ninclude \"stdgates.inc\";\nqubit[5] q;\nbit[5] c;\nh q[0];\ncx q[0], q[4];\nswap q[1], q[3];\nc = measure q;\n"
	prog, meas, width, gotIDs, err := googleProgram(src, dev, ids)
	if err != nil {
		t.Fatal(err)
	}
	if width != 5 || len(meas) != 5 || len(gotIDs) != 5 {
		t.Fatalf("width=%d meas=%v ids=%v", width, meas, gotIDs)
	}
	czs := 0
	for _, c := range prog["constants"].([]map[string]any) {
		op, ok := c["operationValue"].(map[string]any)
		if !ok || op["czpowgate"] == nil {
			continue
		}
		czs++
	}
	// q0 and q4 are 4 hops apart: 3 SWAPs (9 CZ) make them neighbours, plus
	// the CNOT itself; the logical swap is a relabelling and costs nothing.
	if czs != 10 {
		t.Errorf("%d CZs, want 10", czs)
	}
	seen := map[int]bool{}
	for _, m := range meas {
		if seen[m.Qubit] {
			t.Errorf("two classical bits read physical qubit %d", m.Qubit)
		}
		seen[m.Qubit] = true
	}
	if _, _, _, _, err := googleProgram(src, dev, ids[:3]); err == nil || !strings.Contains(err.Error(), "layout places 3") {
		t.Errorf("a layout shorter than the circuit should be refused, got %v", err)
	}
	if _, _, _, _, err := googleProgram(src, dev, []string{"0_0", "0_1", "0_2", "0_3", "9_9"}); err == nil || !strings.Contains(err.Error(), "not on the processor") {
		t.Errorf("a layout qubit off the device should be refused, got %v", err)
	}
	split := []string{"0_0", "0_1", "0_2", "2_0", "2_1"}
	splitDev, _ := gridDevice(split)
	if _, _, _, _, err := googleProgram(src, splitDev, split); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Errorf("a gate across disconnected regions should be refused, got %v", err)
	}
}

func TestGoogleProgram_Structure(t *testing.T) {
	prog, meas, width, ids, err := googleProgram(googleBellQASM, nil, []string{"q(3, 4)", "3_5"})
	if err != nil {
		t.Fatal(err)
	}
	if width != 2 || len(meas) != 2 || ids[0] != "3_4" || ids[1] != "3_5" {
		t.Fatalf("width=%d meas=%v ids=%v", width, meas, ids)
	}
	consts := prog["constants"].([]map[string]any)
	moments := prog["circuit"].(map[string]any)["momentIndices"].([]int)
	// H, CNOT = PhasedXZ(H·H) on q0 | CZ | PhasedXZ on q1 | measure.
	var kinds []string
	for _, mi := range moments {
		for _, oi := range consts[mi]["momentValue"].(map[string]any)["operationIndices"].([]int) {
			for k := range consts[oi]["operationValue"].(map[string]any) {
				if k != "qubitConstantIndex" {
					kinds = append(kinds, k)
				}
			}
		}
	}
	want := []string{"phasedxzgate", "phasedxzgate", "czpowgate", "phasedxzgate", "measurementgate"}
	if strings.Join(kinds, " ") != strings.Join(want, " ") {
		t.Errorf("operations by moment = %v, want %v", kinds, want)
	}
	// The measurement lists its qubits in classical-bit order: c[0] is q[1].
	last := consts[moments[len(moments)-1]]["momentValue"].(map[string]any)["operationIndices"].([]int)[0]
	idx := consts[last]["operationValue"].(map[string]any)["qubitConstantIndex"].([]int)
	if consts[idx[0]]["qubit"].(map[string]any)["id"] != "3_5" || consts[idx[1]]["qubit"].(map[string]any)["id"] != "3_4" {
		t.Errorf("measurement qubits = %v", idx)
	}
}

// phasedXZ must reproduce every single-qubit unitary up to global phase,
// including the diagonal, anti-diagonal and near-identity edge cases.
func TestPhasedXZ_RandomUnitaries(t *testing.T) {
	rng := mrand.New(mrand.NewSource(1))
	rz := func(a float64) mat2 { return mat2{{cmplx.Exp(complex(0, -a/2)), 0}, {0, cmplx.Exp(complex(0, a/2))}} }
	ry := func(a float64) mat2 {
		c, s := complex(math.Cos(a/2), 0), complex(math.Sin(a/2), 0)
		return mat2{{c, -s}, {s, c}}
	}
	var us []mat2
	for i := 0; i < 5000; i++ {
		ang := func() float64 { return (rng.Float64()*2 - 1) * 2 * math.Pi }
		u := rz(ang()).mul(ry(ang())).mul(rz(ang()))
		ph := cmplx.Exp(complex(0, ang()))
		for r := 0; r < 2; r++ {
			for c := 0; c < 2; c++ {
				u[r][c] *= ph
			}
		}
		us = append(us, u)
	}
	for _, a := range []float64{0, 1e-13, math.Pi / 2, math.Pi, -math.Pi, 3 * math.Pi / 2} {
		us = append(us, rz(a), ry(math.Pi).mul(rz(a)), ry(a), rz(a).mul(ry(math.Pi/2)))
	}
	us = append(us, hadamard, mat2{{0, 1}, {1, 0}}, mat2{{0, -1i}, {1i, 0}}, mat2{{1, 0}, {0, -1}})
	for i, u := range us {
		x, z, a, ok := phasedXZ(u)
		if !ok {
			if !sameUpToPhase(u, mat2{{1, 0}, {0, 1}}) {
				t.Fatalf("case %d: %v reported as identity", i, u)
			}
			continue
		}
		if !sameUpToPhase(u, phasedXZMatrix(x, z, a)) {
			t.Fatalf("case %d: %v -> PhasedXZ(x=%g, z=%g, a=%g) differs", i, u, x, z, a)
		}
	}
}

// Results are matched by qubit id and refuse what cannot be keyed.
func TestGoogleCounts_Refusals(t *testing.T) {
	meas := []ionqMeasure{{Qubit: 0, Cbit: 1}, {Qubit: 1, Cbit: 0}}
	if _, err := googleCounts([]byte(googleCirqResult), []string{"4_5", "9_9"}, meas, 2, 9); err == nil ||
		!strings.Contains(err.Error(), "not measured") {
		t.Errorf("a missing qubit record should be refused, got %v", err)
	}
	short := strings.Replace(googleCirqResult, `"bQE="`, `"bQ=="`, 1)
	if _, err := googleCounts([]byte(short), []string{"4_5", "4_6"}, meas, 2, 9); err == nil {
		t.Error("fewer result bits than repetitions should be refused")
	}
	if _, err := googleParseResult(json.RawMessage(`{"@type": "type.googleapis.com/other"}`), nil, meas, 2, 9); err == nil {
		t.Error("a result of another type should be refused")
	}
}
