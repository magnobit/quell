package qec

import (
	"container/heap"
	"context"
	"fmt"
	"math/bits"
	"strings"
)

type DetectionNode struct {
	Time  int    `json:"time"`
	Check string `json:"check"`
}
type DetectionEdge struct {
	ID     int    `json:"id"`
	A      int    `json:"a"`
	B      int    `json:"b"`
	Weight int64  `json:"weight"`
	Qubit  int    `json:"qubit"`
	Kind   string `json:"kind"`
}
type DetectionGraph struct {
	Schema       string          `json:"schema"`
	Sector       string          `json:"sector"`
	CodeHash     string          `json:"code_hash"`
	Nodes        []DetectionNode `json:"nodes"`
	Edges        []DetectionEdge `json:"edges"`
	Boundary     int             `json:"spatial_boundary"`
	CheckIndices []int           `json:"check_indices"`
	Hash         string          `json:"hash"`
}

func BuildDetectionGraph(ctx context.Context, c Code, noise Noise, o DecoderOptions, rounds int, axis string) (DetectionGraph, error) {
	g := DetectionGraph{Schema: "quell-qec-detection-graph-v1", Sector: axis}
	if e := ctx.Err(); e != nil {
		return g, e
	}
	if rounds < 1 || rounds > 32 || axis != "X" && axis != "Z" {
		return g, fmt.Errorf("invalid graph rounds or CSS sector")
	}
	if _, e := ValidateCode(ctx, c); e != nil {
		return g, e
	}
	var e error
	o, e = decoderOptions(&o)
	if e != nil {
		return g, e
	}
	px, pz, pm, e := priors(noise, o)
	if e != nil {
		return g, e
	}
	prob := px
	checkAxis := "Z"
	if axis == "Z" {
		prob = pz
		checkAxis = "X"
	}
	wd, _ := edgeWeight(prob)
	wm, _ := edgeWeight(pm)
	for i, check := range c.Checks {
		if strings.Contains(check.Pauli, checkAxis) {
			g.CheckIndices = append(g.CheckIndices, i)
		}
	}
	width := len(g.CheckIndices)
	if width == 0 {
		return g, fmt.Errorf("code has no checks for requested correction sector")
	}
	if width*(rounds+1)+1 > 512 {
		return g, fmt.Errorf("detection graph exceeds 512 nodes")
	}
	for t := 1; t <= rounds+1; t++ {
		for _, i := range g.CheckIndices {
			g.Nodes = append(g.Nodes, DetectionNode{t, c.Checks[i].ID})
		}
	}
	g.Boundary = len(g.Nodes)
	g.Nodes = append(g.Nodes, DetectionNode{0, "spatial-boundary"})
	add := func(a, b int, w int64, q int, kind string) {
		if w < unreachable {
			g.Edges = append(g.Edges, DetectionEdge{len(g.Edges), a, b, w, q, kind})
		}
	}
	for t := 1; t <= rounds; t++ {
		if e := ctx.Err(); e != nil {
			return g, e
		}
		for q := 0; q < c.N; q++ {
			var incidence []int
			for j, check := range g.CheckIndices {
				if c.Checks[check].Pauli[q] != 'I' {
					incidence = append(incidence, (t-1)*width+j)
				}
			}
			if len(incidence) < 1 || len(incidence) > 2 {
				return g, fmt.Errorf("non-graphlike data fault at qubit %d", q)
			}
			end := g.Boundary
			if len(incidence) == 2 {
				end = incidence[1]
			}
			add(incidence[0], end, wd, q, "data")
		}
		for j := 0; j < width; j++ {
			add((t-1)*width+j, t*width+j, wm, -1, "measurement")
		}
	}
	if len(g.Edges) > 4096 {
		return g, fmt.Errorf("detection graph exceeds 4096 edges")
	}
	g.CodeHash, _ = hash(c)
	g.Hash, e = hash(g)
	return g, e
}
func graphDefects(g DetectionGraph, in DecodeInput) []int {
	var defects []int
	for t, r := range in.Rounds {
		for j, index := range g.CheckIndices {
			if r.Events[index] == '1' {
				defects = append(defects, t*len(g.CheckIndices)+j)
			}
		}
	}
	closing := xorBits(in.Rounds[len(in.Rounds)-1].Syndrome, *in.FinalSyndrome)
	for j, index := range g.CheckIndices {
		if closing[index] == '1' {
			defects = append(defects, len(in.Rounds)*len(g.CheckIndices)+j)
		}
	}
	return defects
}

type queueItem struct {
	node     int
	distance int64
}
type minQueue []queueItem

func (q minQueue) Len() int { return len(q) }
func (q minQueue) Less(i, j int) bool {
	if q[i].distance == q[j].distance {
		return q[i].node < q[j].node
	}
	return q[i].distance < q[j].distance
}
func (q minQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *minQueue) Push(x any)   { *q = append(*q, x.(queueItem)) }
func (q *minQueue) Pop() any     { a := *q; x := a[len(a)-1]; *q = a[:len(a)-1]; return x }

