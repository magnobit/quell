package pkgmgr

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func safeComponent(s string) bool {
	return s != "" && s != "." && s != ".." && filepath.IsLocal(s) && !strings.ContainsAny(s, "/\\:%\x00\r\n") && !strings.HasPrefix(s, "-")
}
func validateRequirement(r Requirement) error {
	if r.Source == "" {
		return fmt.Errorf("requirement has no source")
	}
	if len(r.Source) > 4096 || len(r.Version) > 256 {
		return fmt.Errorf("package source/revision exceeds resource limit")
	}
	if strings.HasPrefix(r.Version, "-") || strings.ContainsAny(r.Version, "\x00\r\n") {
		return fmt.Errorf("invalid package revision")
	}
	if name, ok := strings.CutPrefix(r.Source, registrySourcePrefix); ok {
		if !safeComponent(name) || !safeComponent(r.Version) {
			return fmt.Errorf("registry name/version must be safe single path components")
		}
		return nil
	}
	u, err := url.Parse(cloneURL(r.Source))
	if err != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(r.Source, "\\\x00\r\n") {
		return fmt.Errorf("invalid package source")
	}
	if u.Scheme != "https" && u.Scheme != "ssh" && u.Scheme != "git" && u.Scheme != "file" {
		return fmt.Errorf("unsupported package transport")
	}
	if strings.HasPrefix(u.Hostname(), "-") {
		return fmt.Errorf("invalid package host")
	}
	if u.User != nil {
		if _, password := u.User.Password(); password || strings.HasPrefix(u.User.Username(), "-") {
			return fmt.Errorf("inline package passwords or option-like users are not permitted")
		}
	}
	if u.Scheme != "file" && u.Hostname() == "" {
		return fmt.Errorf("package host required")
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == ".." || part == "." {
			return fmt.Errorf("package path traversal denied")
		}
	}
	return nil
}

// Root operations prevent writes escaping the project through symlinks/junctions.
func safeCachePath(project, dest string) error {
	abs, err := filepath.Abs(project)
	if err != nil {
		return err
	}
	target, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(abs, target)
	if err != nil || !filepath.IsLocal(rel) || !strings.HasPrefix(rel, ".quell"+string(os.PathSeparator)+"pkg"+string(os.PathSeparator)) {
		return fmt.Errorf("package destination escapes cache")
	}
	current := abs
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		current = filepath.Join(current, part)
		info, e := os.Lstat(current)
		if e == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("package cache symlinks/junctions are not permitted")
		}
		if e != nil && !os.IsNotExist(e) {
			return e
		}
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.MkdirAll(filepath.Dir(rel), 0755)
}

func boundedGit(parent context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	base := []string{"-c", "protocol.ext.allow=never", "-c", "core.hooksPath=" + os.DevNull}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	return out, err
}

func extractRegistry(reader io.Reader, dest string) error {
	gz, err := gzip.NewReader(io.LimitReader(reader, (16<<20)+1))
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, (32<<20)+1))
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	seen := map[string]bool{}
	var total int64
	for files := 0; ; files++ {
		h, err := tr.Next()
		if err == io.EOF {
			if files == 0 {
				return fmt.Errorf("empty registry archive")
			}
			return nil
		}
		if err != nil {
			return err
		}
		if files >= 1024 || h.Typeflag != tar.TypeReg || !safeComponent(h.Name) || h.Size < 0 || h.Size > 1<<20 || seen[strings.ToLower(h.Name)] {
			return fmt.Errorf("unsafe archive entry, duplicate or size limit")
		}
		total += h.Size
		if total > 16<<20 {
			return fmt.Errorf("expanded package exceeds 16 MiB")
		}
		seen[strings.ToLower(h.Name)] = true
		f, err := root.OpenFile(h.Name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, copyErr := io.CopyN(f, tr, h.Size)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
}
