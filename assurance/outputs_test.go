package assurance

import (
	"context"
	"github.com/magnobit/quell/portable"
	"testing"
)

func TestObservableDistributionAndStateEvidence(t *testing.T) {
	for _, tc := range []struct {
		method, a, b string
		status       Status
	}{
		{"observables", "observable z = Z(0)\nRY 0.4 0\n", "observable z = Z(0)\nRY -0.4 0\n", Tested},
		{"observables", "observable z = Z(0)\nRY 0.4 0\n", "observable z = X(0)\nRY 0.4 0\n", Failed},
		{"statevector", "X 0\n", "Y 0\n", Tested},
		{"distribution", "H 0\n", "X 0\n", Failed},
		{"channel", "RESET 0\n", "RESET 0\n", NotEstablished},
	} {
		t.Run(tc.method+string(tc.status), func(t *testing.T) {
			r, e := VerifyOutputs(context.Background(), tc.a, tc.b, portable.Target{Observables: []string{"z"}}, tc.method, 0)
			if tc.method != "observables" {
				r, e = VerifyOutputs(context.Background(), tc.a, tc.b, portable.Target{}, tc.method, 0)
			}
			if e != nil || r.Status != tc.status {
				t.Fatal(r, e)
			}
		})
	}
	a := "X 0\nMEASURE 0 -> c[0]\nRESET 0\n"
	b := "X 0\nMEASURE 0 -> c[1]\nRESET 0\n"
	r, e := VerifyOutputs(context.Background(), a, b, portable.Target{Shots: 4096, Seed: 42, ClassicalRegisters: map[string][]int{"flag": {0}}}, "distribution", 0)
	if e != nil || r.Status != Failed {
		t.Fatal(r, e)
	}
}
