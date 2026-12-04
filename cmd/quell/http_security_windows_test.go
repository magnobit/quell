//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Directory junctions are available without symlink privileges on Windows.
func TestRH2WindowsJunctionBoundary(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "private.json"), []byte("private"), 0600)
	junction := filepath.Join(root, "linked")
	script := "& { param($link,$target) New-Item -ItemType Junction -Path $link -Value $target -ErrorAction Stop | Out-Null }"
	out, e := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script, junction, outside).CombinedOutput()
	if e != nil {
		t.Fatalf("junction acceptance unavailable: %v %s", e, out)
	}
	if _, e := readLocalArtifact(root, "linked/private.json"); e == nil {
		t.Fatal("junction escaped artifact root")
	}
	// A relative root itself cannot redirect the server outside its workspace.
	workspace, e := os.OpenRoot(root)
	if e != nil {
		t.Fatal(e)
	}
	defer workspace.Close()
	if nested, e := workspace.OpenRoot("linked"); e == nil {
		nested.Close()
		t.Fatal("directory root followed external junction")
	}
}
