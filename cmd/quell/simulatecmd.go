// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"fmt"

	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"github.com/magnobit/quell/internal/cudaq"
	"os"

	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/engine"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/simulate"
	"github.com/spf13/cobra"
)

// newSimulateCmd is an explicit, discoverable entry point for local
// simulation — equivalent to `quell run --backend local`, which does the
// same thing, but named for anyone specifically looking for a "just run it
// locally, no config file needed" command rather than the backend-selection
// mental model `run` uses.
func newSimulateCmd() *cobra.Command {
	var shots int
	var seed int64
	var noiseFlags []string
	var engineName, recordPath string
	var allowFallback bool

	cmd := &cobra.Command{
		Use:     "simulate <file.quell>",
		Short:   "Simulate a circuit locally (no backend, no credentials, no network)",
		Example: "  quell simulate bell.quell --shots 2000\n  quell simulate bell.quell --noise bit_flip=0.01 --seed 12345",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			circ, err := parser.ParseFile(args[0])
			if err != nil {
				return err
			}
			if err := check.Fail(circ); err != nil {
				return err
			}

			fmt.Printf("Qubits  : %d\n", circ.NumQubits)
			fmt.Printf("Gates   : %d\n", len(circ.Instructions))

			noise, err := mergeNoiseFlags(noiseFlags)
			if err != nil {
				return err
			}
			if noise.Active() {
				fmt.Printf("Noise   : depolarizing=%g amplitude_damping=%g phase_damping=%g bit_flip=%g phase_flip=%g readout=%g\n",
					noise.Depolarizing, noise.AmplitudeDamping, noise.PhaseDamping, noise.BitFlip, noise.PhaseFlip, noise.ReadoutError)
			}
			prog := ir.Lower(circ)
			if engineName == "cudaq-gpu" {
				if noise.Active() {
					return fmt.Errorf("cudaq-gpu: noise flags are unsupported")
				}
				if seed < 0 {
					return fmt.Errorf("cudaq-gpu: seed must be nonnegative")
				}
				actualSeed := seed
				generated := actualSeed == 0
				if generated {
					var raw [8]byte
					if _, err := rand.Read(raw[:]); err != nil {
						return err
					}
					actualSeed = int64(binary.LittleEndian.Uint64(raw[:]) >> 1)
					if actualSeed == 0 {
						actualSeed = 1
					}
				}
				got, err := cudaq.RunGPU(cmd.Context(), prog, shots, uint64(actualSeed))
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Engine ran      : cudaq-gpu\nDevice          : %s\nSeed            : %d\n", got.Target, actualSeed)
				(&simulate.Result{Counts: got.Counts, Shots: shots, NumQubits: prog.NumQubits, Seed: actualSeed, SeedGenerated: generated}).Print()
				return writeSimulationManifest(recordPath, args[0], engine.Decision{Requested: engineName, Actual: engineName, GPU: true}, got.Target, got.Version, shots, actualSeed, generated)
			}
			decision, err := engine.DecideForContext(cmd.Context(), engineName, allowFallback, circ.NumQubits)
			if err != nil {
				return err
			}
			fmt.Printf("Engine requested: %s\nEngine actual   : %s\n", decision.Requested, decision.Actual)
			if decision.Fallback {
				fmt.Printf("Fallback        : %s\n", decision.Reason)
			}
			if decision.Actual == engine.CUDAQ && !decision.GPU {
				fmt.Println("CUDA-Q GPU      : not validated")
			}

			if decision.Actual != engine.LocalStatevector {
				src, err := os.ReadFile(args[0])
				if err != nil {
					return err
				}
				if noise.Active() {
					return fmt.Errorf("noise flags are applied by the local statevector; engine %s was not given a noise translation", decision.Actual)
				}
				got, err := engine.RunContext(cmd.Context(), decision.Actual, string(src), shots)
				if err != nil {
					return err
				}
				fmt.Printf("Engine ran      : %s\n", got.Engine)
				for bits, n := range got.Counts {
					fmt.Printf("%s  %d\n", bits, n)
				}
				return nil
			}
			result, err := simulate.RunProgramContext(cmd.Context(), prog, simulate.Options{Shots: shots, Noise: noise, Seed: seed})
			if err != nil {
				return fmt.Errorf("simulate error: %w", err)
			}
			origin := "supplied"
			if result.SeedGenerated {
				origin = "generated"
			}
			fmt.Printf("Seed    : %d (%s)\n", result.Seed, origin)
			result.Print()
			return writeSimulationManifest(recordPath, args[0], decision, "cpu", "", result.Shots, result.Seed, result.SeedGenerated)
		},
	}

	cmd.Flags().IntVar(&shots, "shots", 1000, "number of measurement samples")
	cmd.Flags().Int64Var(&seed, "seed", 0, "RNG seed; 0 chooses a seed and records it on the result")
	cmd.Flags().StringArrayVar(&noiseFlags, "noise", nil, "noise model: depolarizing|amplitude_damping|phase_damping|bit_flip|phase_flip|readout=<p> (repeatable)")
	cmd.Flags().StringVar(&engineName, "engine", "auto", "auto, local-statevector, stabilizer, tensor-network, density-matrix, cudaq, or cudaq-gpu")
	cmd.Flags().BoolVar(&allowFallback, "allow-fallback", false, "if the requested engine is unavailable, run local-statevector and say so")
	cmd.Flags().StringVar(&recordPath, "record", "", "write an execution manifest JSON file")
	return cmd
}

func writeSimulationManifest(recordPath, sourcePath string, decision engine.Decision, device, version string, shots int, seed int64, generated bool) error {
	if recordPath == "" {
		return nil
	}
	src, err := os.ReadFile(sourcePath)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(src)
	body, err := json.MarshalIndent(map[string]any{
		"schema_version":   "quell-execution-manifest-v1",
		"source_sha256":    hex.EncodeToString(sum[:]),
		"language":         compile.LanguageVersion,
		"ir":               compile.IRVersion,
		"engine_requested": decision.Requested,
		"engine_actual":    decision.Actual,
		"device":           device,
		"engine_version":   version,
		"gpu":              decision.GPU,
		"fallback":         decision.Fallback,
		"seed":             seed,
		"seed_generated":   generated,
		"shots":            shots,
	}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(recordPath, append(body, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("Record  : %s\n", recordPath)
	return nil
}

func mergeNoiseFlags(flags []string) (simulate.NoiseModel, error) {
	var n simulate.NoiseModel
	for _, f := range flags {
		part, err := simulate.ParseNoiseFlag(f)
		if err != nil {
			return n, err
		}
		n = simulate.MergeNoise(n, part)
	}
	return n, n.Validate()
}
