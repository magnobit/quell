// Copyright 2026 Magnobit, Inc. All rights reserved.

// Package pkgmgr is Quell's package manager: it fetches packages referenced
// by a project's quell.pkg.yml into .quell/pkg/, where the import resolver
// (see internal/parser's ParseFile) can find them. Two source kinds are
// requirements, resolved uniformly by Get/GetOne:
//
//   - A git repository, addressed by its clone URL with no scheme
//     (e.g. "github.com/someuser/quell-gates") — the same bring-your-own-VCS
//     model Go itself used for dependencies before GOPROXY existed. Fetched
//     into .quell/pkg/<source>/.
//   - A hosted-registry package, addressed as "registry/<name>" with Version
//     set — QubitLabs's own package registry (see the qubitlabs-platform
//     repo's internal/packages and RegistryBase below), a real publish/
//     download service, not a placeholder. Fetched into
//     .quell/pkg/registry/<name>/<version>/ — the same layout `quell pkg
//     install` (cmd/quell/pkgcmd.go) already produced before this file
//     started tracking it in the manifest too; install now also calls
//     AddRequirement so a fresh `quell pkg get` reproduces it.
//
// There is still no *discovery* UI (browsing what's published) — only the
// CLI (`quell pkg install`, `quell pkg publish`) and the registry's raw API
// talk to it today.
package pkgmgr

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ManifestFile is the well-known manifest filename at a project's root —
// also what internal/parser's import resolver walks up looking for to
// find the project root.
const ManifestFile = "quell.pkg.yml"

type Manifest struct {
	Schema   int    `yaml:"schema,omitempty"`
	Name     string `yaml:"name,omitempty"`
	Version  string `yaml:"version,omitempty"`
	Language string `yaml:"language,omitempty"`
	Entry    string `yaml:"entry,omitempty"`

	Require []Requirement `yaml:"require"`
}

type Requirement struct {
	// Source is a git-clonable host+path, e.g. "github.com/someuser/quell-gates" —
	// no scheme, no ".git" suffix; both are added when cloning.
	Source string `yaml:"source"`
	// Version is a branch, tag, or commit — passed to `git clone --branch`
	// (fresh install) or `git fetch origin <version>` (update). Empty means
	// the remote's default branch.
	Version string `yaml:"version,omitempty"`
}

// FindProjectRoot walks up from dir looking for quell.pkg.yml, returning
// the directory that contains it, or "" if none is found — mirrors
// internal/parser's own project-root search exactly, since both need to
// agree on where ".quell/pkg/" lives.
func FindProjectRoot(dir string) string {
	for {
		if _, err := os.Stat(filepath.Join(dir, ManifestFile)); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func manifestPath(projectRoot string) string {
	return filepath.Join(projectRoot, ManifestFile)
}

// LoadManifest reads quell.pkg.yml under projectRoot. A missing file is not
// an error — it's an empty manifest (a brand new project before its first
// `quell pkg add`).
func LoadManifest(projectRoot string) (*Manifest, error) {
	data, err := readPackageMetadata(projectRoot, ManifestFile)
	if os.IsNotExist(err) {
		return &Manifest{}, nil
	}
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", ManifestFile, err)
	}
	if len(m.Require) > 64 {
		return nil, fmt.Errorf("package manifest exceeds 64 requirements")
	}
	return &m, nil
}

func SaveManifest(projectRoot string, m *Manifest) error {
	data, err := yaml.Marshal(m)
	if err != nil {
		return err
	}
	return os.WriteFile(manifestPath(projectRoot), data, 0644)
}

// AddRequirement adds source@version to the manifest (updating the version
// in place if source is already required), saves it, and fetches it.
func AddRequirement(projectRoot, source, version string) (*Manifest, error) {
	if err := validateRequirement(Requirement{Source: source, Version: version}); err != nil {
		return nil, err
	}
	m, err := LoadManifest(projectRoot)
	if err != nil {
		return nil, err
	}
	found := false
	for i := range m.Require {
		if m.Require[i].Source == source {
			m.Require[i].Version = version
			found = true
			break
		}
	}
	if !found {
		if len(m.Require) >= 64 {
			return nil, fmt.Errorf("package manifest exceeds 64 requirements")
		}
		m.Require = append(m.Require, Requirement{Source: source, Version: version})
	}
	if err := SaveManifest(projectRoot, m); err != nil {
		return nil, err
	}
	return m, nil
}

// Get fetches every requirement in m — see GetOne for where each kind lands.
func Get(projectRoot string, m *Manifest) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, req := range m.Require {
		if err := getOne(ctx, projectRoot, req); err != nil {
			return fmt.Errorf("%s: %w", req.Source, err)
		}
	}
	return nil
}

const registrySourcePrefix = "registry/"

