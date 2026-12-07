// Copyright 2026 Magnobit, Inc. All rights reserved.

package engine

import (
	"context"
	"fmt"

	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/mps"
)

const (
	tensorImplementation = "quell.mps"
	tensorVersion        = "1.0.0"
	// tensorMaxQubits bounds the register; memory is bounded by the bond cap
	// (256): at most 2 MiB per site.
	tensorMaxQubits = 256
	// tensorProbabilityQubits is the largest register for which the exact
	// probability vector is returned alongside samples.
	tensorProbabilityQubits = 20
)

func tensorStatus() Info {
	return Info{Name: TensorNetwork, Status: StatusAvailable, Detail: fmt.Sprintf("pure-Go matrix product state, bond dimension up to %d, at most %d qubits", mps.DefaultMaxBond, tensorMaxQubits)}
}

// runTensorNative executes a noiseless program with terminal measurement on
// the native MPS engine.
func runTensorNative(ctx context.Context, src string, p *ir.Program, shots int, seed int64, names []string) (AdapterResult, error) {
	var observables []parser.ObservableDecl
	if len(names) > 0 {
		c, err := parser.ParseContext(ctx, src)
		if err != nil {
			return AdapterResult{}, err
		}
		for _, name := range names {
			found := false
			for _, obs := range c.Observables {
				if obs.Name == name {
					observables = append(observables, obs)
					found = true
					break
				}
			}
			if !found {
				return AdapterResult{}, fmt.Errorf("unknown observable %q", name)
			}
		}
	}
	if seed == 0 {
		seed = 1
	}
	res, err := mps.Run(ctx, p, mps.Options{Shots: shots, Seed: seed, Observables: observables, Probabilities: max(1, p.NumQubits) <= tensorProbabilityQubits})
	if err != nil {
		return AdapterResult{}, fmt.Errorf("engine %s: %w", TensorNetwork, err)
	}
	timings := map[string]int64{}
	for k, v := range res.PhasesNS {
		timings[k] = v
	}
	return AdapterResult{
		Counts:         res.Counts,
		Version:        tensorVersion,
		Device:         "cpu",
		Implementation: tensorImplementation,
		Probabilities:  res.Probabilities,
		Expectations:   res.Expectations,
		TimingsNS:      timings,
	}, nil
}

// runTensor is the legacy engine entry point (source in, counts out).
func runTensor(ctx context.Context, src string, shots int) (map[string]int, error) {
	circuit, err := parser.ParseContext(ctx, src)
	if err != nil {
		return nil, err
	}
	if err := check.Fail(circuit); err != nil {
		return nil, err
	}
	p := ir.Lower(circuit)
	if ir.NeedsBind(p) {
		return nil, fmt.Errorf("engine %s requires bound parameters; use portable run --parameters", TensorNetwork)
	}
	contract, _ := Describe(TensorNetwork)
	if p.NumQubits > contract.MaxQubits || shots < 1 || shots > contract.MaxShots {
		return nil, fmt.Errorf("engine %s resource limits exceeded", TensorNetwork)
	}
	out, err := runTensorNative(ctx, "", p, shots, 1, nil)
	if err != nil {
		return nil, err
	}
	return out.Counts, nil
}
