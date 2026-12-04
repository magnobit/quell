package optimizer_test

import (
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optequiv"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/internal/topology"
	"testing"
)

func TestDirectedRoutingEquivalence(t *testing.T) {
	p := &ir.Program{NumQubits: 4, Ops: []ir.Op{
		{Kind: ir.OpH, Qubits: []int{3}},
		{Kind: ir.OpCNOT, Qubits: []int{3, 0}},
		{Kind: ir.OpCZ, Qubits: []int{0, 2}},
		{Kind: ir.OpSWAP, Qubits: []int{2, 3}},
	}}
	ring := topology.New("ring", [][2]int{{0, 1}, {1, 2}, {2, 3}, {3, 0}})
	for _, m := range []*topology.CouplingMap{topology.Linear(4), ring} {
		for _, method := range []string{"shortest", "lookahead", "sabre"} {
			got, report, err := optimizer.RouteForTarget(p, optimizer.TargetProfile{Coupling: m, DirectedEdges: m.Edges, Native: []string{"RZ", "SX", "CNOT"}}, method, 17)
			if err != nil {
				t.Fatal(method, err)
			}
			for _, op := range got.Ops {
				if op.Kind == ir.OpCNOT && !containsEdge(m.Edges, [2]int{op.Qubits[0], op.Qubits[1]}) {
					t.Fatalf("illegal direction: %+v", op)
				}
			}
			layout := append([]int(nil), report.FinalLayout...)
			for logical := range layout {
				for layout[logical] != logical {
					other := layout[logical]
					got.Ops = append(got.Ops, ir.Op{Kind: ir.OpSWAP, Qubits: []int{other, layout[other]}})
					layout[logical], layout[other] = layout[other], layout[logical]
				}
			}
			if ev := optequiv.Compare(p, got, optequiv.Options{}); ev.Status != optequiv.StatusEquivalent {
				t.Fatalf("%s %+v", method, ev)
			}
		}
	}
}

func containsEdge(edges [][2]int, pair [2]int) bool {
	for _, edge := range edges {
		if edge == pair {
			return true
		}
	}
	return false
}
