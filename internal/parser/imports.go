// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ParseFile parses the .quell file at path, first resolving any "import"
// lines relative to path's directory (recursively), splicing each
// imported file's source in place. This is preprocessor-#include
// semantics, not a module/namespace system: an imported file's named
// qubits share the importing file's qubit namespace (as if its text had
// been pasted in directly), because Quell has no concept of an isolated
// scope or a callable/parameterized circuit to import instead.
//
//	import "./bell_pair.quell"                       // relative to this file
//	import "github.com/someuser/quell-gates/qft.quell" // a package — see pkgmgr
//
// A path starting with "." is always a plain relative filesystem path. Any
// other path is resolved against .quell/pkg/<path> under the project root
// (the nearest ancestor directory containing quell.pkg.yml) — see the
// pkgmgr package for how packages get there.
//
// Diamond imports (the same file reachable via two different, non-cyclic
// paths) are spliced in each time they're referenced, not deduplicated —
// the simplest, most literal "paste this text here" behavior, with only
// true cycles (a file importing itself, directly or transitively) rejected.
func ParseFile(path string) (*Circuit, error) {
	root := FindProjectRoot(filepath.Dir(path))
	expanded, err := resolveImports(path, root, nil, 0, os.ReadFile, nil)
	if err != nil {
		return nil, err
	}
	return Parse(expanded)
}

const maxImportDepth = 64

// ExpandProjectContext reuses compiler import resolution with an explicit root
// and reader. Callers can supply a closed snapshot instead of the development
// filesystem. Expansion is bounded to 64 KiB and checks cancellation per line.
func ExpandProjectContext(ctx context.Context, path, projectRoot string, read func(string) ([]byte, error)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	trace := &macroTrace{ctx: ctx, remaining: 64 << 10}
	return resolveImports(path, projectRoot, nil, 0, read, trace)
}

// ImportLineRe matches a Quell "import "path"" line — exported so tooling
// (the LSP's go-to-definition) can recognize the same import syntax the
// parser itself resolves, instead of re-deriving the pattern.
var ImportLineRe = regexp.MustCompile(`^import\s+"([^"]+)"\s*$`)

func resolveImports(path, projectRoot string, ancestors []string, depth int, read func(string) ([]byte, error), trace *macroTrace) (string, error) {
	if depth > maxImportDepth {
		return "", fmt.Errorf("import depth exceeds %d — likely a runaway import chain starting at %s", maxImportDepth, path)
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve path %s: %w", path, err)
	}
	for _, a := range ancestors {
		if a == abs {
			chain := append(append([]string{}, ancestors...), abs)
			return "", fmt.Errorf("import cycle: %s", strings.Join(chain, " -> "))
		}
	}
	nextAncestors := append(append([]string{}, ancestors...), abs)

	data, err := read(path)
	if err != nil {
		return "", fmt.Errorf("import %s: %w", path, err)
	}

	return expandImports(string(data), path, projectRoot, nextAncestors, depth, read, trace)
}

// ParseDocument resolves on-disk imports from an unsaved document buffer.
func ParseDocument(path, text string) (*Circuit, error) {
	return ParseDocumentWithImports(path, text, os.ReadFile)
}

// ParseDocumentWithImports uses the compiler's import expansion with an alternate source reader.
func ParseDocumentWithImports(path, text string, read func(string) ([]byte, error)) (*Circuit, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	expanded, err := expandImports(text, abs, FindProjectRoot(filepath.Dir(abs)), []string{abs}, 0, read, nil)
	if err != nil {
		return nil, err
	}
	return Parse(expanded)
}

// ParseDocumentWithSourceMap retains the physical source of expanded lines for diagnostics.
func ParseDocumentWithSourceMap(path, text string, read func(string) ([]byte, error)) (*Circuit, []SourceLine, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, err
	}
	trace := &macroTrace{ctx: context.Background(), remaining: int(^uint(0) >> 1)}
	expanded, err := expandImports(text, abs, FindProjectRoot(filepath.Dir(abs)), []string{abs}, 0, read, trace)
	if err != nil {
		return nil, nil, err
	}
	circuit, err := Parse(expanded)
	return circuit, trace.lines, err
}

func expandImports(text, path, projectRoot string, nextAncestors []string, depth int, read func(string) ([]byte, error), trace *macroTrace) (string, error) {
	dir := filepath.Dir(path)
	var out strings.Builder
	scanner := bufio.NewScanner(strings.NewReader(text))
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		if trace != nil {
			if err := trace.ctx.Err(); err != nil {
				return "", err
			}
			trace.remaining -= len(scanner.Bytes()) + 1
			if trace.remaining < 0 {
				return "", fmt.Errorf("symbol index import expansion exceeds its byte limit")
			}
		}
		raw := scanner.Text()
		trimmed := strings.TrimSpace(raw)

		if m := ImportLineRe.FindStringSubmatch(trimmed); m != nil {
			importPath, err := ResolveImportPath(m[1], dir, projectRoot)
			if err != nil {
				return "", fmt.Errorf("%s:%d: %w", path, lineNum, err)
			}
			first := 0
			if trace != nil {
				first = len(trace.lines)
			}
			sub, err := resolveImports(importPath, projectRoot, nextAncestors, depth+1, read, trace)
			if err != nil {
				return "", fmt.Errorf("%s:%d: %w", path, lineNum, err)
			}
			if trace != nil && depth == 0 {
				for i := first; i < len(trace.lines); i++ {
					trace.lines[i].RootImportLine = lineNum
				}
			}
			out.WriteString(sub)
			if trace != nil {
				trace.lines = append(trace.lines, SourceLine{})
			}
			out.WriteString("\n")
			continue
		}

		if trace != nil {
			trace.lines = append(trace.lines, SourceLine{Path: path, Line: lineNum, Text: raw})
		}
		out.WriteString(raw)
		out.WriteString("\n")
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return out.String(), nil
}

