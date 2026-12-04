// Copyright 2026 Magnobit, Inc. All rights reserved.

package format

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExamplesFormatTwice(t *testing.T) {
	matches, err := filepath.Glob(filepath.Join("..", "examples", "*.quell"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) == 0 {
		t.Fatal("no examples")
	}
	for _, path := range matches {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		src := strings.ReplaceAll(string(raw), "\r\n", "\n")
		once := Format(src)
		twice := Format(once)
		if once != twice {
			t.Fatalf("%s is not idempotent", filepath.Base(path))
		}
	}
}
