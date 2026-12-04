package processio

import (
	"context"
	"testing"
)

func TestRH2OutputLimit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := &boundedBuffer{limit: 16, cancel: cancel}
	b.Write([]byte("safe"))
	if _, e := b.Write(make([]byte, 17)); e == nil || !b.exceeded || ctx.Err() == nil || b.Len() != 4 {
		t.Fatal("output limit did not cancel without retaining excess")
	}
}
