package simulate

import (
	"context"
	"errors"
	"maps"
	"math/rand"
	"testing"
)

func TestSamplingStrategiesShareExactSeededDraws(t *testing.T) {
	state := New(6)
	for i := 0; i < 6; i++ {
		state.RY(i, float64(i+1)/7)
	}
	linear, e := state.SampleContextStrategy(context.Background(), 10000, rand.New(rand.NewSource(42)), "linear")
	if e != nil {
		t.Fatal(e)
	}
	cdf, e := state.SampleContextStrategy(context.Background(), 10000, rand.New(rand.NewSource(42)), "cdf")
	if e != nil || !maps.Equal(linear, cdf) {
		t.Fatal("sampling changed seeds/distribution", e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = state.SampleContextStrategy(ctx, 0, rand.New(rand.NewSource(42)), "cdf"); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e = state.SampleContextStrategy(context.Background(), 100, rand.New(rand.NewSource(42)), "alias"); e == nil {
		t.Fatal("unimplemented sampler accepted")
	}
}
