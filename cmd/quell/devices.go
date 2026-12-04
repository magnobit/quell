// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"encoding/json"
	"fmt"

	"github.com/magnobit/quell/device"
	"github.com/spf13/cobra"
)

func newDevicesCmd() *cobra.Command {
	var asJSON bool
	root := &cobra.Command{
		Use:   "devices",
		Short: "List built-in device profiles",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			list := device.List()
			if asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(list)
			}
			for _, p := range list {
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\tqubits=%d %s\ttopology=%s\n", p.ID, p.Kind, p.Qubits, p.QubitState, p.Topology)
			}
			return nil
		},
	}
	root.Flags().BoolVar(&asJSON, "json", false, "print profile JSON")
	root.AddCommand(&cobra.Command{
		Use:   "inspect <id>",
		Short: "Print one device profile",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := device.Get(args[0])
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(p)
		},
	})
	return root
}
