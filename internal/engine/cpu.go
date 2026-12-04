package engine

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
)

//go:embed cpu.py
var cpuScript string

func runCPUProgram(ctx context.Context, name, src string, p *ir.Program, shots int, seed int64, names []string) (AdapterResult, error) {
	c, err := parser.ParseContext(ctx, src)
	if err != nil {
		return AdapterResult{}, err
	}
	observables := make([]parser.ObservableDecl, 0, len(names))
	for _, name := range names {
		found := false
		for _, obs := range c.Observables {
			if obs.Name == name {
				observables = append(observables, obs)
				found = true
				break
			}
		}
		if !found {
			return AdapterResult{}, fmt.Errorf("unknown observable %q", name)
		}
	}
	request := struct {
		Engine      string                  `json:"engine"`
		Program     *ir.Program             `json:"program"`
		Shots       int                     `json:"shots"`
		Seed        int64                   `json:"seed"`
		Observables []parser.ObservableDecl `json:"observables"`
	}{name, p, shots, seed, observables}
	payload, err := json.Marshal(request)
	if err != nil {
		return AdapterResult{}, err
	}
	out, err := pythonStdin(ctx, cpuScript, payload)
	if err != nil {
		return AdapterResult{}, fmt.Errorf("engine %s: %w: %s", name, err, out)
	}
	var result AdapterResult
	if err := json.Unmarshal(out, &result); err != nil {
		return AdapterResult{}, fmt.Errorf("engine %s invalid response: %w", name, err)
	}
	expected := "qiskit.quantum_info.DensityMatrix"
	if name == TensorNetwork {
		expected = "quimb.tensor.Circuit"
	}
	if result.Version == "" || result.Implementation != expected || len(result.Probabilities) != (1<<p.NumQubits) {
		return AdapterResult{}, fmt.Errorf("engine %s invalid provenance or probability dimensions", name)
	}
	total := 0.0
	for _, prob := range result.Probabilities {
		if math.IsNaN(prob) || math.IsInf(prob, 0) || prob < 0 || prob > 1 {
			return AdapterResult{}, fmt.Errorf("invalid backend probability")
		}
		total += prob
	}
	if math.Abs(total-1) > 1e-8 {
		return AdapterResult{}, fmt.Errorf("backend probabilities sum to %g", total)
	}
	for _, name := range names {
		value, ok := result.Expectations[name]
		if !ok || math.IsNaN(value) || math.IsInf(value, 0) {
			return AdapterResult{}, fmt.Errorf("invalid backend observable %q", name)
		}
	}
	return result, ctx.Err()
}
