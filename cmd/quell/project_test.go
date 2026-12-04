package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestStandaloneProjectJourney(t *testing.T) {
	root := filepath.Join(t.TempDir(), "sample-app")
	invoke := func(args ...string) {
		t.Helper()
		cmd := newRootCmd()
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	invoke("init", root)
	invoke("check", root)
	invoke("fmt", root)
	invoke("fmt", "--check", root)
	invoke("check", root)
	invoke("test", root, "--json")
	out := filepath.Join(root, "app.json")
	invoke("build", root, "--output", out)
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var app map[string]any
	if err := json.Unmarshal(data, &app); err != nil || app["schema_version"] != "quell-app-v1" {
		t.Fatalf("%s %v", data, err)
	}
}
