package assurance

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/portable"
	"github.com/magnobit/quell/simulate"
	"math"
	"strings"
)

// VerifyOutputs states its narrower claim: one input state's amplitudes,
// requested observables or measurement probabilities, never a process proof.
func VerifyOutputs(ctx context.Context, aSource, bSource string, target portable.Target, method string, tolerance float64) (Verification, error) {
	a, e := bound(ctx, aSource, target.Parameters)
	if e != nil {
		return Verification{}, e
	}
	b, e := bound(ctx, bSource, target.Parameters)
	if e != nil {
		return Verification{}, e
	}
	if tolerance == 0 {
		tolerance = 1e-9
	}
	if !finite(tolerance) || tolerance <= 0 || tolerance > .1 {
		return Verification{}, fmt.Errorf("invalid tolerance")
	}
	out := Verification{Status: NotEstablished, Method: method, OriginalIR: ir.Hash(a), CandidateIR: ir.Hash(b), Tolerance: tolerance, Assumptions: []string{"zero computational input state only; not universal transformation equivalence", "canonical bit order; source noise contracts and adapter semantics apply"}}
	if method == "channel" {
		return verifyChannel(ctx, aSource, bSource, a, b, target, tolerance)
	}
	if a.NumQubits != b.NumQubits {
		out.Status = Failed
		return out, nil
	}
	if a.NumQubits > 8 {
		return out, fmt.Errorf("output verification is bounded to 8 qubits")
	}
	if method == "statevector" {
		if target.Engine != "" && target.Engine != "local-statevector" {
			return out, fmt.Errorf("statevector verification uses local-statevector only")
		}
		// This gate also rejects dynamic/noisy and differing readout contracts.
		eligible, e := verifyPrograms(ctx, a, b, tolerance)
		if e != nil {
			return out, e
		}
		if eligible.Status == NotEstablished {
			return out, nil
		}
		x, e := simulate.EvolveUnitaryContext(ctx, a)
		if e != nil {
			return out, e
		}
		y, e := simulate.EvolveUnitaryContext(ctx, b)
		if e != nil {
			return out, e
		}
		fidelity, e := simulate.Fidelity(x, y)
		if e != nil {
			return out, e
		}
		out.MaximumError = math.Abs(1 - fidelity)
		out.BasisInputs = 1
	} else {
		if method != "observables" && method != "distribution" {
			return out, fmt.Errorf("unsupported verification method %q", method)
		}
		if method == "observables" && len(target.Observables) == 0 {
			return out, fmt.Errorf("observable names required")
		}
		if target.Shots == 0 {
			target.Shots = 4096
		}
		target.Seed = nonzeroSeed(target.Seed)
		x, e := portable.Run(ctx, aSource, target)
		if e != nil {
			return out, e
		}
		y, e := portable.Run(ctx, bSource, target)
		if e != nil {
			return out, e
		}
		if method == "observables" {
			for _, name := range target.Observables {
				u, ok := x.Expectations[name]
				v, other := y.Expectations[name]
				if !ok || !other {
					return out, fmt.Errorf("missing observable %s", name)
				}
				out.MaximumError = math.Max(out.MaximumError, math.Abs(u-v))
			}
		} else {
			if len(x.Probabilities) > 0 && len(y.Probabilities) == len(x.Probabilities) {
				for i, v := range x.Probabilities {
					out.MaximumError += math.Abs(v-y.Probabilities[i]) / 2
				}
				out.Assumptions = append(out.Assumptions, "exact output probability arrays, numerically evaluated")
			} else {
				out.MaximumError = histogramTV(x.Counts, y.Counts, target.Shots)
				out.Tolerance += histogramThreshold(max(1, a.NumQubits), target.Shots, 1)
				out.Assumptions = append(out.Assumptions, "two-sample IID histogram bound, failure probability <=0.01")
				if out.Tolerance >= 1 {
					return out, nil
				}
			}
			if len(target.ClassicalRegisters) > 0 {
				n := jointBits(x.JointReadoutCounts, y.JointReadoutCounts)
				limit := tolerance + histogramThreshold(n, target.Shots, 2)
				if limit >= 1 {
					out.Assumptions = append(out.Assumptions, "joint classical sample budget is non-discriminating")
					return out, nil
				}
				v := histogramTV(x.JointReadoutCounts, y.JointReadoutCounts, target.Shots)
				if v > limit {
					out.Status = Failed
					out.MaximumError = v
					out.Tolerance = limit
					return out, nil
				}
			}
		}
	}
	out.Status = Tested
	if out.MaximumError > out.Tolerance {
		out.Status = Failed
	}
	return out, ctx.Err()
}
func histogramThreshold(bits, shots, pairs int) float64 {
	if bits > 16 || bits < 0 || shots <= 0 {
		return math.Inf(1)
	}
	bins := math.Ldexp(1, bits)
	return bins * math.Sqrt(math.Log(4*bins*float64(max(1, pairs))/.01)/(2*float64(shots)))
}
func jointBits(a, b map[string]int) int {
	n := 0
	for k := range a {
		n = max(n, len(strings.ReplaceAll(k, "/", "")))
	}
	for k := range b {
		n = max(n, len(strings.ReplaceAll(k, "/", "")))
	}
	return n
}
