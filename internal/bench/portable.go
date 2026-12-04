package bench

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/portable"
)

// RunPortable reuses the benchmark artifact schema and Sentinel protocol gate.
// It measures full adapter requests, including external subprocess startup.
func RunPortable(ctx context.Context) (Report, error) {
	rep := Report{Schema: SchemaV2, Protocol: "quell-portable-cpu-v2", Go: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), Measured: time.Now().UTC().Format(time.RFC3339Nano), GPU: "BLOCKED_EXTERNAL until NVIDIA acceptance", Timing: "One warmup and five single portable.Run requests per engine and workload. Includes parsing, compatibility, subprocess startup and imports. Identical bound source, shots and seed. Phases that an adapter does not expose are absent. RSS is external-process peak; CPU workspace is estimated separately. No kernel-only or universal performance ranking."}
	rep.Hardware = fmt.Sprintf("%s; GOMAXPROCS=%s; OPENBLAS_NUM_THREADS=%s; OMP_NUM_THREADS=%s; NUMBA_NUM_THREADS=%s", os.Getenv("PROCESSOR_IDENTIFIER"), os.Getenv("GOMAXPROCS"), os.Getenv("OPENBLAS_NUM_THREADS"), os.Getenv("OMP_NUM_THREADS"), os.Getenv("NUMBA_NUM_THREADS"))
	if version, err := exec.CommandContext(ctx, "python", "--version").Output(); err == nil {
		rep.Python = strings.TrimSpace(string(version))
	}
	jobs := []struct {
		name, source string
		qubits       int
		observables  []string
	}{
		{"portable_bell_2", "H 0\nCNOT 0 1\nMEASURE\n", 2, nil},
		{"portable_ghz_4", "H 0\nCNOT 0 1\nCNOT 1 2\nCNOT 2 3\nMEASURE\n", 4, nil},
		{"portable_rotation_2", "observable z = Z(0)\nRY 0.4 0\nCNOT 0 1\nMEASURE\n", 2, []string{"z"}},
	}
	phases := map[string]string{"parsing_and_checking": "compile", "compatibility_and_lowering": "route", "initialization": "prepare", "evolution": "evolve", "sampling_and_readout": "sample", "observables": "observable", "end_to_end": "end_to_end"}
	for _, job := range jobs {
		reference, err := portable.Run(ctx, job.source, portable.Target{Shots: 256, Seed: 42, Observables: job.observables})
		if err != nil {
			return rep, err
		}
		for _, name := range []string{"local-statevector", "stabilizer", "density-matrix", "tensor-network", "cudaq", "cudaq-gpu", "cuquantum"} {
			if err := ctx.Err(); err != nil {
				return rep, err
			}
			row := Row{SchemaVersion: SchemaV2, Workload: job.name, Framework: name, Engine: name, Device: "cpu", Qubits: job.qubits, Shots: 256, Status: "skipped", Correctness: "not-run", WarmupRuns: 0, MeasuredRuns: 0, Phases: map[string]timing{}}
			if name == "cudaq-gpu" || name == "cuquantum" {
				row.Device = "gpu"
			}
			target := portable.Target{Engine: name, Shots: 256, Seed: 42, Observables: job.observables}
			variant, err := portable.Check(ctx, job.source, target)
			if err != nil || variant.Compatibility.Status == portable.Unsupported || variant.Compatibility.Status == portable.Unknown {
				row.Detail = fmt.Sprintf("unsupported fixture: %v %v", variant.Compatibility.Reasons, err)
				row.MeasuredRuns = 0
				rep.Rows = append(rep.Rows, row)
				continue
			}
			if _, err = portable.Run(ctx, job.source, target); err != nil {
				row.Detail = "FAILED: " + err.Error()
				row.Status, row.Correctness = "error", "fail"
				if portable.ExternalUnavailable(err) {
					row.Status, row.Correctness = "skipped", "not-run"
					row.Detail = "BLOCKED_EXTERNAL: " + err.Error()
				}
				row.MeasuredRuns = 0
				rep.Rows = append(rep.Rows, row)
				continue
			}
			samples := map[string][]float64{}
			row.Correctness = "pass"
			row.WarmupRuns = 1
			row.MeasuredRuns = 5
			row.Status = "measured"
			for range 5 {
				measured, err := portable.Run(ctx, job.source, target)
				if err != nil {
					return rep, err
				}
				row.FrameworkVersion = measured.BackendVersion
				if row.FrameworkVersion == "" {
					row.FrameworkVersion = compile.BuildIdentity().PinnedCompiler()
				}
				row.PeakRSSBytes = max(row.PeakRSSBytes, measured.BackendPeakRSSBytes)
				for key, phase := range phases {
					if value, ok := measured.TimingsNS[key]; ok {
						samples[phase] = append(samples[phase], float64(value)/1e6)
					}
				}
				if len(measured.Probabilities) > 0 {
					tv := 0.0
					for i, p := range measured.Probabilities {
						tv += math.Abs(p - reference.Probabilities[i])
					}
					if tv/2 > 1e-9 {
						row.Correctness = "fail"
					}
				}
				total := 0
				for bits, count := range measured.Counts {
					total += count
					if len(job.observables) == 0 && bits != stringZero(job.qubits) && bits != stringOne(job.qubits) {
						row.Correctness = "fail"
					}
				}
				if total != 256 {
					row.Correctness = "fail"
				}
				for observable, value := range reference.Expectations {
					if math.Abs(measured.Expectations[observable]-value) > 1e-9 {
						row.Correctness = "fail"
					}
				}
			}
			for key, values := range samples {
				row.Phases[key] = sampleStats(values)
			}
			elapsed := row.Phases["end_to_end"]
			row.ExecuteMedianMS, row.ExecuteStdMS, row.ExecuteMinMS, row.ExecuteMaxMS = elapsed.Median, elapsed.Std, elapsed.Min, elapsed.Max
			rep.Rows = append(rep.Rows, row)
		}
	}
	return rep, nil
}

func stringZero(n int) string {
	result := make([]byte, n)
	for i := range result {
		result[i] = '0'
	}
	return string(result)
}
func stringOne(n int) string {
	result := make([]byte, n)
	for i := range result {
		result[i] = '1'
	}
	return string(result)
}
func sampleStats(values []float64) timing {
	sort.Float64s(values)
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	mean := sum / float64(len(values))
	variance := 0.0
	for _, v := range values {
		variance += (v - mean) * (v - mean)
	}
	return timing{Median: values[len(values)/2], Min: values[0], Max: values[len(values)-1], Std: math.Sqrt(variance / float64(len(values))), Iterations: 1}
}
