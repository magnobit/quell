package pkgmgr

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func archiveFor(t *testing.T, headers ...tar.Header) []byte {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, h := range headers {
		if e := tw.WriteHeader(&h); e != nil {
			t.Fatal(e)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write(bytes.Repeat([]byte("x"), int(h.Size)))
		}
	}
	tw.Close()
	gz.Close()
	return b.Bytes()
}
func TestRH2ArchiveAdversaries(t *testing.T) {
	for _, h := range []tar.Header{{Name: "../escape.quell", Typeflag: tar.TypeReg}, {Name: "/escape.quell", Typeflag: tar.TypeReg}, {Name: "a:stream", Typeflag: tar.TypeReg}, {Name: "x", Typeflag: tar.TypeSymlink, Linkname: "outside"}, {Name: "x", Typeflag: tar.TypeLink, Linkname: "outside"}, {Name: "big", Typeflag: tar.TypeReg, Size: (1 << 20) + 1}} {
		if e := extractRegistry(bytes.NewReader(archiveFor(t, h)), t.TempDir()); e == nil {
			t.Fatalf("unsafe header: %+v", h)
		}
	}
	h := tar.Header{Name: "lib.quell", Typeflag: tar.TypeReg, Size: 1}
	if e := extractRegistry(bytes.NewReader(archiveFor(t, h, h)), t.TempDir()); e == nil {
		t.Fatal("duplicate accepted")
	}
	d := t.TempDir()
	if e := extractRegistry(bytes.NewReader(archiveFor(t, h)), d); e != nil {
		t.Fatal(e)
	}
	if b, e := os.ReadFile(filepath.Join(d, "lib.quell")); e != nil || string(b) != "x" {
		t.Fatal(e, string(b))
	}
}
func TestRH2RequirementEscapeAndOptions(t *testing.T) {
	for _, r := range []Requirement{{Source: "registry/../escape", Version: "1"}, {Source: "registry/name", Version: "../../escape"}, {Source: "../escape"}, {Source: "https://example.test/../outside"}, {Source: "github.com/org/repo", Version: "--upload-pack=malicious"}, {Source: "ext://arbitrary/command"}} {
		if e := GetOne(t.TempDir(), r); e == nil {
			t.Fatalf("unsafe requirement: %+v", r)
		}
	}
}

func TestRH2CachedGitCannotSelectCommands(t *testing.T) {
	t.Setenv("QUELL_ALLOW_GIT_FETCH", "1")
	for _, extra := range []string{"\tsshCommand = arbitrary-command\n", "\tfsmonitor = arbitrary-command\n", "[include]\n\tpath = outside\n"} {
		root := t.TempDir()
		source := "github.com/example/untrusted"
		dest := destPath(root, source)
		os.MkdirAll(filepath.Join(dest, ".git"), 0700)
		config := "[remote \"origin\"]\n url = https://github.com/example/untrusted.git\n[core]\n" + extra
		os.WriteFile(filepath.Join(dest, ".git/config"), []byte(config), 0600)
		if e := GetOne(root, Requirement{Source: source}); e == nil {
			t.Fatal("cache selected native execution configuration")
		}
	}
}

func TestRH2GitRequiresExplicitTrust(t *testing.T) {
	_, source := newFixtureRepo(t)
	t.Setenv("QUELL_ALLOW_GIT_FETCH", "")
	if e := GetOne(t.TempDir(), Requirement{Source: source}); e == nil {
		t.Fatal("untrusted manifest started native Git")
	}
}
