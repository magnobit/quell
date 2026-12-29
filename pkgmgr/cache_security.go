package pkgmgr

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func readPackageMetadata(project, name string) ([]byte, error) {
	info, err := os.Lstat(filepath.Join(project, name))
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, fmt.Errorf("package metadata must be an ordinary file <=1 MiB")
	}
	root, err := os.OpenRoot(project)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if len(data) > 1<<20 {
		return nil, fmt.Errorf("package metadata exceeds 1 MiB")
	}
	return data, err
}

// A downloaded project may contain a pre-populated cache. Never let its Git
// configuration select command hooks, credential helpers or a different remote.
func validateCachedPackage(dest, expectedRemote string) error {
	count := 0
	var total int64
	if err := filepath.WalkDir(dest, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		count++
		if count > 8192 {
			return fmt.Errorf("package cache exceeds 8192 entries")
		}
		if e.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("package cache symlink/junction denied")
		}
		if !e.IsDir() && !e.Type().IsRegular() {
			return fmt.Errorf("package cache must contain ordinary files")
		}
		rel, _ := filepath.Rel(dest, path)
		if !e.IsDir() && !strings.HasPrefix(rel, ".git"+string(os.PathSeparator)) {
			info, err := e.Info()
			if err != nil {
				return err
			}
			total += info.Size()
			if info.Size() > 1<<20 || total > 16<<20 {
				return fmt.Errorf("package source content exceeds resource limits")
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if expectedRemote == "" {
		return nil
	}
	info, err := os.Lstat(filepath.Join(dest, ".git"))
	if err != nil || !info.IsDir() {
		return fmt.Errorf("package cache requires an ordinary .git directory")
	}
	for _, name := range []string{"config.worktree", "commondir"} {
		if _, e := os.Lstat(filepath.Join(dest, ".git", name)); !os.IsNotExist(e) {
			return fmt.Errorf("linked/worktree package caches are not supported")
		}
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	file, err := root.Open(".git/config")
	if err != nil {
		return err
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || info.Size() > 64<<10 {
		return fmt.Errorf("package Git configuration exceeds resource limit")
	}
	scan := bufio.NewScanner(file)
	section := ""
	remote := false
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			section = strings.ToLower(line)
			if section != "[core]" && section != "[remote \"origin\"]" && !strings.HasPrefix(section, "[branch ") {
				return fmt.Errorf("unsupported package Git configuration section")
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if strings.HasPrefix(value, "\"") {
			if decoded, e := strconv.Unquote(value); e == nil {
				value = decoded
			}
		}
		if !ok {
			return fmt.Errorf("invalid package Git configuration")
		}
		allowed := false
		switch section {
		case "[core]":
			switch key {
			case "repositoryformatversion", "filemode", "bare", "logallrefupdates", "symlinks", "ignorecase", "precomposeunicode": // the last one is written by git on macOS
				allowed = true
			}
		case "[remote \"origin\"]":
			if key == "fetch" {
				allowed = true
			}
			if key == "url" {
				allowed = value == expectedRemote
				remote = allowed
			}
		default:
			allowed = (key == "remote" || key == "merge") && strings.HasPrefix(section, "[branch ")
		}
		if !allowed {
			return fmt.Errorf("unsafe or unsupported package Git configuration key %q", key)
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	if !remote {
		return fmt.Errorf("package origin does not match requirement")
	}
	return nil
}
