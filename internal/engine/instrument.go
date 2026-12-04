package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/magnobit/quell/internal/ir"
	"math"
)

type Instrument struct {
	Implementation string                    `json:"implementation"`
	Version        string                    `json:"version"`
	Inputs         []map[string][][2]float64 `json:"inputs"`
}

// DensityInstrument reuses the CPU adapter's exact branch evolution. There is
// no shot sampling or noisy gate-based preparation of tomography input states.
func DensityInstrument(ctx context.Context, p *ir.Program, classicalBits int) (Instrument, error) {
	var result Instrument
	if e := ctx.Err(); e != nil {
		return result, e
	}
	if p == nil || p.NumQubits < 1 || p.NumQubits > 2 || len(p.Ops) > 128 || classicalBits < 1 || classicalBits > 4 || p.NoiseReadout != 0 {
		return result, fmt.Errorf("instrument tomography limits exceeded")
	}
	payload, e := json.Marshal(map[string]any{"engine": DensityMatrix, "program": p, "shots": 1, "seed": 42, "observables": []any{}, "tomography": true, "classical_bits": classicalBits})
	if e != nil {
		return result, e
	}
	raw, e := pythonStdin(ctx, cpuScript, payload)
	if e != nil {
		return result, fmt.Errorf("density instrument: %w: %s", e, raw)
	}
	if e = json.Unmarshal(raw, &result); e != nil {
		return Instrument{}, e
	}
	if result.Implementation != "qiskit.quantum_info.DensityMatrix" || result.Version == "" || len(result.Inputs) != 1<<(2*p.NumQubits) {
		return Instrument{}, fmt.Errorf("invalid instrument provenance or input basis")
	}
	dim := 1 << p.NumQubits
	for _, input := range result.Inputs {
		trace := 0.
		if len(input) < 1 || len(input) > 1<<classicalBits {
			return Instrument{}, fmt.Errorf("invalid instrument branch count")
		}
		for key, matrix := range input {
			if len(key) != classicalBits || len(matrix) != dim*dim {
				return Instrument{}, fmt.Errorf("invalid instrument shape")
			}
			for _, c := range key {
				if c != '0' && c != '1' {
					return Instrument{}, fmt.Errorf("invalid classical label")
				}
			}
			for i, v := range matrix {
				if math.IsNaN(v[0]) || math.IsInf(v[0], 0) || math.IsNaN(v[1]) || math.IsInf(v[1], 0) {
					return Instrument{}, fmt.Errorf("non-finite instrument")
				}
				j := (i%dim)*dim + i/dim
				if math.Abs(v[0]-matrix[j][0]) > 1e-8 || math.Abs(v[1]+matrix[j][1]) > 1e-8 {
					return Instrument{}, fmt.Errorf("non-Hermitian instrument")
				}
			}
			for i := 0; i < dim; i++ {
				trace += matrix[i*dim+i][0]
			}
		}
		if math.Abs(trace-1) > 1e-8 {
			return Instrument{}, fmt.Errorf("instrument total trace differs from one")
		}
	}
	return result, ctx.Err()
}
