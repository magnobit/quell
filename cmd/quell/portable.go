// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/magnobit/quell/analysis"
	"github.com/magnobit/quell/portable"
	"github.com/magnobit/quell/simulate"
	"github.com/spf13/cobra"
)

func newPortableCmd() *cobra.Command {
	root := &cobra.Command{Use: "portable", Short: "Check, build, or execute a portable quantum variant"}
	var probe bool
	engines := &cobra.Command{Use: "engines", Short: "Report adapter contracts and optionally execute availability probes", Args: cobra.NoArgs}
	engines.Flags().BoolVar(&probe, "probe", false, "Execute a real bounded sample on each engine")
	engines.RunE = func(cmd *cobra.Command, _ []string) error {
		ctx, cancel := context.WithTimeout(cmd.Context(), 3*time.Minute)
		defer cancel()
		result, err := portable.Engines(ctx, probe)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	}
	root.AddCommand(engines)
	for _, action := range []string{"check", "plan", "run", "hybrid"} {
		var target portable.Target
		var alternatives []string
		var fromPlan string
		var index int
		var parameterJSON string
		var classicalJSON string
		var evaluations int
		cmd := &cobra.Command{Use: action + " <source.quell>", Args: cobra.ExactArgs(1)}
		cmd.Flags().StringVar(&target.Engine, "engine", "auto", "Runtime engine")
		cmd.Flags().StringVar(&target.Device, "device", "local-statevector", "Device profile")
		cmd.Flags().StringVar(&target.Router, "router", "shortest", "Routing strategy (shortest, lookahead, sabre)")
		cmd.Flags().StringVar(&target.OptimizationLevel, "optimization-level", "", "Optional bound-IR optimization level O0..O3 (static/noiseless)")
		cmd.Flags().StringVar(&target.SamplingStrategy, "sampling-strategy", "", "Local statevector sampler: auto, linear, cdf, or batched-trajectories (Pauli noise, terminal measurement)")
		cmd.Flags().StringVar(&classicalJSON, "classical-registers", "", "JSON object of named c[i] register views (least significant bit first)")
		cmd.Flags().StringVar(&parameterJSON, "parameters", "", "JSON object of static parameter bindings")
		cmd.Flags().StringArrayVar(&target.Observables, "observable", nil, "Declared observable to evaluate (repeatable)")
		cmd.Flags().IntVar(&target.Shots, "shots", 1000, "Sampling shots")
		cmd.Flags().Int64Var(&target.Seed, "seed", 0, "Execution and routing seed")
		cmd.Flags().Uint64Var(&target.MemoryBytes, "memory-bytes", 0, "CPU workspace budget in bytes")
		if action == "hybrid" {
			cmd.Flags().IntVar(&evaluations, "max-evaluations", 128, "Maximum exact hybrid objective evaluations")
		}
		if action == "plan" {
			cmd.Flags().StringArrayVar(&alternatives, "variant", nil, "Additional engine/device variant (repeatable)")
		}
		if action == "run" {
			cmd.Flags().StringVar(&fromPlan, "plan-file", "", "Execute a variant from an existing portable plan")
			cmd.Flags().IntVar(&index, "variant-index", 0, "Zero-based index for --plan-file")
		}
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			raw, err := readLimitedFile(args[0], simulate.MaxPreparedSource)
			if err != nil {
				return err
			}
			if classicalJSON != "" {
				if err := json.Unmarshal([]byte(classicalJSON), &target.ClassicalRegisters); err != nil {
					return fmt.Errorf("classical register views: %w", err)
				}
			}
			if parameterJSON != "" {
				if err := json.Unmarshal([]byte(parameterJSON), &target.Parameters); err != nil {
					return fmt.Errorf("parameters: %w", err)
				}
			}
			var result any
			ctx := cmd.Context()
			switch action {
			case "hybrid":
				if len(target.ClassicalRegisters) > 0 {
					return fmt.Errorf("hybrid exact objectives do not return classical register views")
				}
				if len(target.Observables) != 1 {
					return fmt.Errorf("hybrid requires exactly one --observable")
				}
				if target.Engine != "auto" && target.Engine != "local-statevector" {
					return fmt.Errorf("hybrid currently supports local-statevector")
				}
				if target.Device != "local-statevector" {
					return fmt.Errorf("hybrid uses the local prepared runtime")
				}
				result, err = portable.HybridMinimize(ctx, string(raw), target.Observables[0], target.Parameters, analysis.MinOptions{MaxEvaluations: evaluations}, target.MemoryBytes)
			case "check":
				result, err = portable.Check(ctx, string(raw), target)
			case "plan":
				targets := []portable.Target{target}
				for _, alternative := range alternatives {
					engine, device, ok := strings.Cut(alternative, "/")
					if !ok || engine == "" || device == "" {
						return fmt.Errorf("variant %q must have the form engine/device", alternative)
					}
					next := target
					next.Engine, next.Device = engine, device
					targets = append(targets, next)
				}
				result, err = portable.Build(ctx, string(raw), targets)
			case "run":
				if fromPlan == "" {
					result, err = portable.Run(ctx, string(raw), target)
					break
				}
				for _, name := range []string{"engine", "device", "router", "shots", "seed", "memory-bytes", "parameters", "observable", "classical-registers"} {
					if cmd.Flags().Changed(name) {
						return fmt.Errorf("--%s cannot override a variant in --plan-file", name)
					}
				}
				encoded, readErr := readLimitedFile(fromPlan, 16<<20)
				if readErr != nil {
					return readErr
				}
				var plan portable.Plan
				if err := json.Unmarshal(encoded, &plan); err != nil {
					return fmt.Errorf("decode portable plan: %w", err)
				}
				result, err = portable.RunPlan(ctx, string(raw), plan, index)
			}
			if err != nil {
				return err
			}
			out := json.NewEncoder(cmd.OutOrStdout())
			out.SetIndent("", "  ")
			return out.Encode(result)
		}
		root.AddCommand(cmd)
	}
	return root
}
