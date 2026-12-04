// Copyright 2026 Magnobit, Inc. All rights reserved.

package simulate

import (
	"testing"

	"github.com/magnobit/quell/internal/ir"
)

func TestSeedIsRecorded(t *testing.T) {
	p := &ir.Program{NumQubits: 1, Ops: []ir.Op{
		{Kind: ir.OpH, Qubits: []int{0}},
		{Kind: ir.OpMEASURE, Qubits: []int{0}},
	}}
	a, err := RunProgramOpts(p, Options{Shots: 32, Seed: 9})
	if err != nil {
		t.Fatal(err)
	}
	b, err := RunProgramOpts(p, Options{Shots: 32, Seed: 9})
	if err != nil {
		t.Fatal(err)
	}
	if a.Seed != 9 || a.SeedGenerated || b.Seed != 9 {
		t.Fatalf("supplied seed not kept: %+v %+v", a.Seed, b.Seed)
	}
	if a.Counts["0"]+a.Counts["1"] != 32 {
		t.Fatalf("counts %+v", a.Counts)
	}
	for bits, n := range a.Counts {
		if b.Counts[bits] != n {
			t.Fatalf("same seed diverged: %v vs %v", a.Counts, b.Counts)
		}
	}
	gen, err := RunProgramOpts(p, Options{Shots: 8, Seed: 0})
	if err != nil {
		t.Fatal(err)
	}
	if gen.Seed == 0 || !gen.SeedGenerated {
		t.Fatalf("generated seed missing: %+v", gen)
	}
}
