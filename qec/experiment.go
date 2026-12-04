package qec

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/assurance"
	"github.com/magnobit/quell/internal/bench"
	"github.com/magnobit/quell/portable"
	"runtime"
)

type Experiment struct {
	Identity            assurance.ExecutionIdentity `json:"identity"`
	Schema              string                      `json:"schema"`
	Plan                Plan                        `json:"plan"`
	Result              Result                      `json:"result"`
	PhysicalPreparation *assurance.Experiment       `json:"physical_preparation_lock,omitempty"`
	PhysicalLockStatus  string                      `json:"physical_lock_status"`
	Checksum            string                      `json:"checksum"`
}

func Lock(ctx context.Context, p Plan) (*Experiment, error) {
	identity, e := assurance.CurrentExecutionIdentity()
	if e != nil {
		return nil, e
	}
	r, e := Run(ctx, p)
	if e != nil {
		return nil, e
	}
	out := &Experiment{Identity: identity, Schema: "quell-qec-lock-v1", Plan: p, Result: *r, PhysicalLockStatus: "NOT_ESTABLISHED: physical preparation lock uses existing portable default device capacity <=24; QEC phenomenological run has its own contract"}
	if p.Code.N <= 9 {
		out.PhysicalPreparation, e = assurance.LockExperiment(ctx, p.PreparationSource+"MEASURE\n", portable.Target{Engine: "stabilizer", Shots: 32, Seed: p.Config.Seed})
		if e != nil {
			return nil, e
		}
		out.PhysicalLockStatus = "recorded physical preparation is separate from the syndrome experiment"
	}
	out.Checksum, e = hash(out)
	if cancel := ctx.Err(); cancel != nil {
		return nil, cancel
	}
	return out, e
}
func Replay(ctx context.Context, artifact Experiment) (*Result, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	saved := artifact.Checksum
	artifact.Checksum = ""
	h, e := hash(artifact)
	if e != nil || saved != h {
		return nil, fmt.Errorf("QEC experiment checksum mismatch")
	}
	if artifact.Schema != "quell-qec-lock-v1" || artifact.Result.Runtime != runtime.Version() {
		return nil, fmt.Errorf("incompatible QEC schema/runtime RNG identity")
	}
	identity, e := assurance.CurrentExecutionIdentity()
	if e != nil {
		return nil, e
	}
	want, _ := hash(artifact.Identity)
	got, _ := hash(identity)
	if want != got {
		return nil, fmt.Errorf("QEC executable/dependency identity mismatch")
	}
	if e = ValidatePlan(ctx, artifact.Plan); e != nil {
		return nil, e
	}
	if e = VerifyResult(artifact.Plan, artifact.Result); e != nil {
		return nil, e
	}
	if artifact.PhysicalPreparation != nil {
		_, e = assurance.ReplayExperiment(ctx, *artifact.PhysicalPreparation)
		if e != nil {
			return nil, e
		}
	}
	result, e := Run(ctx, artifact.Plan)
	if e != nil {
		return nil, e
	}
	if result.OutputHash != artifact.Result.OutputHash {
		return nil, fmt.Errorf("QEC seeded replay differs")
	}
	return result, nil
}

type Request struct {
	Sweep             *SweepRequest      `json:"sweep,omitempty"`
	SweepArtifact     *SweepReport       `json:"sweep_artifact,omitempty"`
	Assurance         *AssuranceRequest  `json:"assurance,omitempty"`
	AssuranceArtifact *AssuranceArtifact `json:"assurance_artifact,omitempty"`
	Resources         *ResourceRequest   `json:"resources,omitempty"`
	ResourceArtifact  *ResourceEstimate  `json:"resource_artifact,omitempty"`
	DecodeInput       *DecodeInput       `json:"decode_input,omitempty"`
	Decoders          []string           `json:"decoders,omitempty"`
	Baseline          *Benchmark         `json:"baseline,omitempty"`
	Candidate         *Benchmark         `json:"candidate,omitempty"`
	Action            string             `json:"action"`
	Config            Config             `json:"config"`
	Plan              *Plan              `json:"plan,omitempty"`
	Experiment        *Experiment        `json:"experiment,omitempty"`
}
type Response struct {
	Schema string `json:"schema"`
	Action string `json:"action"`
	Data   any    `json:"data"`
}

