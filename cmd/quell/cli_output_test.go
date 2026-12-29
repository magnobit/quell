// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A redirected program must be the program and nothing else.
func TestCompile_StdoutHoldsOnlyTheProgram(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a.quell")
	if err := os.WriteFile(src, []byte("H 0\nH 0\nX 0\nMEASURE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{nil, {"--device", "linear-5"}} {
		var out, notes bytes.Buffer
		cmd := newCompileCmd()
		cmd.SetArgs(append([]string{"--target", "qiskit", src}, extra...))
		cmd.SetOut(&out)
		cmd.SetErr(&notes)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "Optimizer:") || strings.Contains(out.String(), "Device ") || !strings.Contains(out.String(), "qiskit") {
			t.Errorf("%v stdout:\n%s", extra, out.String())
		}
		if notes.Len() == 0 {
			t.Errorf("%v: the notes are gone", extra)
		}
	}
}

func TestLoadConfig_BadFileIsAnError(t *testing.T) {
	t.Chdir(t.TempDir())
	if cfg, err := loadConfigFrom(""); err != nil || cfg.Backend != "local" {
		t.Fatalf("no file: %+v %v", cfg, err)
	}
	put := func(name, content string) {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("good.yml", "local:\n  shots: 3\n")
	if cfg, err := loadConfigFrom("good.yml"); err != nil || cfg.Local.Shots != 3 {
		t.Fatalf("good file: %+v %v", cfg, err)
	}
	put("bad.yml", "local: [shots")
	for _, path := range []string{"missing.yml", "bad.yml"} {
		if _, err := loadConfigFrom(path); err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: %v", path, err)
		}
	}
	put("quell.config.yaml", "local: [shots")
	if _, err := loadConfigFrom(""); err == nil {
		t.Error("a malformed quell.config.yaml was ignored")
	}
}