// GetOne fetches a single requirement.
//   - registry/<name> (Version required): downloads the published tarball
//     from the hosted registry into .quell/pkg/registry/<name>/<version>/.
//     Already present at that exact version → no-op (registry packages are
//     immutable per version, unlike a git branch/tag that can move; there's
//     nothing to "update" without a version bump, which is just a new
//     requirement version, handled the normal way).
//   - anything else: a fresh git clone if not already present under
//     .quell/pkg/, otherwise a fetch + checkout to (re)pin it to req.Version.
func GetOne(projectRoot string, req Requirement) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return getOne(ctx, projectRoot, req)
}
func getOne(ctx context.Context, projectRoot string, req Requirement) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var err error
	projectRoot, err = filepath.Abs(projectRoot)
	if err != nil {
		return err
	}
	if err := validateRequirement(req); err != nil {
		return err
	}
	if req.Source == "" {
		return fmt.Errorf("requirement has no source")
	}

	if name, ok := strings.CutPrefix(req.Source, registrySourcePrefix); ok {
		if req.Version == "" {
			return fmt.Errorf("registry package %q requires a version", name)
		}
		dest := registryDestPath(projectRoot, name, req.Version)
		if err := safeCachePath(projectRoot, dest); err != nil {
			return err
		}
		if _, err := os.Stat(dest); err == nil {
			return validateCachedPackage(dest, "") // no symlink-bearing or executable cache configuration
		}
		return fetchRegistryPackage(ctx, dest, name, req.Version)
	}

	dest := destPath(projectRoot, req.Source)
	if err := safeCachePath(projectRoot, dest); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dest, ".git")); err == nil {
		if err := validateCachedPackage(dest, cloneURL(req.Source)); err != nil {
			return err
		}
		if os.Getenv("QUELL_ALLOW_GIT_FETCH") != "1" {
			return fmt.Errorf("Git package mutation is disabled; explicitly trust the source and set QUELL_ALLOW_GIT_FETCH=1, or restore an offline locked mirror")
		}
		if err := updatePackage(ctx, dest, req.Version); err != nil {
			return err
		}
		return validateCachedPackage(dest, cloneURL(req.Source))
	}
	if os.Getenv("QUELL_ALLOW_GIT_FETCH") != "1" {
		return fmt.Errorf("Git package fetch is disabled; explicitly trust the source and set QUELL_ALLOW_GIT_FETCH=1, or restore an offline locked mirror")
	}
	if err := clonePackage(ctx, req.Source, dest, req.Version); err != nil {
		return err
	}
	return validateCachedPackage(dest, cloneURL(req.Source))
}

// registryDestPath matches the layout cmd/quell/pkgcmd.go's install command
// already wrote to before requirements were tracked in the manifest —
// changing it would silently orphan every package a user installed with an
// older CLI build.
func registryDestPath(projectRoot, name, version string) string {
	return filepath.Join(projectRoot, ".quell", "pkg", "registry", name, version)
}

// RegistryBase returns the hosted-registry API base URL: QUELL_REGISTRY_URL
// if set, otherwise the local dev API. Exported so cmd/quell can share this
// one definition instead of keeping its own copy in sync.
func RegistryBase() string {
	if u := os.Getenv("QUELL_REGISTRY_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	return "http://localhost:8085/api/v1"
}

// fetchRegistryPackage downloads name@version's tarball from the hosted
// registry and extracts its .quell files into dest.
func fetchRegistryPackage(ctx context.Context, dest, name, version string) error {
	url := fmt.Sprintf("%s/packages/%s/%s/download", RegistryBase(), name, version)
	client := &http.Client{Timeout: 30 * time.Second}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(request)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("registry fetch: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".quell-download-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := extractRegistry(resp.Body, stage); err != nil {
		return err
	}
	return os.Rename(stage, dest)
}

// destPath is the local cache directory for source, under
// <projectRoot>/.quell/pkg/. A scheme (if any, e.g. for a file:// source
// used in tests) is stripped first so the cache layout stays predictable —
// real usage never has one ("github.com/user/repo" has no "://"). A
// Windows drive letter left behind by a file:// test fixture (file://C:/...)
// would otherwise leave a bare "C:" path segment, which Windows rejects
// anywhere but the very start of a path — so ":" is stripped too; real
// sources never contain one either.
func destPath(projectRoot, source string) string {
	clean := source
	if i := strings.Index(clean, "://"); i >= 0 {
		clean = clean[i+3:]
	}
	clean = strings.TrimPrefix(clean, "/")
	clean = strings.ReplaceAll(clean, ":", "")
	return filepath.Join(projectRoot, ".quell", "pkg", filepath.FromSlash(clean))
}

func clonePackage(ctx context.Context, source, dest, version string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	url := cloneURL(source)
	args := []string{"clone", "--depth", "1"}
	if version != "" {
		args = append(args, "--branch", version)
	}
	args = append(args, "--", url, dest)

	out, err := boundedGit(ctx, args...)
	if err != nil {
		return fmt.Errorf("git clone %s: %w: %s", url, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// cloneURL turns a bare "source" (e.g. "github.com/someuser/quell-gates")
// into a real clone URL. A source that already has a scheme (file://,
// ssh://, git://, https://) is passed through unchanged — this is what
// lets tests point at a local fixture repo without network access, and
// lets real users opt into ssh:// for a private package.
func cloneURL(source string) string {
	if strings.Contains(source, "://") {
		return source
	}
	return "https://" + source + ".git"
}

func updatePackage(ctx context.Context, dest, version string) error {
	ref := version
	if ref == "" {
		ref = "HEAD"
	}
	if out, err := boundedGit(ctx, "-C", dest, "fetch", "--depth", "1", "--", "origin", ref); err != nil {
		return fmt.Errorf("git fetch: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := boundedGit(ctx, "-C", dest, "checkout", "FETCH_HEAD"); err != nil {
		return fmt.Errorf("git checkout: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// List returns the source paths of packages actually present on disk under
// <projectRoot>/.quell/pkg/ — read from the filesystem, not the manifest,
// so it reflects reality even if the two have drifted.
func List(projectRoot string) ([]string, error) {
	root := filepath.Join(projectRoot, ".quell", "pkg")
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return nil, nil
	}

	var sources []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			rel, relErr := filepath.Rel(root, filepath.Dir(path))
			if relErr == nil {
				sources = append(sources, filepath.ToSlash(rel))
			}
			return filepath.SkipDir
		}
		return nil
	})
	return sources, err
}
