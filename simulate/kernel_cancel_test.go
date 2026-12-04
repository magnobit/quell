package simulate

import (
	"context"
	"errors"
	"testing"

	"github.com/magnobit/quell/internal/ir"
)

type cancelAtAmplitudeCheckpoint struct {
	context.Context
	cancel context.CancelFunc
	left   int
}

func (c *cancelAtAmplitudeCheckpoint) Err() error {
	c.left--
	if c.left == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestDenseControlledGateCancellation(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &cancelAtAmplitudeCheckpoint{Context: parent, cancel: cancel, left: 4}
	p := &ir.Program{NumQubits: 17, Ops: []ir.Op{{Kind: ir.OpCRY, Qubits: []int{0, 16}, Args: []float64{0.4}}}}
	sv, err := EvolveUnitaryContext(ctx, p)
	if sv != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("state=%v error=%v", sv, err)
	}
	replayed, err := EvolveUnitary(p)
	if err != nil || replayed.Amplitudes()[0] != 1 {
		t.Fatalf("replay error=%v", err)
	}
}
