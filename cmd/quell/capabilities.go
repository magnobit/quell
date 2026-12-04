// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/device"
	"github.com/magnobit/quell/internal/cudaq"
	"github.com/magnobit/quell/internal/engine"
	"github.com/spf13/cobra"
)

func newCapabilitiesCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "capabilities",
		Short: "Print language, IR, and what this process can actually run",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			if asJSON {
				return json.NewEncoder(out).Encode(map[string]any{
					"schema_version": "quell-mvp-capabilities-v1", "language_version": compile.LanguageVersion,
					"ir_version": compile.IRVersion, "last_published_module": compile.ModuleTag,
					"last_published_wrapper": compile.PublishedWrapper, "build": compile.BuildIdentity(),
					"features": compile.FeatureStatus(), "cudaq_gpu_release_validation": "unverified",
				})
			}
			fmt.Fprintf(out, "language: %s\n", compile.LanguageVersion)
			fmt.Fprintf(out, "ir: %s\n", compile.IRVersion)
			fmt.Fprintf(out, "compiler: %s\n", compile.CompilerVersion)
			fmt.Fprintf(out, "optimizer: %s\n", compile.OptimizerVersion)
			fmt.Fprintf(out, "last-published-module: %s\n", compile.ModuleTag)
			fmt.Fprintf(out, "published-wrapper: %s\n", compile.PublishedWrapper)
			fmt.Fprintf(out, "this-binary: %s\n", version)
			fmt.Fprintf(out, "compile-language-flag: --target\n")
			fmt.Fprintf(out, "device-profile-flag: --device\n")
			probe := cudaq.Probe()
			gpu := "unverified for this release"
			if probe.GPU {
				gpu = "local NVIDIA probe passed; release validation remains unverified"
			}
			fmt.Fprintf(out, "cudaq-gpu: %s\n", gpu)
			if probe.CPU {
				fmt.Fprintf(out, "cudaq-cpu: available (%s, not a GPU)\n", probe.Selected)
			} else {
				fmt.Fprintf(out, "cudaq-cpu: unavailable\n")
			}
			fmt.Fprintf(out, "qir: %s\n", compile.FeatureStatus()["qir"])
			fmt.Fprintf(out, "qir-runner: %s\n", compile.FeatureStatus()["qir_runner"])
			fmt.Fprintf(out, "parameter-shift: %s\n", compile.FeatureStatus()["parameter_shift"])
			fmt.Fprintln(out, "engines:")
			for _, info := range engine.Capabilities() {
				fmt.Fprintf(out, "  %s: %s — %s\n", info.Name, info.Status, info.Detail)
			}
			fmt.Fprintln(out, "device-profiles:")
			for _, p := range device.List() {
				fmt.Fprintf(out, "  %s: %s qubits=%d %s topology=%s\n", p.ID, p.Kind, p.Qubits, p.QubitState, p.Topology)
			}
			ids := make([]string, 0)
			for id, status := range compile.FeatureStatus() {
				ids = append(ids, fmt.Sprintf("  %s: %s", id, status))
			}
			sort.Strings(ids)
			fmt.Fprintln(out, "features:")
			for _, line := range ids {
				fmt.Fprintln(out, line)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the MVP capability manifest without probing optional engines")
	return cmd
}
