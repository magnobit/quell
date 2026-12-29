// Copyright 2026 Magnobit, Inc. All rights reserved.

package optimizer

import (
	"context"
	"fmt"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/topology"
)

// Options configures optional Phase-3 passes.
type Options struct {
	// Coupling, when set, inserts SWAPs so two-qubit gates land on edges.
	Coupling *topology.CouplingMap
	// NoiseAware appends a rough fidelity-cost score note after routing.
	NoiseAware bool
}

// OptimizeWithOptions runs conservative passes, then optional routing / noise scoring.
func OptimizeWithOptions(p *ir.Program, opts Options) (*ir.Program, []string) {
	cur, notes := Optimize(p)
	if opts.Coupling != nil {
		var n []string
		cur, n = routeToCoupling(cur, opts.Coupling)
		notes = append(notes, n...)
	}
	if opts.NoiseAware {
		notes = append(notes, noiseScoreNote(cur)...)
	}
	return cur, notes
}

// RouteShortestPath runs only the existing coupling pass.
func RouteShortestPath(p *ir.Program, m *topology.CouplingMap) (*ir.Program, []string) {
	return routeToCoupling(p, m)
}

// routeToCoupling inserts SWAP chains so CNOT/CZ/SWAP targets are adjacent.
func routeToCoupling(p *ir.Program, m *topology.CouplingMap) (*ir.Program, []string) {
	out, notes, _ := routeToCouplingLayout(p, m)
	return out, notes
}

func routeToCouplingLayout(p *ir.Program, m *topology.CouplingMap) (*ir.Program, []string, []int) {
	return routeToCouplingLayoutContext(context.Background(), p, m)
}

// routeToCouplingLayoutContext routes p onto m and returns the final
// logical → physical layout. Classical bits are never remapped: a measurement
// of a moved qubit still writes the classical bit the source named.
func routeToCouplingLayoutContext(ctx context.Context, p *ir.Program, m *topology.CouplingMap) (*ir.Program, []string, []int) {
	if m == nil || p == nil {
		return p, nil, nil
	}
	nq := p.NumQubits
	r := &couplingRouter{
		ctx: ctx, name: m.Name,
		// Paths stay on the qubits the program declares. A device is usually
		// larger, and a path through an undeclared qubit has no register slot.
		m:    m.Within(nq),
		phys: make([]int, nq), inv: make([]int, nq),
	}
	for i := range r.phys {
		r.phys[i], r.inv[i] = i, i
	}
	out := r.route(p.Ops)
	if ctx.Err() != nil {
		return nil, nil, nil
	}
	if r.swaps > 0 {
		r.notes = append(r.notes, fmt.Sprintf(
			"routing (%s): inserted %d SWAP(s) for coupling constraints", m.Name, r.swaps))
	} else {
		r.notes = append(r.notes, fmt.Sprintf("routing (%s): circuit already coupling-compliant", m.Name))
	}
	return withOps(p, out), r.notes, r.phys
}

type couplingRouter struct {
	ctx   context.Context
	name  string
	m     *topology.CouplingMap
	phys  []int    // phys[logical] = physical
	inv   []int    // inv[physical] = logical
	log   [][2]int // SWAPs inserted since the enclosing branch began
	swaps int
	notes []string
}

func (r *couplingRouter) swap(a, b int) ir.Op {
	la, lb := r.inv[a], r.inv[b]
	r.phys[la], r.phys[lb] = b, a
	r.inv[a], r.inv[b] = lb, la
	r.swaps++
	return ir.Op{Kind: ir.OpSWAP, Qubits: []int{a, b}}
}

func (r *couplingRouter) moved() bool {
	for logical, physical := range r.phys {
		if logical != physical {
			return true
		}
	}
	return false
}

func (r *couplingRouter) route(ops []ir.Op) []ir.Op {
	var out []ir.Op
	for _, op := range ops {
		if r.ctx.Err() != nil {
			return nil
		}
		switch op.Kind {
		case ir.OpMEASURE:
			out = append(out, r.measure(op))
		case ir.OpIF, ir.OpWHILE, ir.OpSWITCH:
			out = append(out, r.control(op))
		case ir.OpPAR:
			before := r.swaps
			body := r.route(op.Then)
			if r.swaps > before {
				out = append(out, body...) // SWAPs make it a sequence, not one layer
				continue
			}
			op.Then = body
			out = append(out, op)
		case ir.OpCCX, ir.OpCSWAP:
			if len(op.Qubits) == 3 && !r.allAdjacent(op.Qubits) {
				out = append(out, r.route(threeQubitToCNOT(op))...)
				continue
			}
			op.Qubits = remapQ(op.Qubits, r.phys)
			out = append(out, op)
		default:
			out = append(out, r.gate(op)...)
		}
	}
	return out
}

// measure moves the measured qubits and pins the classical destinations.
func (r *couplingRouter) measure(op ir.Op) ir.Op {
	if !r.moved() {
		return op
	}
	logical := op.Qubits
	if len(logical) == 0 { // a bare MEASURE writes c[q] for every qubit q
		logical = make([]int, len(r.phys))
		for q := range logical {
			logical[q] = q
		}
	}
	targets := append([]int(nil), logical...)
	copy(targets, op.MeasTargets)
	op.Qubits, op.MeasTargets = remapQ(logical, r.phys), targets
	return op
}

