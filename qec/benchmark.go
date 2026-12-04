package qec

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/bench"
	"os"
	"runtime"
	"time"
)

type Benchmark = bench.Report

func Measure(ctx context.Context, p Plan) (Benchmark, error) {
	report := Benchmark{Schema: bench.SchemaV2, Protocol: "quell-qec-syndrome-batched-v1", OS: runtime.GOOS, Arch: runtime.GOARCH, Go: runtime.Version(), CPUs: runtime.NumCPU(), Hardware: fmt.Sprintf("%s; GOMAXPROCS=%d", os.Getenv("PROCESSOR_IDENTIFIER"), runtime.GOMAXPROCS(0)), Timing: "existing 1-warmup,5-batch >=8 calls/>=5ms protocol; complete bounded QEC validation+syndrome run and retained history; no decoding/FT estimates", GPU: "not applicable"}
	if p.Config.Decoder != "none" {
		report.Protocol = "quell-qec-correction-batched-v1"
		report.Timing = "existing 1-warmup,5-batch >=8 calls/>=5ms protocol; full bounded validation, syndrome simulation, decoding and post-correction evaluation; not isolated decoder throughput or FT estimation"
	}
	if p.Config.Rounds > 16 || p.Config.Shots > 8 {
		return report, fmt.Errorf("QEC benchmark is bounded to <=16 rounds and <=8 shots")
	}
	reference, e := CheckPreparation(ctx, p)
	if e != nil {
		return report, e
	}
	if reference.Status != "TESTED_WITH_TOLERANCE" {
		return report, fmt.Errorf("encoded preparation reference failed")
	}
	var first string
	m, e := bench.MeasureContext(ctx, func() error {
		r, e := Run(ctx, p)
		if e != nil {
			return e
		}
		if r.Statistics != nil && r.Statistics.Unestablished != 0 {
			return fmt.Errorf("QEC correction benchmark has unestablished trials; not a correctness pass")
		}
		if first == "" {
			first = r.OutputHash
		} else if first != r.OutputHash {
			return fmt.Errorf("QEC benchmark seeded replay differs")
		}
		return nil
	})
	if e != nil {
		return report, e
	}
	id, e := hash(struct {
		Code   Code
		Config Config
	}{p.Code, p.Config})
	if e != nil {
		return report, e
	}
	report.Measured = time.Now().UTC().Format(time.RFC3339Nano)
	report.Rows = []bench.Row{{SchemaVersion: bench.SchemaV2, SourceHash: id, SemanticHash: id, Workload: "qec:" + id, Framework: "quell", FrameworkVersion: compile.BuildIdentity().PinnedCompiler(), Engine: "qec-pauli-frame-v1", Device: "phenomenological-no-device", Qubits: p.Code.N, Shots: p.Config.Shots, WarmupRuns: 1, MeasuredRuns: 5, IterationsPerSample: m.Iterations, ExecuteMedianMS: m.MedianMS, ExecuteMinMS: m.MinMS, ExecuteMaxMS: m.MaxMS, ExecuteStdMS: m.StdMS, Correctness: "pass", Status: "measured", ResourceEstimateBytes: p.Resources.EstimatedMemoryBytes, Detail: "ideal encoded preparation checked, seeded syndrome replay checked; no decoded logical-error/convergence claim"}}
	if p.Config.Decoder != "none" {
		report.Rows[0].Detail = "ideal preparation reference, complete outcome classification and deterministic correction replay checked; logical failures remain valid measured experiment outcomes, not decoder success guarantees"
	}
	return report, ctx.Err()
}
