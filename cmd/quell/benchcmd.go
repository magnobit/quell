// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"fmt"
	"os"

	"github.com/magnobit/quell/internal/bench"
	"github.com/spf13/cobra"
)

func newBenchCmd() *cobra.Command {
	var usePortable bool
	cmd := &cobra.Command{
		Use:   "bench",
		Short: "Measure a small local suite and skip competitors that are not imported",
		Long:  "Measures shared CPU statevector fixtures up to 20 qubits and records correctness, timing phases, and unavailable frameworks.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := "benchmarks/results"
			var rep bench.Report
			if usePortable {
				dir = "benchmarks/stage4"
				var err error
				rep, err = bench.RunPortable(cmd.Context())
				if err != nil {
					return err
				}
			} else {
				rep = bench.RunLocal()
			}
			if _, err := bench.WriteArtifact(dir, rep); err != nil {
				return err
			}
			body, err := os.ReadFile(dir + "/latest.json")
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), string(body))
			return nil
		},
	}
	cmd.Flags().BoolVar(&usePortable, "portable", false, "Benchmark equivalent portable CPU adapter requests and archive separately")
	return cmd
}
