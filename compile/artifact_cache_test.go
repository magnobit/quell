package compile

import (
	"context"
	"sync"
	"testing"
)

func TestArtifactCacheKeysAndIsolation(t *testing.T) {
	cache := NewArtifactCache(1 << 20)
	src := "H 0\nCNOT 3 0\nMEASURE\n"
	opt := CompileOptions{Device: "directed-ring-5", OptimizationLevel: "O2", Routing: "sabre", RoutingSeed: 7}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			result, _, _, err := cache.Compile(context.Background(), src, OpenQASM, opt, false)
			if err != nil {
				t.Error(err)
				return
			}
			result.Routing.FinalLayout[0] = 99
		})
	}
	wg.Wait()
	got, hit, stats, err := cache.Compile(context.Background(), src, OpenQASM, opt, false)
	if err != nil || !hit || stats.Misses != 1 || got.Routing.FinalLayout[0] == 99 {
		t.Fatalf("%+v %+v %v", got, stats, err)
	}
	opt.RoutingSeed++
	if _, hit, _, err := cache.Compile(context.Background(), src, OpenQASM, opt, false); err != nil || hit {
		t.Fatalf("changed seed: %v %v", hit, err)
	}
	opt.Device = "directed-linear-5"
	if _, hit, _, err := cache.Compile(context.Background(), src, OpenQASM, opt, false); err != nil || hit {
		t.Fatalf("changed profile: %v %v", hit, err)
	}
}