// ResolveImportPath resolves one import spec (the quoted string in an
// `import "..."` line) to an absolute filesystem path, using the same
// relative-vs-package rules ParseFile itself uses — exported so the LSP can
// resolve go-to-definition for an import line the same way the compiler
// would resolve it at parse time.
func ResolveImportPath(spec, currentDir, projectRoot string) (string, error) {
	var path, boundary string
	if strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") {
		path = filepath.Join(currentDir, filepath.FromSlash(spec))
		boundary = projectRoot
	} else {
		if projectRoot == "" {
			return "", fmt.Errorf("cannot resolve package import %q without a Quell project (quell.pkg.yml missing)", spec)
		}
		normalized := filepath.FromSlash(normalizePackageSpec(spec))
		if !filepath.IsLocal(normalized) {
			return "", fmt.Errorf("invalid package import %q", spec)
		}
		boundary = filepath.Join(projectRoot, ".quell", "pkg")
		path = filepath.Join(boundary, normalized)
	}
	if boundary != "" {
		rel, err := filepath.Rel(boundary, path)
		if err != nil || !filepath.IsLocal(rel) {
			return "", fmt.Errorf("import escapes project boundary: %q", spec)
		}
		if target, err := filepath.EvalSymlinks(path); err == nil {
			base, err := filepath.EvalSymlinks(projectRoot)
			if err != nil {
				return "", err
			}
			rel, err := filepath.Rel(base, target)
			if err != nil || !filepath.IsLocal(rel) {
				return "", fmt.Errorf("import escapes project boundary through symlink: %q", spec)
			}
		}
	}
	return path, nil

}

// normalizePackageSpec must produce exactly what pkgmgr.destPath would
// produce for the same source string (a scheme, if any, and any ":"
// stripped) — the two packages don't share code, but they have to agree
// on where a package ends up on disk. A real source ("github.com/user/repo")
// is untouched by this; the normalization only matters for a schemed
// source (file://, ssh://) that includes a host:port or a Windows drive
// letter, which would otherwise leave an invalid path segment.
func normalizePackageSpec(spec string) string {
	clean := spec
	if i := strings.Index(clean, "://"); i >= 0 {
		clean = clean[i+3:]
	}
	clean = strings.TrimPrefix(clean, "/")
	clean = strings.ReplaceAll(clean, ":", "")
	return clean
}

// FindProjectRoot walks up from dir looking for quell.pkg.yml, returning
// the directory that contains it, or "" if none is found (package imports
// will then fail with a clear error; relative imports still work fine).
// Exported for the same reason as ResolveImportPath above.
func FindProjectRoot(dir string) string {
	for {
		if _, err := os.Stat(filepath.Join(dir, "quell.pkg.yml")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// SourceLine identifies a physical line before compiler import expansion.
type SourceLine struct {
	Path           string
	Line           int
	Text           string
	RootImportLine int
}

// MacroBinding records a declaration or a compiler-bound invocation.
type MacroBinding struct {
	Declaration                         SourceLine
	Occurrence                          SourceLine
	IsDeclaration                       bool
	DeclarationColumn, OccurrenceColumn int
	Quantum                             bool
}

type macroTrace struct {
	ctx       context.Context
	remaining int
	lines     []SourceLine
	bindings  []MacroBinding
}

// ParseSymbolUnit parses one compilation unit and retains its physical source lines.
func ParseSymbolUnit(ctx context.Context, path, text string, read func(string) ([]byte, error)) (*Circuit, []SourceLine, []MacroBinding, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, nil, err
	}
	trace := &macroTrace{ctx: ctx, remaining: 256 << 10}
	expanded, err := expandImports(text, abs, FindProjectRoot(filepath.Dir(abs)), []string{abs}, 0, read, trace)
	if err != nil {
		return nil, nil, nil, err
	}
	circuit, err := parseContext(ctx, expanded, trace)
	if err == errEmptyCircuit {
		err = nil
	}
	return circuit, trace.lines, trace.bindings, err
}

func (trace *macroTrace) add(declaration, occurrence int, isDeclaration bool) {
	if trace != nil {
		trace.bindings = append(trace.bindings, MacroBinding{Declaration: trace.lines[declaration-1], Occurrence: trace.lines[occurrence-1], IsDeclaration: isDeclaration})
	}
}

func (trace *macroTrace) addQuantum(fn *QuantumFn, src quantumSource, col int, declaration bool) {
	if trace == nil {
		return
	}
	decl := trace.lines[fn.Line-1]
	declColumn := fn.nameColumn + len(decl.Text) - len(strings.TrimLeft(decl.Text, " \t"))
	trace.bindings = append(trace.bindings, MacroBinding{
		Declaration: decl, Occurrence: trace.lines[src.line-1],
		DeclarationColumn: declColumn, OccurrenceColumn: col, IsDeclaration: declaration, Quantum: true,
	})
}
