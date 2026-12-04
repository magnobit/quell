package assurance

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/internal/engine"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/simulate"
	"math"
	"strings"
)

type strategyRun struct {
	Counts                  map[string]int
	Target, Version, Device string
	TV, Threshold           float64
}

func executeStrategy(ctx context.Context, source string, p *ir.Program, name string, shots int, seed int64, sampling ...string) (strategyRun, error) {
	policy := ""
	if len(sampling) > 0 {
		policy = sampling[0]
	}
	contract, ok := engine.Describe(name)
	if !ok {
		return strategyRun{}, fmt.Errorf("unknown engine %s", name)
	}
	if name == engine.LocalStatevector {
		program := *p
		if len(program.Ops) > 0 {
			last := program.Ops[len(program.Ops)-1]
			if last.Kind == ir.OpMEASURE && len(last.MeasTargets) > 0 && len(last.Qubits) == program.NumQubits {
				program.Ops = program.Ops[:len(program.Ops)-1]
			}
		}
		result, e := simulate.RunProgramContext(ctx, &program, simulate.Options{Shots: shots, Seed: seed, SamplingStrategy: policy})
		if e != nil {
			return strategyRun{}, e
		}
		return strategyRun{Counts: result.Counts, Target: contract.Target}, nil
	}
	if policy != "" && policy != "auto" {
		return strategyRun{}, fmt.Errorf("unsupported explicit sampling policy for %s", name)
	}
	result, e := engine.RunAdapter(ctx, contract, source, p, shots, seed)
	if e != nil {
		return strategyRun{}, e
	}
	out := strategyRun{Counts: result.Counts, Target: contract.Target, Version: result.Version, Device: result.Device}
	if contract.Processor == "gpu" && (out.Device == "" || out.Device == "nvidia") {
		return out, fmt.Errorf("actual GPU device identity not established")
	}
	state, e := simulate.EvolveUnitaryContext(ctx, p)
	if e != nil {
		return out, e
	}
	probabilities := state.Probs()
	if len(result.Probabilities) > 0 {
		for i, p := range probabilities {
			out.TV += math.Abs(p-result.Probabilities[i]) / 2
		}
		out.Threshold = 1e-9
	} else {
		// Full-support union bound, not only observed bins.
		out.Threshold = histogramThreshold(max(1, p.NumQubits), shots, 1)
		if out.Threshold >= 1 {
			return out, fmt.Errorf("sample budget is non-discriminating for engine verification")
		}
		for i, v := range probabilities {
			bits := fmt.Sprintf("%0*b", p.NumQubits, i)
			out.TV += math.Abs(v-float64(out.Counts[bits])/float64(shots)) / 2
		}
	}
	if out.TV > out.Threshold {
		return out, fmt.Errorf("backend distribution mismatch: TV %g exceeds %g", out.TV, out.Threshold)
	}
	return out, ctx.Err()
}
func expectedEngineRejection(err error) bool {
	text := strings.ToLower(err.Error())
	for _, s := range []string{"unsupported op", "outside the clifford", "does not model", "cannot apply", "no portable adapter", "non-discriminating", "not established"} {
		if strings.Contains(text, s) {
			return true
		}
	}
	return false
}
