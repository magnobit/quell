package assurance

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/bench"
	"github.com/magnobit/quell/internal/engine"
	"github.com/magnobit/quell/portable"
	"runtime"
	"time"
)

func BenchmarkExecution(ctx context.Context, source string, target portable.Target) (Benchmark, error) {
	if target.Engine == "" || target.Engine == "local-statevector" {
		return BenchmarkPrepared(ctx, source, target)
	}
	return BenchmarkPortable(ctx, source, target)
}

func BenchmarkPortable(ctx context.Context, source string, target portable.Target) (Benchmark, error) {
	if target.Engine == "" {
		target.Engine = "local-statevector"
	}
	out := Benchmark{Schema: bench.SchemaV2, Protocol: "quell-assurance-portable-v1", Go: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), Hardware: host(), Timing: "1 warmup and 5 single portable requests; population std; includes parsing/checking, lowering, owned CPU process startup/imports, execution and sampling; only exposed phases recorded", Measured: time.Now().UTC().Format(time.RFC3339Nano), GPU: "BLOCKED_EXTERNAL"}
	contract, known := engine.Describe(target.Engine)
	if !known || contract.Processor != "cpu" {
		return out, fmt.Errorf("external calibration requires an explicit supported CPU engine; GPU calibration not established")
	}
	if target.Shots < 1 || target.Shots > 100000 || target.Seed == 0 {
		return out, fmt.Errorf("explicit bounded shots and nonzero seed required")
	}
	p, e := bound(ctx, source, target.Parameters)
	if e != nil {
		return out, e
	}
	if target.Engine != "local-statevector" && target.Engine != "stabilizer" {
		out.Python, e = engine.InstalledPythonVersion(ctx)
		if e != nil {
			return out, e
		}
	}
	reference, e := portable.Run(ctx, source, target)
	if e != nil {
		return out, e
	}
	referenceHash, e := outputHash(*reference)
	if e != nil {
		return out, e
	}
	samples := map[string][]float64{}
	peak := reference.BackendPeakRSSBytes
	for i := 0; i < 5; i++ {
		run, e := portable.Run(ctx, source, target)
		if e != nil {
			return out, e
		}
		hash, e := outputHash(*run)
		if e != nil || hash != referenceHash {
			return out, fmt.Errorf("external seeded replay/provenance mismatch")
		}
		for phase, ns := range run.TimingsNS {
			samples[phase] = append(samples[phase], float64(ns)/1e6)
		}
		peak = max(peak, run.BackendPeakRSSBytes)
	}
	phases := map[string]bench.PhaseTiming{}
	for phase, values := range samples {
		stat, e := bench.SingleRequestStats(values)
		if e != nil {
			return out, e
		}
		if stat.Median > 0 {
			phases[phase] = stat
		}
	}
	total := phases["end_to_end"]
	if total.Median <= 0 {
		return out, fmt.Errorf("portable request timing is below clock resolution; increase the bounded workload or use the prepared batched protocol")
	}
	build, e := binaryHash()
	if e != nil {
		return out, e
	}
	targetID, _ := digest(target)
	version := reference.BackendVersion
	if version == "" {
		version = compile.BuildIdentity().PinnedCompiler()
	}
	runtimeHash := ""
	if target.Engine != "stabilizer" && target.Engine != "local-statevector" {
		environment, e := engine.CPUEnvironment(ctx, target.Engine)
		if e != nil {
			return out, e
		}
		runtimeHash, e = digest(environment)
		if e != nil {
			return out, e
		}
	}
	out.Rows = []bench.Row{{SchemaVersion: bench.SchemaV2, BuildHash: build, SourceHash: sourceID(source), Workload: "portable:" + targetID, Framework: target.Engine, FrameworkVersion: version, Engine: target.Engine, Device: reference.ActualTarget, Qubits: p.NumQubits, Shots: target.Shots, WarmupRuns: 1, MeasuredRuns: 5, IterationsPerSample: 1, ExecuteMedianMS: total.Median, ExecuteMinMS: total.Min, ExecuteMaxMS: total.Max, ExecuteStdMS: total.Std, PeakRSSBytes: peak, Phases: phases, Correctness: "pass", Status: "measured", Detail: "seeded replay/provenance verified; numerical differential acceptance recorded separately"}}
	out.Rows[0].RuntimeHash = runtimeHash
	out.Rows[0].SemanticHash = semanticID(source, target)
	return out, ctx.Err()
}
