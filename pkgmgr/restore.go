package pkgmgr

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// RestoreOffline installs a local mirror of .quell/pkg using the project's
// existing lock. It leaves an existing package cache in place.
func RestoreOffline(root string, m *Manifest, mirror string) error {
	lock, err := os.ReadFile(filepath.Join(root, LockFile))
	if err != nil {
		return fmt.Errorf("offline lock: %w", err)
	}
	info, err := os.Lstat(mirror)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("offline mirror must be a directory: %s", mirror)
	}

	physicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	physicalMirror, err := filepath.EvalSymlinks(mirror)
	if err != nil {
		return err
	}
	physicalRoot, err = filepath.Abs(physicalRoot)
	if err != nil {
		return err
	}
	physicalMirror, err = filepath.Abs(physicalMirror)
	if err != nil {
		return err
	}
	if rel, err := filepath.Rel(physicalMirror, filepath.Join(physicalRoot, ".quell")); err == nil && filepath.IsLocal(rel) {
		return fmt.Errorf("offline mirror contains the project cache")
	}

	cache := filepath.Join(physicalRoot, ".quell")
	if err := os.Mkdir(cache, 0755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err = os.Lstat(cache)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("project cache must be a directory: %s", cache)
	}
	target := filepath.Join(cache, "pkg")
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf("package cache already exists: %s", target)
	}

	stage, err := os.MkdirTemp(cache, "restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := os.WriteFile(filepath.Join(stage, LockFile), lock, 0600); err != nil {
		return err
	}
	stagedPackages := filepath.Join(stage, ".quell", "pkg")
	// CopyFS accepts regular files and directories and refuses symlink entries.
	if err := os.CopyFS(stagedPackages, os.DirFS(mirror)); err != nil {
		return fmt.Errorf("copy offline mirror: %w", err)
	}
	if err := VerifyOffline(stage, m); err != nil {
		return err
	}
	return os.Rename(stagedPackages, target)
}
