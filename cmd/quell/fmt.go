// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/magnobit/quell/format"
	"github.com/spf13/cobra"
)

func newFmtCmd() *cobra.Command {
	var write, check bool

	cmd := &cobra.Command{
		Use:   "fmt <file-or-directory>",
		Short: "Format Quell source files",
		Example: `  quell fmt bell.quell            # print formatted source to stdout
  quell fmt --write bell.quell    # reformat the file in place
  quell fmt --check bell.quell    # exit 1 if the file isn't already formatted`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			paths, err := sourceFiles(args[0])
			if err != nil {
				return err
			}
			info, err := os.Stat(args[0])
			if err != nil {
				return err
			}
			changed := false
			for _, path := range paths {
				if err := cmd.Context().Err(); err != nil {
					return err
				}
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				formatted := format.Format(string(data))
				if !check && !write && !info.IsDir() {
					_, err = fmt.Fprint(cmd.OutOrStdout(), formatted)
					return err
				}
				if formatted == string(data) {
					continue
				}
				if check {
					fmt.Fprintln(cmd.OutOrStdout(), path)
					changed = true
					continue
				}
				if err := replaceFormatted(path, []byte(formatted)); err != nil {
					return err
				}
			}
			if changed {
				return fmt.Errorf("some Quell files need formatting")
			}
			return nil

		},
	}

	cmd.Flags().BoolVarP(&write, "write", "w", false, "write result back to the file instead of stdout")
	cmd.Flags().BoolVar(&check, "check", false, "exit 1 and print the path if the file isn't already formatted (no output written)")
	return cmd
}

func replaceFormatted(path string, data []byte) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to rewrite non-regular file %s", path)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".quell-format-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Chmod(info.Mode().Perm())
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}
