package bench

import (
	"fmt"
	"math"
)

// SingleRequestStats retains the portable-adapter population-std protocol.
func SingleRequestStats(values []float64) (PhaseTiming, error) {
	if len(values) == 0 {
		return PhaseTiming{}, fmt.Errorf("empty timing samples")
	}
	for _, v := range values {
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return PhaseTiming{}, fmt.Errorf("invalid timing sample")
		}
	}
	return sampleStats(values), nil
}
