package qasmimport_test

import (
	"math/cmplx"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/simulate"
)

// sameUpToPhase compares states ignoring a global phase: |<want|got>| = 1.
func sameUpToPhase(t *testing.T, got, want []complex128, ctx string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: dim %d vs %d", ctx, len(got), len(want))
	}
	var ip complex128
	for i := range got {
		ip += cmplx.Conj(want[i]) * got[i]
	}
	if f := cmplx.Abs(ip); f < 1-1e-9 {
		t.Fatalf("%s: overlap %.9f, want 1\n got=%v\nwant=%v", ctx, f, got, want)
	}
}

// These three were wrong before (CH as CRY(π/2), ECR missing its second
// RZX, cu unsupported). Each reference is built a different way from the
// importer's lowering.
func TestStandardGatesAgainstIndependentReferences(t *testing.T) {
	cases := []struct{ name, qasm, ref string }{
		// qelib1.inc's own ch definition.
		{"ch", "ch q[2], q[0];\n",
			"H 0\nSDG 0\nCNOT 2 0\nH 0\nT 0\nCNOT 2 0\nT 0\nH 0\nS 0\nX 0\nS 2\n"},
		// Qiskit's exported ecr definition (equal up to global phase).
		{"ecr", "ecr q[0], q[2];\n", "S 0\nSX 2\nCNOT 0 2\nX 0\n"},
		// cu by ZYZ: P(γ)·P((φ+λ)/2) on the control, CRZ(λ), CRY(θ), CRZ(φ).
		{"cu", "cu(0.73, -1.21, 2.05, 0.4) q[1], q[2];\n",
			"P 0.4 1\nCRZ 2.05 1 2\nCRY 0.73 1 2\nCRZ -1.21 1 2\nP 0.42 1\n"},
		{"cu3", "cu3(0.73, -1.21, 2.05) q[2], q[0];\n",
			"CRZ 2.05 2 0\nCRY 0.73 2 0\nCRZ -1.21 2 0\nP 0.42 2\n"},
	}
	for _, tc := range cases {
		got := amps(t, stripMeasure(convertOK(t, qasm3(tc.qasm))))
		want := amps(t, prep3Quell+tc.ref)
		sameUpToPhase(t, got, want, tc.name)
	}
}

// A cu with symbolic angles binds to the same state as the constant form.
func TestCUSymbolic(t *testing.T) {
	head := "OPENQASM 3.0;\ninclude \"stdgates.inc\";\ninput float theta;\ninput float g;\nqubit[2] q;\nh q[0];\nry(0.3) q[1];\n"
	out := convertOK(t, head+"cu(theta/2, -theta, 2*g, g) q[0], q[1];\n")
	c, err := parser.Parse(stripMeasure(out))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	bound, err := ir.Bind(ir.Lower(c), map[string]float64{"theta": 1.1, "g": 0.35})
	if err != nil {
		t.Fatal(err)
	}
	sv, err := simulate.EvolveUnitary(bound)
	if err != nil {
		t.Fatal(err)
	}
	want := amps(t, stripMeasure(convertOK(t, head+"cu(0.55, -1.1, 0.7, 0.35) q[0], q[1];\n")))
	sameState(t, sv.Amplitudes(), want, "symbolic cu")
}
