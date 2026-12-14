package optimizer

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/magnobit/quell/internal/ir"
)

type RoutingReport struct {
	DurationNS  int64  `json:"duration_ns"`
	Method      string `json:"method"`
	Seed        int64  `json:"seed"`
	Swaps       int    `json:"inserted_swaps"`
	Depth       int    `json:"depth"`
	FinalLayout []int  `json:"logical_to_physical"`
}

func RouteForTarget(p *ir.Program, tp TargetProfile, method string, seed int64) (*ir.Program, *RoutingReport, error) {
	return RouteForTargetContext(context.Background(), p, tp, method, seed)
}

func RouteForTargetContext(ctx context.Context, p *ir.Program, tp TargetProfile, method string, seed int64) (*ir.Program, *RoutingReport, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	started := time.Now()
	switch method {
	case "shortest", "lookahead", "sabre":
	default:
		return nil, nil, fmt.Errorf("unknown routing method %q", method)
	}
	if p == nil || tp.Coupling == nil || len(p.Ops) > 10000 || p.NumQubits > 128 || (tp.MaxQubits > 0 && p.NumQubits > tp.MaxQubits) {
		return nil, nil, fmt.Errorf("routing requires a coupling map and a circuit within device capacity (128 qubits and 10000 operations maximum)")
	}
	if tp.Dynamic {
		for i, op := range p.Ops {
			if op.Kind == ir.OpRESET || op.Kind == ir.OpIF || op.Kind == ir.OpMEASURE && i != len(p.Ops)-1 {
				return routeDynamicContext(ctx, p, tp, method, seed)
			}
		}
	}
	var gates, measurements []ir.Op
	logicalSwaps := 0
	for _, op := range p.Ops {
		switch op.Kind {
		case ir.OpMEASURE:
			measurements = append(measurements, op)
			continue
		case ir.OpRESET, ir.OpIF, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT, ir.OpPAR, ir.OpBARRIER:
			return nil, nil, fmt.Errorf("routing does not support %s", op.Kind)
		}
		if len(measurements) > 0 {
			return nil, nil, fmt.Errorf("routing requires terminal measurements")
		}
		for _, q := range op.Qubits {
			if q < 0 || q >= p.NumQubits {
				return nil, nil, fmt.Errorf("invalid qubit %d", q)
			}
		}
		if len(op.Qubits) > 2 {
			return nil, nil, fmt.Errorf("decompose %s before routing", op.Kind)
		}
		if len(op.Qubits) == 2 && op.Qubits[0] == op.Qubits[1] {
			return nil, nil, fmt.Errorf("duplicate operands for %s", op.Kind)
		}
		if op.Kind == ir.OpSWAP {
			logicalSwaps++
		}
		gates = append(gates, op)
	}
	// Restrict paths to the allocated register, even if the device is larger.
	tp.Coupling = tp.Coupling.Within(p.NumQubits)
	for _, op := range gates {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if len(op.Qubits) == 2 && tp.Coupling.ShortestPath(op.Qubits[0], op.Qubits[1]) == nil {
			return nil, nil, fmt.Errorf("disconnected operands for %s %v", op.Kind, op.Qubits)
		}
	}
	var out *ir.Program
	var layout []int
	switch method {
	case "shortest":
		out, _, layout = routeToCouplingLayoutContext(ctx, withOps(p, gates), tp.Coupling)
	case "lookahead":
		var notes []string
		out, notes, layout = routeLookaheadLayoutContext(ctx, withOps(p, gates), tp.Coupling)
		for _, note := range notes {
			if strings.Contains(note, "stopped after") {
				return nil, nil, fmt.Errorf("%s", note)
			}
		}
	case "sabre":
		result, err := RouteSABREContext(ctx, withOps(p, gates), tp.Coupling, seed)
		if err != nil {
			return nil, nil, err
		}
		out, layout = result.Program, result.FinalLayout
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if len(out.Ops) < len(gates) {
		return nil, nil, fmt.Errorf("routing did not finish")
	}
	swaps := -logicalSwaps
	for _, op := range out.Ops {
		if op.Kind == ir.OpSWAP {
			swaps++
		}
		if len(op.Qubits) == 2 && !tp.Coupling.Connected(op.Qubits[0], op.Qubits[1]) {
			return nil, nil, fmt.Errorf("routing left a nonlocal %s %v", op.Kind, op.Qubits)
		}
	}
	native := nativeSet(tp.Native)
	directed := make(map[[2]int]bool, len(tp.DirectedEdges))
	for _, edge := range tp.DirectedEdges {
		directed[edge] = true
	}
	if len(directed) > 0 && (!native[ir.OpCNOT] || native[ir.OpSWAP] || native[ir.OpCZ]) {
		return nil, nil, fmt.Errorf("directed routing requires a CNOT basis with decomposed SWAP and CZ")
	}
	var lowered []ir.Op
	var lower func(ir.Op) error
	lower = func(op ir.Op) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		q := op.Qubits
		if len(directed) > 0 && len(q) == 2 && op.Kind != ir.OpCNOT && op.Kind != ir.OpSWAP && op.Kind != ir.OpCZ && op.Kind != ir.OpCRX && op.Kind != ir.OpCRY && op.Kind != ir.OpCRZ {
			return fmt.Errorf("directed native lowering does not support %s", op.Kind)
		}
		if len(directed) > 0 && op.Kind == ir.OpCNOT && !directed[[2]int{q[0], q[1]}] {
			if !directed[[2]int{q[1], q[0]}] {
				return fmt.Errorf("no native CNOT direction on %v", q)
			}
			for _, i := range q {
				if err := lower(ir.Op{Kind: ir.OpH, Qubits: []int{i}}); err != nil {
					return err
				}
			}
			if err := lower(ir.Op{Kind: ir.OpCNOT, Qubits: []int{q[1], q[0]}}); err != nil {
				return err
			}
			for _, i := range q {
				if err := lower(ir.Op{Kind: ir.OpH, Qubits: []int{i}}); err != nil {
					return err
				}
			}
			return nil
		}
		if len(native) == 0 || native[op.Kind] {
			lowered = append(lowered, op)
			return nil
		}
		var seq []ir.Op
		h := func(q int) ir.Op { return ir.Op{Kind: ir.OpH, Qubits: []int{q}} }
		cx := func(a, b int) ir.Op { return ir.Op{Kind: ir.OpCNOT, Qubits: []int{a, b}} }
		switch op.Kind {
		case ir.OpRX:
			if native[ir.OpRZ] && (native[ir.OpH] || native[ir.OpSX]) {
				seq = []ir.Op{h(q[0]), {Kind: ir.OpRZ, Qubits: q, Args: op.Args}, h(q[0])}
			}
		case ir.OpRY:
			if native[ir.OpRZ] && (native[ir.OpH] || native[ir.OpSX]) {
				seq = []ir.Op{{Kind: ir.OpRZ, Qubits: q, Args: []float64{-math.Pi / 2}}, h(q[0]), {Kind: ir.OpRZ, Qubits: q, Args: op.Args}, h(q[0]), {Kind: ir.OpRZ, Qubits: q, Args: []float64{math.Pi / 2}}}
			}
		case ir.OpP:
			if native[ir.OpRZ] {
				seq = []ir.Op{{Kind: ir.OpRZ, Qubits: q, Args: op.Args}}
			}
		case ir.OpU:
			if len(op.Args) == 3 && native[ir.OpRZ] && (native[ir.OpH] || native[ir.OpSX]) {
				seq = []ir.Op{{Kind: ir.OpRZ, Qubits: q, Args: []float64{op.Args[2]}}, {Kind: ir.OpRY, Qubits: q, Args: []float64{op.Args[0]}}, {Kind: ir.OpRZ, Qubits: q, Args: []float64{op.Args[1]}}}
			}
		case ir.OpCRX:
			if len(op.Args) == 1 {
				seq = []ir.Op{h(q[1]), {Kind: ir.OpCRZ, Qubits: q, Args: op.Args}, h(q[1])}
			}
		case ir.OpCRY, ir.OpCRZ:
			if len(op.Args) == 1 {
				kind := ir.OpRY
				if op.Kind == ir.OpCRZ {
					kind = ir.OpRZ
				}
				seq = []ir.Op{{Kind: kind, Qubits: []int{q[1]}, Args: []float64{op.Args[0] / 2}}, cx(q[0], q[1]), {Kind: kind, Qubits: []int{q[1]}, Args: []float64{-op.Args[0] / 2}}, cx(q[0], q[1])}
			}
		case ir.OpH:
			if native[ir.OpRZ] && native[ir.OpSX] {
				z := ir.Op{Kind: ir.OpRZ, Qubits: q, Args: []float64{math.Pi / 2}}
				seq = []ir.Op{z, {Kind: ir.OpSX, Qubits: q}, z}
			}
		case ir.OpX:
			switch {
			case native[ir.OpSX]:
				sx := ir.Op{Kind: ir.OpSX, Qubits: q}
				seq = []ir.Op{sx, sx}
			case native[ir.OpH] && native[ir.OpRZ]:
				seq = []ir.Op{h(q[0]), {Kind: ir.OpRZ, Qubits: q, Args: []float64{math.Pi}}, h(q[0])}
			}
		case ir.OpZ, ir.OpS, ir.OpSDG, ir.OpT, ir.OpTDG:
			if native[ir.OpRZ] {
				var angle float64
				switch op.Kind {
				case ir.OpZ:
					angle = math.Pi
				case ir.OpS:
					angle = math.Pi / 2
				case ir.OpSDG:
					angle = -math.Pi / 2
				case ir.OpT:
					angle = math.Pi / 4
				case ir.OpTDG:
					angle = -math.Pi / 4
				}
				seq = []ir.Op{{Kind: ir.OpRZ, Qubits: q, Args: []float64{angle}}}
			}
		case ir.OpSWAP:
			seq = []ir.Op{cx(q[0], q[1]), cx(q[1], q[0]), cx(q[0], q[1])}
		case ir.OpCNOT:
			if native[ir.OpCZ] {
				seq = []ir.Op{h(q[1]), {Kind: ir.OpCZ, Qubits: q}, h(q[1])}
			}
		case ir.OpCZ:
			if native[ir.OpCNOT] {
				seq = []ir.Op{h(q[1]), cx(q[0], q[1]), h(q[1])}
			}
		}
		if len(seq) == 0 {
			return fmt.Errorf("device native basis cannot represent %s", op.Kind)
		}
		for _, gate := range seq {
			if err := lower(gate); err != nil {
				return err
			}
		}
		return nil
	}
	for _, op := range out.Ops {
		if err := lower(op); err != nil {
			return nil, nil, err
		}
	}
	for _, op := range measurements {
		logical := op.Qubits
		if len(logical) == 0 {
			logical = make([]int, len(layout))
			for q := range logical {
				logical[q] = q
			}
		}
		op.Qubits = remapQ(logical, layout)
		targets := append([]int(nil), logical...)
		copy(targets, op.MeasTargets)
		op.MeasTargets = targets
		for i, q := range logical {
			// Classical destinations are not remapped and may exceed the
			// qubit count (one ancilla measured into many bits).
			if q < 0 || q >= len(layout) || targets[i] < 0 || targets[i] >= max(len(layout), p.ClassicalWidth()) {
				return nil, nil, fmt.Errorf("invalid routed measurement operand or destination")
			}
		}
		lowered = append(lowered, op)
	}
	out = withOps(out, lowered)
	return out, &RoutingReport{DurationNS: time.Since(started).Nanoseconds(), Method: method, Seed: seed, Swaps: swaps, Depth: DepthLayers(out), FinalLayout: layout}, nil
}

func routablePair(op ir.Op) bool {
	switch op.Kind {
	case ir.OpCNOT, ir.OpCZ, ir.OpSWAP, ir.OpCRX, ir.OpCRY, ir.OpCRZ, ir.OpISWAP:
		return len(op.Qubits) == 2
	default:
		return false
	}
}
