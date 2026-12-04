package qec

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/assurance"
	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/bench"
	"os"
	"runtime"
	"time"
)

type PhaseMemory struct {
	Phase              string  `json:"phase"`
	Calls              int     `json:"calls"`
	BytesPerCall       uint64  `json:"bytes_per_call"`
	AllocationsPerCall uint64  `json:"allocations_per_call"`
	RSSBefore          *uint64 `json:"rss_before_bytes,omitempty"`
	RSSAfter           *uint64 `json:"rss_after_bytes,omitempty"`
	Meaning            string  `json:"meaning"`
}
type ProfileReport struct {
	Schema    string                      `json:"schema"`
	Identity  assurance.ExecutionIdentity `json:"identity"`
	Benchmark Benchmark                   `json:"benchmark"`
	Memory    []PhaseMemory               `json:"memory"`
}

func Profile(ctx context.Context, cfg Config, resources ResourceRequest) (*ProfileReport, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	p, e := Build(ctx, cfg)
	if e != nil {
		return nil, e
	}
	if p.Config.Decoder == "none" || p.Config.Rounds > 8 || p.Config.Shots > 8 {
		return nil, fmt.Errorf("phase profile requires actual decoder, <=8 rounds and <=8 shots")
	}
	if _, e = EstimateResources(ctx, resources); e != nil {
		return nil, e
	}
	ref, e := CheckPreparation(ctx, *p)
	if e != nil {
		return nil, e
	}
	if ref.Status != assurance.Tested {
		return nil, fmt.Errorf("profile preparation reference failed")
	}
	ex, e := Lock(ctx, *p)
	if e != nil {
		return nil, e
	}
	if ex.Result.Statistics.Unestablished > 0 {
		return nil, fmt.Errorf("profile requires complete decoding coverage")
	}
	plain := p.Config
	plain.Decoder = "none"
	plain.Decoding = nil
	syndromePlan, e := Build(ctx, plain)
	if e != nil {
		return nil, e
	}
	identity, e := assurance.CurrentExecutionIdentity()
	if e != nil {
		return nil, e
	}
	report := Benchmark{Schema: bench.SchemaV2, Protocol: "quell-qec-phases-batched-v1", OS: runtime.GOOS, Arch: runtime.GOARCH, Go: runtime.Version(), CPUs: runtime.NumCPU(), Hardware: fmt.Sprintf("%s; GOMAXPROCS=%d", os.Getenv("PROCESSOR_IDENTIFIER"), runtime.GOMAXPROCS(0)), Timing: "existing harness: 1 warmup,5 batched samples,>=8 calls and >=5ms/sample; allocations separate 32-call batch; process endpoint RSS not peak; phase scopes explicit", GPU: "not applicable"}
	phases := []struct {
		name, detail string
		fn           func() error
	}{
		{"syndrome_generation", "validation+seeded syndrome history run, no decoding; includes identity/hash overhead", func() error { _, e := Run(ctx, *syndromePlan); return e }},
		{"decoder_execution", "observed histories only; decoder input/code validation included, physical simulation and classification excluded", func() error {
			for _, s := range ex.Result.Shots {
				d, e := Decode(ctx, visibleInput(*p, s))
				if e != nil {
					return e
				}
				if d.Status != assurance.Tested {
					return fmt.Errorf("decoder coverage incomplete")
				}
			}
			return nil
		}},
		{"correction_classification", "post-run ground-truth residual Pauli and logical classification, including code validation", func() error {
			for _, s := range ex.Result.Shots {
				if e := ctx.Err(); e != nil {
					return e
				}
				last := s.Rounds[len(s.Rounds)-1]
				if _, e := EvaluateCorrection(p.Code, Frame{last.ErrorX, last.ErrorZ}, *s.Decoded); e != nil {
					return e
				}
			}
			return nil
		}},
		{"complete_experiment", "validation, simulation, decoding, correction and result hash; not preparation compilation", func() error {
			r, e := Run(ctx, *p)
			if e != nil {
				return e
			}
			if r.Statistics.Unestablished > 0 {
				return fmt.Errorf("coverage incomplete")
			}
			return nil
		}},
		{"resource_estimator", "bounded analytical calculation+identity+checksum; not physical execution time", func() error { _, e := EstimateResources(ctx, resources); return e }},
		{"replay", "existing QEC lock integrity, plan validation, eligible physical lock replay and deterministic full rerun", func() error { _, e := Replay(ctx, *ex); return e }},
	}
	out := &ProfileReport{Schema: "quell-qec-profile-v1", Identity: identity}
	for _, phase := range phases {
		m, e := bench.MeasureContext(ctx, phase.fn)
		if e != nil {
			return nil, e
		}
		memory := PhaseMemory{Phase: phase.name, Calls: 32, RSSBefore: processRSS(), Meaning: "separate 32-call process TotalAlloc/Mallocs batch; concurrent activity included, integer means; endpoint process RSS/workingset, not peak or exclusive memory; absent RSS means unavailable"}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for i := 0; i < memory.Calls; i++ {
			if e = ctx.Err(); e != nil {
				return nil, e
			}
			if e = phase.fn(); e != nil {
				return nil, e
			}
		}
		runtime.ReadMemStats(&after)
		memory.BytesPerCall = (after.TotalAlloc - before.TotalAlloc) / uint64(memory.Calls)
		memory.AllocationsPerCall = (after.Mallocs - before.Mallocs) / uint64(memory.Calls)
		memory.RSSAfter = processRSS()
		out.Memory = append(out.Memory, memory)
		source, e := hash(struct {
			Plan      string
			Resources ResourceRequest
			Phase     string
		}{p.Hash, resources, phase.name})
		if e != nil {
			return nil, e
		}
		report.Rows = append(report.Rows, bench.Row{SchemaVersion: bench.SchemaV2, SourceHash: source, SemanticHash: source, BuildHash: identity.BinaryHash, Workload: "qec-phase:" + phase.name + ":" + source, Framework: "quell", FrameworkVersion: compile.BuildIdentity().PinnedCompiler(), Engine: "qec-pauli-frame-v1", Device: "phenomenological-no-device", Qubits: p.Code.N, Shots: p.Config.Shots, WarmupRuns: 1, MeasuredRuns: 5, IterationsPerSample: m.Iterations, ExecuteMedianMS: m.MedianMS, ExecuteMinMS: m.MinMS, ExecuteMaxMS: m.MaxMS, ExecuteStdMS: m.StdMS, AllocatedBytes: int64(memory.BytesPerCall), Status: "measured", Correctness: "pass", Detail: phase.detail + "; pass means reference/integrity/coverage checked, not all noisy trials succeed or hardware is certified"})
	}
	report.Measured = time.Now().UTC().Format(time.RFC3339Nano)
	out.Benchmark = report
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	return out, nil
}
