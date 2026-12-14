// Copyright 2026 Magnobit, Inc. All rights reserved.

package engine

import (
	"context"
	"fmt"

	"github.com/magnobit/quell/densitymatrix"
	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
)

const (
	// densityImplementation names the native engine in provenance records.
	densityImplementation = "quell.densitymatrix"
	// densityVersion changes whenever the engine's numerical semantics change.
	densityVersion   = "1.0.0"
	densityMaxQubits = densitymatrix.DefaultMaxQubits
)

func densityStatus() Info {
	return Info{Name: DensityMatrix, Status: StatusAvailable, Detail: fmt.Sprintf("pure-Go exact density matrix with Kraus noise and mid-circuit branching, at most %d qubits", densityMaxQubits)}
}

// runDensityNative executes a program on the native density-matrix engine.
// src supplies named observables; it may be empty when names is empty.
func runDensityNative(ctx context.Context, src string, p *ir.Program, shots int, seed int64, names []string) (AdapterResult, error) {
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
	noise, err := densitymatrix.FromProgram(p, 0)
	if err != nil {
		return AdapterResult{}, fmt.Errorf("engine %s: %w", DensityMatrix, err)
	}
	if seed == 0 {
		seed = 1
	}
	res, err := densitymatrix.Run(ctx, p, densitymatrix.Options{Shots: shots, Seed: seed, Noise: noise, Observables: observables, MaxQubits: densityMaxQubits})
	if err != nil {
		return AdapterResult{}, fmt.Errorf("engine %s: %w", DensityMatrix, err)
	}
	return AdapterResult{
		Counts:         res.Counts,
		Version:        densityVersion,
		Device:         "cpu",
		Implementation: densityImplementation,
		Probabilities:  res.ReadoutProbabilities,
		Expectations:   res.Expectations,
		TimingsNS:      res.PhasesNS,
	}, nil
}

// runDensity is the legacy engine entry point (source in, counts out).
func runDensity(ctx context.Context, src string, shots int) (map[string]int, error) {
	circuit, err := parser.ParseContext(ctx, src)
	if err != nil {
		return nil, err
	}
	if err := check.Fail(circuit); err != nil {
		return nil, err
	}
	p := ir.Lower(circuit)
	if ir.NeedsBind(p) {
		return nil, fmt.Errorf("engine %s requires bound parameters; use portable run --parameters", DensityMatrix)
	}
	contract, _ := Describe(DensityMatrix)
	if p.NumQubits > contract.MaxQubits || shots < 1 || shots > contract.MaxShots {
		return nil, fmt.Errorf("engine %s resource limits exceeded", DensityMatrix)
	}
	out, err := runDensityNative(ctx, "", p, shots, 1, nil)
	if err != nil {
		return nil, err
	}
	return out.Counts, nil
}
