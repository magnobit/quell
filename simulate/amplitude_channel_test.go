package simulate

import (
	"math"
	"math/cmplx"
	"math/rand"
	"testing"
)

func TestAmplitudeDampingEntangledJump(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	partner := 0.0
	for range 4096 {
		sv := New(2)
		sv.H(0)
		sv.CNOT(0, 1)
		applyAmplitudeDamping(sv, 0, 1, rng)
		norm := 0.0
		for _, a := range sv.amp {
			norm += cmplx.Abs(a) * cmplx.Abs(a)
		}
		if math.Abs(norm-1) > 1e-12 || cmplx.Abs(sv.amp[1])+cmplx.Abs(sv.amp[3]) > 1e-12 {
			t.Fatal("damping jump failed to project and normalize")
		}
		partner += cmplx.Abs(sv.amp[2]) * cmplx.Abs(sv.amp[2])
	}
	if math.Abs(partner/4096-.5) > .04 {
		t.Fatalf("partner probability %g", partner/4096)
	}
}