// control routes each branch from the current layout and undoes the branch's
// SWAPs at its end, so the layout afterwards does not depend on which branch
// ran or how often a loop repeated.
func (r *couplingRouter) control(op ir.Op) ir.Op {
	branch := func(ops []ir.Op) []ir.Op {
		if len(ops) == 0 {
			return nil
		}
		outer := r.log
		r.log = nil
		body := r.route(ops)
		for i := len(r.log) - 1; i >= 0; i-- {
			body = append(body, r.swap(r.log[i][0], r.log[i][1]))
		}
		r.log = outer
		return body
	}
	if op.Body != nil && len(op.Then) == 0 {
		if body := branch([]ir.Op{*op.Body}); len(body) == 1 {
			op.Body = &body[0]
		} else {
			op.Body, op.Then = nil, body
		}
	} else {
		op.Then = branch(op.Then)
	}
	op.Else = branch(op.Else)
	cases := make([]ir.CaseArm, len(op.Cases))
	for i, arm := range op.Cases {
		arm.Body = branch(arm.Body)
		cases[i] = arm
	}
	if len(cases) > 0 {
		op.Cases = cases
	}
	return op
}

func (r *couplingRouter) allAdjacent(logical []int) bool {
	qs := remapQ(logical, r.phys)
	for i := range qs {
		for j := i + 1; j < len(qs); j++ {
			if !r.m.Connected(qs[i], qs[j]) {
				return false
			}
		}
	}
	return true
}

func (r *couplingRouter) gate(op ir.Op) []ir.Op {
	var out []ir.Op
	if routablePair(op) {
		pc, pt := r.phys[op.Qubits[0]], r.phys[op.Qubits[1]]
		if !r.m.Connected(pc, pt) {
			path := r.m.ShortestPath(pc, pt)
			if len(path) < 2 {
				r.notes = append(r.notes, fmt.Sprintf(
					"routing: no path on %s between physical %d and %d — left %s unmapped", r.name, pc, pt, op.Kind))
			}
			// Bubble target toward control along path with SWAPs.
			for i := len(path) - 1; i > 1; i-- {
				out = append(out, r.swap(path[i], path[i-1]))
				r.log = append(r.log, [2]int{path[i], path[i-1]})
			}
		}
	}
	op.Qubits = remapQ(op.Qubits, r.phys)
	return append(out, op)
}

// threeQubitToCNOT is the exact Clifford+T expansion of CCX and CSWAP.
func threeQubitToCNOT(op ir.Op) []ir.Op {
	a, b, c := op.Qubits[0], op.Qubits[1], op.Qubits[2]
	g := func(k ir.OpKind, qs ...int) ir.Op { return ir.Op{Kind: k, Qubits: qs} }
	ccx := []ir.Op{
		g(ir.OpH, c), g(ir.OpCNOT, b, c), g(ir.OpTDG, c), g(ir.OpCNOT, a, c), g(ir.OpT, c),
		g(ir.OpCNOT, b, c), g(ir.OpTDG, c), g(ir.OpCNOT, a, c), g(ir.OpT, b), g(ir.OpT, c), g(ir.OpH, c),
		g(ir.OpCNOT, a, b), g(ir.OpT, a), g(ir.OpTDG, b), g(ir.OpCNOT, a, b),
	}
	if op.Kind == ir.OpCSWAP {
		ccx = append([]ir.Op{g(ir.OpCNOT, c, b)}, append(ccx, g(ir.OpCNOT, c, b))...)
	}
	return ccx
}

func noiseScoreNote(p *ir.Program) []string {
	if p == nil {
		return nil
	}
	depth := 0
	twoQ := 0
	swaps := 0
	// Approximate depth = gate count layers (quick proxy).
	qubitLayer := make([]int, p.NumQubits)
	for _, op := range p.Ops {
		qs := touchedQubits(op, p.NumQubits)
		maxD := 0
		for _, q := range qs {
			if q >= 0 && q < len(qubitLayer) && qubitLayer[q] > maxD {
				maxD = qubitLayer[q]
			}
		}
		for _, q := range qs {
			if q >= 0 && q < len(qubitLayer) {
				qubitLayer[q] = maxD + 1
			}
		}
		if op.Kind == ir.OpCNOT || op.Kind == ir.OpCZ || op.Kind == ir.OpSWAP ||
			op.Kind == ir.OpCRX || op.Kind == ir.OpCRY || op.Kind == ir.OpCRZ ||
			op.Kind == ir.OpCCX || op.Kind == ir.OpCSWAP {
			twoQ++
		}
		if op.Kind == ir.OpSWAP {
			swaps++
		}
	}
	for _, d := range qubitLayer {
		if d > depth {
			depth = d
		}
	}
	// Educational score: lower is better. Weight SWAPs heavily (noise).
	score := float64(depth) + 2.5*float64(twoQ) + 4.0*float64(swaps)
	return []string{fmt.Sprintf(
		"noise-aware score ≈ %.1f (depth=%d twoQ=%d swaps=%d; lower is better)",
		score, depth, twoQ, swaps)}
}
