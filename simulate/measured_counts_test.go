package simulate_test

import (
	"context"
	"testing"

	"github.com/magnobit/quell/simulate"
)

// X on qubit 0, measured into classical bit 2: hardware reports "100"
// (bit 2 set); the qubit view reports "001".
func TestMeasuredCountsFollowDestinations(t *testing.T) {
	src := "X 0\nMEASURE 0 -> c[2]\nMEASURE 1 -> c[1]\nMEASURE 2 -> c[0]\n"
	res, err := simulate.RunContextOpts(context.Background(), src, simulate.Options{Shots: 20, CaptureClassical: true, Seed: 3})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.MeasuredCounts(); got["100"] != 20 || len(got) != 1 {
		t.Fatalf("measured counts %v", got)
	}
	if res.Counts["001"] != 20 {
		t.Fatalf("qubit counts %v", res.Counts)
	}
	plain, err := simulate.RunContextOpts(context.Background(), "X 0\nMEASURE\n", simulate.Options{Shots: 5, Seed: 3})
	if err != nil {
		t.Fatal(err)
	}
	if got := plain.MeasuredCounts(); got["1"] != 5 {
		t.Fatalf("fallback %v", got)
	}
}
