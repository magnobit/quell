package compile

import (
	"context"
	"strings"
	"testing"

	"github.com/magnobit/quell/simulate"
)

// Syndrome-style circuit: one ancilla (qubit 1) measured three times into
// c[2], c[3], c[4]. It needs 2 qubits and 5 classical bits, not 5 qubits.
const ancillaReuse = "X 0\nCNOT 0 1\nMEASURE 1 -> c[2]\nRESET 1\nCNOT 0 1\nMEASURE 1 -> c[3]\nRESET 1\nMEASURE 1 -> c[4]\nMEASURE 0 -> c[0]\n"

func TestClassicalBitsDoNotBecomeQubits(t *testing.T) {
	res, err := simulate.RunContextOpts(context.Background(), ancillaReuse, simulate.Options{Shots: 32, CaptureClassical: true, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.NumQubits != 2 {
		t.Fatalf("simulated %d qubits, want 2", res.NumQubits)
	}
	// c[0]=1 (qubit 0), c[2]=1, c[3]=1, c[4]=0 → "01101" (c[4] leftmost).
	if got := res.MeasuredCounts(); got["01101"] != 32 || len(got) != 1 {
		t.Fatalf("classical counts %v", got)
	}

	for target, want := range map[Target][]string{
		OpenQASM:  {"qubit[2] q;", "bit[5] c;", "c[4] = measure q[1];"},
		OpenQASM2: {"qreg q[2];", "creg c[5];"},
		Qiskit:    {"QuantumCircuit(2, 5)"},
	} {
		out, err := Compile(ancillaReuse, target)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("%s output missing %q:\n%s", target, w, out)
			}
		}
	}
}

func TestWideClassicalTargetsSurviveRouting(t *testing.T) {
	src := "H 0\nCNOT 0 2\nMEASURE 2 -> c[7]\nMEASURE 0 -> c[6]\n"
	out, err := CompileWithOptions(src, OpenQASM, CompileOptions{Device: "linear-5", Routing: "sabre", RoutingSeed: 3})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Code, "bit[8] c;") || !strings.Contains(out.Code, "c[7] = measure") {
		t.Fatalf("routed output:\n%s", out.Code)
	}
}
