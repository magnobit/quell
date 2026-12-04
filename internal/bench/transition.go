package bench

import (
	"fmt"
	"github.com/magnobit/quell/internal/engine"
)

type Transition struct {
	BaselineEngine  string `json:"baseline_engine"`
	CandidateEngine string `json:"candidate_engine"`
}

// CompareTransition adapts only explicitly paired, semantically identified CPU
// workloads. The existing Sentinel still enforces protocols and statistical gates.
func CompareTransition(base, candidate Report, threshold float64, transition Transition) (Sentinel, error) {
	for _, name := range []string{transition.BaselineEngine, transition.CandidateEngine} {
		contract, ok := engine.Describe(name)
		if !ok || contract.Processor != "cpu" {
			return Sentinel{}, fmt.Errorf("transition comparison requires explicit known CPU engines")
		}
	}
	normalize := func(report Report, name string) (Report, error) {
		out := report
		out.Rows = nil
		seen := map[string]bool{}
		for _, row := range report.Rows {
			if row.Engine != name {
				continue
			}
			if row.SemanticHash == "" || row.SourceHash == "" {
				return out, fmt.Errorf("transition requires source and semantic configuration identities")
			}
			if seen[row.SemanticHash] {
				return out, fmt.Errorf("ambiguous semantic workload; supply a single variant per engine")
			}
			seen[row.SemanticHash] = true
			row.Workload = "semantic:" + row.SemanticHash
			row.Engine = "explicit-cpu-transition"
			row.Framework = "quell"
			row.Device = "same-host-cpu"
			out.Rows = append(out.Rows, row)
		}
		if len(out.Rows) == 0 {
			return out, fmt.Errorf("requested transition engine missing")
		}
		return out, nil
	}
	a, e := normalize(base, transition.BaselineEngine)
	if e != nil {
		return Sentinel{}, e
	}
	b, e := normalize(candidate, transition.CandidateEngine)
	if e != nil {
		return Sentinel{}, e
	}
	// Runtime identity differences are part of the explicitly requested engine
	// comparison. Actual Python identities are retained in the finding below.
	b.Python = a.Python
	out, e := CompareSentinel(a, b, threshold)
	if e != nil {
		return out, e
	}
	out.Findings = append(out.Findings, Finding{"engine-transition", "identity", fmt.Sprintf("explicit comparison %s (Python %q) -> %s (Python %q); identical timing protocol still required", transition.BaselineEngine, base.Python, transition.CandidateEngine, candidate.Python)})
	return out, nil
}
