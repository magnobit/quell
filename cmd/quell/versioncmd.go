// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"fmt"

	"github.com/magnobit/quell/compile"
	"github.com/spf13/cobra"
)

func newVersionCmd() *cobra.Command {
	var verbose bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print this binary's version",
		Long: `This binary's version string is not the published quell-cli tag,
the Go module tag, or the language version. --verbose prints all four.`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			if !verbose {
				fmt.Println("quell " + version)
				return
			}
			fmt.Printf("this-binary: %s\n", version)
			fmt.Printf("published-wrapper: %s\n", compile.PublishedWrapper)
			fmt.Printf("module: %s\n", compile.ModuleTag)
			fmt.Printf("language: %s\n", compile.LanguageVersion)
			fmt.Printf("ir: %s\n", compile.IRVersion)
			fmt.Printf("compiler: %s\n", compile.CompilerVersion)
			fmt.Printf("optimizer: %s\n", compile.OptimizerVersion)
			fmt.Println("The in-tree binary and the published wrapper stay separate until a release unifies them.")
		},
	}
	cmd.Flags().BoolVar(&verbose, "verbose", false, "print language, module, wrapper, and this binary")
	return cmd
}
