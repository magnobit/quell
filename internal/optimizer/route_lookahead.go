// Copyright 2026 Magnobit, Inc. All rights reserved.

package optimizer

import (
	"context"
	"fmt"
	"sort"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/topology"
)

// RouteLookahead inserts SWAPs with a deterministic one-gate lookahead.
// The basic shortest-path router is unchanged. This heuristic is used when
// a caller asks for it. Ties break toward the lower physical qubit id.
func RouteLookahead(p *ir.Program, m *topology.CouplingMap) (*ir.Program, []string) {
	out, notes, _ := RouteLookaheadLayout(p, m)
	return out, notes
}

func RouteLookaheadLayout(p *ir.Program, m *topology.CouplingMap) (*ir.Program, []string, []int) {
	return routeLookaheadLayoutContext(context.Background(), p, m)
}

func routeLookaheadLayoutContext(ctx context.Context, p *ir.Program, m *topology.CouplingMap) (*ir.Program, []string, []int) {
	if m == nil || p == nil {
		return p, nil, nil
	}
	nq := p.NumQubits
	phys := make([]int, nq)
	for i := 0; i < nq; i++ {
		phys[i] = i
	}
	inv := make([]int, nq)
	copy(inv, phys)
	var out []ir.Op
	var notes []string
	swaps := 0
	budget := nq * nq
	if budget < 4 {
		budget = 4
	}
	twoQ := func(op ir.Op) bool {
		return routablePair(op)
	}
	for gi, op := range p.Ops {
		if ctx.Err() != nil {
			return nil, nil, nil
		}
		if !twoQ(op) {
			cp := op
			cp.Qubits = remapQ(op.Qubits, phys)
			out = append(out, cp)
			continue
		}
		c, t := op.Qubits[0], op.Qubits[1]
		nextC, nextT := -1, -1
		for _, later := range p.Ops[gi+1:] {
			if twoQ(later) {
				nextC, nextT = later.Qubits[0], later.Qubits[1]
				break
			}
		}
		for !m.Connected(phys[c], phys[t]) {
			if ctx.Err() != nil {
				return nil, nil, nil
			}
			if swaps >= budget {
				notes = append(notes, fmt.Sprintf("lookahead routing: stopped after %d SWAPs", swaps))
				cp := op
				cp.Qubits = []int{phys[c], phys[t]}
				out = append(out, cp)
				goto done
			}
			a, b, ok := bestLookaheadSwap(m, phys, c, t, nextC, nextT)
			if !ok {
				path := m.ShortestPath(phys[c], phys[t])
				if len(path) < 3 {
					notes = append(notes, fmt.Sprintf("lookahead routing: no path between %d and %d", phys[c], phys[t]))
					break
				}
				a, b = path[len(path)-1], path[len(path)-2]
			}
			out = append(out, ir.Op{Kind: ir.OpSWAP, Qubits: []int{a, b}})
			swapMap(phys, inv, a, b)
			swaps++
		}
		cp := op
		cp.Qubits = []int{phys[c], phys[t]}
		out = append(out, cp)
	}
done:
	notes = append(notes, fmt.Sprintf("lookahead routing (%s): inserted %d SWAP(s)", m.Name, swaps))
	routed := withOps(p, out)
	return routed, notes, phys
}

func bestLookaheadSwap(m *topology.CouplingMap, phys []int, c, t, nextC, nextT int) (int, int, bool) {
	pc, pt := phys[c], phys[t]
	before := hop(m, pc, pt)
	type cand struct {
		a, b  int
		score float64
	}
	var cands []cand
	for _, e := range m.Edges {
		a, b := e[0], e[1]
		if a != pc && b != pc && a != pt && b != pt {
			continue
		}
		trial := append([]int(nil), phys...)
		inv := invert(trial)
		swapMap(trial, inv, a, b)
		score := float64(hop(m, trial[c], trial[t]))
		if nextC >= 0 && nextC < len(trial) && nextT >= 0 && nextT < len(trial) {
			score += 0.5 * float64(hop(m, trial[nextC], trial[nextT]))
		}
		cands = append(cands, cand{a: min(a, b), b: max(a, b), score: score})
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score == cands[j].score {
			if cands[i].a == cands[j].a {
				return cands[i].b < cands[j].b
			}
			return cands[i].a < cands[j].a
		}
		return cands[i].score < cands[j].score
	})
	if len(cands) == 0 {
		return 0, 0, false
	}
	trial := append([]int(nil), phys...)
	inv := invert(trial)
	swapMap(trial, inv, cands[0].a, cands[0].b)
	if hop(m, trial[c], trial[t]) >= before {
		return 0, 0, false
	}
	return cands[0].a, cands[0].b, true
}

func hop(m *topology.CouplingMap, a, b int) int {
	path := m.ShortestPath(a, b)
	if path == nil {
		return 1 << 20
	}
	return len(path) - 1
}

func remapQ(qs, phys []int) []int {
	out := make([]int, len(qs))
	for i, q := range qs {
		if q >= 0 && q < len(phys) {
			out[i] = phys[q]
		} else {
			out[i] = q
		}
	}
	return out
}

func invert(phys []int) []int {
	inv := make([]int, len(phys))
	for logical, physical := range phys {
		if physical >= 0 && physical < len(inv) {
			inv[physical] = logical
		}
	}
	return inv
}

func swapMap(phys, inv []int, a, b int) {
	la, lb := inv[a], inv[b]
	phys[la], phys[lb] = b, a
	inv[a], inv[b] = lb, la
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
