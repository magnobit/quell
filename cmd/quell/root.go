// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"errors"
	"fmt"
	"io/fs"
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

// loadConfigFrom loads the file at path, or else quell.config.yml/.yaml from
// the current directory when there is one, or else the defaults. A file that
// is there but cannot be used is an error: running with other settings than
// the ones written down would be worse than not running.
func loadConfigFrom(path string) (*config.Config, error) {
	if path != "" {
		cfg, err := config.Load(path)
		if err != nil {
			return nil, fmt.Errorf("config %s: %w", path, err)
		}
		return cfg, nil
	}
	for _, p := range []string{"quell.config.yml", "quell.config.yaml"} {
		cfg, err := config.Load(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("config %s: %w", p, err)
		}
		return cfg, nil
	}
	return config.Default(), nil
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
