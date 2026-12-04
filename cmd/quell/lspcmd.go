// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"fmt"
	"os"

	"github.com/magnobit/quell/lsp"
	"github.com/spf13/cobra"
)

func newLSPCmd() *cobra.Command {
	var protocolVersion bool
	cmd := &cobra.Command{
		Use:   "lsp",
		Short: "Start the Quell language server (speaks LSP over stdio)",
		Long: `Start the Quell language server (speaks LSP over stdio)

Point your editor's LSP client at "quell lsp" for a .quell file — it
provides diagnostics (parse errors and semantic warnings, as red
squiggles) and format-on-save (the same formatting as "quell fmt").`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if protocolVersion {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), lsp.ProtocolVersion)
				return err
			}
			return lsp.Run(os.Stdin, os.Stdout)
		},
	}
	cmd.Flags().Bool("stdio", false, "use standard input and output (default)")
	cmd.Flags().BoolVar(&protocolVersion, "protocol-version", false, "print the language server protocol version and exit")
	return cmd
}
