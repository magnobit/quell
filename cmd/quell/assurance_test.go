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

func TestAssuranceHTTPAndCLI(t *testing.T) {
	mux := http.NewServeMux()
	registerAssurance(mux)
	for _, tc := range []struct {
		body     string
		code     int
		contains string
	}{
		{`{"action":"verify","code":"H 0\nH 0\n","candidate":"RZ 0 0\n"}`, 200, "TESTED_WITH_TOLERANCE"},
		{`{"action":"verify","code":"H 0\n","candidate":"X 0\n"}`, 200, "FAILED"},
		{`{"action":"advise","code":"H 0\n","target":{"memory_bytes":1}}`, 400, "exceeds budget"},
		{`{"action":"unknown"}`, 400, "unsupported assurance"},
		{`{"action":"verify","extra":true}`, 400, "unknown field"},
		{`{} {}`, 400, "one JSON"},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", "/assurance", strings.NewReader(tc.body)))
		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.contains) {
			t.Fatal(rec.Code, rec.Body.String())
		}
	}
	path := filepath.Join(t.TempDir(), "request.json")
	if e := os.WriteFile(path, []byte(`{"action":"verify","code":"H 0\n","candidate":"X 0\n"}`), 0600); e != nil {
		t.Fatal(e)
	}
	cmd := newAssuranceCmd()
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{path})
	if e := cmd.Execute(); e == nil {
		t.Fatal("CLI did not fail incorrect transformation")
	}
	var result map[string]any
	if e := json.Unmarshal(output.Bytes(), &result); e != nil {
		t.Fatal(e, output.String())
	}
	if result["schema"] != "quell-assurance-v1" {
		t.Fatal(result)
	}
}
