package optimizer_test

import (
	"reflect"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optequiv"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/internal/topology"
)

func TestSABREEquivalenceAndConnectivity(t *testing.T) {
	circ, err := parser.Parse("H 0\nCNOT 0 3\nRY 0.43 2\nCRZ 0.22 3 4\nSWAP 0 4\nCNOT 0 1\n")
	if err != nil {
		t.Fatal(err)
	}
	p := ir.Lower(circ)
	m := topology.Linear(5)
	got, err := optimizer.RouteSABRE(p, m, 41)
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := optimizer.RouteSABRE(p, m, 41)
	if err != nil || !reflect.DeepEqual(got, repeat) {
		t.Fatal("same seed changed routing")
	}
	for _, op := range got.Program.Ops {
		if len(op.Qubits) == 2 && !m.Connected(op.Qubits[0], op.Qubits[1]) {
			t.Fatalf("nonlocal op: %+v", op)
		}
	}
	// Undo the final permutation using swaps after the routed unitary.
	inverse := append([]int(nil), got.FinalLayout...)
	for q := range inverse {
		for inverse[q] != q {
			other := inverse[q]
			got.Program.Ops = append(got.Program.Ops, ir.Op{Kind: ir.OpSWAP, Qubits: []int{other, inverse[other]}})
			inverse[q], inverse[other] = inverse[other], inverse[q]
		}
	}
	ev := optequiv.Compare(p, got.Program, optequiv.Options{})
	if ev.Status != optequiv.StatusEquivalent {
		t.Fatalf("%+v", ev)
	}
	if _, err := optimizer.RouteSABRE(p, topology.New("islands", [][2]int{{0, 1}, {2, 3}}), 41); err == nil {
		t.Fatal("disconnected gate was accepted")
	}
}

func TestSABRETopologyFixtures(t *testing.T) {
	profiles := []*topology.CouplingMap{
		topology.New("ring", [][2]int{{0, 1}, {1, 2}, {2, 3}, {3, 4}, {4, 0}}),
		topology.New("grid", [][2]int{{0, 1}, {1, 2}, {3, 4}, {4, 5}, {0, 3}, {1, 4}, {2, 5}}),
		topology.HeavyHexToy(), topology.FullyConnected(5),
	}
	for _, profile := range profiles {
		t.Run(profile.Name, func(t *testing.T) {
			n := 5
			if profile.Name == "grid" {
				n = 6
			}
			if profile.Name == "heavyhex-toy" {
				n = 12
			}
			p := &ir.Program{NumQubits: n, Ops: []ir.Op{
				{Kind: ir.OpCNOT, Qubits: []int{0, n - 1}},
				{Kind: ir.OpCNOT, Qubits: []int{0, 2}},
			}}
			result, err := optimizer.RouteSABRE(p, profile, 4)
			if err != nil {
				t.Fatal(err)
			}
			for _, op := range result.Program.Ops {
				if !profile.Connected(op.Qubits[0], op.Qubits[1]) {
					t.Fatalf("non-local instruction: %+v", op)
				}
			}
			if profile.Name == "fully-connected-5" && result.Swaps != 0 {
				t.Fatal("complete graph inserted swaps")
			}
		})
	}
}
