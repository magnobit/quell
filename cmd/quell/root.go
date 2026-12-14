// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/config"
	"github.com/magnobit/quell/log"
	"github.com/spf13/cobra"
)

const version = compile.InTreeBinary

func newRootCmd() *cobra.Command {
	var logLevel string
	root := &cobra.Command{
		Use:          "quell",
		Short:        "Quell — backend-agnostic quantum circuit language",
		Long:         "Quell is a readable, provider-independent quantum programming language and compiler toolchain.\nThe compiler and runtime in this module are proprietary. The public quell-cli is a separately licensed CLI.\nCircuits lower to a canonical IR, then compile to supported targets (Qiskit, OpenQASM 2/3, Cirq, Braket, Q#) or simulate locally.",
		Version:      version,
		SilenceUsage: true,
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			if logLevel != "" {
				log.SetLevel(logLevel)
			}
		},
	}
	root.SetVersionTemplate("quell {{.Version}}\n")
	root.PersistentFlags().StringVar(&logLevel, "log-level", os.Getenv("QUELL_LOG_LEVEL"), "log level: debug|info|warn|error (env QUELL_LOG_LEVEL)")

	root.AddCommand(newRunCmd())
	root.AddCommand(newAnnealCmd())
	root.AddCommand(newSimulateCmd())
	root.AddCommand(newCompileCmd())
	root.AddCommand(newInspectCmd())
	root.AddCommand(newDrawCmd())
	root.AddCommand(newStateCmd())
	root.AddCommand(newObserveCmd())
	root.AddCommand(newGradientCmd())
	root.AddCommand(newVQECmd())
	root.AddCommand(newFmtCmd())
	root.AddCommand(newInitCmd(), newCheckCmd(), newTestCmd(), newBuildCmd(), newProfileCmd())
	root.AddCommand(newLSPCmd())
	root.AddCommand(newPkgCmd())
	root.AddCommand(newServeCmd())
	root.AddCommand(newAskCmd())
	root.AddCommand(newConvertCmd())
	root.AddCommand(newEstimateCmd())
	root.AddCommand(newBackendsCmd())
	root.AddCommand(newCloudCmd())
	root.AddCommand(newDevicesCmd())
	root.AddCommand(newBenchCmd())
	root.AddCommand(newSweepCmd())
	root.AddCommand(newStage2Cmd())
	root.AddCommand(newRegressionCmd())
	root.AddCommand(newCapabilitiesCmd())
	root.AddCommand(newPortableCmd())
	root.AddCommand(newAssuranceCmd())
	root.AddCommand(newInteropCmd())
	root.AddCommand(newInteropVerifyCmd())
	root.AddCommand(newSDKCmd())
	root.AddCommand(newQECCmd())
	root.AddCommand(newVersionCmd())

	return root
}

// loadConfigFrom loads quell.config.yml/.yaml, or the file at path if given,
// falling back to config.Default() when nothing is found. It's just the
// base layer — callers then apply CLI-flag and --set overrides on top.
func loadConfigFrom(path string) *config.Config {
	paths := []string{"quell.config.yml", "quell.config.yaml"}
	if path != "" {
		paths = []string{path}
	}
	for _, p := range paths {
		cfg, err := config.Load(p)
		if err == nil {
			return cfg
		}
	}
	return config.Default()
}

func readFile(path string) string {
	if !strings.HasSuffix(path, ".quell") && !strings.HasSuffix(path, ".py") {
		fatalf("expected .quell or .py file, got: %s", filepath.Ext(path))
	}
	data, err := os.ReadFile(path)
	must(err, "cannot read file")
	return string(data)
}

func must(err error, msg string) {
	if err != nil {
		fatalf("%s: %v", msg, err)
	}
}

func fatalf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Error(msg)
	fmt.Fprintf(os.Stderr, "quell: %s\n", msg)
	os.Exit(1)
}
