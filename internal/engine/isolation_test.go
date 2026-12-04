package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRH2PythonImportIsolation(t *testing.T) {
	d := t.TempDir()
	marker := filepath.Join(d, "executed")
	module := "from pathlib import Path\nPath(" + fmtPythonPath(marker) + ").write_text('unsafe')\n"
	if e := os.WriteFile(filepath.Join(d, "rh2_injected.py"), []byte(module), 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PYTHONPATH", d)
	raw, e := pythonStdin(context.Background(), "import sys,importlib.util; print(sys.flags.isolated); print(importlib.util.find_spec('rh2_injected'))", nil)
	if e != nil {
		t.Fatal(e, string(raw))
	}
	if !strings.Contains(strings.ReplaceAll(string(raw), "\r\n", "\n"), "1\nNone") {
		t.Fatal(string(raw))
	}
	if _, e := os.Stat(marker); !os.IsNotExist(e) {
		t.Fatal("import path executed")
	}
}
func fmtPythonPath(path string) string { return "r'" + strings.ReplaceAll(path, "'", "\\'") + "'" }
