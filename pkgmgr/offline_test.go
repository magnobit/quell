package pkgmgr

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOfflineIntegrity(t *testing.T) {
	root := t.TempDir()
	req := Requirement{Source: "example.test/org/lib", Version: "v1.0.0"}
	project := &Manifest{Schema: 1, Require: []Requirement{req}}
	dir := destPath(root, req.Source)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "lib.quell")
	if err := os.WriteFile(path, []byte("H 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	sum, err := HashTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveLock(root, &Lock{Schema: 1, Require: []LockEntry{{Source: req.Source, Version: req.Version, SHA256: sum}}}); err != nil {
		t.Fatal(err)
	}
	if err := VerifyOffline(root, project); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("X 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyOffline(root, project); err == nil {
		t.Fatal("accepted changed dependency")
	}
}

func TestRestoreOfflineCleanProject(t *testing.T) {
	source := "example.test/org/lib"
	req := Requirement{Source: source, Version: "v1.0.0"}
	manifest := &Manifest{Schema: 1, Require: []Requirement{req}}
	mirror := t.TempDir()
	pkg := filepath.Join(mirror, filepath.FromSlash(source))
	if err := os.MkdirAll(pkg, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(pkg, "lib.quell")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("H 0\n")
	hash, err := HashTree(pkg)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := SaveLock(root, &Lock{Schema: LockSchema, Require: []LockEntry{{Source: source, Version: req.Version, SHA256: hash}}}); err != nil {
		t.Fatal(err)
	}
	if err := RestoreOffline(root, manifest, t.TempDir()); err == nil {
		t.Fatal("accepted missing package")
	}
	write("X 0\n")
	if err := RestoreOffline(root, manifest, mirror); err == nil {
		t.Fatal("accepted corrupted mirror")
	}
	if _, err := os.Stat(filepath.Join(root, ".quell", "pkg")); !os.IsNotExist(err) {
		t.Fatalf("failed restore installed a cache: %v", err)
	}
	write("H 0\n")
	if err := RestoreOffline(root, manifest, mirror); err != nil {
		t.Fatal(err)
	}
	write("X 0\n")
	if err := RestoreOffline(root, manifest, mirror); err == nil {
		t.Fatal("overwrote existing package cache")
	}
	if err := VerifyOffline(root, manifest); err != nil {
		t.Fatal(err)
	}
}
