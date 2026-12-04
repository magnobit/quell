// Package processio bounds output retained from owned adapter subprocesses.
package processio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
)

var ErrOutputLimit = errors.New("adapter output limit exceeded")

type boundedBuffer struct {
	bytes.Buffer
	limit    int
	cancel   context.CancelFunc
	exceeded bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		b.exceeded = true
		b.cancel()
		return 0, ErrOutputLimit
	}
	return b.Buffer.Write(p)
}

// Capture preserves stdout/stderr separation; overflow terminates the owned
// process promptly rather than retaining unlimited warnings or result bytes.
func Capture(cmd *exec.Cmd, cancel context.CancelFunc) ([]byte, []byte, error) {
	out := &boundedBuffer{limit: 64 << 20, cancel: cancel}
	errout := &boundedBuffer{limit: 1 << 20, cancel: cancel}
	cmd.Stdout = out
	cmd.Stderr = errout
	err := cmd.Run()
	if out.exceeded || errout.exceeded {
		err = fmt.Errorf("%w (stdout 64 MiB, stderr 1 MiB)", ErrOutputLimit)
	}
	return out.Bytes(), errout.Bytes(), err
}
