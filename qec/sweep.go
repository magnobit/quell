package qec

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/assurance"
	"github.com/magnobit/quell/compile"
)

type SweepRequest struct {
	Schema string   `json:"schema"`
	Cases  []Config `json:"cases"`
}
type SweepCase struct {
	Config     Config               `json:"config"`
	CodeHash   string               `json:"code_hash"`
	PlanHash   string               `json:"plan_hash"`
	OutputHash string               `json:"output_hash"`
	Statistics CorrectionStatistics `json:"statistics"`
}
type SweepReport struct {
	Schema      string                      `json:"schema"`
	Status      string                      `json:"status"`
	Request     SweepRequest                `json:"request"`
	Compiler    string                      `json:"compiler"`
	Identity    assurance.ExecutionIdentity `json:"identity"`
	Cases       []SweepCase                 `json:"cases"`
	Assumptions []string                    `json:"assumptions"`
	Checksum    string                      `json:"checksum"`
}

func sweepCases(ctx context.Context, req SweepRequest, locked bool) (*SweepReport, []Experiment, error) {
	if e := ctx.Err(); e != nil {
		return nil, nil, e
	}
	if req.Schema != "quell-qec-sweep-request-v1" || len(req.Cases) < 1 || len(req.Cases) > 16 {
		return nil, nil, fmt.Errorf("sweep requires versioned request and 1..16 explicit cases")
	}
	plans := []*Plan{}
	records, trials := 0, 0
	var work uint64
	for _, cfg := range req.Cases {
		for _, fault := range cfg.Injections {
			if fault.Shot != -1 {
				return nil, nil, fmt.Errorf("statistical sweep requires identical per-trial injections: use shot -1 or direct single-run inspection")
			}
		}
		for _, fault := range cfg.MeasurementFlips {
			if fault.Shot != -1 {
				return nil, nil, fmt.Errorf("statistical sweep requires identical per-trial measurement-fault scenarios: use shot -1 or direct run")
			}
		}
		p, e := Build(ctx, cfg)
		if e != nil {
			return nil, nil, e
		}
		if p.Config.Decoder == "none" {
			return nil, nil, fmt.Errorf("statistical sweep requires an actual compatible decoder")
		}
		records += p.Config.Rounds * p.Config.Shots
		trials += p.Config.Shots
		work += p.Resources.WorkUnits
		if records > 4096 || trials > 1024 || work > 64_000_000 {
			return nil, nil, fmt.Errorf("aggregate sweep resource limit: <=4096 round records, <=1024 trials and <=64000000 work units")
		}
		plans = append(plans, p)
	}
	identity, e := assurance.CurrentExecutionIdentity()
	if e != nil {
		return nil, nil, e
	}
	out := &SweepReport{Schema: "quell-qec-sweep-v1", Status: "TESTED_WITH_TOLERANCE", Request: req, Compiler: compile.BuildIdentity().PinnedCompiler(), Identity: identity, Assumptions: []string{"ordered explicit cases, seeded IID phenomenological noise; no cross-case pooling or independence assumption between same-seed cases", "nominal 95% Wilson intervals are per case/component, not simultaneous confidence bands; unknown trials stay in denominators", "exploratory distance/noise/round/seed comparisons, not a physical threshold or demonstrated FT advantage", "resource guard: <=16 cases/1024 trials/4096 records/64m work, sequential scratch reuse; not measured RSS"}}
	experiments := []Experiment{}
	for _, p := range plans {
		if e := ctx.Err(); e != nil {
			return nil, nil, e
		}
		var r *Result
		if locked {
			ex, e := Lock(ctx, *p)
			if e != nil {
				return nil, nil, e
			}
			experiments = append(experiments, *ex)
			r = &ex.Result
		} else {
			r, e = Run(ctx, *p)
			if e != nil {
				return nil, nil, e
			}
		}
		out.Cases = append(out.Cases, SweepCase{p.Config, p.CodeHash, p.Hash, r.OutputHash, *r.Statistics})
		if r.Statistics.Unestablished > 0 {
			out.Status = "NOT_ESTABLISHED"
		}
	}
	out.Checksum, e = hash(out)
	if e != nil {
		return nil, nil, e
	}
	if e = ctx.Err(); e != nil {
		return nil, nil, e
	}
	return out, experiments, nil
}
func Sweep(ctx context.Context, req SweepRequest) (*SweepReport, error) {
	r, _, e := sweepCases(ctx, req, false)
	return r, e
}
func ReplaySweep(ctx context.Context, a SweepReport) (*SweepReport, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	saved := a.Checksum
	a.Checksum = ""
	h, e := hash(a)
	if e != nil || saved != h {
		return nil, fmt.Errorf("sweep checksum mismatch")
	}
	r, e := Sweep(ctx, a.Request)
	if e != nil {
		return nil, e
	}
	if r.Checksum != saved {
		return nil, fmt.Errorf("sweep replay differs in source identity, configuration or numerical outcomes")
	}
	return r, nil
}
