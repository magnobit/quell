package analysis

import (
	"math"
	"testing"
)

func TestControlledRotationCoherence(t *testing.T) {
	for _, gate := range []string{"CRX", "CRY", "CRZ"} {
		t.Run(gate, func(t *testing.T) {
			// The control coherence contains the half-frequency component.
			m := mustLoad(t, "PARAM a : angle\nPARAM b : angle\nobservable x = X(0)\nH 0\n"+
				gate+" a 0 1\n"+gate+" a 0 1\n"+gate+" b 0 1\nMEASURE\n")
			p := map[string]float64{"a": 0.3, "b": 0.5}
			base := -math.Sin((2*p["a"]+p["b"])/2) / 2
			for method, evaluations := range map[string]int{"reverse-adjoint": 1, "adjoint": 3, "parameter-shift": 12, "finite-difference": 4} {
				got, err := m.Differentiate(method, "x", p, nil, 0)
				if err != nil {
					t.Fatal(err)
				}
				if math.Abs(got.Gradient["a"]-2*base) > 1e-7 || math.Abs(got.Gradient["b"]-base) > 1e-7 || got.Evaluations != evaluations {
					t.Fatalf("%s: %+v, expected [%g %g] and %d evaluations", method, got, 2*base, base, evaluations)
				}
			}
		})
	}
}
