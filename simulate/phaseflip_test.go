// Copyright 2026 Magnobit, Inc. All rights reserved.

package simulate

import (
	"testing"

	"github.com/magnobit/quell/internal/ir"
)

func TestPhaseFlipIsATrajectory(t *testing.T) {
	p := &ir.Program{NumQubits: 1, Ops: []ir.Op{
		{Kind: ir.OpH, Qubits: []int{0}},
		{Kind: ir.OpH, Qubits: []int{0}},
		{Kind: ir.OpMEASURE, Qubits: []int{0}},
	}}
	res, err := RunProgramOpts(p, Options{Shots: 20, Seed: 3, Noise: NoiseModel{PhaseFlip: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Counts["1"] != 20 {
		t.Fatalf("phase flip between Hadamards should act as X, got %+v", res.Counts)
	}
	if res.Seed != 3 || res.SeedGenerated {
		t.Fatalf("seed %+v", res)
	}
}
