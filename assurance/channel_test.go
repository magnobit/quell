package assurance

import (
	"context"
	"github.com/magnobit/quell/portable"
	"os/exec"
	"testing"
)

func TestChannelQiskitNumericalAcceptance(t *testing.T) {
	// The instrument runs python -I (no user site-packages), so probe the
	// same interpreter mode or a user-site Qiskit turns a skip into a failure.
	if e := exec.Command("python", "-I", "-c", "import numpy, qiskit").Run(); e != nil {
		t.Skip("BLOCKED_EXTERNAL: Qiskit optional instrument acceptance")
	}
	for _, tc := range []struct {
		name, a, b string
		status     Status
		inputs     int
	}{
		{"coherence-negative", "RZ 0 0\n", "Z 0\n", Failed, 4},
		{"noisy-positive", "NOISE amplitude_damping 0.3\nX 0\n", "NOISE amplitude_damping 0.3\nX 0\n", Tested, 4},
		{"noise-model-negative", "NOISE amplitude_damping 0.3\nX 0\n", "NOISE amplitude_damping 0.4\nX 0\n", Failed, 4},
		{"reset-feedforward", "H 0\nMEASURE 0 -> c[0]\nRESET 0\n", "H 0\nMEASURE 0 -> c[0]\nIF c[0] == 1 X 0\n", Tested, 4},
		{"classical-branch-negative", "RZ 0 1\nH 0\nMEASURE 0 -> c[0]\nRESET 0\n", "RZ 0 1\nH 0\nMEASURE 0 -> c[1]\nRESET 0\n", Failed, 16},
		{"two-qubit-complete-basis", "H 0\nH 0\nCNOT 0 1\nCNOT 0 1\n", "RZ 0 1\n", Tested, 16},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, e := VerifyOutputs(context.Background(), tc.a, tc.b, portable.Target{Engine: "density-matrix"}, "channel", 1e-9)
			if e != nil || r.Status != tc.status || r.BasisInputs != tc.inputs {
				t.Fatal(r, e)
			}
			t.Logf("instrument inputs %d maximum error %.12g Qiskit %s", r.BasisInputs, r.MaximumError, r.BackendVersion)
		})
	}
}
