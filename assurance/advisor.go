package assurance

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/bench"
	"github.com/magnobit/quell/internal/engine"
	"github.com/magnobit/quell/portable"
	"github.com/magnobit/quell/simulate"
	"math"
	"os"
	"runtime"
	"time"
)

type Benchmark = bench.Report

func semanticID(source string, target portable.Target) string {
	target.Engine = ""
	target.Router = ""
	target.OptimizationLevel = ""
	target.SamplingStrategy = ""
	target.MemoryBytes = 0
	id, _ := digest(struct {
		Source string
		Target portable.Target
	}{sourceID(source), target})
	return id
}

type Advice struct {
	PredictedPhases    map[string]bench.PhaseTiming `json:"predicted_phases,omitempty"`
	Status             Status                       `json:"status"`
	StatevectorBytes   uint64                       `json:"statevector_bytes"`
	DensityMatrixBytes uint64                       `json:"density_matrix_bytes"`
	CPUWorkspace       simulate.CPUPlan             `json:"cpu_workspace"`
	PredictedMS        *float64                     `json:"predicted_ms,omitempty"`
	EmpiricalStdMS     *float64                     `json:"empirical_std_ms,omitempty"`
	CalibrationRows    int                          `json:"calibration_rows"`
	Notes              []string                     `json:"notes"`
}

func sourceID(s string) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(s))) }
func host() string {
	return fmt.Sprintf("%s; GOMAXPROCS=%s; OPENBLAS_NUM_THREADS=%s; OMP_NUM_THREADS=%s", os.Getenv("PROCESSOR_IDENTIFIER"), os.Getenv("GOMAXPROCS"), os.Getenv("OPENBLAS_NUM_THREADS"), os.Getenv("OMP_NUM_THREADS"))
}

// calibrationTarget spells out the defaults, so that a benchmark and a later
// question about the same execution have the same identity.
func calibrationTarget(target portable.Target) portable.Target {
	target = withoutDefaultDevice(target)
	if target.Engine == "" {
		target.Engine = engine.LocalStatevector
	}
	return target
}

func PerfAdvisor(ctx context.Context, source string, target portable.Target, gradient bool, calibration *Benchmark) (Advice, error) {
	target = calibrationTarget(target)
	if target.Shots == 0 {
		target.Shots = 1000
	}
	p, e := bound(ctx, source, target.Parameters)
	if e != nil {
		return Advice{}, e
	}
	n := max(1, p.NumQubits)
	if n > 24 {
		return Advice{}, fmt.Errorf("analytical dense estimate limit 24 qubits")
	}
	plan, e := simulate.PlanCPU(n, max(0, target.Shots), gradient, target.MemoryBytes)
	out := Advice{Status: Tested, CPUWorkspace: plan, StatevectorBytes: 16 << n, DensityMatrixBytes: 16 << (2 * n), Notes: []string{"dense complex128 storage formulas; excludes allocator, parser, external interpreter and GPU context overhead", "tensor contraction peak memory and GPU latency unknown without validated contraction/hardware measurements", "no source-identical calibration means latency is unknown; empirical std is not a confidence guarantee"}}
	if e != nil {
		return out, e
	}
	if target.Engine == "density-matrix" && target.MemoryBytes > 0 && out.DensityMatrixBytes > target.MemoryBytes {
		return out, fmt.Errorf("dense density matrix alone requires %d bytes, exceeds budget", out.DensityMatrixBytes)
	}
	if target.Engine == "tensor-network" || target.Engine == "cudaq-gpu" || target.Engine == "cuquantum" {
		out.Status = NotEstablished
		out.Notes = append(out.Notes, "selected engine peak-memory model is not established; dense formulas are reference storage only")
	}
	if target.Shots < 0 || target.Shots > 100000 {
		return out, fmt.Errorf("unsupported shots")
	}
	if calibration != nil {
		build, e := binaryHash()
		if e != nil {
			return out, e
		}
		if gradient {
			out.Notes = append(out.Notes, "forward prepared-execution calibration does not predict gradient latency")
			return out, ctx.Err()
		}
		name := target.Engine
		runtimeHash := ""
		protocol, prefix := "quell-assurance-batched-v2", "prepared:"
		version := compile.BuildIdentity().PinnedCompiler()
		if name != "local-statevector" {
			protocol, prefix = "quell-assurance-portable-v1", "portable:"
		}
		if name == "local-statevector" && calibration.Protocol == "quell-assurance-portable-v1" {
			protocol, prefix = calibration.Protocol, "portable:"
		}
		if calibration.Schema != bench.SchemaV2 || calibration.Protocol != protocol || calibration.Hardware != host() || calibration.CPUs != runtime.NumCPU() || calibration.OS != runtime.GOOS || calibration.Arch != runtime.GOARCH || calibration.Go != runtime.Version() {
			out.Notes = append(out.Notes, "calibration rejected: incompatible protocol/host/runtime")
			return out, nil
		}
		if name != "local-statevector" {
			contract, ok := engine.Describe(name)
			if !ok || contract.Processor != "cpu" {
				out.Notes = append(out.Notes, "GPU/unknown-engine calibration is not established")
				return out, nil
			}
			if name != "stabilizer" {
				version, e = engine.InstalledCPUVersion(ctx, name)
				if e != nil {
					out.Notes = append(out.Notes, "current backend version unavailable: "+e.Error())
					return out, nil
				}
			}
			if name != "stabilizer" {
				environment, e := engine.CPUEnvironment(ctx, name)
				if e != nil {
					out.Notes = append(out.Notes, "dependency identity unavailable: "+e.Error())
					return out, nil
				}
				runtimeHash, _ = digest(environment)
				// Only these engines run in Python; the native ones record none.
				python, e := engine.InstalledPythonVersion(ctx)
				if e != nil || calibration.Python != python {
					out.Notes = append(out.Notes, "Python interpreter calibration mismatch")
					return out, nil
				}
			}
		}
		targetID, _ := digest(target)
		for _, r := range calibration.Rows {
			if r.BuildHash == build && r.RuntimeHash == runtimeHash && r.SourceHash == sourceID(source) && r.Workload == prefix+targetID && r.Engine == name && r.Shots == target.Shots && r.Status == "measured" && r.Correctness == "pass" && r.FrameworkVersion == version && r.MeasuredRuns >= 5 && r.ExecuteMedianMS > 0 && finite(r.ExecuteMedianMS) && finite(r.ExecuteStdMS) {
				m, s := r.ExecuteMedianMS, r.ExecuteStdMS
				out.PredictedMS = &m
				out.EmpiricalStdMS = &s
				out.CalibrationRows++
				out.PredictedPhases = r.Phases
				if s/m > 0.2 {
					out.Notes = append(out.Notes, "high-variance calibration: empirical standard deviation exceeds 20% of median; prediction is unstable")
				}
				break
			}
		}
	}
	return out, ctx.Err()
}

