package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/magnobit/quell/assurance"
	"github.com/spf13/cobra"
)

func newInteropCmd() *cobra.Command {
	var bindings string
	cmd := &cobra.Command{
		Use: "interop-export <source.quell>", Short: "Export a checked Stage 7A OpenQASM 3 candidate and report",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var values map[string]float64
			if err := json.Unmarshal([]byte(bindings), &values); err != nil {
				return fmt.Errorf("invalid bindings: %w", err)
			}
			f, err := os.Open(args[0])
			if err != nil {
				return err
			}
			defer f.Close()
			src, err := io.ReadAll(io.LimitReader(f, (64<<10)+1))
			if err != nil {
				return err
			}
			report, err := assurance.ExportInterop(cmd.Context(), string(src), values)
			if e := json.NewEncoder(cmd.OutOrStdout()).Encode(report); e != nil {
				return e
			}
			return err
		},
	}
	cmd.Flags().StringVar(&bindings, "bindings", "{}", "JSON map of finite parameter values in radians")
	return cmd
}
