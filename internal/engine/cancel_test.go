package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestManagedPythonCancellation(t *testing.T) {
	if _, err := exec.LookPath("python"); err != nil {
		if _, err := exec.LookPath("python3"); err != nil {
			t.Skip("no Python interpreter")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	folder := t.TempDir()
	ready := filepath.Join(folder, "ready")
	done := filepath.Join(folder, "done")
	script := "import pathlib, sys, time\np = pathlib.Path(sys.stdin.read())\n(p / 'ready').touch()\ntime.sleep(10)\n(p / 'done').touch()"
	result := make(chan error, 1)
	go func() { _, err := pythonStdin(ctx, script, []byte(folder)); result <- err }()
	startup := time.NewTimer(8 * time.Second)
	defer startup.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-result:
			t.Fatalf("process exited before cancellation: %v", err)
		case <-startup.C:
			t.Fatal("Python did not start")
		case <-ticker.C:
			if _, err := os.Stat(ready); err != nil {
				continue
			}
			cancel()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("error=%v", err)
				}
				if _, err := os.Stat(done); !os.IsNotExist(err) {
					t.Fatalf("script wrote completion marker: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("managed Python did not exit promptly")
			}
			return
		}
	}
}