// BenchmarkPrepared measures existing bound prepared execution, not a new
// simulator. Source/parameters/seed and timing contract identify calibration.
func BenchmarkPrepared(ctx context.Context, source string, target portable.Target) (Benchmark, error) {
	target = calibrationTarget(target)
	out := Benchmark{Schema: bench.SchemaV2, Protocol: "quell-assurance-batched-v2", Go: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), Hardware: host(), Timing: "1 warmup, 5 batches each >=8 calls and >=5ms, cap 200000; per-call bound prepared execution including fresh state and sampling; separate phase batches measure compile/prepare/bind, evolution with allocation and sampling from a prepared state; phases are independent, not additive", Measured: time.Now().UTC().Format(time.RFC3339Nano), GPU: "BLOCKED_EXTERNAL"}
	if target.OptimizationLevel != "" && target.OptimizationLevel != "O0" {
		return out, fmt.Errorf("prepared calibration does not execute selected optimization levels; use AutoPilot runtime candidate measurements")
	}
	if target.Engine != "" && target.Engine != "local-statevector" {
		return out, fmt.Errorf("prepared calibration supports explicit local-statevector only")
	}
	if target.Device != "" || target.Router != "" || len(target.Observables) > 0 || len(target.ClassicalRegisters) > 0 {
		return out, fmt.Errorf("prepared calibration does not cover device routing, exact observables or named classical views")
	}
	if target.Shots < 1 || target.Shots > 100000 || target.Seed == 0 {
		return out, fmt.Errorf("calibration requires explicit shots 1..100000 and nonzero seed")
	}
	prepared, e := simulate.Prepare(source)
	if e != nil {
		return out, e
	}
	bound, e := prepared.Bind(target.Parameters)
	if e != nil {
		return out, e
	}
	plan, e := simulate.PlanCPU(prepared.Metadata().Qubits, target.Shots, false, target.MemoryBytes)
	if e != nil {
		return out, e
	}
	var initial map[string]int
	m, e := bench.MeasureContext(ctx, func() error {
		result, e := bound.Execute(ctx, simulate.PreparedRunOptions{Options: simulate.Options{Shots: target.Shots, Seed: target.Seed, SamplingStrategy: target.SamplingStrategy}, MaxMemoryBytes: target.MemoryBytes})
		if e != nil {
			return e
		}
		h, e := digest(result.Counts)
		if e != nil {
			return e
		}
		if initial == nil {
			initial = result.Counts
		} else {
			want, _ := digest(initial)
			if h != want {
				return fmt.Errorf("seeded replay diverged during benchmark")
			}
		}
		return nil
	})
	if e != nil {
		return out, e
	}
	// Calibration identity includes parameters and the seed in Workload.
	id, _ := digest(target)
	build, e := binaryHash()
	if e != nil {
		return out, e
	}
	out.Rows = []bench.Row{{SchemaVersion: bench.SchemaV2, SourceHash: sourceID(source), Workload: "prepared:" + id, Framework: "quell", FrameworkVersion: compile.BuildIdentity().PinnedCompiler(), Engine: "local-statevector", Device: "cpu", Qubits: prepared.Metadata().Qubits, Shots: target.Shots, WarmupRuns: 1, MeasuredRuns: 5, IterationsPerSample: m.Iterations, ExecuteMedianMS: m.MedianMS, ExecuteMinMS: m.MinMS, ExecuteMaxMS: m.MaxMS, ExecuteStdMS: m.StdMS, Correctness: "pass", Status: "measured", ResourceEstimateBytes: plan.EstimatedBytes, Detail: "correctness checks seeded repeatability; independent numerical validation is separate"}}
	out.Rows[0].BuildHash = build
	out.Rows[0].SemanticHash = semanticID(source, target)
	phases, e := measurePreparedPhases(ctx, source, target.Parameters, target.Shots, target.Seed, target.SamplingStrategy)
	if e != nil {
		return out, e
	}
	out.Rows[0].Phases = phases
	return out, ctx.Err()
}
func predictionError(predicted, actual float64) float64 {
	if actual <= 0 {
		return math.NaN()
	}
	return math.Abs(predicted-actual) / actual
}
