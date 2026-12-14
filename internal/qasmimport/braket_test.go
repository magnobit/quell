package qasmimport_test

import "testing"

// Amazon Braket's OpenQASM 3 export uses its own gate names. Each one must
// give the same state as the standard-library gate it aliases.
func TestBraketGateNamesMatchStandard(t *testing.T) {
	cases := []struct{ braket, std string }{
		{"si q[0];\n", "sdg q[0];\n"},
		{"ti q[1];\n", "tdg q[1];\n"},
		{"v q[2];\n", "sx q[2];\n"},
		{"vi q[0];\n", "sxdg q[0];\n"},
		{"phaseshift(0.6) q[1];\n", "p(0.6) q[1];\n"},
		{"cphaseshift(1.1) q[0], q[2];\n", "cp(1.1) q[0], q[2];\n"},
		{"ccnot q[0], q[1], q[2];\n", "ccx q[0], q[1], q[2];\n"},
		{"xx(0.4) q[0], q[1];\n", "rxx(0.4) q[0], q[1];\n"},
		{"yy(0.4) q[1], q[2];\n", "ryy(0.4) q[1], q[2];\n"},
		{"zz(0.4) q[0], q[2];\n", "rzz(0.4) q[0], q[2];\n"},
		{"cnot q[2], q[0];\n", "cx q[2], q[0];\n"},
	}
	for _, tc := range cases {
		got := amps(t, stripMeasure(convertOK(t, qasm3(tc.braket))))
		want := amps(t, stripMeasure(convertOK(t, qasm3(tc.std))))
		sameState(t, got, want, tc.braket)
	}
}

// Braket's own export shape: bit register, measure assignment, no include.
func TestBraketExportShape(t *testing.T) {
	src := "OPENQASM 3.0;\nbit[2] b;\nqubit[2] q;\nh q[0];\ncnot q[0], q[1];\nb[0] = measure q[0];\nb[1] = measure q[1];\n"
	got := amps(t, stripMeasure(convertOK(t, src)))
	want := amps(t, "H 0\nCNOT 0 1\n")
	sameState(t, got, want, "braket bell")
}

// A user-defined gate named like an alias keeps its own definition.
func TestCustomGateShadowsBraketAlias(t *testing.T) {
	src := qasm3("gate v a { x a; }\nv q[0];\n")
	got := amps(t, stripMeasure(convertOK(t, src)))
	want := amps(t, prep3Quell+"X 0\n")
	sameState(t, got, want, "custom v")
}
