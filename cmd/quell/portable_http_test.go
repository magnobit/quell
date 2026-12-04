package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/magnobit/quell/portable"
)

func TestPortableHTTPCompatibility(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/portable/check", strings.NewReader(`{"code":"H 0\nCNOT 0 1\nMEASURE\n","target":{"device":"directed-ring-5","shots":128}}`))
	out := httptest.NewRecorder()
	serveMux(t.TempDir()).ServeHTTP(out, req)
	var variant portable.Variant
	if err := json.Unmarshal(out.Body.Bytes(), &variant); err != nil || out.Code != http.StatusOK ||
		variant.Compatibility.Status != portable.RequiresLowering || variant.Resources == nil ||
		len(variant.LogicalToPhysical) != 2 || variant.Verification != "compiler_checked" {
		t.Fatalf("%d: %s", out.Code, out.Body.String())
	}
}

func TestPortableHTTPPlanAndExecute(t *testing.T) {
	mux := serveMux(t.TempDir())
	payload := `{"code":"PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\nMEASURE\n","target":{"parameters":{"theta":0.4},"observables":["z"],"seed":42,"shots":128}}`
	out := httptest.NewRecorder()
	mux.ServeHTTP(out, httptest.NewRequest(http.MethodPost, "/portable/plan", strings.NewReader(payload)))
	if out.Code != http.StatusOK {
		t.Fatal(out.Body.String())
	}
	var plan portable.Plan
	if err := json.Unmarshal(out.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	request := struct {
		Code string        `json:"code"`
		Plan portable.Plan `json:"plan"`
	}{"PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\nMEASURE\n", plan}
	raw, _ := json.Marshal(request)
	out = httptest.NewRecorder()
	mux.ServeHTTP(out, httptest.NewRequest(http.MethodPost, "/portable/run", strings.NewReader(string(raw))))
	var result portable.Execution
	if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil || out.Code != http.StatusOK || math.Abs(result.Expectations["z"]-math.Cos(.4)) > 1e-10 || result.ResultID == "" {
		t.Fatalf("%d %s", out.Code, out.Body.String())
	}
}

func TestHybridHTTPRejectsUnhonoredDevice(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/portable/hybrid", strings.NewReader(`{"code":"PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\n","target":{"device":"directed-ring-5","observables":["z"]}}`))
	out := httptest.NewRecorder()
	serveMux(t.TempDir()).ServeHTTP(out, request)
	if out.Code != http.StatusUnprocessableEntity || !strings.Contains(out.Body.String(), "device routing is unsupported") {
		t.Fatalf("%d %s", out.Code, out.Body.String())
	}
}
