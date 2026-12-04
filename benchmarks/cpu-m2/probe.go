package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"strconv"
	"time"

	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/portable"
	"github.com/magnobit/quell/simulate"
)

type request struct {
	Source                           string
	Width, Shots, Repeat, DeadlineMS int
	Seed, Mode                       string
	Bindings                         []map[string]float64
	PreCanceled                      bool
}

type envelope struct {
	Schema string         `json:"schema"`
	Data   map[string]any `json:"data"`
}

func digest(s string) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(s))) }

func main() {
	var r request
	dec := json.NewDecoder(os.Stdin)
	if err := dec.Decode(&r); err != nil {
		panic(err)
	}
	if r.Width < 1 || r.Width > 16 || r.Shots < 1 || r.Shots > 256 || r.Repeat < 1 || r.Repeat > 16 ||
		len(r.Bindings) < 1 || len(r.Bindings) > 4 || r.DeadlineMS < 1 || r.DeadlineMS > 60000 {
		panic("benchmark fixture outside limits")
	}
	if path := os.Getenv("QUELL_M2_PROFILE"); path != "" {
		file, err := os.Create(path)
		if err != nil {
			panic(err)
		}
		defer file.Close()
		if err := pprof.StartCPUProfile(file); err != nil {
			panic(err)
		}
		defer pprof.StopCPUProfile()
	}
	// Repeat small fixtures inside the profiled process to collect useful samples.
	iterations := 1
	if os.Getenv("QUELL_M2_PROFILE") != "" && r.Width == 4 {
		iterations = 400
	}
	start := time.Now()
	var out map[string]any
	var err error
	for i := 0; i < iterations; i++ {
		out, err = measure(r)
		if err != nil {
			break
		}
	}
	if err != nil {
		kind := "error"
		if errors.Is(err, context.Canceled) {
			kind = "canceled"
		}
		if errors.Is(err, context.DeadlineExceeded) {
			kind = "timeout"
		}
		out = map[string]any{"status": kind, "message": err.Error(), "elapsed_ns": time.Since(start).Nanoseconds()}
	}
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		panic(err)
	}
}

func measure(r request) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(r.DeadlineMS)*time.Millisecond)
	defer cancel()
	if r.PreCanceled {
		cancel()
	}
	seed, err := strconv.ParseInt(r.Seed, 10, 64)
	if err != nil || seed == 0 {
		return nil, fmt.Errorf("benchmark requires a nonzero seed")
	}
	start := time.Now()
	circuit, err := parser.ParseContext(ctx, r.Source)
	if err != nil {
		return nil, err
	}
	parsed := time.Now()
	if err := check.Fail(circuit); err != nil {
		return nil, err
	}
	if circuit.NumQubits != r.Width {
		return nil, fmt.Errorf("width mismatch")
	}
	checked := time.Now()
	p := ir.Lower(circuit)
	lowered := time.Now()
	compile := map[string]int64{"parse_ns": parsed.Sub(start).Nanoseconds(), "check_ns": checked.Sub(parsed).Nanoseconds(), "lower_ns": lowered.Sub(checked).Nanoseconds()}
	bits := make([]int, r.Width)
	for i := range bits {
		bits[i] = i
	}
	target := portable.Target{Engine: "local-statevector", Device: "local-statevector", Seed: seed, Shots: r.Shots,
		ClassicalRegisters: map[string][]int{"c": bits}}
	entries := make([]map[string]any, 0, r.Repeat*len(r.Bindings))
	for iteration := 0; iteration < r.Repeat; iteration++ {
		for _, binding := range r.Bindings {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			itemStart := time.Now()
			var data map[string]any
			var phases map[string]int64
			switch r.Mode {
			case "portable":
				target.Parameters = binding
				result, err := portable.Run(ctx, r.Source, target)
				if err != nil {
					return nil, err
				}
				phases = result.TimingsNS
				data = map[string]any{"counts": result.Counts, "classical_readouts": result.ClassicalReadouts,
					"joint_readout_counts": result.JointReadoutCounts, "probabilities": result.Probabilities,
					"seed": strconv.FormatInt(result.Seed, 10), "seed_generated": result.SeedGenerated, "engine": result.ActualEngine,
					"target": result.ActualTarget, "result_id": result.ResultID, "source_hash": result.SourceHash}
			case "batch", "direct":
				bound, err := ir.Bind(p, binding)
				if err != nil {
					return nil, err
				}
				bindNS := time.Since(itemStart).Nanoseconds()
				runStart := time.Now()
				result, err := simulate.RunProgramContext(ctx, bound, simulate.Options{Seed: seed, Shots: r.Shots, CaptureClassical: r.Mode == "batch"})
				if err != nil {
					return nil, err
				}
				runNS := time.Since(runStart).Nanoseconds()
				startProjection := time.Now()
				phases = result.PhasesNS
				if phases == nil {
					phases = map[string]int64{}
				}
				phases["bind_ns"], phases["simulator_ns"] = bindNS, runNS
				if r.Mode == "direct" {
					data = map[string]any{"counts": result.Counts, "probabilities": result.Probs, "joint_readout_counts": result.JointReadoutCounts}
				} else {
					// Identity readout view and SDK result digest for the frozen, prequalified local target.
					// The runner proves equality against the actual independently invoked SDK.
					sourceHash := digest(r.Source)
					views := map[string]map[string]int{"c": result.ClassicalCounts}
					var expectations map[string]float64
					id := digest(fmt.Sprintf("%s/%s/%s/%d/%v/%v", sourceHash, ir.Hash(bound), "local-statevector", seed, result.Counts, expectations))
					id = digest(fmt.Sprintf("%s/%v/%v", id, views, result.JointReadoutCounts))
					data = map[string]any{"counts": result.Counts, "classical_readouts": views, "joint_readout_counts": result.JointReadoutCounts,
						"probabilities": result.Probs, "seed": r.Seed, "seed_generated": result.SeedGenerated, "engine": "local-statevector",
						"target": "go-statevector", "result_id": id, "source_hash": sourceHash}
				}
				phases["projection_ns"] = time.Since(startProjection).Nanoseconds()
			default:
				return nil, fmt.Errorf("unknown benchmark mode")
			}
			data["timings_ns"] = phases
			encodeStart := time.Now()
			encoded, err := json.Marshal(envelope{"quell-sdk-v1", data})
			if err != nil {
				return nil, err
			}
			finished := time.Now()
			runtime.ReadMemStats(&after)
			entries = append(entries, map[string]any{"payload": json.RawMessage(encoded), "phase_ns": phases,
				"serialize_ns": finished.Sub(encodeStart).Nanoseconds(),
				"item_ns":      finished.Sub(itemStart).Nanoseconds(), "allocated_bytes": after.TotalAlloc - before.TotalAlloc,
				"allocations": after.Mallocs - before.Mallocs})
		}
	}
	return map[string]any{"status": "ok", "compile": compile, "entries": entries}, nil
}
