package assurance

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/pkgmgr"
	"github.com/magnobit/quell/portable"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ProjectSnapshot is a closed, caller-supplied source/package bundle. It never
// implicitly reads arbitrary local paths through the HTTP API.
type ProjectSnapshot struct {
	Entry string            `json:"entry"`
	Files map[string]string `json:"files"`
}
type ProjectIdentity struct {
	Snapshot   ProjectSnapshot    `json:"snapshot"`
	FileHashes map[string]string  `json:"file_hashes"`
	Packages   []pkgmgr.LockEntry `json:"packages"`
}

func expandProject(ctx context.Context, snapshot ProjectSnapshot) (string, ProjectIdentity, error) {
	if len(snapshot.Files) < 2 || len(snapshot.Files) > 64 {
		return "", ProjectIdentity{}, fmt.Errorf("project snapshot must contain 2..64 files")
	}
	files := make(map[string]string, len(snapshot.Files))
	for name, body := range snapshot.Files {
		files[name] = body
	}
	snapshot.Files = files
	identity := ProjectIdentity{Snapshot: snapshot, FileHashes: map[string]string{}}
	if len(snapshot.Files) < 2 || len(snapshot.Files) > 64 {
		return "", identity, fmt.Errorf("project snapshot must contain 2..64 files")
	}
	valid := func(name string) bool {
		return len(name) > 0 && len(name) <= 240 && filepath.IsLocal(filepath.FromSlash(name)) && !strings.ContainsAny(name, "\\:") && filepath.ToSlash(filepath.Clean(filepath.FromSlash(name))) == name && name != "."
	}
	if !valid(snapshot.Entry) || !strings.HasSuffix(snapshot.Entry, ".quell") {
		return "", identity, fmt.Errorf("invalid snapshot entry")
	}
	if _, ok := snapshot.Files[snapshot.Entry]; !ok {
		return "", identity, fmt.Errorf("snapshot entry missing")
	}
	if _, ok := snapshot.Files[pkgmgr.ManifestFile]; !ok {
		return "", identity, fmt.Errorf("explicit project manifest required")
	}
	root, e := os.MkdirTemp("", "quell-experiment-project-")
	if e != nil {
		return "", identity, e
	}
	defer os.RemoveAll(root)
	names := make([]string, 0, len(snapshot.Files))
	for name := range snapshot.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	seen := map[string]bool{}
	total := 0
	for _, name := range names {
		if e := ctx.Err(); e != nil {
			return "", identity, e
		}
		body := snapshot.Files[name]
		total += len(body)
		if !valid(name) || seen[strings.ToLower(name)] || len(body) > 65536 || total > 1<<20 {
			return "", identity, fmt.Errorf("snapshot path collision, escape, or size limit: %q", name)
		}
		seen[strings.ToLower(name)] = true
		path := filepath.Join(root, filepath.FromSlash(name))
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			return "", identity, e
		}
		if e := os.WriteFile(path, []byte(body), 0600); e != nil {
			return "", identity, e
		}
		identity.FileHashes[name] = sourceID(body)
	}
	manifest, e := pkgmgr.LoadManifest(root)
	if e != nil {
		return "", identity, e
	}
	if manifest.Entry != "" && filepath.ToSlash(filepath.Clean(manifest.Entry)) != snapshot.Entry {
		return "", identity, fmt.Errorf("snapshot entry conflicts with project manifest")
	}
	if e = pkgmgr.VerifyOffline(root, manifest); e != nil {
		return "", identity, e
	}
	lock, e := pkgmgr.LoadLock(root)
	if e != nil {
		return "", identity, e
	}
	identity.Packages = lock.Require
	read := func(path string) ([]byte, error) {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		relative, e := filepath.Rel(root, path)
		if e != nil || !filepath.IsLocal(relative) {
			return nil, fmt.Errorf("import escapes closed snapshot")
		}
		name := filepath.ToSlash(relative)
		body, ok := snapshot.Files[name]
		if !ok {
			return nil, fmt.Errorf("import missing from closed snapshot: %s", name)
		}
		return []byte(body), nil
	}
	expanded, e := parser.ExpandProjectContext(ctx, filepath.Join(root, filepath.FromSlash(snapshot.Entry)), root, read)
	return expanded, identity, e
}
func LockProject(ctx context.Context, snapshot ProjectSnapshot, target portable.Target) (*Experiment, error) {
	expanded, identity, e := expandProject(ctx, snapshot)
	if e != nil {
		return nil, e
	}
	out, e := LockExperiment(ctx, expanded, target)
	if e != nil {
		return nil, e
	}
	out.Project = &identity
	out.Checksum = ""
	out.Checksum, e = digest(out)
	return out, e
}