func Execute(ctx context.Context, r Request) (Response, error) {
	out := Response{Schema: "quell-qec-api-v1", Action: r.Action}
	if e := ctx.Err(); e != nil {
		return out, e
	}
	if r.Action == "sweep" {
		if r.Sweep == nil {
			return out, fmt.Errorf("versioned sweep request required")
		}
		v, e := Sweep(ctx, *r.Sweep)
		if e != nil {
			return out, e
		}
		out.Data = v
		return out, nil
	}
	if r.Action == "sweep-replay" {
		if r.SweepArtifact == nil {
			return out, fmt.Errorf("sweep artifact required")
		}
		v, e := ReplaySweep(ctx, *r.SweepArtifact)
		if e != nil {
			return out, e
		}
		out.Data = v
		return out, nil
	}
	if r.Action == "assure" {
		if r.Assurance == nil {
			return out, fmt.Errorf("versioned assurance request required")
		}
		v, e := Assure(ctx, *r.Assurance)
		if e != nil {
			return out, e
		}
		out.Data = v
		return out, nil
	}
	if r.Action == "assurance-replay" {
		if r.AssuranceArtifact == nil {
			return out, fmt.Errorf("assurance artifact required")
		}
		v, e := ReplayAssurance(ctx, *r.AssuranceArtifact)
		if e != nil {
			return out, e
		}
		out.Data = v
		return out, nil
	}
	if r.Action == "resources" {
		// Resource calculations remain separate from measured CPU profiles.
		if r.Resources == nil {
			return out, fmt.Errorf("versioned resources request required")
		}
		v, e := EstimateResources(ctx, *r.Resources)
		out.Data = v
		return out, e
	}
	if r.Action == "profile" {
		if r.Resources == nil {
			return out, fmt.Errorf("profile requires explicit resource request")
		}
		v, e := Profile(ctx, r.Config, *r.Resources)
		if e != nil {
			return out, e
		}
		out.Data = v
		return out, nil
	}
	if r.Action == "resources-replay" {
		if r.ResourceArtifact == nil {
			return out, fmt.Errorf("resource artifact required")
		}
		v, e := ReplayResources(ctx, *r.ResourceArtifact)
		out.Data = v
		return out, e
	}
	if r.Action == "regression" {
		if r.Baseline == nil || r.Candidate == nil {
			return out, fmt.Errorf("baseline and candidate QEC benchmark artifacts required")
		}
		if (r.Baseline.Protocol != "quell-qec-syndrome-batched-v1" && r.Baseline.Protocol != "quell-qec-correction-batched-v1" && r.Baseline.Protocol != "quell-qec-phases-batched-v1") || r.Candidate.Protocol != r.Baseline.Protocol {
			return out, fmt.Errorf("QEC comparisons require their own matching protocol")
		}
		v, e := bench.CompareSentinel(*r.Baseline, *r.Candidate, .2)
		out.Data = v
		return out, e
	}
	if r.Action == "decode" {
		if r.DecodeInput == nil {
			return out, fmt.Errorf("observable-only decoder input required")
		}
		v, e := Decode(ctx, *r.DecodeInput)
		if e != nil {
			return out, e
		}
		out.Data = v
		return out, nil
	}
	if r.Action == "compare" {
		v, e := CompareDecoders(ctx, r.Config, r.Decoders)
		if e != nil {
			return out, e
		}
		out.Data = v
		return out, nil
	}
	if r.Action == "replay" {
		if r.Experiment == nil {
			return out, fmt.Errorf("QEC experiment required")
		}
		v, e := Replay(ctx, *r.Experiment)
		out.Data = v
		return out, e
	}
	var p *Plan
	var e error
	if r.Plan != nil {
		p = r.Plan
		e = ValidatePlan(ctx, *p)
	} else {
		p, e = Build(ctx, r.Config)
	}
	if e != nil {
		return out, e
	}
	switch r.Action {
	case "inspect":
		out.Data = p
	case "run":
		out.Data, e = Run(ctx, *p)
	case "reference":
		out.Data, e = CheckPreparation(ctx, *p)
	case "differential":
		out.Data, e = DifferentialPreparation(ctx, *p)
	case "lock":
		out.Data, e = Lock(ctx, *p)
	case "benchmark":
		out.Data, e = Measure(ctx, *p)
	default:
		e = fmt.Errorf("unsupported QEC action %q", r.Action)
	}
	if e == nil {
		e = ctx.Err()
	}
	if e != nil {
		out.Data = nil
	}
	return out, e
}
func Rejected(r Response) bool {
	switch v := r.Data.(type) {
	case *SweepReport:
		return v.Status != "TESTED_WITH_TOLERANCE"
	case *AssuranceArtifact:
		return v.Status != "TESTED_WITH_TOLERANCE"
	case *Result:
		return v.Statistics != nil && v.Statistics.Unestablished > 0
	case *DecoderComparison:
		return v.Status != "TESTED_WITH_TOLERANCE"
	case *DecodeResult:
		return v.Status != assurance.Tested
	case *Reference:
		return v.Status != assurance.Tested
	case assurance.DifferentialReport:
		return v.Status != assurance.Tested
	case bench.Sentinel:
		return v.Failed || v.Incomplete
	}
	return false
}
