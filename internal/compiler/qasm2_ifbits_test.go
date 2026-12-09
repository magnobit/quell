// Copyright 2026 Magnobit, Inc. All rights reserved.

package compiler_test

import (
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/compiler"
	"github.com/magnobit/quell/internal/parser"
)

// OpenQASM 2 can only test a whole register, so a program that branches on
// one bit must give every classical bit its own register.
func TestOpenQASM2IFUsesPerBitRegisters(t *testing.T) {
	circ, err := parser.Parse("X 1\nH 0\nMEASURE 1\nMEASURE 0\nIF c[0]==1 X 2\nIF c[1]==0 { Z 2 }\nELSE { Y 2 }\nMEASURE 2\n")
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := compiler.Compile(circ, compiler.TargetOpenQASM2, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"creg c0[1];", "creg c2[1];", "measure q[1] -> c1[0];", "if(c0==1) x q[2];", "if(c1==0) z q[2];", "if(c1==1) y q[2];"} {
		if !strings.Contains(code, want) {
			t.Errorf("missing %q in:\n%s", want, code)
		}
	}
	for _, bad := range []string{"if(c==", "if(c[", "creg c["} {
		if strings.Contains(code, bad) {
			t.Errorf("unexpected %q in:\n%s", bad, code)
		}
	}
}

func TestOpenQASM2WithoutIFKeepsOneRegister(t *testing.T) {
	circ, _ := parser.Parse("H 0\nCNOT 0 1\nMEASURE\n")
	code, _, err := compiler.Compile(circ, compiler.TargetOpenQASM2, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(code, "creg c[2];") || !strings.Contains(code, "measure q -> c;") {
		t.Fatalf("got:\n%s", code)
	}
}
