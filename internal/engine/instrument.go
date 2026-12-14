package engine

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"github.com/magnobit/quell/internal/ir"
	"math"
)

type Instrument struct {
	Implementation  string                    `json:"implementation"`
	Version         string                    `json:"version"`
	ImporterVersion string                    `json:"importer_version,omitempty"`
	Inputs          []map[string][][2]float64 `json:"inputs"`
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
	return decodeInstrument(ctx, raw, p.NumQubits, classicalBits)
}

//go:embed qasm_instrument.py
var qasmInstrumentScript string

// QASMInstrument imports actual OpenQASM through Qiskit, independently of
// Quell's IR interpreter. Subset rejections are distinct from runtime errors.
func QASMInstrument(ctx context.Context, qasm string, qubits, classicalBits int) (Instrument, string, error) {
	if len(qasm) == 0 || len(qasm) > 16<<10 || qubits < 1 || qubits > 2 || classicalBits < 1 || classicalBits > 4 {
		return Instrument{}, "", fmt.Errorf("OpenQASM instrument limits exceeded")
	}
	payload, err := json.Marshal(map[string]any{"qasm": qasm, "qubits": qubits, "classical_bits": classicalBits})
	if err != nil {
		return Instrument{}, "", err
	}
	raw, err := pythonStdin(ctx, qasmInstrumentScript, payload)
	if err != nil {
		return Instrument{}, "", fmt.Errorf("OpenQASM instrument: %w: %s", err, raw)
	}
	var reply struct {
		Rejection string `json:"rejection"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return Instrument{}, "", err
	}
	if reply.Rejection != "" {
		return Instrument{}, reply.Rejection, nil
	}
	result, err := decodeInstrument(ctx, raw, qubits, classicalBits)
	if err == nil && result.ImporterVersion == "" {
		err = fmt.Errorf("missing OpenQASM importer provenance")
	}
	return result, "", err
}

func decodeInstrument(ctx context.Context, raw []byte, qubits, classicalBits int) (Instrument, error) {
	var result Instrument
	if e := json.Unmarshal(raw, &result); e != nil {
		return Instrument{}, e
	}
	if result.Implementation != "qiskit.quantum_info.DensityMatrix" || result.Version == "" || len(result.Inputs) != 1<<(2*qubits) {
		return Instrument{}, fmt.Errorf("invalid instrument provenance or input basis")
	}
	dim := 1 << qubits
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
