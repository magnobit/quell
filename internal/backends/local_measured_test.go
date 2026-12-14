// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"testing"

	"github.com/magnobit/quell/internal/config"
)

// The simulator fallbacks report the classical register, like a QPU: X on
// qubit 0 measured into c[1] is "10", not the qubit-state key "01".
func TestFallbackCountsAreClassicalBits(t *testing.T) {
	src := "X 0\nMEASURE 0 -> c[1]\n"
	counts, err := localMeasuredCounts(src, 50)
	if err != nil {
		t.Fatal(err)
	}
	if counts["10"] != 50 {
		t.Fatalf("counts = %v, want 10:50", counts)
	}
	res, err := RunIntel(&config.IntelConfig{Shots: 50, Extra: map[string]string{"quell_source": src}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Counts["10"] != 50 {
		t.Fatalf("intel fallback counts = %v, want 10:50", res.Counts)
	}
}
