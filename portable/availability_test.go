package portable

import (
	"context"
	"errors"
	"os/exec"
	"testing"
)

func TestExternalAvailabilityClassification(t *testing.T) {
	for _, err := range []error{exec.ErrNotFound, errors.New("ModuleNotFoundError: cudaq"), errors.New("ImportError: missing core"), errors.New("CUDA driver unavailable")} {
		if !ExternalUnavailable(err) {
			t.Fatalf("missing dependency/hardware: %v", err)
		}
	}
	for _, err := range []error{nil, context.Canceled, context.DeadlineExceeded, errors.New("invalid JSON response"), errors.New("kernel compilation failed"), errors.New("Bell support mismatch")} {
		if ExternalUnavailable(err) {
			t.Fatalf("software failure concealed as external: %v", err)
		}
	}
}
