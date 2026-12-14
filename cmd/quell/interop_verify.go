package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/magnobit/quell/assurance"
	"github.com/spf13/cobra"
)

func newInteropVerifyCmd() *cobra.Command {
	var bindings, candidatePath string
	var tolerance float64
	cmd := &cobra.Command{
		Use:   "interop-verify <source.quell>",
		Short: "Verify the classical branches and quantum outputs of bounded OpenQASM 3",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var parameters map[string]float64
			if err := json.Unmarshal([]byte(bindings), &parameters); err != nil {
				return fmt.Errorf("invalid bindings: %w", err)
			}
			source, err := readInteropInput(args[0], 64<<10)
			if err != nil {
				return err
			}
			var candidate *string
			if cmd.Flags().Changed("candidate") {
				qasm, err := readInteropInput(candidatePath, 16<<10)
				if err != nil {
					return err
				}
				candidate = &qasm
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			report, err := assurance.VerifyInterop(ctx, source, parameters, candidate, tolerance)
			if encErr := json.NewEncoder(cmd.OutOrStdout()).Encode(report); encErr != nil {
				return encErr
			}
			if err != nil {
				return err
			}
			if report.Status != assurance.Tested {
				return fmt.Errorf("interop verification %s; see JSON evidence", report.Status)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&bindings, "bindings", "{}", "JSON map of finite parameter values in radians")
	cmd.Flags().StringVar(&candidatePath, "candidate", "", "compare an OpenQASM 3 file in place of the Quell export")
	cmd.Flags().Float64Var(&tolerance, "tolerance", 1e-9, "absolute tolerance for weighted density-matrix entries")
	return cmd
}

func readInteropInput(path string, limit int64) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return "", err
	}
	if len(data) == 0 || int64(len(data)) > limit {
		return "", fmt.Errorf("interop input must contain 1..%d bytes", limit)
	}
	return string(data), nil
}
