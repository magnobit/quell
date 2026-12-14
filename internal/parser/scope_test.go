// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser

import (
	"fmt"
	"strings"
	"testing"
)

func gatesOf(c *Circuit) string {
	var b []string
	for _, in := range c.Instructions {
		b = append(b, fmt.Sprintf("%s%v", in.Gate, in.Qubits))
	}
	return strings.Join(b, " ")
}

func TestForBodyCallsGate(t *testing.T) {
	src := "GATE bell a b {\n  H a\n  CNOT a b\n}\nFOR i IN 0..2 {\n  bell i 3\n}\nMEASURE\n"
	c, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	want := "H[0] CNOT[0 3] H[1] CNOT[1 3] H[2] CNOT[2 3] MEASURE[]"
	if got := gatesOf(c); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestForBodyCallsQuantumFnOnRegister(t *testing.T) {
	src := strings.Join([]string{
		"quantum fn flip(q: qubit) {",
		"    X q",
		"}",
		"qubit r[3]",
		"FOR i IN 0..2 {",
		"  flip r[i]",
		"}",
		"MEASURE",
		"",
	}, "\n")
	c, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if got := gatesOf(c); !strings.HasPrefix(got, "X[0] X[1] X[2]") {
		t.Fatalf("got %s", got)
	}
}

func TestGateBodyCallsGate(t *testing.T) {
	src := "GATE hh a {\n  H a\n  H a\n}\nGATE twice a b {\n  hh a\n  CNOT a b\n}\ntwice 1 0\nMEASURE\n"
	c, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if got := gatesOf(c); got != "H[1] H[1] CNOT[1 0] MEASURE[]" {
		t.Fatalf("got %s", got)
	}
}

// A gate defined inside a FOR body does not leak into the program.
func TestBodyDefinitionStaysLocal(t *testing.T) {
	src := "FOR i IN 0..0 {\n  GATE inner a {\n    X a\n  }\n  inner 0\n}\ninner 0\nMEASURE\n"
	if _, err := Parse(src); err == nil || !strings.Contains(strings.ToLower(err.Error()), "inner") {
		t.Fatalf("want unknown gate inner, got %v", err)
	}
}

// Self-recursive gates stop at the parse depth limit instead of hanging.
func TestRecursiveGateIsBounded(t *testing.T) {
	src := "GATE loop a {\n  loop a\n}\nloop 0\nMEASURE\n"
	if _, err := Parse(src); err == nil {
		t.Fatal("recursive gate must fail")
	}
}
