// Copyright 2026 Magnobit, Inc. All rights reserved.

package pkgmgr

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Options controls lock enforcement. Get stays permissive.
// Strict fails when the lock file is missing or a checksum does not match.
// WriteLock records the resolved sources after a successful fetch.
type Options struct {
	Strict    bool
	WriteLock bool
}

// Sync fetches like Get, then enforces a lock when one exists.
// A project with no lock still resolves. Strict mode does not.
func Sync(projectRoot string, m *Manifest, opt Options) ([]string, error) {
	if m == nil {
		var err error
		m, err = LoadManifest(projectRoot)
		if err != nil {
			return nil, err
		}
	}
	lockPath := filepath.Join(projectRoot, LockFile)
	_, statErr := os.Stat(lockPath)
	missing := os.IsNotExist(statErr)
	if statErr != nil && !missing {
		return nil, statErr
	}
	var warnings []string
	if missing {
		if opt.Strict {
			return nil, fmt.Errorf("strict package install requires %s", LockFile)
		}
		warnings = append(warnings, "no quell.pkg.lock.yml; resolving without checksum enforcement")
	}
	lock, err := LoadLock(projectRoot)
	if err != nil {
		return nil, err
	}
	if !missing {
		if err := matchLock(m, lock); err != nil {
			return nil, err
		}
	}
	if err := Get(projectRoot, m); err != nil {
		return nil, err
	}
	if !missing {
		if err := enforceChecksums(projectRoot, lock); err != nil {
			return nil, err
		}
	}
	if opt.WriteLock {
		next := &Lock{Schema: LockSchema}
		for _, req := range m.Require {
			entry := LockEntry{Source: req.Source, Version: req.Version}
			if sum, err := hashPackage(projectRoot, req); err == nil {
				entry.SHA256 = sum
			}
			next.Require = append(next.Require, entry)
		}
		if err := SaveLock(projectRoot, next); err != nil {
			return nil, err
		}
	}
	return warnings, nil
}

func matchLock(m *Manifest, lock *Lock) error {
	have := map[string]LockEntry{}
	for _, e := range lock.Require {
		have[e.Source] = e
	}
	for _, req := range m.Require {
		e, ok := have[req.Source]
		if !ok {
			return fmt.Errorf("lock does not contain %s", req.Source)
		}
		delete(have, req.Source)
		if e.Version != req.Version {
			return fmt.Errorf("lock version for %s is %q, manifest says %q", req.Source, e.Version, req.Version)
		}
	}
	return nil
}

func enforceChecksums(projectRoot string, lock *Lock) error {
	for _, e := range lock.Require {
		if e.SHA256 == "" {
			continue
		}
		got, err := hashPackage(projectRoot, Requirement{Source: e.Source, Version: e.Version})
		if err != nil {
			return fmt.Errorf("%s: %w", e.Source, err)
		}
		if got != e.SHA256 {
			return ChecksumMismatch(e.Source, e.SHA256, got)
		}
	}
	return nil
}

func hashPackage(projectRoot string, req Requirement) (string, error) {
	var root string
	if name, ok := strings.CutPrefix(req.Source, registrySourcePrefix); ok {
		root = registryDestPath(projectRoot, name, req.Version)
	} else {
		root = destPath(projectRoot, req.Source)
	}
	return HashTree(root)
}

func HashTree(root string) (string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("dependency contains symlink: %s", path)
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("dependency contains non-regular file: %s", path)
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Slice(files, func(i, j int) bool { return filepath.ToSlash(files[i]) < filepath.ToSlash(files[j]) })
	h := sha256.New()
	for _, path := range files {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return "", err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		h.Write([]byte(filepath.ToSlash(rel)))
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{0})
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// VerifyOffline checks the installed dependencies without fetching or writing files.
func VerifyOffline(root string, m *Manifest) error {
	if m.Schema != 1 {
		return fmt.Errorf("offline verification requires manifest schema 1")
	}
	if _, err := os.Stat(filepath.Join(root, LockFile)); err != nil {
		return fmt.Errorf("offline lock: %w", err)
	}
	lock, err := LoadLock(root)
	if err != nil {
		return err
	}
	if lock.Schema != LockSchema || len(lock.Require) != len(m.Require) {
		return fmt.Errorf("manifest and lock dependency sets differ")
	}
	if err := matchLock(m, lock); err != nil {
		return err
	}
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, entry := range lock.Require {
		source := entry.Source
		parts := strings.Split(source, "/")
		if len(parts) < 2 || strings.ContainsAny(source, ":\\%") || entry.Version == "" || !filepath.IsLocal(entry.Version) || strings.ContainsAny(entry.Version, "/\\") {
			return fmt.Errorf("invalid offline dependency source or version: %q", source)
		}
		for _, part := range parts {
			if part == "" || part == "." || part == ".." || !filepath.IsLocal(part) {
				return fmt.Errorf("invalid dependency source %q", source)
			}
		}
		if seen[strings.ToLower(source)] {
			return fmt.Errorf("duplicate locked dependency %q", source)
		}
		seen[strings.ToLower(source)] = true
		sum, err := hex.DecodeString(entry.SHA256)
		if err != nil || len(sum) != sha256.Size {
			return fmt.Errorf("invalid checksum for %q", source)
		}
		dir := destPath(root, source)
		if name, ok := strings.CutPrefix(source, registrySourcePrefix); ok {
			dir = registryDestPath(root, name, entry.Version)
		}
		physical, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return fmt.Errorf("missing installed dependency %q: %w", source, err)
		}
		relative, err := filepath.Rel(root, dir)
		if err != nil || !filepath.IsLocal(relative) || physical != filepath.Join(base, relative) {
			return fmt.Errorf("dependency uses a symlink or escapes project root: %q", source)
		}
	}
	return enforceChecksums(root, lock)
}
