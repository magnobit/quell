// Copyright 2026 Magnobit, Inc. All rights reserved.

package migrate

import (
	"strings"
	"testing"
)

func TestQiskitMeasureDestinations(t *testing.T) {
	src := "from qiskit import QuantumCircuit\nqc = QuantumCircuit(3, 3)\nqc.h(0)\nqc.measure(0, 2)\nqc.measure([1, 2], [1, 0])\nqc.measure(range(qc.num_qubits), range(qc.num_qubits))\n"
	r, err := ToQuell(src, "qiskit")
	if err != nil {
		t.Fatal(err)
	}
	out := r.Quell
	for _, want := range []string{"MEASURE 0 -> c[2]", "MEASURE 1\n", "MEASURE 2 -> c[0]", "\nMEASURE"} {
		if !strings.Contains(out+"\n", want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
