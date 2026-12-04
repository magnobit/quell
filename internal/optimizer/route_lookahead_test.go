// Copyright 2026 Magnobit, Inc. All rights reserved.

package optimizer

import (
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/topology"
)

func TestLookaheadIsDeterministicAndConnected(t *testing.T) {
	m := topology.Linear(5)
	p := &ir.Program{NumQubits: 5, Ops: []ir.Op{
		{Kind: ir.OpCNOT, Qubits: []int{0, 3}},
		{Kind: ir.OpCNOT, Qubits: []int{0, 1}},
	}}
	a, notesA := RouteLookahead(p, m)
	b, _ := RouteLookahead(p, m)
	if len(a.Ops) != len(b.Ops) {
		t.Fatalf("lookahead was not deterministic")
	}
	swaps := 0
	for _, op := range a.Ops {
		if op.Kind == ir.OpSWAP {
			swaps++
			if !m.Connected(op.Qubits[0], op.Qubits[1]) {
				t.Fatalf("SWAP %v is off the line", op.Qubits)
			}
		}
		if op.Kind == ir.OpCNOT && !m.Connected(op.Qubits[0], op.Qubits[1]) {
			t.Fatalf("CNOT %v is not on an edge", op.Qubits)
		}
	}
	if swaps == 0 {
		t.Fatal("CNOT 0 3 on a line requires a SWAP")
	}
	basic, _ := routeToCoupling(p, m)
	basicSwaps := 0
	for _, op := range basic.Ops {
		if op.Kind == ir.OpSWAP {
			basicSwaps++
		}
	}
	if len(notesA) == 0 {
		t.Fatal("missing routing note")
	}
	t.Logf("lookahead swaps %d, basic swaps %d", swaps, basicSwaps)
}
