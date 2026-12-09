// Copyright 2026 Magnobit, Inc. All rights reserved.

package qasmimport

import (
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/parser"
)

func convertOK(t *testing.T, src string) Result {
	t.Helper()
	r, err := Convert(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.Parse(r.Quell); err != nil {
		t.Fatalf("parse: %v\n%s", err, r.Quell)
	}
	return r
}

// if(c==1) is a whole-register test in OpenQASM 2: it must not become a
// test of bit 0 alone.
func TestImportRegisterEqualityIsWholeRegister(t *testing.T) {
	r := convertOK(t, "OPENQASM 2.0;\ninclude \"qelib1.inc\";\nqreg q[3];\ncreg c[3];\nx q[1];\nh q[0];\nmeasure q[1] -> c[1];\nmeasure q[0] -> c[0];\nif(c==1) x q[2];\n")
	if !strings.Contains(r.Quell, "IF c == 1 {") || strings.Contains(r.Quell, "IF c[0]") {
		t.Fatalf("got:\n%s", r.Quell)
	}
}

func TestImportRegisterEqualityWithElse(t *testing.T) {
	r := convertOK(t, "OPENQASM 2.0;\ninclude \"qelib1.inc\";\nqreg q[2];\ncreg c[2];\nh q[0];\nmeasure q[0] -> c[0];\nif(c==1) x q[1];\nelse z q[1];\n")
	if !strings.Contains(r.Quell, "IF c == 1 {") || !strings.Contains(r.Quell, "ELSE {") {
		t.Fatalf("got:\n%s", r.Quell)
	}
}

// Registers are laid out in declaration order and measure destinations are
// honoured.
func TestImportCregOffsetsAndMeasureDestinations(t *testing.T) {
	r := convertOK(t, "OPENQASM 2.0;\ninclude \"qelib1.inc\";\nqreg q[3];\ncreg a[1];\ncreg b[2];\nh q[0];\nmeasure q[0] -> b[1];\nmeasure q[2] -> a[0];\nif(b[1]==1) x q[1];\n")
	for _, want := range []string{"MEASURE 0 -> c[2]", "MEASURE 2 -> c[0]", "IF c[2]==1 X 1"} {
		if !strings.Contains(r.Quell, want) {
			t.Errorf("missing %q in:\n%s", want, r.Quell)
		}
	}
}

func TestImportMultiBitRegisterAmongSeveralWarns(t *testing.T) {
	r := convertOK(t, "OPENQASM 2.0;\ninclude \"qelib1.inc\";\nqreg q[2];\ncreg a[1];\ncreg b[2];\nmeasure q[0] -> b[1];\nif(b==2) x q[1];\n")
	if strings.Contains(r.Quell, "IF ") || len(r.Warnings) == 0 {
		t.Fatalf("expected a warning and no IF:\n%s\n%v", r.Quell, r.Warnings)
	}
}
