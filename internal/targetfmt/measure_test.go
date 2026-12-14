// Copyright 2026 Magnobit, Inc. All rights reserved.

package targetfmt

import (
	"strings"
	"testing"
)

// The provider programs keep the circuit's measurement destinations and do
// not measure qubits the circuit left unmeasured.
func TestMeasureDestinationsKept(t *testing.T) {
	src := "OPENQASM 3.0;\nqubit[2] q;\nbit[3] c;\nx q[0];\nh q[1];\nc[2] = measure q[0];\n"
	quil, err := RigettiQuil(src)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(quil, "DECLARE ro BIT[3]") || !strings.Contains(quil, "MEASURE 0 ro[2]") || strings.Contains(quil, "MEASURE 1") {
		t.Fatalf("quil:\n%s", quil)
	}
	qasm, err := QuantinuumOpenQASM(src)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(qasm, "creg c[3];") || !strings.Contains(qasm, "measure q[0] -> c[2];") || strings.Contains(qasm, "measure q[1]") {
		t.Fatalf("qasm:\n%s", qasm)
	}
}

// Quantinuum H-series and Rigetti measure and reset mid-circuit, so a
// dynamic circuit is kept in source order for them; Pasqal measures once at
// the end and refuses it.
func TestMidCircuitMeasurementKeptInOrder(t *testing.T) {
	src := "OPENQASM 3.0;\nqubit[2] q;\nbit[2] c;\nh q[0];\nc[0] = measure q[0];\nreset q[0];\nx q[0];\ncx q[0], q[1];\nc[0] = measure q[1];\nc[1] = measure q[0];\n"
	c, err := ParseOpenQASM(src)
	if err != nil || !c.Dynamic {
		t.Fatalf("dynamic circuit: %v dynamic=%v", err, c != nil && c.Dynamic)
	}
	qasm, err := QuantinuumOpenQASM(src)
	if err != nil {
		t.Fatal(err)
	}
	want := "h q[0];\nmeasure q[0] -> c[0];\nreset q[0];\nx q[0];\ncx q[0], q[1];\nmeasure q[1] -> c[0];\nmeasure q[0] -> c[1];\n"
	if !strings.HasSuffix(qasm, want) {
		t.Errorf("quantinuum:\n%s", qasm)
	}
	quil, err := RigettiQuil(src)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(quil, "MEASURE 0 ro[0]\nRESET 0\nX 0\nCNOT 0 1\nMEASURE 1 ro[0]\nMEASURE 0 ro[1]\n") {
		t.Errorf("quil:\n%s", quil)
	}
	for _, s := range []string{src, "OPENQASM 2.0;\ninclude \"qelib1.inc\";\nqreg q[1];\ncreg c[2];\nmeasure q[0] -> c[0];\nmeasure q[0] -> c[1];\n"} {
		if _, err := PasqalPulser(s); err == nil || !strings.Contains(err.Error(), "mid-circuit") {
			t.Errorf("pasqal accepted a dynamic circuit (%v):\n%s", err, s)
		}
	}
}
