package compile

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type checkpointCancellation struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (ctx *checkpointCancellation) Err() error {
	ctx.checks--
	if ctx.checks == 0 {
		ctx.cancel()
	}
	return ctx.Context.Err()
}

func TestCanceledCompilationDoesNotPopulateCache(t *testing.T) {
	cache := NewArtifactCache(1 << 20)
	src := strings.Repeat("H 0\n", 80) + "MEASURE\n"
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &checkpointCancellation{Context: parent, cancel: cancel, checks: 20}
	opts := CompileOptions{OptimizationLevel: "O3"}
	result, hit, stats, err := cache.Compile(ctx, src, Target("openqasm"), opts, false)
	if !errors.Is(err, context.Canceled) || result.Code != "" || hit || stats.Entries != 0 {
		t.Fatalf("canceled compile: result=%+v, hit=%v, stats=%+v, err=%v", result, hit, stats, err)
	}
	result, hit, stats, err = cache.Compile(context.Background(), src, Target("openqasm"), opts, false)
	if err != nil || hit || result.Code == "" || stats.Entries != 1 {
		t.Fatalf("replay: result=%+v, hit=%v, stats=%+v, err=%v", result, hit, stats, err)
	}
}
