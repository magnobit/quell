// Copyright 2026 Magnobit, Inc. All rights reserved.

package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/magnobit/quell/internal/cudaq"
	"github.com/magnobit/quell/internal/ir"
)

type AdapterResult struct {
	PeakRSSBytes   uint64             `json:"peak_rss_bytes"`
	Counts         map[string]int     `json:"counts"`
	Version        string             `json:"version"`
	Device         string             `json:"device"`
	Implementation string             `json:"implementation"`
	Probabilities  []float64          `json:"probabilities"`
	Expectations   map[string]float64 `json:"expectations"`
	TimingsNS      map[string]int64   `json:"timings_ns"`
}

// RunAdapter runs an explicitly selected adapter and validates its response.
// The caller must first check semantic compatibility.
func RunAdapter(ctx context.Context, contract Contract, src string, p *ir.Program, shots int, seed int64, observables ...string) (AdapterResult, error) {
	var result AdapterResult
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if p == nil || p.NumQubits < 1 || p.NumQubits > contract.MaxQubits || shots < 1 || shots > contract.MaxShots {
		return result, fmt.Errorf("engine %s: adapter resource limits exceeded", contract.Name)
	}
	if contract.Cancellation == "owned-process" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	switch contract.Name {
	case DensityMatrix:
		var err error
		result, err = runDensityNative(ctx, src, p, shots, seed, observables)
		if err != nil {
			return AdapterResult{}, err
		}
	case TensorNetwork:
		var err error
		result, err = runCPUProgram(ctx, contract.Name, src, p, shots, seed, observables)
		if err != nil {
			return AdapterResult{}, err
		}
	case CuQuantum:
		var err error
		result, err = runCuQuantum(ctx, p, shots, seed)
		if err != nil {
			return AdapterResult{}, err
		}
	case CUDAQ:
		out, err := cudaq.RunCPUProgram(ctx, p, shots, seed)
		if err != nil {
			return AdapterResult{}, err
		}
		result = AdapterResult{Counts: out.Counts, Version: out.Version, Implementation: "cudaq.qpp-cpu"}
	case CUDAQGPU:
		out, err := cudaq.RunGPU(ctx, p, shots, uint64(seed))
		if err != nil {
			return result, err
		}
		result = AdapterResult{Counts: out.Counts, Version: out.Version, Implementation: "cudaq.nvidia", Device: out.Device}
	case Stabilizer:
		var counts map[string]int
		var err error
		if contract.Name == Stabilizer {
			counts, err = RunStabilizerProgramContext(ctx, p, shots, seed)
		} else {
			var out *Result
			out, err = RunContext(ctx, contract.Name, src, shots)
			if err == nil {
				counts = out.Counts
			}
		}
		if err != nil {
			return result, err
		}
		if contract.Name != DensityMatrix {
			// These adapters report qubit zero first; Quell counts put it last.
			result.Counts = make(map[string]int, len(counts))
			for bits, count := range counts {
				b := []byte(bits)
				for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
					b[i], b[j] = b[j], b[i]
				}
				result.Counts[string(b)] = count
			}
		} else {
			result.Counts = counts
		}
	default:
		return result, fmt.Errorf("engine %s: no portable adapter", contract.Name)
	}
	total := 0
	for bits, count := range result.Counts {
		if err := ctx.Err(); err != nil {
			return AdapterResult{}, err
		}
		if len(bits) != p.NumQubits || strings.Trim(bits, "01") != "" || count < 1 || count > shots-total {
			return AdapterResult{}, fmt.Errorf("engine %s: malformed samples for %q", contract.Name, bits)
		}
		total += count
	}
	if total != shots {
		return AdapterResult{}, fmt.Errorf("engine %s: received %d of %d shots", contract.Name, total, shots)
	}
	return result, ctx.Err()
}
