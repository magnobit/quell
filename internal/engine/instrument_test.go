package engine

import (
	"context"
	"errors"
	"github.com/magnobit/quell/internal/ir"
	"testing"
)

func TestInstrumentPreflight(t *testing.T) {
	for _, p := range []*ir.Program{nil, {NumQubits: 3}, {NumQubits: 1, NoiseReadout: .2}} {
		if _, e := DensityInstrument(context.Background(), p, 1); e == nil {
			t.Fatal("unsupported instrument accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := DensityInstrument(ctx, &ir.Program{NumQubits: 1}, 1); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
