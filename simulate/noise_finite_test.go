package simulate

import (
	"github.com/magnobit/quell/internal/parser"
	"math"
	"testing"
)

func TestNoiseRejectsNonFiniteRates(t *testing.T) {
	for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if err := (NoiseModel{BitFlip: value}).Validate(); err == nil {
			t.Fatal("non-finite noise accepted")
		}
	}
	for _, source := range []string{"NOISE bit_flip NaN\nX 0\n", "NOISE amplitude_damping +Inf\nX 0\n"} {
		if _, err := parser.Parse(source); err == nil {
			t.Fatal("non-finite source noise accepted")
		}
	}
}
