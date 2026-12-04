package bench

import "context"

type Measurement struct {
	MedianMS   float64 `json:"median_ms"`
	MinMS      float64 `json:"min_ms"`
	MaxMS      float64 `json:"max_ms"`
	StdMS      float64 `json:"std_ms"`
	Iterations int     `json:"iterations_per_sample"`
}

type PhaseTiming = timing

func PhaseFromMeasurement(m Measurement) PhaseTiming {
	return timing{Median: m.MedianMS, Min: m.MinMS, Max: m.MaxMS, Std: m.StdMS, Iterations: m.Iterations}
}

// MeasureContext reuses the established warmup/5-batch/5ms timing protocol.
func MeasureContext(ctx context.Context, fn func() error) (Measurement, error) {
	m, lo, hi, s, n, e := timeIt(func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		return fn()
	})
	return Measurement{m, lo, hi, s, n}, e
}
