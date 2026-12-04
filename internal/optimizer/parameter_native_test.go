package optimizer_test

import (
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optequiv"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/internal/topology"
	"testing"
)

func TestParameterizedNativeLowering(t *testing.T) {
	graph := topology.Linear(2)
	for _, kind := range []ir.OpKind{ir.OpRX, ir.OpRY, ir.OpP, ir.OpU, ir.OpCRX, ir.OpCRY, ir.OpCRZ} {
		q := []int{0}
		args := []float64{.71}
		if kind == ir.OpU {
			args = []float64{.71, -.3, .8}
		}
		if kind == ir.OpCRX || kind == ir.OpCRY || kind == ir.OpCRZ {
			q = []int{1, 0}
		}
		p := &ir.Program{NumQubits: 2, Ops: []ir.Op{{Kind: ir.OpH, Qubits: []int{1}}, {Kind: ir.OpRY, Qubits: []int{0}, Args: []float64{.3}}, {Kind: kind, Qubits: q, Args: args}, {Kind: ir.OpH, Qubits: []int{0}}}}
		for _, method := range []string{"shortest", "lookahead", "sabre"} {
			out, _, err := optimizer.RouteForTarget(p, optimizer.TargetProfile{Coupling: graph, DirectedEdges: graph.Edges, Native: []string{"RZ", "SX", "CNOT"}}, method, 42)
			if err != nil {
				t.Fatalf("%s/%s: %v", kind, method, err)
			}
			for _, op := range out.Ops {
				if op.Kind != ir.OpRZ && op.Kind != ir.OpSX && op.Kind != ir.OpCNOT {
					t.Fatalf("non-native operation %s", op.Kind)
				}
				if op.Kind == ir.OpCNOT && !containsEdge(graph.Edges, [2]int{op.Qubits[0], op.Qubits[1]}) {
					t.Fatal("illegal edge")
				}
			}
			evidence := optequiv.Compare(p, out, optequiv.Options{})
			if evidence.Status != optequiv.StatusEquivalent {
				t.Fatalf("%s/%s: %+v", kind, method, evidence)
			}
		}
	}
}
