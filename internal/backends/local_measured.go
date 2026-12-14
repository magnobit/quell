// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"context"

	"github.com/magnobit/quell/simulate"
)

// localMeasuredCounts runs a local-simulator fallback and returns counts keyed
// by classical bit, as a QPU reports them. simulate.Run's Counts are keyed by
// final qubit state instead, which is wrong for any circuit that measures a
// qubit into another bit (q[0] -> c[1]), reuses an ancilla, or branches on a
// measurement.
func localMeasuredCounts(src string, shots int) (map[string]int, error) {
	res, err := simulate.RunContextOpts(context.Background(), src, simulate.Options{Shots: shots, CaptureClassical: true, TerminalSampling: true})
	if err != nil {
		return nil, err
	}
	return res.MeasuredCounts(), nil
}
