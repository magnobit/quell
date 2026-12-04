package assurance

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/portable"
	"math"
)

type DifferentialRow struct {
	ClassicalThreshold float64             `json:"classical_threshold"`
	Engine             string              `json:"engine"`
	Status             Status              `json:"status"`
	Detail             string              `json:"detail,omitempty"`
	Method             string              `json:"method,omitempty"`
	TV                 float64             `json:"total_variation"`
	Threshold          float64             `json:"threshold"`
	ObservableError    float64             `json:"observable_error"`
	ClassicalTV        float64             `json:"classical_tv"`
	Execution          *portable.Execution `json:"execution,omitempty"`
}
type DifferentialReport struct {
	Status      Status            `json:"status"`
	Reference   string            `json:"reference"`
	Rows        []DifferentialRow `json:"rows"`
	Assumptions []string          `json:"assumptions"`
}

func histogramTV(a, b map[string]int, shots int) float64 {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	v := 0.
	for k := range keys {
		v += math.Abs(float64(a[k]-b[k]) / float64(shots))
	}
	return v / 2
}
func DifferentialLab(ctx context.Context, source string, targets []portable.Target, tolerance float64) (DifferentialReport, error) {
	out := DifferentialReport{Status: NotEstablished, Assumptions: []string{"same bound source, target noise semantics and canonical bit order", "exact probability comparison where exposed; otherwise IID two-sample Hoeffding union bound at family failure probability 0.01", "distribution evidence is not full channel equivalence"}}
	if len(targets) < 2 || len(targets) > 7 {
		return out, fmt.Errorf("provide 2..7 explicitly selected targets; first is reference")
	}
	if tolerance == 0 {
		tolerance = 1e-9
	}
	if !finite(tolerance) || tolerance <= 0 || tolerance > 0.1 {
		return out, fmt.Errorf("invalid tolerance")
	}
	p, e := bound(ctx, source, targets[0].Parameters)
	if e != nil {
		return out, e
	}
	if p.NumQubits > 8 {
		return out, fmt.Errorf("differential distribution limit is 8 qubits")
	}
	var reference *portable.Execution
	out.Reference = targets[0].Engine
	compared := 0
	seen := map[string]bool{}
	for i, t := range targets {
		if e := ctx.Err(); e != nil {
			return out, e
		}
		if t.Engine == "" || t.Engine == "auto" || seen[t.Engine] {
			return out, fmt.Errorf("distinct explicit engines required")
		}
		seen[t.Engine] = true
		if t.Shots == 0 {
			t.Shots = 4096
		}
		if t.Seed == 0 {
			t.Seed = 42
		}
		if i > 0 {
			views, _ := digest(t.ClassicalRegisters)
			refviews, _ := digest(targets[0].ClassicalRegisters)
			observables, _ := digest(t.Observables)
			refobs, _ := digest(targets[0].Observables)
			if views != refviews || observables != refobs {
				return out, fmt.Errorf("requested classical views or observables differ")
			}
			a, _ := digest(t.Parameters)
			b, _ := digest(targets[0].Parameters)
			if a != b {
				return out, fmt.Errorf("parameter bindings differ between engines")
			}
			if t.Shots != referenceShots(targets[0]) {
				return out, fmt.Errorf("shots differ between engines")
			}
		}
		row := DifferentialRow{Engine: t.Engine, Status: NotEstablished}
		v, e := portable.Check(ctx, source, t)
		if e != nil {
			return out, e
		}
		if v.Compatibility.Status == portable.Unsupported || v.Compatibility.Status == portable.Unknown {
			row.Detail = fmt.Sprintf("inapplicable: %v", v.Compatibility.Reasons)
			out.Rows = append(out.Rows, row)
			if i == 0 {
				out.Status = row.Status
				return out, nil
			}
			continue
		}
		run, e := portable.Run(ctx, source, t)
		if e != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			row.Detail = e.Error()
			if portable.ExternalUnavailable(e) {
				row.Detail = "BLOCKED_EXTERNAL: " + e.Error()
			} else {
				row.Status = Failed
			}
			out.Rows = append(out.Rows, row)
			if i == 0 {
				out.Status = row.Status
				return out, nil
			}
			continue
		}
		row.Execution = run
		if i == 0 {
			reference = run
			row.Status = Tested
			row.Method = "reference"
			out.Rows = append(out.Rows, row)
			continue
		}
		compared++
		row.Status = Tested
		row.Threshold = tolerance
		if len(reference.Probabilities) > 0 && len(run.Probabilities) > 0 {
			row.Method = "exact-probabilities"
			if len(reference.Probabilities) != len(run.Probabilities) {
				row.Status = Failed
			} else {
				for k, p := range reference.Probabilities {
					row.TV += math.Abs(p-run.Probabilities[k]) / 2
				}
			}
		} else {
			row.Method = "two-sample-histogram"
			row.TV = histogramTV(reference.Counts, run.Counts, t.Shots)
			bins := float64(uint64(1) << max(1, p.NumQubits))
			row.Threshold += bins * math.Sqrt(math.Log(4*bins*float64(len(targets))/.01)/(2*float64(t.Shots)))
			out.Assumptions = append(out.Assumptions, "histogram threshold may be loose and non-discriminating at high dimension")
			if row.Threshold >= 1 {
				row.Status = NotEstablished
				row.Detail = "sample budget does not discriminate distributions at this dimension"
			}
		}
		for _, name := range targets[0].Observables {
			x, ok := run.Expectations[name]
			y, refok := reference.Expectations[name]
			if !ok || !refok {
				row.Status = Failed
				row.Detail = "missing requested observable"
			} else {
				row.ObservableError = math.Max(row.ObservableError, math.Abs(x-y))
			}
		}
		if len(reference.ClassicalReadouts) > 0 {
			row.ClassicalThreshold = tolerance + histogramThreshold(jointBits(reference.JointReadoutCounts, run.JointReadoutCounts), t.Shots, len(targets))
			row.ClassicalTV = histogramTV(reference.JointReadoutCounts, run.JointReadoutCounts, t.Shots)
			if len(run.JointReadoutCounts) == 0 {
				row.Status = Failed
			}
			if row.ClassicalThreshold >= 1 && row.Status != Failed {
				row.Status = NotEstablished
				row.Detail = "joint classical sample budget is non-discriminating"
			}
		}
		if row.TV > row.Threshold || row.ObservableError > tolerance || row.ClassicalTV > row.ClassicalThreshold {
			row.Status = Failed
		}
		out.Rows = append(out.Rows, row)
	}
	if compared > 0 {
		out.Status = Tested
	}
	for _, r := range out.Rows {
		if r.Status == Failed {
			out.Status = Failed
		}
		if r.Status == NotEstablished && out.Status != Failed {
			out.Status = NotEstablished
		}
	}
	return out, ctx.Err()
}
func referenceShots(t portable.Target) int {
	if t.Shots == 0 {
		return 4096
	}
	return t.Shots
}
