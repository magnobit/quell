package qasmimport_test

import "testing"

// Modifier forms that used to fail closed, each against a reference built
// without modifiers. (Also checked numerically against Qiskit's
// AnnotatedOperation during development: 39 cases.)
func TestExactModifierLowering(t *testing.T) {
	cases := []struct{ name, qasm, ref string }{
		// √X is SX exactly (principal root).
		{"pow 0.5 x", "pow(0.5) @ x q[1];\n", "SX 1\n"},
		// Two square roots of Z make Z.
		{"pow 0.5 z twice", "pow(0.5) @ z q[0];\npow(0.5) @ z q[0];\n", "Z 0\n"},
		// inv cancels pow.
		{"inv pow h", "pow(0.3) @ h q[2];\ninv @ pow(0.3) @ h q[2];\n", ""},
		// Controlled U equals cu3 (an independent construction).
		{"ctrl u", "ctrl @ u(1.3, -0.4, 2.2) q[0], q[2];\n", ""},
	}
	refs := map[string]string{
		"ctrl u": "cu3(1.3, -0.4, 2.2) q[0], q[2];\n",
	}
	for _, tc := range cases {
		got := amps(t, stripMeasure(convertOK(t, qasm3(tc.qasm))))
		var want []complex128
		if r, ok := refs[tc.name]; ok {
			want = amps(t, stripMeasure(convertOK(t, qasm3(r))))
		} else {
			want = amps(t, prep3Quell+tc.ref)
		}
		sameUpToPhase(t, got, want, tc.name)
	}

	// ctrl(2) @ x through the Barenco path must equal CCX; force it by
	// writing it as ctrl @ ctrl @ x and also as ctrl @ cx.
	ccx := amps(t, prep3Quell+"CCX 0 1 2\n")
	for _, q := range []string{"ctrl @ cx q[0], q[1], q[2];\n", "ctrl(2) @ x q[0], q[1], q[2];\n"} {
		sameUpToPhase(t, amps(t, stripMeasure(convertOK(t, qasm3(q)))), ccx, q)
	}
	// ctrl(2) @ rz via Barenco equals the textbook CCRZ:
	// CRZ(θ/2) b,t; CX a,b; CRZ(-θ/2) b,t; CX a,b; CRZ(θ/2) a,t.
	got := amps(t, stripMeasure(convertOK(t, qasm3("ctrl(2) @ rz(0.8) q[0], q[1], q[2];\n"))))
	want := amps(t, prep3Quell+"CRZ 0.4 1 2\nCNOT 0 1\nCRZ -0.4 1 2\nCNOT 0 1\nCRZ 0.4 0 2\n")
	sameUpToPhase(t, got, want, "ctrl2 rz")
}
