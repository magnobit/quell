package optimizer

import (
	"context"
	"fmt"
	"time"

	"github.com/magnobit/quell/internal/ir"
)

// routeDynamicContext restores the logical layout at every classical boundary.
// Each unitary segment uses the existing router and native lowering. This
// deliberately trades extra SWAPs for stable measurement and branch semantics.
func routeDynamicContext(ctx context.Context, p *ir.Program, tp TargetProfile, method string, seed int64) (*ir.Program, *RoutingReport, error) {
	if len(tp.DirectedEdges) > 0 {
		return nil, nil, fmt.Errorf("dynamic routing currently requires undirected connectivity")
	}
	native := nativeSet(tp.Native)
	if !native[ir.OpCNOT] {
		return nil, nil, fmt.Errorf("dynamic layout restoration requires native CNOT")
	}
	started := time.Now()
	static := tp
	static.Dynamic = false
	var out []ir.Op
	var pending []ir.Op
	swaps := 0
	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		segment := *p
		segment.Ops = pending
		routed, report, err := RouteForTargetContext(ctx, &segment, static, method, seed)
		if err != nil {
			return err
		}
		out = append(out, routed.Ops...)
		swaps += report.Swaps
		layout := append([]int(nil), report.FinalLayout...)
		emitSwap := func(a, b int) {
			out = append(out, ir.Op{Kind: ir.OpCNOT, Qubits: []int{a, b}}, ir.Op{Kind: ir.OpCNOT, Qubits: []int{b, a}}, ir.Op{Kind: ir.OpCNOT, Qubits: []int{a, b}})
			swaps++
		}
		for logical := range layout {
			for layout[logical] != logical {
				if err := ctx.Err(); err != nil {
					return err
				}
				a, b := layout[logical], layout[layout[logical]]
				path := tp.Coupling.Within(p.NumQubits).ShortestPath(a, b)
				if len(path) < 2 {
					return fmt.Errorf("cannot restore dynamic layout between %d and %d", a, b)
				}
				for i := 0; i < len(path)-1; i++ {
					emitSwap(path[i], path[i+1])
				}
				for i := len(path) - 3; i >= 0; i-- {
					emitSwap(path[i], path[i+1])
				}
				other := layout[logical]
				layout[logical], layout[other] = layout[other], layout[logical]
			}
		}
		pending = nil
		return nil
	}
	for _, op := range p.Ops {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		switch op.Kind {
		case ir.OpMEASURE, ir.OpRESET, ir.OpBARRIER:
			if err := flush(); err != nil {
				return nil, nil, err
			}
			out = append(out, op)
		case ir.OpIF:
			if err := flush(); err != nil {
				return nil, nil, err
			}
			routeBody := func(body []ir.Op) ([]ir.Op, error) {
				if len(body) == 0 {
					return nil, nil
				}
				for _, child := range body {
					if child.Kind == ir.OpIF || child.Kind == ir.OpMEASURE || child.Kind == ir.OpRESET || child.Kind == ir.OpWHILE || child.Kind == ir.OpSWITCH || child.Kind == ir.OpPAR {
						return nil, fmt.Errorf("dynamic branch supports ordinary gates only")
					}
				}
				segment := *p
				segment.Ops = append(append([]ir.Op(nil), body...), ir.Op{Kind: ir.OpBARRIER})
				result, report, err := routeDynamicContext(ctx, &segment, tp, method, seed)
				if err != nil {
					return nil, err
				}
				swaps += report.Swaps
				return result.Ops[:len(result.Ops)-1], nil
			}
			var err error
			if op.Body != nil {
				op.Then = []ir.Op{*op.Body}
				op.Body = nil
			}
			op.Then, err = routeBody(op.Then)
			if err != nil {
				return nil, nil, err
			}
			op.Else, err = routeBody(op.Else)
			if err != nil {
				return nil, nil, err
			}
			out = append(out, op)
		case ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT, ir.OpPAR:
			return nil, nil, fmt.Errorf("dynamic routing does not support %s", op.Kind)
		default:
			pending = append(pending, op)
		}
	}
	if err := flush(); err != nil {
		return nil, nil, err
	}
	result := *p
	result.Ops = out
	layout := make([]int, p.NumQubits)
	for i := range layout {
		layout[i] = i
	}
	return &result, &RoutingReport{Method: method, Seed: seed, Swaps: swaps, FinalLayout: layout, DurationNS: time.Since(started).Nanoseconds(), Depth: DepthLayers(&result)}, ctx.Err()
}
