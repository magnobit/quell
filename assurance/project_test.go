package assurance

import (
	"context"
	"github.com/magnobit/quell/pkgmgr"
	"github.com/magnobit/quell/portable"
	"os"
	"path/filepath"
	"testing"
)

func projectFixture(t *testing.T) ProjectSnapshot {
	t.Helper()
	root := t.TempDir()
	packageRoot := filepath.Join(root, ".quell", "pkg", "example.test", "org", "gates")
	if e := os.MkdirAll(packageRoot, 0700); e != nil {
		t.Fatal(e)
	}
	body := "H 0\nCNOT 0 1\n"
	if e := os.WriteFile(filepath.Join(packageRoot, "bell.quell"), []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
	hash, e := pkgmgr.HashTree(packageRoot)
	if e != nil {
		t.Fatal(e)
	}
	manifest := &pkgmgr.Manifest{Schema: 1, Language: "0.10.0", Require: []pkgmgr.Requirement{{Source: "example.test/org/gates", Version: "v1.0.0"}}}
	if e = pkgmgr.SaveManifest(root, manifest); e != nil {
		t.Fatal(e)
	}
	if e = pkgmgr.SaveLock(root, &pkgmgr.Lock{Schema: 1, Require: []pkgmgr.LockEntry{{Source: "example.test/org/gates", Version: "v1.0.0", SHA256: hash}}}); e != nil {
		t.Fatal(e)
	}
	m, _ := os.ReadFile(filepath.Join(root, pkgmgr.ManifestFile))
	l, _ := os.ReadFile(filepath.Join(root, pkgmgr.LockFile))
	return ProjectSnapshot{Entry: "main.quell", Files: map[string]string{"main.quell": "import \"example.test/org/gates/bell.quell\"\nMEASURE\n", pkgmgr.ManifestFile: string(m), pkgmgr.LockFile: string(l), ".quell/pkg/example.test/org/gates/bell.quell": body}}
}
func TestProjectLockRestoresClosedPackageSnapshot(t *testing.T) {
	snapshot := projectFixture(t)
	lock, e := LockProject(context.Background(), snapshot, portable.Target{Engine: "local-statevector", Seed: 42, Shots: 256})
	if e != nil {
		t.Fatal(e)
	}
	replay, e := ReplayExperiment(context.Background(), *lock)
	if e != nil || replay.Status != Tested || len(lock.Project.Packages) != 1 {
		t.Fatal(replay, e)
	}
	t.Logf("closed project files %d package hash %s", len(lock.Project.FileHashes), lock.Project.Packages[0].SHA256)
	snapshot.Files[".quell/pkg/example.test/org/gates/bell.quell"] = "X 0\n"
	if _, e = LockProject(context.Background(), snapshot, portable.Target{}); e == nil {
		t.Fatal("corrupt package checksum accepted")
	}
}
func TestProjectSnapshotRejectsEscapesMissingAndCycles(t *testing.T) {
	for _, tc := range []string{"escape", "missing", "case-collision", "cycle", "wrong-lock", "oversized"} {
		t.Run(tc, func(t *testing.T) {
			s := projectFixture(t)
			switch tc {
			case "escape":
				s.Files["../outside.quell"] = "H 0"
			case "missing":
				delete(s.Files, ".quell/pkg/example.test/org/gates/bell.quell")
			case "case-collision":
				s.Files["MAIN.quell"] = "X 0"
			case "cycle":
				s.Files["main.quell"] = "import \"./main.quell\"\n"
			case "wrong-lock":
				s.Files[pkgmgr.LockFile] = "schema: 1\nrequire: []\n"
			case "oversized":
				s.Files["huge.quell"] = string(make([]byte, 65537))
			}
			if _, e := LockProject(context.Background(), s, portable.Target{}); e == nil {
				t.Fatal("invalid closed snapshot accepted")
			}
		})
	}
}
