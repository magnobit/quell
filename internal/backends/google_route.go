// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// googleDevice is the part of a processor's cirq.google.api.v2
// DeviceSpecification the translation needs: its physical qubits and the
// pairs a two-qubit gate may join.
type googleDevice struct {
	ids  []string
	adj  [][]int
	dist [][]int // all-pairs hop count; -1 when unreachable
}

// parseGoogleDeviceSpec reads a DeviceSpecification in proto3 JSON form, as
// GET /projects/{p}/processors/{id} returns it in deviceSpec. A spec that
// lists its gates must offer cz and phased_xz, the gates this translation
// emits (sqrt-iSWAP-only gatesets are refused, not silently mis-targeted).
func parseGoogleDeviceSpec(raw []byte) (*googleDevice, error) {
	var spec struct {
		ValidQubits  []string `json:"validQubits"`
		ValidTargets []struct {
			Name    string `json:"name"`
			Targets []struct {
				IDs []string `json:"ids"`
			} `json:"targets"`
		} `json:"validTargets"`
		ValidGates []map[string]json.RawMessage `json:"validGates"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, fmt.Errorf("device specification: %w", err)
	}
	if len(spec.ValidQubits) == 0 {
		return nil, fmt.Errorf("device specification lists no qubits")
	}
	if len(spec.ValidGates) > 0 {
		have := map[string]bool{}
		for _, g := range spec.ValidGates {
			for k := range g {
				have[k] = true
			}
		}
		for _, need := range []string{"cz", "phasedXz", "meas"} {
			if !have[need] {
				return nil, fmt.Errorf("the processor's gateset has no %s; this translation needs cz, phased_xz and measurement", need)
			}
		}
	}
	var pairs [][2]string
	for _, t := range spec.ValidTargets {
		for _, p := range t.Targets {
			if len(p.IDs) == 2 {
				pairs = append(pairs, [2]string{p.IDs[0], p.IDs[1]})
			}
		}
	}
	return newGoogleDevice(spec.ValidQubits, pairs)
}

// gridDevice treats an explicit layout as the device: its qubits, coupled
// where they are grid neighbours. Used when the processor's spec cannot be
// read, so routing still stays inside the qubits the user chose.
func gridDevice(layout []string) (*googleDevice, error) {
	ids := make([]string, len(layout))
	pos := make([][2]int, len(layout))
	for i, raw := range layout {
		m := googleGridIDRe.FindStringSubmatch(strings.TrimSpace(raw))
		if m == nil {
			return nil, fmt.Errorf("Google qubit %q is not a GridQubit id like 4_5", raw)
		}
		r, _ := strconv.Atoi(m[1])
		c, _ := strconv.Atoi(m[2])
		ids[i], pos[i] = fmt.Sprintf("%d_%d", r, c), [2]int{r, c}
	}
	var pairs [][2]string
	for i := range ids {
		for j := i + 1; j < len(ids); j++ {
			if abs(pos[i][0]-pos[j][0])+abs(pos[i][1]-pos[j][1]) == 1 {
				pairs = append(pairs, [2]string{ids[i], ids[j]})
			}
		}
	}
	return newGoogleDevice(ids, pairs)
}

func newGoogleDevice(ids []string, pairs [][2]string) (*googleDevice, error) {
	d := &googleDevice{ids: append([]string(nil), ids...)}
	index := map[string]int{}
	for i, id := range d.ids {
		if _, dup := index[id]; dup {
			return nil, fmt.Errorf("Google qubit %s is listed twice", id)
		}
		index[id] = i
	}
	n := len(d.ids)
	d.adj = make([][]int, n)
	seen := map[[2]int]bool{}
	for _, p := range pairs {
		a, ok1 := index[p[0]]
		b, ok2 := index[p[1]]
		if !ok1 || !ok2 || a == b || seen[[2]int{a, b}] {
			continue
		}
		seen[[2]int{a, b}], seen[[2]int{b, a}] = true, true
		d.adj[a] = append(d.adj[a], b)
		d.adj[b] = append(d.adj[b], a)
	}
	d.dist = make([][]int, n)
	for s := range d.dist {
		row := make([]int, n)
		for i := range row {
			row[i] = -1
		}
		row[s] = 0
		queue := []int{s}
		for len(queue) > 0 {
			u := queue[0]
			queue = queue[1:]
			for _, v := range d.adj[u] {
				if row[v] < 0 {
					row[v] = row[u] + 1
					queue = append(queue, v)
				}
			}
		}
		d.dist[s] = row
	}
	return d, nil
}

func (d *googleDevice) coupled(a, b int) bool { return d.dist[a][b] == 1 }

func (d *googleDevice) index(id string) int {
	for i, x := range d.ids {
		if x == id {
			return i
		}
	}
	return -1
}

// googleRoute places the circuit's qubits on the device and inserts SWAPs
// so every two-qubit gate acts on coupled qubits. It returns the gates on
// physical qubits (device indices) and the measurement map rewritten to the
// physical qubit each logical qubit ends on. initial, when set, fixes the
// starting physical qubit of logical qubit i; otherwise qubits are placed
// greedily so strongly interacting qubits sit close together. A logical
// SWAP is applied by relabelling, so it costs no gates. Every gate here is
// exact; the cross-check runs the routed program on willow_pink's spec.
func googleRoute(dev *googleDevice, nq int, gates []ionqGate, meas []ionqMeasure, initial []int) ([]ionqGate, []ionqMeasure, error) {
	used := make([]bool, nq)
	weight := map[[2]int]int{}
	for _, g := range gates {
		for _, q := range googleGateQubits(g) {
			used[q] = true
		}
		if qs := googleGateQubits(g); len(qs) == 2 {
			a, b := min(qs[0], qs[1]), max(qs[0], qs[1])
			weight[[2]int{a, b}]++
		}
	}
	for _, m := range meas {
		used[m.Qubit] = true
	}
	nUsed := 0
	for _, u := range used {
		if u {
			nUsed++
		}
	}
	if nUsed > len(dev.ids) {
		return nil, nil, fmt.Errorf("the circuit uses %d qubits but the device has %d", nUsed, len(dev.ids))
	}

	phys := make([]int, nq) // logical -> physical
	for i := range phys {
		phys[i] = -1
	}
	holder := make([]int, len(dev.ids)) // physical -> logical, -1 when free
	for i := range holder {
		holder[i] = -1
	}
	if initial != nil {
		for q := 0; q < nq; q++ {
			if !used[q] {
				continue
			}
			if q >= len(initial) || initial[q] < 0 {
				return nil, nil, fmt.Errorf("the qubit layout places %d qubits but the circuit uses qubit %d", len(initial), q)
			}
			phys[q], holder[initial[q]] = initial[q], q
		}
	} else if err := googlePlace(dev, nq, used, weight, phys, holder); err != nil {
		return nil, nil, err
	}

	var out []ionqGate
	cnot := func(c, t int) {
		cc, tt := c, t
		out = append(out, ionqGate{Gate: "cnot", Control: &cc, Target: &tt})
	}
	swapPhys := func(a, b int) {
		cnot(a, b)
		cnot(b, a)
		cnot(a, b)
		la, lb := holder[a], holder[b]
		holder[a], holder[b] = lb, la
		if la >= 0 {
			phys[la] = b
		}
		if lb >= 0 {
			phys[lb] = a
		}
	}
	for _, g := range gates {
		switch g.Gate {
		case "swap":
			a, b := g.Targets[0], g.Targets[1]
			pa, pb := phys[a], phys[b]
			phys[a], phys[b] = pb, pa
			holder[pa], holder[pb] = b, a
		case "cnot":
			c, t := *g.Control, *g.Target
			if dev.dist[phys[c]][phys[t]] < 0 {
				return nil, nil, fmt.Errorf("qubits %s and %s are not connected on the device", dev.ids[phys[c]], dev.ids[phys[t]])
			}
			// Bring the two qubits together from both ends of a shortest path.
			for moveC := true; !dev.coupled(phys[c], phys[t]); moveC = !moveC {
				from, to := phys[c], phys[t]
				if !moveC {
					from, to = to, from
				}
				swapPhys(from, googleStep(dev, from, to))
			}
			cnot(phys[c], phys[t])
		default:
			q := phys[*g.Target]
			ng := g
			ng.Target = &q
			out = append(out, ng)
		}
	}
	routed := make([]ionqMeasure, len(meas))
	for i, m := range meas {
		routed[i] = ionqMeasure{Qubit: phys[m.Qubit], Cbit: m.Cbit}
	}
	return out, routed, nil
}

func googleGateQubits(g ionqGate) []int {
	switch {
	case g.Gate == "swap":
		return g.Targets
	case g.Control != nil:
		return []int{*g.Control, *g.Target}
	case g.Target != nil:
		return []int{*g.Target}
	}
	return nil
}

// googleStep is the neighbour of from one hop closer to to.
func googleStep(dev *googleDevice, from, to int) int {
	best := -1
	for _, v := range dev.adj[from] {
		if dev.dist[v][to] == dev.dist[from][to]-1 && (best < 0 || v < best) {
			best = v
		}
	}
	return best
}

// googlePlace puts the most connected logical qubit on the device's most
// central well-connected qubit, then each next qubit (the one most
// entangled with those already placed) on the free physical qubit that
// minimises its weighted distance to its placed partners.
func googlePlace(dev *googleDevice, nq int, used []bool, weight map[[2]int]int, phys, holder []int) error {
	w := func(a, b int) int { return weight[[2]int{min(a, b), max(a, b)}] }
	degree := make([]int, nq)
	for k, n := range weight {
		degree[k[0]] += n
		degree[k[1]] += n
	}
	// Centre: most neighbours, then smallest total distance to the rest of
	// its connected component.
	centre, bestScore := -1, [2]int{}
	for p := range dev.ids {
		far := 0
		for _, d := range dev.dist[p] {
			if d > 0 {
				far += d
			}
		}
		score := [2]int{len(dev.adj[p]), -far}
		if centre < 0 || score[0] > bestScore[0] || score[0] == bestScore[0] && score[1] > bestScore[1] {
			centre, bestScore = p, score
		}
	}
	var order []int
	for q := 0; q < nq; q++ {
		if used[q] {
			order = append(order, q)
		}
	}
	placed := map[int]bool{}
	for len(placed) < len(order) {
		next, nextScore := -1, [2]int{}
		for _, q := range order {
			if placed[q] {
				continue
			}
			link := 0
			for p := range placed {
				link += w(q, p)
			}
			score := [2]int{link, degree[q]}
			if next < 0 || score[0] > nextScore[0] || score[0] == nextScore[0] && score[1] > nextScore[1] {
				next, nextScore = q, score
			}
		}
		target, cost := -1, 0
		for p := range dev.ids {
			if holder[p] >= 0 || dev.dist[centre][p] < 0 {
				continue
			}
			c := 0
			for q := range placed {
				c += w(next, q) * dev.dist[p][phys[q]] * 1000
			}
			c += dev.dist[centre][p]
			if target < 0 || c < cost {
				target, cost = p, c
			}
		}
		if target < 0 {
			return fmt.Errorf("the device's largest connected region is too small for %d qubits", len(order))
		}
		phys[next], holder[target] = target, next
		placed[next] = true
	}
	return nil
}
