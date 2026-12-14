package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/pkgmgr"
	"github.com/magnobit/quell/qtest"
	"github.com/spf13/cobra"
)

func newProfileCmd() *cobra.Command {
	return &cobra.Command{Use: "profile <file-or-project>", Short: "Measure local parsing, checks and OpenQASM compilation", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		entry, err := projectEntry(args[0])
		if err != nil {
			return err
		}
		start := time.Now()
		circuit, err := parser.ParseFile(entry)
		parse := time.Since(start)
		if err != nil {
			return err
		}
		start = time.Now()
		if err := check.Fail(circuit); err != nil {
			return err
		}
		checked := time.Since(start)
		start = time.Now()
		_, err = compile.Emit(ir.Lower(circuit), []compile.Target{compile.OpenQASM}, true)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"schema_version": "quell-profile-v1", "parse_ns": parse.Nanoseconds(), "check_ns": checked.Nanoseconds(), "lower_optimize_emit_ns": time.Since(start).Nanoseconds(), "target": "openqasm"})
	}}
}

var projectName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)

func projectEntry(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return path, nil
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	root := pkgmgr.FindProjectRoot(absolute)
	if root == "" {
		return "", fmt.Errorf("no %s found from %s", pkgmgr.ManifestFile, path)
	}
	manifest, err := pkgmgr.LoadManifest(root)
	if err != nil {
		return "", err
	}
	if manifest.Schema != 1 || !compile.LanguageCompatible(manifest.Language) {
		return "", fmt.Errorf("project requires manifest schema 1 and language %s", compile.LanguageVersion)
	}
	if err := pkgmgr.VerifyOffline(root, manifest); err != nil {
		return "", err
	}

	if !filepath.IsLocal(manifest.Entry) || filepath.Ext(manifest.Entry) != ".quell" {
		return "", fmt.Errorf("project entry must be a relative .quell file")
	}
	entry, err := filepath.EvalSymlinks(filepath.Join(root, manifest.Entry))
	if err != nil {
		return "", err
	}
	physical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(physical, entry)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("project entry escapes project root")
	}
	return entry, nil
}

func newInitCmd() *cobra.Command {
	return &cobra.Command{Use: "init <directory>", Short: "Create a standalone local Quell project", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		root := filepath.Clean(args[0])
		name := filepath.Base(root)
		if !projectName.MatchString(name) {
			return fmt.Errorf("invalid project name %q", name)
		}
		if err := os.Mkdir(root, 0755); err != nil {
			return err
		}
		for _, dir := range []string{"src", "tests"} {
			if err := os.Mkdir(filepath.Join(root, dir), 0755); err != nil {
				return err
			}
		}
		for path, contents := range map[string]string{
			"src/main.quell":     "import \"./circuits.quell\"\nMEASURE\n",
			"src/circuits.quell": "H 0\nCNOT 0 1\n",
			"tests/bell.quell":   "H 0\nCNOT 0 1\n",
			"tests/bell.expect":  "probability 00 0.5 0.00000001\nprobability 11 0.5 0.00000001\n",
			"README.md":          "# " + name + "\n\nRun quell check ., quell run ., quell test ./..., and quell build.\n",
		} {
			if err := writeNew(filepath.Join(root, path), []byte(contents)); err != nil {
				return err
			}
		}
		if err := pkgmgr.SaveManifest(root, &pkgmgr.Manifest{Schema: 1, Name: name, Version: "0.1.0", Language: compile.LanguageVersion, Entry: "src/main.quell"}); err != nil {
			return err
		}
		return pkgmgr.SaveLock(root, &pkgmgr.Lock{Schema: pkgmgr.LockSchema})
	}}
}

func writeNew(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func sourceFiles(path string) ([]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		if filepath.Ext(path) != ".quell" {
			return nil, fmt.Errorf("expected a .quell file")
		}
		return []string{path}, nil
	}
	var paths []string
	err = filepath.WalkDir(path, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && name != path && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() && filepath.Ext(name) == ".quell" {
			paths = append(paths, name)
		}
		return nil
	})
	if err == nil && len(paths) == 0 {
		return nil, fmt.Errorf("no .quell files in %s", path)
	}
	return paths, err
}

func newCheckCmd() *cobra.Command {
	return &cobra.Command{Use: "check <file-or-directory>", Short: "Check syntax and types without executing", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		paths, err := sourceFiles(args[0])
		if err != nil {
			return err
		}
		for _, path := range paths {
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			circuit, err := parser.ParseFile(path)
			if err == nil {
				err = check.Fail(circuit)
			}
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Checked %d Quell source file(s)\n", len(paths))
		return nil
	}}
}

func newTestCmd() *cobra.Command {
	var filter string
	var asJSON bool
	cmd := &cobra.Command{Use: "test [directory]", Short: "Run local .expect assertions", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		root := "."
		if len(args) > 0 {
			root = strings.TrimSuffix(filepath.ToSlash(args[0]), "/...")
		}
		result, err := qtest.RunDirOptions(root, qtest.RunOptions{Filter: filter, Seed: 1})
		if err != nil {
			return err
		}
		if asJSON {
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(result); err != nil {
				return err
			}
		} else {
			fmt.Fprint(cmd.OutOrStdout(), result.Text())
		}
		if result.Failed > 0 {
			return fmt.Errorf("%d Quell test(s) failed", result.Failed)
		}
		return nil
	}}
	cmd.Flags().StringVar(&filter, "filter", "", "test filename substring")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit structured result")
	return cmd
}

func newBuildCmd() *cobra.Command {
	var out string
	cmd := &cobra.Command{Use: "build [file-or-project]", Short: "Build a checksummed OpenQASM artifact", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		path := "."
		if len(args) > 0 {
			path = args[0]
		}
		entry, err := projectEntry(path)
		if err != nil {
			return err
		}
		c, err := parser.ParseFile(entry)
		if err != nil {
			return err
		}
		if err := check.Fail(c); err != nil {
			return err
		}
		prog := ir.Lower(c)
		result, err := compile.Emit(prog, []compile.Target{compile.OpenQASM}, true)
		if err != nil {
			return err
		}
		code := result[compile.OpenQASM].Code
		artifact := map[string]any{"schema_version": "quell-app-v1", "language": compile.LanguageVersion, "ir": compile.IRVersion, "compiler": compile.BuildIdentity().PinnedCompiler(), "format": "openqasm3", "canonical_ir_sha256": fmt.Sprintf("%x", sha256.Sum256(ir.CanonicalBytes(prog))), "sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(code))), "code": code}
		data, err := json.MarshalIndent(artifact, "", "  ")
		if err != nil {
			return err
		}
		if err := writeNew(out, append(data, '\n')); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), out)
		return nil
	}}
	cmd.Flags().StringVarP(&out, "output", "o", "quell.app.json", "new artifact file (existing files are preserved)")
	return cmd
}
