// Copyright 2026 Magnobit, Inc. All rights reserved.

package simulate

import (
	"context"
	"fmt"
	"math/rand"
	"sort"
	"time"

	"github.com/magnobit/quell/internal/ir"
)

// MethodTerminalMeasurements samples a pure state once and derives the
// classical bits from each sample, for circuits whose measurements all come
// at the end (any number of MEASURE ops, any destinations).
const MethodTerminalMeasurements = "statevector-terminal-measurements"

// terminalOnly reports whether the per-shot trajectory loop can be replaced:
// no gate noise, no classical control or reset, and nothing but MEASURE or
// BARRIER after the first MEASURE.
func terminalOnly(ctx context.Context, p *ir.Program, noise NoiseModel) bool {
	return !noise.GateNoise() && validateUnitaryOps(ctx, p.Ops, false) == nil
}

type measureWrite struct{ q, dst int }

// runTerminalMeasurements matches runTrajectoryShots in distribution for a
// terminalOnly program. A trajectory collapses each measured qubit and then
// samples the full register from the collapsed state, which is one joint
// sample of the final state; the classical bits are the measured qubits'
// values, written in program order, and readout error applies to the qubit
// key only.
func runTerminalMeasurements(ctx context.Context, p *ir.Program, shots, n int, noise NoiseModel, opt Options) (*Result, error) {
	var writes []measureWrite
	width := p.ClassicalWidth()
	for _, op := range p.Ops {
		if op.Kind != ir.OpMEASURE {
			continue
		}
		qs := op.Qubits
		if len(qs) == 0 {
			qs = make([]int, n)
			for i := range qs {
				qs[i] = i
			}
		}
		for i, q := range qs {
			if q < 0 || q >= n {
				return nil, fmt.Errorf("simulate: MEASURE qubit %d out of range", q)
			}
			dst := q
			if i < len(op.MeasTargets) {
				dst = op.MeasTargets[i]
			}
			if dst < 0 || dst >= width {
				return nil, fmt.Errorf("simulate: MEASURE target c[%d] out of range", dst)
			}
			writes = append(writes, measureWrite{q, dst})
		}
	}

	preparedAt := time.Now()
	sv := newExecutionState(ctx, n)
	evolvedAt := time.Now()
	if err := sv.applyUnitaryPrefix(ctx, p); err != nil {
		return nil, err
	}
	sampledAt := time.Now()
	seed, generated := resolveSeed(opt.Seed)
	rng := rand.New(rand.NewSource(seed))
	raw, err := sv.SampleContextStrategy(ctx, shots, rng, opt.SamplingStrategy)
	if err != nil {
		return nil, err
	}
	// Sorted, so readout draws consume the RNG in a seed-determined order.
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	counts := map[string]int{}
	var classicalCounts, jointReadoutCounts map[string]int
	if opt.CaptureClassical {
		classicalCounts, jointReadoutCounts = map[string]int{}, map[string]int{}
	}
	cls := make([]byte, width)
	for _, k := range keys {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c := raw[k]
		var classical string
		if opt.CaptureClassical {
			for i := range cls {
				cls[i] = '0'
			}
			for _, w := range writes {
				cls[width-1-w.dst] = k[n-1-w.q]
			}
			classical = string(cls)
			classicalCounts[classical] += c
		}
		if noise.ReadoutError <= 0 {
			counts[k] += c
			if opt.CaptureClassical {
				jointReadoutCounts[k+"/"+classical] += c
			}
			continue
		}
		for i := 0; i < c; i++ {
			read := noise.ApplyReadout(k, rng)
			counts[read]++
			if opt.CaptureClassical {
				jointReadoutCounts[read+"/"+classical]++
			}
		}
	}
	finishedSampling := time.Now()
	probs, err := sv.probsContext(ctx)
	if err != nil {
		return nil, err
	}
	return &Result{
		ExecutionMethod:    MethodTerminalMeasurements,
		ClassicalCounts:    classicalCounts,
		JointReadoutCounts: jointReadoutCounts,
		PhasesNS:           map[string]int64{"initialization": evolvedAt.Sub(preparedAt).Nanoseconds(), "evolution": sampledAt.Sub(evolvedAt).Nanoseconds(), "sampling_and_readout": finishedSampling.Sub(sampledAt).Nanoseconds(), "probabilities": time.Since(finishedSampling).Nanoseconds()},
		NumQubits:          n,
		Shots:              shots,
		Counts:             counts,
		Probs:              probs,
		Seed:               seed, SeedGenerated: generated,
	}, nil
}