type shortest struct {
	distance []int64
	parent   []int
	edge     []int
}

func shortestPaths(ctx context.Context, g DetectionGraph, start int, adj [][]int) (shortest, error) {
	s := shortest{make([]int64, len(g.Nodes)), make([]int, len(g.Nodes)), make([]int, len(g.Nodes))}
	for i := range s.distance {
		s.distance[i] = unreachable
		s.parent[i] = -1
		s.edge[i] = -1
	}
	s.distance[start] = 0
	q := &minQueue{{start, 0}}
	heap.Init(q)
	for q.Len() > 0 {
		if e := ctx.Err(); e != nil {
			return s, e
		}
		item := heap.Pop(q).(queueItem)
		if item.distance != s.distance[item.node] || item.node == g.Boundary {
			continue
		}
		for _, id := range adj[item.node] {
			edge := g.Edges[id]
			other := edge.A
			if other == item.node {
				other = edge.B
			}
			candidate := addCost(item.distance, edge.Weight)
			if candidate < s.distance[other] {
				s.distance[other] = candidate
				s.parent[other] = item.node
				s.edge[other] = id
				heap.Push(q, queueItem{other, candidate})
			}
		}
	}
	return s, nil
}
func solveGraph(ctx context.Context, g DetectionGraph, defects []int, maxDefects int) (SectorResult, uint32, error) {
	result := SectorResult{Sector: g.Sector, GraphHash: g.Hash, Nodes: len(g.Nodes), Edges: len(g.Edges), Defects: append([]int{}, defects...)}
	if maxDefects < 1 || maxDefects > 16 || len(defects) > maxDefects {
		return result, 0, fmt.Errorf("exact matching defect bound exceeded: %d defects, configured cap %d (hard cap 16)", len(defects), maxDefects)
	}
	if len(g.Nodes) > 512 || len(g.Edges) > 4096 {
		return result, 0, fmt.Errorf("matching graph resource bound exceeded")
	}
	if len(defects) == 0 {
		return result, 0, ctx.Err()
	}
	seen := map[int]bool{}
	for _, d := range defects {
		if d < 0 || d >= len(g.Nodes) || d == g.Boundary || seen[d] {
			return result, 0, fmt.Errorf("invalid or duplicate defect node")
		}
		seen[d] = true
	}
	adj := make([][]int, len(g.Nodes))
	for i, edge := range g.Edges {
		if edge.ID != i || edge.A < 0 || edge.B < 0 || edge.A >= len(g.Nodes) || edge.B >= len(g.Nodes) || edge.Weight < 1 || edge.Weight >= unreachable {
			return result, 0, fmt.Errorf("invalid matching edge")
		}
		adj[edge.A] = append(adj[edge.A], i)
		adj[edge.B] = append(adj[edge.B], i)
	}
	paths := make([]shortest, len(defects))
	for i, d := range defects {
		p, e := shortestPaths(ctx, g, d, adj)
		if e != nil {
			return result, 0, e
		}
		paths[i] = p
	}
	states := 1 << len(defects)
	dp := make([]int64, states)
	choice := make([]int16, states)
	for mask := 1; mask < states; mask++ {
		if mask&255 == 0 {
			if e := ctx.Err(); e != nil {
				return result, 0, e
			}
		}
		i := bits.TrailingZeros(uint(mask))
		rest := mask &^ (1 << i)
		dp[mask] = addCost(paths[i].distance[g.Boundary], dp[rest])
		choice[mask] = -1
		for j := i + 1; j < len(defects); j++ {
			if rest&(1<<j) == 0 {
				continue
			}
			candidate := addCost(paths[i].distance[defects[j]], dp[rest&^(1<<j)])
			if candidate < dp[mask] {
				dp[mask] = candidate
				choice[mask] = int16(j)
			}
		}
	}
	full := states - 1
	if dp[full] >= unreachable {
		return result, 0, fmt.Errorf("defects cannot reach each other or a valid spatial boundary under configured probabilities")
	}
	result.Weight = dp[full]
	var correction uint32
	for mask := full; mask != 0; {
		i := bits.TrailingZeros(uint(mask))
		j := int(choice[mask])
		end := g.Boundary
		mask &^= 1 << i
		if j >= 0 {
			end = defects[j]
			mask &^= 1 << j
		}
		match := Match{First: defects[i], Second: end, Weight: paths[i].distance[end]}
		for node, steps := end, 0; node != defects[i]; steps++ {
			if steps >= len(g.Nodes) || paths[i].edge[node] < 0 {
				return result, 0, fmt.Errorf("invalid shortest-path reconstruction")
			}
			id := paths[i].edge[node]
			match.Edges = append(match.Edges, id)
			edge := g.Edges[id]
			if edge.Kind == "data" {
				correction ^= 1 << edge.Qubit
			}
			node = paths[i].parent[node]
		}
		result.Matches = append(result.Matches, match)
	}
	return result, correction, ctx.Err()
}
