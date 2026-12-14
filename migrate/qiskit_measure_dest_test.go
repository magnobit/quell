package migrate_test

import (
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/migrate"
	"github.com/magnobit/quell/simulate"
)

// Results must land in the classical bits the Qiskit program named.
func TestQiskitMeasureDestinations(t *testing.T) {
	src := "from qiskit import QuantumCircuit\nqc = QuantumCircuit(3, 3)\nqc.x(0)\nqc.measure(0, 2)\nqc.measure([1, 2], [1, 0])\n"
	r, err := migrate.ToQuell(src, "qiskit")
	if err != nil || len(r.Warnings) > 0 {
		t.Fatalf("err=%v warnings=%v\n%s", err, r.Warnings, r.Quell)
	}
	for _, want := range []string{"MEASURE 0 -> c[2]", "MEASURE 1\n", "MEASURE 2 -> c[0]"} {
		if !strings.Contains(r.Quell+"\n", want) {
			t.Fatalf("missing %q in:\n%s", want, r.Quell)
		}
	}
	// Qubit 0 is |1> and lands in c[2]: the same classical result as
	// flipping qubit 2 and measuring every qubit into its own clbit.
	got := classicalKey(t, r.Quell)
	if want := classicalKey(t, "X 2\nMEASURE\n"); got != want {
		t.Fatalf("classical result %q, want %q (c[2] set)\n%s", got, want, r.Quell)
	}
}

func classicalKey(t *testing.T, quell string) string {
	t.Helper()
	c, err := parser.Parse(quell)
	if err != nil {
		t.Fatalf("%v\n%s", err, quell)
	}
	// Classical-register counts, which is what hardware reports.
	res, err := simulate.RunProgramOpts(ir.Lower(c), simulate.Options{Shots: 32, CaptureClassical: true, Seed: 7})
	if err != nil {
		t.Fatalf("%v\n%s", err, quell)
	}
	counts := res.ClassicalCounts
	if len(counts) != 1 {
		t.Fatalf("want one deterministic outcome, got %v", counts)
	}
	for k := range counts {
		return k
	}
	return ""
}

func TestQiskitMeasureAllForms(t *testing.T) {
	for _, line := range []string{
		"qc.measure(range(qc.num_qubits), range(qc.num_qubits))",
		"qc.measure(qc.qubits, qc.clbits)",
		"qc.measure_all()",
	} {
		r, err := migrate.ToQuell("from qiskit import QuantumCircuit\nqc = QuantumCircuit(2, 2)\nqc.h(0)\n"+line+"\n", "qiskit")
		if err != nil || len(r.Warnings) > 0 || !strings.Contains(r.Quell, "\nMEASURE") {
			t.Fatalf("%s: err=%v warnings=%v\n%s", line, err, r.Warnings, r.Quell)
		}
	}
}
