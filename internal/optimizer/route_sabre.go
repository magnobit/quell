package optimizer

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/topology"
)

// SABREResult reports routing overhead and the output permutation. The caller
// must interpret output qubit FinalLayout[q] as logical qubit q.
type SABREResult struct {
	Program     *ir.Program
	FinalLayout []int
	Swaps       int
}

// RouteSABRE routes a static, already decomposed circuit on an undirected map.
// It scores swaps touching the ready frontier using bounded lookahead and
// decay. A distance-reducing escape guarantees progress after a stalled search.
func RouteSABRE(p *ir.Program, m *topology.CouplingMap, seed int64) (SABREResult, error) {
	return RouteSABREContext(context.Background(), p, m, seed)
}

func RouteSABREContext(ctx context.Context, p *ir.Program, m *topology.CouplingMap, seed int64) (SABREResult, error) {
	if err := ctx.Err(); err != nil {
		return SABREResult{}, err
	}
	var result SABREResult
	if p == nil || m == nil || p.NumQubits < 1 {
		return result, fmt.Errorf("sabre: a circuit and coupling map are required")
	}
	n := p.NumQubits
	edges := append([][2]int(nil), m.Edges...)
	sort.Slice(edges, func(i, j int) bool { a, b := edges[i], edges[j]; return a[0] < b[0] || a[0] == b[0] && a[1] < b[1] })
	distance := make([][]int, n)
	for q := range n {
		distance[q] = make([]int, n)
		for r := range n {
			if q != r {
				distance[q][r] = 1 << 20
			}
		}
	}
	for _, e := range edges {
		if e[0] >= 0 && e[1] >= 0 && e[0] < n && e[1] < n {
			distance[e[0]][e[1]] = 1
			distance[e[1]][e[0]] = 1
		}
	}
	for k := range n {
		if err := ctx.Err(); err != nil {
			return SABREResult{}, err
		}
		for a := range n {
			for b := range n {
				distance[a][b] = min(distance[a][b], distance[a][k]+distance[k][b])
			}
		}
	}
	last := make([]int, n)
	for q := range last {
		last[q] = -1
	}
	pending := make([]int, len(p.Ops))
	children := make([][]int, len(p.Ops))
	for i, op := range p.Ops {
		switch op.Kind {
		case ir.OpMEASURE, ir.OpRESET, ir.OpIF, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT, ir.OpPAR, ir.OpBARRIER:
			return result, fmt.Errorf("sabre: %s requires separate lowering", op.Kind)
		}
		if len(op.Qubits) > 2 {
			return result, fmt.Errorf("sabre: decompose %s before routing", op.Kind)
		}
		for _, q := range op.Qubits {
			if q < 0 || q >= n {
				return result, fmt.Errorf("sabre: invalid qubit %d", q)
			}
		}
		if len(op.Qubits) == 2 {
			a, b := op.Qubits[0], op.Qubits[1]
			if a == b || distance[a][b] >= 1<<20 {
				return result, fmt.Errorf("sabre: disconnected or identical operands %d and %d", a, b)
			}
		}
		for _, q := range op.Qubits {
			if last[q] >= 0 {
				pending[i]++
				children[last[q]] = append(children[last[q]], i)
			}
			last[q] = i
		}
	}
	phys := make([]int, n)
	decay := make([]float64, n)
	for q := range n {
		phys[q] = q
	}
	inv := invert(phys)
	rng := rand.New(rand.NewSource(seed))
	var out []ir.Op
	done := make([]bool, len(p.Ops))
	var front, future []int
	stalled := 0
	for emitted := 0; emitted < len(p.Ops); {
		if err := ctx.Err(); err != nil {
			return SABREResult{}, err
		}
		front = front[:0]
		future = future[:0]
		for i, op := range p.Ops {
			if done[i] {
				continue
			}
			if pending[i] > 0 {
				if len(op.Qubits) == 2 && len(future) < 16 {
					future = append(future, i)
				}
				continue
			}
			if len(op.Qubits) == 2 && distance[phys[op.Qubits[0]]][phys[op.Qubits[1]]] != 1 {
				front = append(front, i)
				continue
			}
			op.Qubits = remapQ(op.Qubits, phys)
			out = append(out, op)
			done[i] = true
			emitted++
			for _, j := range children[i] {
				pending[j]--
			}
			stalled = 0
			clear(decay)
		}
		if len(front) == 0 {
			continue
		}
		score := func(layer []int) float64 {
			total := 0
			for _, i := range layer {
				q := p.Ops[i].Qubits
				total += distance[phys[q[0]]][phys[q[1]]]
			}
			return float64(total) / float64(max(1, len(layer)))
		}
		first := p.Ops[front[0]].Qubits
		before := distance[phys[first[0]]][phys[first[1]]]
		best := math.Inf(1)
		var choice [2]int
		ties := 0
		for _, e := range edges {
			a, b := e[0], e[1]
			if a < 0 || b < 0 || a >= n || b >= n {
				continue
			}
			touches := false
			for _, i := range front {
				q := p.Ops[i].Qubits
				touches = touches || phys[q[0]] == a || phys[q[0]] == b || phys[q[1]] == a || phys[q[1]] == b
			}
			if !touches {
				continue
			}
			swapMap(phys, inv, a, b)
			candidate := (1 + math.Max(decay[a], decay[b])) * (score(front) + 0.5*score(future))
			progress := distance[phys[first[0]]][phys[first[1]]] < before
			swapMap(phys, inv, a, b)
			if stalled >= n && !progress {
				continue
			}
			if candidate < best {
				best = candidate
				ties = 0
			}
			if candidate == best {
				ties++
				if rng.Intn(ties) == 0 {
					choice = e
				}
			}
		}
		if ties == 0 {
			return SABREResult{}, fmt.Errorf("sabre: no valid swap")
		}
		a, b := choice[0], choice[1]
		swapMap(phys, inv, a, b)
		out = append(out, ir.Op{Kind: ir.OpSWAP, Qubits: []int{a, b}})
		decay[a] += 0.01
		decay[b] += 0.01
		result.Swaps++
		stalled++
	}
	result.Program = withOps(p, out)
	result.FinalLayout = phys
	return result, nil
}
