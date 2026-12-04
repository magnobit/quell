package main

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"strconv"
	"time"

	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/simulate"
)

type input struct {
	Source   string
	Static   bool
	Shots    int
	Seed     string
	Bindings []map[string]float64
	Repeat   int
	Exact    bool
	Capture  bool
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	var req input
	must(json.NewDecoder(os.Stdin).Decode(&req))
	if req.Repeat < 1 || req.Repeat > 10 || len(req.Bindings) > 8 || req.Shots > 256 {
		panic("benchmark request outside fixture bounds")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	seed, err := strconv.ParseInt(req.Seed, 10, 64)
	must(err)
	// This is a benchmark-only process. It does not expose a worker protocol.
	runtime.LockOSThread()
	start := time.Now()
	circuit, err := parser.ParseContext(ctx, req.Source)
	must(err)
	must(check.Fail(circuit))
	p := ir.Lower(circuit)
	compileNS := time.Since(start).Nanoseconds()
	rows := make([]map[string]any, 0)
	for pass := 0; pass < req.Repeat; pass++ {
		for _, values := range req.Bindings {
			start := time.Now()
			bound, err := ir.Bind(p, values)
			must(err)
			bindNS := time.Since(start).Nanoseconds()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start = time.Now()
			result, err := simulate.RunProgramContext(ctx, bound, simulate.Options{
				Seed: seed, Shots: req.Shots, CaptureClassical: req.Capture || !req.Static,
			})
			must(err)
			coreNS := time.Since(start).Nanoseconds()
			runtime.ReadMemStats(&after)
			row := map[string]any{"bind_ns": bindNS, "core_ns": coreNS, "allocated_bytes": after.TotalAlloc - before.TotalAlloc,
				"allocations": after.Mallocs - before.Mallocs, "phases_ns": result.PhasesNS,
				"counts": result.Counts, "joint_counts": result.JointReadoutCounts}
			if req.Exact && req.Static && pass == 0 {
				// Remove terminal measurement solely for exact state comparison.
				unitary := *bound
				unitary.Ops = unitary.Ops[:len(unitary.Ops)-1]
				state, err := simulate.EvolveUnitaryContext(ctx, &unitary)
				must(err)
				amps := state.Amplitudes()
				pairs := make([][2]float64, len(amps))
				for i, a := range amps {
					pairs[i] = [2]float64{real(a), imag(a)}
				}
				row["amplitudes"] = pairs
			}
			rows = append(rows, row)
		}
	}
	must(json.NewEncoder(os.Stdout).Encode(map[string]any{"compile_ns": compileNS, "rows": rows, "gomaxprocs": runtime.GOMAXPROCS(0)}))
}
