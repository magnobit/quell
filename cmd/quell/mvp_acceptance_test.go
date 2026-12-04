package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMVPLabsHTTP(t *testing.T) {
	dir := t.TempDir()
	mux := serveMux(dir)
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	if got := get("/bench/latest"); got.Code != http.StatusNotFound {
		t.Fatalf("missing artifact: %d", got.Code)
	}
	if err := os.WriteFile(filepath.Join(dir, "latest.json"), []byte(`{"schema_version":"quell-benchmark-v2","rows":[{"workload":"bell_2","status":"measured"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := get("/bench/latest"); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "bell_2") {
		t.Fatalf("%d %s", got.Code, got.Body)
	}
	if got := get("/devices"); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "linear-5") {
		t.Fatalf("%d %s", got.Code, got.Body)
	}
	explain := func(code string) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]any{"code": code, "device": "linear-5", "routing": "sabre", "routing_seed": 17})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/explain", bytes.NewReader(body)))
		return w
	}
	w := explain("H 0\nCNOT 0 3\nMEASURE\n")
	var result struct {
		Original  string `json:"original_ir"`
		Optimized string `json:"optimized_ir"`
		Routing   struct {
			Swaps int `json:"inserted_swaps"`
			Seed  int `json:"seed"`
		} `json:"routing"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || result.Routing.Swaps < 1 || result.Routing.Seed != 17 || result.Original == result.Optimized {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	w = explain("H 0\nRESET 0\n")
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "RESET") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestPrepareHTTPReusesCheckedSource(t *testing.T) {
	mux := serveMux(t.TempDir())
	for i := range 2 {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/prepare", strings.NewReader(`{"code":"PARAM theta : angle\nRY theta 0\n"}`))
		mux.ServeHTTP(w, r)
		var result struct {
			Schema string `json:"schema_version"`
			Hit    bool   `json:"cache_hit"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if w.Code != 200 || result.Schema != "quell-prepared-v1" || result.Hit != (i == 1) {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
}
