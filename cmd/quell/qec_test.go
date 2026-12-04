package main

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/magnobit/quell/qec"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQECLabStructuredErrorsAndSweep(t *testing.T) {
	cfg := qec.Config{Code: "repetition", Parameter: 3, Decoder: "repetition-reference-v1", Rounds: 2, Shots: 4, Seed: 42, Noise: qec.Noise{X: .01}}
	request := qec.Request{Action: "sweep", Sweep: &qec.SweepRequest{Schema: "quell-qec-sweep-request-v1", Cases: []qec.Config{cfg}}}
	raw, _ := json.Marshal(request)
	w := httptest.NewRecorder()
	serveMux(t.TempDir()).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/qec", bytes.NewReader(raw)))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "quell-qec-sweep-v1") {
		t.Fatal(w.Body.String())
	}
	for _, tc := range []struct{ body, code string }{{`{bad`, "INVALID_REQUEST"}, {`{"action":"assurance-replay","assurance_artifact":{}}`, "INVALID_EVIDENCE"}} {
		w = httptest.NewRecorder()
		serveMux(t.TempDir()).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/qec", strings.NewReader(tc.body)))
		if w.Code != 400 || !strings.Contains(w.Body.String(), tc.code) {
			t.Fatal(w.Body.String())
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w = httptest.NewRecorder()
	serveMux(t.TempDir()).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/qec", bytes.NewReader(raw)).WithContext(ctx))
	if w.Code != 499 || !strings.Contains(w.Body.String(), "CANCELED") {
		t.Fatal(w.Code, w.Body.String())
	}
	file := filepath.Join(t.TempDir(), "bad.json")
	os.WriteFile(file, []byte(`{"action":"sweep"}`), 0600)
	cmd := newRootCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"qec", "sweep", file})
	if e := cmd.ExecuteContext(t.Context()); e == nil {
		t.Fatal("bad sweep accepted")
	}
	var structured map[string]any
	if e := json.Unmarshal(errOut.Bytes(), &structured); e != nil || structured["schema"] != "quell-qec-error-v1" {
		t.Fatal(errOut.String(), e)
	}
}

func TestQECResourceHandlerAndStrictArtifact(t *testing.T) {
	fixture, e := os.ReadFile("../../examples/qec/resources.json")
	if e != nil {
		t.Fatal(e)
	}
	w := httptest.NewRecorder()
	serveMux(t.TempDir()).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/qec", bytes.NewReader(fixture)))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	var result struct {
		Data qec.ResourceEstimate `json:"data"`
	}
	if e = json.Unmarshal(w.Body.Bytes(), &result); e != nil {
		t.Fatal(e)
	}
	if result.Data.Physical.TotalPhysicalQubits != 102 || *result.Data.DurationNS != 28000 {
		t.Fatal(result)
	}
	request := qec.Request{Action: "resources-replay", ResourceArtifact: &result.Data}
	body, _ := json.Marshal(request)
	w = httptest.NewRecorder()
	serveMux(t.TempDir()).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/qec", bytes.NewReader(body)))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if _, e = decodeQEC(strings.NewReader(`{"action":"resources","resources":{"schema":"quell-ft-resource-request-v1","invented":true}}`)); e == nil {
		t.Fatal("unknown resource field accepted")
	}
}

func TestQECStrictRequestAndNamespace(t *testing.T) {
	for _, body := range []string{`{"config":{"code":"repetition","parameter":3,"unknown":1}}`, `{} {}`, `{"action":"run","config":{"code":"repetition","parameter":3,"noise":{"x":2}}}`} {
		request, e := decodeQEC(strings.NewReader(body))
		if e == nil {
			_, e = qec.Execute(t.Context(), request)
		}
		if e == nil {
			t.Fatal("invalid QEC request accepted", body)
		}
	}
}
func TestQECLiveHandlerSemantics(t *testing.T) {
	mux := serveMux(t.TempDir())
	request := httptest.NewRequest(http.MethodPost, "/qec", strings.NewReader(`{"action":"run","config":{"code":"repetition","parameter":3,"rounds":3,"seed":42,"injections":[{"round":2,"shot":0,"qubit":1,"pauli":"X"}]}}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, request)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	var out struct {
		Schema string     `json:"schema"`
		Data   qec.Result `json:"data"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
		t.Fatal(e)
	}
	if out.Schema != "quell-qec-api-v1" || out.Data.Shots[0].Rounds[1].Observed != "11" || out.Data.Shots[0].Rounds[2].DetectionEvents != "00" {
		t.Fatal(out)
	}
	bad := httptest.NewRequest(http.MethodPost, "/qec", strings.NewReader(`{"action":"inspect","config":{"code":"repetition","parameter":3,"decoder":"mwpm"}}`))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, bad)
	if w.Code != 400 || !bytes.Contains(w.Body.Bytes(), []byte("no fallback")) {
		t.Fatal(w.Body.String())
	}
}
