package qasmimport_test

import (
	"testing"

	"github.com/magnobit/quell/internal/qasmimport"
)

const prep3 = "ry(0.7) q[0];\nry(1.9) q[1];\nry(2.3) q[2];\nrz(0.4) q[1];\n"
const prep3Quell = "RY 0.7 0\nRY 1.9 1\nRY 2.3 2\nRZ 0.4 1\n"

func qasm3(body string) string {
	return "OPENQASM 3;\ninclude \"stdgates.inc\";\nqubit[3] q;\n" + prep3 + body
}

func TestGateModifiersMatchReference(t *testing.T) {
	cases := []struct{ name, qasm, quell string }{
		{"inv s", "inv @ s q[0];\n", "SDG 0\n"},
		{"inv u", "u(0.3, 0.8, -1.1) q[2];\ninv @ u(0.3, 0.8, -1.1) q[2];\n", ""},
		{"ctrl x", "ctrl @ x q[0], q[2];\n", "CNOT 0 2\n"},
		{"ctrl(2) x", "ctrl(2) @ x q[0], q[1], q[2];\n", "CCX 0 1 2\n"},
		{"ctrl ctrl x", "ctrl @ ctrl @ x q[0], q[1], q[2];\n", "CCX 0 1 2\n"},
		{"negctrl x", "negctrl @ x q[1], q[0];\n", "X 1\nCNOT 1 0\nX 1\n"},
		{"ctrl rz", "ctrl @ rz(pi/5) q[2], q[1];\n", "CRZ PI/5 2 1\n"},
		{"ctrl t", "ctrl @ t q[0], q[1];\n", "P PI/8 0\nP PI/8 1\nCNOT 0 1\nP -PI/8 1\nCNOT 0 1\n"},
		{"pow 3 t", "pow(3) @ t q[1];\n", "T 1\nT 1\nT 1\n"},
		{"pow -1 s", "pow(-1) @ s q[1];\n", "SDG 1\n"},
		{"inv ctrl rx", "inv @ ctrl @ rx(0.9) q[0], q[1];\n", "CRX -0.9 0 1\n"},
	}
	for _, tc := range cases {
		got := amps(t, stripMeasure(convertOK(t, qasm3(tc.qasm))))
		want := amps(t, prep3Quell+tc.quell)
		sameState(t, got, want, tc.name)
	}
}

func TestModifiersOnCustomGates(t *testing.T) {
	// Controlled custom gate: its gphase becomes a phase on the control.
	src := qasm3("gate g a { gphase(pi/3); rz(pi/5) a; }\nctrl @ g q[0], q[1];\n")
	got := amps(t, stripMeasure(convertOK(t, src)))
	want := amps(t, prep3Quell+"P PI/3 0\nCRZ PI/5 0 1\n")
	sameState(t, got, want, "ctrl @ custom with gphase")

	// inv @ custom gate undoes it.
	src = qasm3("gate k a, b { h a; cx a, b; t b; ry(0.6) a; }\nk q[0], q[2];\ninv @ k q[0], q[2];\n")
	got = amps(t, stripMeasure(convertOK(t, src)))
	want = amps(t, prep3Quell)
	sameState(t, got, want, "inv @ custom")

	// Uncontrolled gphase stays unobservable and is dropped silently.
	src = qasm3("gate g2 a { gphase(0.5); x a; }\ng2 q[1];\n")
	got = amps(t, stripMeasure(convertOK(t, src)))
	want = amps(t, prep3Quell+"X 1\n")
	sameState(t, got, want, "uncontrolled gphase")
}

func TestUnsupportedModifiersFailClosed(t *testing.T) {
	for name, body := range map[string]string{
		"ctrl ccx, too few qubits": "ctrl @ ccx q[0], q[1], q[2];\n",
		"fractional pow swap":      "pow(0.5) @ swap q[0], q[1];\n",
		"fractional pow u":         "pow(0.3) @ u(0.1, 0.2, 0.3) q[0];\n",
		"ctrl rxx":                 "ctrl @ rxx(0.4) q[0], q[1], q[2];\n",
		"fractional pow custom":    "gate g a { h a; }\npow(0.5) @ g q[0];\n",
	} {
		r, err := qasmimport.Convert(qasm3(body))
		if err == nil && len(r.Warnings) == 0 {
			t.Errorf("%s: converted silently:\n%s", name, r.Quell)
		}
	}
}
