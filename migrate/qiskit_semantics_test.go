package migrate_test

import (
	"math/cmplx"
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/migrate"
	"github.com/magnobit/quell/simulate"
)

func state(t *testing.T, quell string) []complex128 {
	t.Helper()
	var b strings.Builder
	for _, l := range strings.Split(quell, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "MEASURE") {
			b.WriteString(l + "\n")
		}
	}
	c, err := parser.Parse(b.String())
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, quell)
	}
	sv, err := simulate.EvolveUnitary(ir.Lower(c))
	if err != nil {
		t.Fatal(err)
	}
	return sv.Amplitudes()
}

// qc.cp(λ) used to become CRZ(λ), which gives different measurement results.
func TestQiskitCPIsControlledPhase(t *testing.T) {
	src := `from qiskit import QuantumCircuit
import numpy as np
qc = QuantumCircuit(2, 2)
qc.ry(0.7, 0)
qc.ry(1.9, 1)
qc.cp(np.pi/3, 0, 1)
qc.measure(range(2), range(2))
`
	r, err := migrate.ToQuell(src, "qiskit")
	if err != nil {
		t.Fatalf("%v\n%s", err, r.Quell)
	}
	if len(r.Warnings) > 0 {
		t.Fatalf("warnings: %v\n%s", r.Warnings, r.Quell)
	}
	got := state(t, r.Quell)
	want := state(t, "RY 0.7 0\nRY 1.9 1\nP (PI/3)/2 0\nP (PI/3)/2 1\nCNOT 0 1\nP -(PI/3)/2 1\nCNOT 0 1\n")
	for i := range got {
		if cmplx.Abs(got[i]-want[i]) > 1e-9 {
			t.Fatalf("amp %d: %v want %v\n%s", i, got[i], want[i], r.Quell)
		}
	}
	if !strings.Contains(r.Quell, "MEASURE 0\nMEASURE 1") {
		t.Fatalf("measure(range(2)) dropped:\n%s", r.Quell)
	}
}

func TestQiskitDroppedCodeIsReported(t *testing.T) {
	for name, src := range map[string]string{
		"library append": "from qiskit import QuantumCircuit\nfrom qiskit.circuit.library import QFT\nqc = QuantumCircuit(3)\nqc.h(0)\nqc.append(QFT(3), [0,1,2])\nqc.measure_all()\n",
		"compose":        "from qiskit import QuantumCircuit\nqc = QuantumCircuit(2)\nqc.h(0)\nqc = qc.compose(other)\nqc.measure_all()\n",
		"variable":       "from qiskit import QuantumCircuit\nqc = QuantumCircuit(1)\ntheta = 0.5\nqc.rx(theta, 0)\nqc.measure_all()\n",
	} {
		r, err := migrate.ToQuell(src, "qiskit")
		if err == nil && len(r.Warnings) == 0 {
			t.Errorf("%s: dropped code was not reported:\n%s", name, r.Quell)
		}
	}
}

// Qiskit Parameters become PARAMs; expressions such as theta/2 stay symbolic
// and bind at run time. np.pi with spaces around operators stays one token.
func TestQiskitParametersAndNumpyPi(t *testing.T) {
	src := `from qiskit import QuantumCircuit
from qiskit.circuit import Parameter
import numpy as np
theta = Parameter("θ")
qc = QuantumCircuit(2, 2)
qc.ry(np.pi / 4, 0)
qc.h(1)
qc.rx(theta/2, 0)
qc.cp(theta, 0, 1)
qc.measure([0, 1], [0, 1])
`
	r, err := migrate.ToQuell(src, "qiskit")
	if err != nil || len(r.Warnings) > 0 {
		t.Fatalf("err=%v warnings=%v\n%s", err, r.Warnings, r.Quell)
	}
	if !strings.Contains(r.Quell, "PARAM theta") {
		t.Fatalf("Parameter not declared:\n%s", r.Quell)
	}
	c, err := parser.Parse(r.Quell)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, l := range strings.Split(r.Quell, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "MEASURE") {
			b.WriteString(l + "\n")
		}
	}
	c, err = parser.Parse(b.String())
	if err != nil {
		t.Fatal(err)
	}
	bound, err := ir.Bind(ir.Lower(c), map[string]float64{"theta": 1.1})
	if err != nil {
		t.Fatal(err)
	}
	sv, err := simulate.EvolveUnitary(bound)
	if err != nil {
		t.Fatal(err)
	}
	want := state(t, "RY PI/4 0\nH 1\nRX 0.55 0\nP 0.55 0\nP 0.55 1\nCNOT 0 1\nP -0.55 1\nCNOT 0 1\n")
	got := sv.Amplitudes()
	for i := range got {
		if cmplx.Abs(got[i]-want[i]) > 1e-9 {
			t.Fatalf("amp %d: %v want %v\n%s", i, got[i], want[i], r.Quell)
		}
	}
}
