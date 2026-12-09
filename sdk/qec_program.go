// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk

import (
	"context"
	"fmt"
	"math"
	"math/rand"

	"github.com/magnobit/quell/internal/engine"
	"github.com/magnobit/quell/internal/ir"
)

// QEC for hand-written circuits: a program with DETECTOR and
// OBSERVABLE_INCLUDE annotations, Clifford gates (H, S, SDG, X, Y, Z,
// CNOT, CZ, SWAP), MEASURE (into any classical bit), RESET and Pauli noise
// (NOISE depolarizing, bit_flip, phase_flip, phase_damping, depolarizing2,
// scoped or not) gets a detector error model, a frame sampler and BP+OSD
// decoding. Noise acts exactly as in the trajectory simulator: after every
// gate on its qubits, never after MEASURE or RESET. Detectors and
// observables are parities of the final classical register.

type pop struct {
	kind  ir.OpKind
	q     []int
	cbits []int // MEASURE targets
	noise []pauliLocation
	flip  []float64 // MEASURE: probability each recorded result is flipped
	// IF with Pauli bodies: the condition's classical bits and value, and
	// the Pauli applied on each branch (also as ops for the tableau).
	condBits         []int
	condEq           int
	wholeReg         bool // IF c == v over the whole register (little-endian)
	thenOps, elseOps []ir.Op
	diffX, diffZ     []byte // Then (+) Else Pauli, applied when the condition flips
}

type pauliLocation struct {
	p       float64
	choices []pauliChoice // disjoint, equally likely given an event
}

type programQEC struct {
	nq, nc    int
	ops       []pop
	detectors [][]int
	obs       [][]int
	cbitToDet [][]int
	cbitToObs [][]int
	prog      *ir.Program
	// noDEM is set when a feed-forward branch makes error propagation depend
	// on the measured outcome (a non-Pauli branch, or noise on a conditional
	// gate): there is no fixed detector error model, but exact stabilizer
	// sampling still works.
	noDEM string
}

func newProgramQEC(p *ir.Program) (*programQEC, error) {
	if len(p.Detectors) == 0 && len(p.LogicalObservables) == 0 {
		return nil, fmt.Errorf("sdk: the program declares no DETECTOR or OBSERVABLE_INCLUDE")
	}
	if p.NoiseAmplitudeDamping > 0 {
		return nil, fmt.Errorf("sdk: amplitude damping is not a Pauli channel; detector error models need Pauli noise")
	}
	g := &programQEC{nq: max(1, p.NumQubits), nc: p.Clbits(), detectors: p.Detectors, obs: p.LogicalObservables}
	g.prog = p
	var walk func(ops []ir.Op) error
	walk = func(ops []ir.Op) error {
		for _, op := range ops {
			switch op.Kind {
			case ir.OpBARRIER:
				continue
			case ir.OpPAR:
				if err := walk(op.Then); err != nil {
					return err
				}
				continue
			case ir.OpMEASURE:
				qs := op.Qubits
				if len(qs) == 0 {
					for q := 0; q < g.nq; q++ {
						qs = append(qs, q)
					}
				}
				cb := make([]int, len(qs))
				for i, q := range qs {
					cb[i] = q
					if i < len(op.MeasTargets) {
						cb[i] = op.MeasTargets[i]
					}
				}
				po := pop{kind: op.Kind, q: qs, cbits: cb, flip: make([]float64, len(qs))}
				for _, r := range p.NoiseRules {
					if r.Channel != ir.MeasureFlipChannel || r.P <= 0 {
						continue
					}
					for i, q := range qs {
						if r.OnQubit(q) {
							po.flip[i] = po.flip[i]*(1-r.P) + r.P*(1-po.flip[i])
						}
					}
				}
				g.ops = append(g.ops, po)
				continue
			case ir.OpRESET:
				g.ops = append(g.ops, pop{kind: op.Kind, q: op.Qubits})
				continue
			case ir.OpIF:
				po, err := g.feedForward(op, p)
				if err != nil {
					return err
				}
				g.ops = append(g.ops, po)
				continue
			case ir.OpH, ir.OpS, ir.OpSDG, ir.OpX, ir.OpY, ir.OpZ, ir.OpCNOT, ir.OpCZ, ir.OpSWAP:
			default:
				return fmt.Errorf("sdk: %s is not supported in detector error models (Clifford gates H, S, SDG, X, Y, Z, CNOT, CZ, SWAP, MEASURE and RESET only)", op.Kind)
			}
			po := pop{kind: op.Kind, q: op.Qubits}
			noise, err := gateNoise(op, p)
			if err != nil {
				return err
			}
			po.noise = noise
			g.ops = append(g.ops, po)
		}
		return nil
	}
	if err := walk(p.Ops); err != nil {
		return nil, err
	}
	g.cbitToDet = make([][]int, g.nc)
	for d, bits := range g.detectors {
		for _, b := range bits {
			if b < 0 || b >= g.nc {
				return nil, fmt.Errorf("sdk: detector %d uses c[%d] outside the classical register", d, b)
			}
			g.cbitToDet[b] = append(g.cbitToDet[b], d)
		}
	}
	g.cbitToObs = make([][]int, g.nc)
	for k, bits := range g.obs {
		for _, b := range bits {
			if b < 0 || b >= g.nc {
				return nil, fmt.Errorf("sdk: observable %d uses c[%d] outside the classical register", k, b)
			}
			g.cbitToObs[b] = append(g.cbitToObs[b], k)
		}
	}
	return g, nil
}

// gateNoise lists the Pauli fault locations after one gate, following the
// trajectory simulator: unscoped channels on every touched qubit, then the
// scoped rules matching the gate.
func gateNoise(op ir.Op, p *ir.Program) ([]pauliLocation, error) {
	one := func(q int, x, z byte, prob float64) pauliChoice {
		return pauliChoice{prob: prob, q: [2]int{q}, x: [2]byte{x}, z: [2]byte{z}}
	}
	dep1 := func(q int, p float64) pauliLocation {
		return pauliLocation{p, []pauliChoice{one(q, 1, 0, p/3), one(q, 1, 1, p/3), one(q, 0, 1, p/3)}}
	}
	var out []pauliLocation
	seen := map[int]bool{}
	for _, q := range op.Qubits {
		if seen[q] {
			continue
		}
		seen[q] = true
		if p.NoiseDepolarizing > 0 {
			out = append(out, dep1(q, p.NoiseDepolarizing))
		}
		if p.NoisePhaseDamping > 0 {
			out = append(out, pauliLocation{p.NoisePhaseDamping, []pauliChoice{one(q, 0, 1, p.NoisePhaseDamping)}})
		}
		if p.NoiseBitFlip > 0 {
			out = append(out, pauliLocation{p.NoiseBitFlip, []pauliChoice{one(q, 1, 0, p.NoiseBitFlip)}})
		}
	}
	for _, r := range p.NoiseRules {
		if r.P <= 0 || r.Channel == ir.MeasureFlipChannel || !r.MatchesGate(string(op.Kind)) {
			continue
		}
		switch r.Channel {
		case "amplitude_damping", ir.KrausChannel:
			return nil, fmt.Errorf("sdk: noise rule %s is not a Pauli channel; detector error models need Pauli noise", r.String())
		case "depolarizing2":
			if len(op.Qubits) >= 2 && r.OnQubit(op.Qubits[0]) && r.OnQubit(op.Qubits[1]) {
				var ch []pauliChoice
				for k := 1; k < 16; k++ {
					pa, pb := k%4, k/4
					bitsOf := func(x int) (byte, byte) {
						return map[bool]byte{true: 1}[x == 1 || x == 2], map[bool]byte{true: 1}[x == 2 || x == 3]
					}
					xa, za := bitsOf(pa)
					xb, zb := bitsOf(pb)
					ch = append(ch, pauliChoice{prob: r.P / 15, q: [2]int{op.Qubits[0], op.Qubits[1]}, x: [2]byte{xa, xb}, z: [2]byte{za, zb}, two: true})
				}
				out = append(out, pauliLocation{r.P, ch})
			}
			continue
		}
		seen := map[int]bool{}
		for _, q := range op.Qubits {
			if seen[q] || !r.OnQubit(q) {
				continue
			}
			seen[q] = true
			switch r.Channel {
			case "depolarizing":
				out = append(out, dep1(q, r.P))
			case "phase_damping", "phase_flip":
				out = append(out, pauliLocation{r.P, []pauliChoice{one(q, 0, 1, r.P)}})
			case "bit_flip":
				out = append(out, pauliLocation{r.P, []pauliChoice{one(q, 1, 0, r.P)}})
			}
		}
	}
	return out, nil
}

// feedForward accepts IF on one classical bit (c[k] == v) or on two
// (c[a] == c[b]) with Clifford branches. Pauli branches without noise keep a
// detector error model; anything else is sampled exactly on a tableau.
func (g *programQEC) feedForward(op ir.Op, p *ir.Program) (pop, error) {
	po := pop{kind: ir.OpIF, condEq: op.CondEq, diffX: make([]byte, g.nq), diffZ: make([]byte, g.nq)}
	switch {
	case op.CondCbit < 0:
		// Whether an error flips this branch depends on the whole register's
		// value in that shot, so there is no fixed error model.
		po.wholeReg = true
		if g.noDEM == "" {
			g.noDEM = "an IF tests the whole classical register, so whether an error changes the branch depends on each shot's outcomes"
		}
	case op.CondRightBit >= 0:
		po.condBits = []int{op.CondCbit, op.CondRightBit}
	default:
		po.condBits = []int{op.CondCbit}
	}
	for _, b := range po.condBits {
		if b >= g.nc {
			return po, fmt.Errorf("sdk: IF reads c[%d] outside the classical register", b)
		}
	}
	po.thenOps = op.Then
	if len(po.thenOps) == 0 && op.Body != nil {
		po.thenOps = []ir.Op{*op.Body}
	}
	po.elseOps = op.Else
	for _, branch := range [][]ir.Op{po.thenOps, po.elseOps} {
		for _, b := range branch {
			switch b.Kind {
			case ir.OpBARRIER:
				continue
			case ir.OpX, ir.OpY, ir.OpZ:
				q := b.Qubits[0]
				if b.Kind == ir.OpX || b.Kind == ir.OpY {
					po.diffX[q] ^= 1
				}
				if b.Kind == ir.OpZ || b.Kind == ir.OpY {
					po.diffZ[q] ^= 1
				}
			case ir.OpH, ir.OpS, ir.OpSDG, ir.OpCNOT, ir.OpCZ, ir.OpSWAP:
				if g.noDEM == "" {
					g.noDEM = fmt.Sprintf("an IF branch applies %s, so how an error spreads depends on each shot's measured outcome", b.Kind)
				}
			default:
				return po, fmt.Errorf("sdk: IF branches may only apply Clifford gates (H, S, SDG, X, Y, Z, CNOT, CZ, SWAP), found %s", b.Kind)
			}
			noise, err := gateNoise(b, p)
			if err != nil {
				return po, err
			}
			if len(noise) > 0 && g.noDEM == "" {
				g.noDEM = fmt.Sprintf("noise acts on the conditional %s, which runs only on some shots", b.Kind)
			}
		}
	}
	return po, nil
}

// propagate runs the frame from op index `from` (after its noise when
// afterNoise) and returns the final per-classical-bit flips.
func (g *programQEC) propagate(x, z []byte, from int, inject func(loc pauliLocation, x, z []byte), init []byte, measErr func(p float64) bool) []byte {
	flip := make([]byte, g.nc)
	copy(flip, init)
	for i := from; i < len(g.ops); i++ {
		o := g.ops[i]
		switch o.kind {
		case ir.OpH:
			q := o.q[0]
			x[q], z[q] = z[q], x[q]
		case ir.OpS, ir.OpSDG:
			z[o.q[0]] ^= x[o.q[0]]
		case ir.OpCNOT:
			c, t := o.q[0], o.q[1]
			x[t] ^= x[c]
			z[c] ^= z[t]
		case ir.OpCZ:
			a, b := o.q[0], o.q[1]
			z[a] ^= x[b]
			z[b] ^= x[a]
		case ir.OpSWAP:
			a, b := o.q[0], o.q[1]
			x[a], x[b] = x[b], x[a]
			z[a], z[b] = z[b], z[a]
		case ir.OpMEASURE:
			for k, q := range o.q {
				flip[o.cbits[k]] = x[q]
				if measErr != nil && o.flip[k] > 0 && measErr(o.flip[k]) {
					flip[o.cbits[k]] ^= 1
				}
				z[q] = 0 // a Z on a Z eigenstate is a global phase
			}
		case ir.OpRESET:
			for _, q := range o.q {
				x[q], z[q] = 0, 0
			}
		case ir.OpIF:
			var c byte
			for _, b := range o.condBits {
				c ^= flip[b]
			}
			if c == 1 { // the other branch runs: frame gains Then (+) Else
				for q := range x {
					x[q] ^= o.diffX[q]
					z[q] ^= o.diffZ[q]
				}
			}
		}
		if inject != nil {
			for _, loc := range o.noise {
				inject(loc, x, z)
			}
		}
	}
	return flip
}

func (g *programQEC) signature(flip []byte) (dets, obs []int) {
	fd := make([]byte, len(g.detectors))
	fo := make([]byte, len(g.obs))
	for b, f := range flip {
		if f == 0 {
			continue
		}
		for _, d := range g.cbitToDet[b] {
			fd[d] ^= 1
		}
		for _, k := range g.cbitToObs[b] {
			fo[k] ^= 1
		}
	}
	for d, v := range fd {
		if v == 1 {
			dets = append(dets, d)
		}
	}
	for k, v := range fo {
		if v == 1 {
			obs = append(obs, k)
		}
	}
	return dets, obs
}

func (g *programQEC) dem() []DEMMechanism {
	merged := map[string]*DEMMechanism{}
	var order []string
	for i, o := range g.ops {
		for _, loc := range o.noise {
			for _, ch := range loc.choices {
				x, z := make([]byte, g.nq), make([]byte, g.nq)
				nq := 1
				if ch.two {
					nq = 2
				}
				for k := 0; k < nq; k++ {
					x[ch.q[k]] ^= ch.x[k]
					z[ch.q[k]] ^= ch.z[k]
				}
				dets, obs := g.signature(g.propagate(x, z, i+1, nil, nil, nil))
				if len(dets) == 0 && len(obs) == 0 {
					continue
				}
				key := fmt.Sprint(dets, obs)
				if m, ok := merged[key]; ok {
					m.P = m.P*(1-ch.prob) + ch.prob*(1-m.P)
				} else {
					merged[key] = &DEMMechanism{P: ch.prob, Detectors: dets, Observables: obs}
					order = append(order, key)
				}
			}
		}
	}
	// Measurement errors flip one recorded bit, unless a later MEASURE
	// overwrites it.
	for i, o := range g.ops {
		for k, p := range o.flip {
			if p <= 0 {
				continue
			}
			init := make([]byte, g.nc)
			init[o.cbits[k]] = 1
			dets, obs := g.signature(g.propagate(make([]byte, g.nq), make([]byte, g.nq), i+1, nil, init, nil))
			if len(dets) == 0 && len(obs) == 0 {
				continue
			}
			key := fmt.Sprint(dets, obs)
			if m, ok := merged[key]; ok {
				m.P = m.P*(1-p) + p*(1-m.P)
			} else {
				merged[key] = &DEMMechanism{P: p, Detectors: dets, Observables: obs}
				order = append(order, key)
			}
		}
	}
	out := make([]DEMMechanism, 0, len(order))
	for _, k := range order {
		out = append(out, *merged[k])
	}
	return out
}

func (g *programQEC) sample(ctx context.Context, shots int, seed int64) (dets, obs [][]byte, err error) {
	rng := rand.New(rand.NewSource(seed))
	x, z := make([]byte, g.nq), make([]byte, g.nq)
	for s := 0; s < shots; s++ {
		if s&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
		}
		clear(x)
		clear(z)
		flip := g.propagate(x, z, 0, func(loc pauliLocation, x, z []byte) {
			if rng.Float64() >= loc.p {
				return
			}
			c := loc.choices[rng.Intn(len(loc.choices))]
			nq := 1
			if c.two {
				nq = 2
			}
			for k := 0; k < nq; k++ {
				x[c.q[k]] ^= c.x[k]
				z[c.q[k]] ^= c.z[k]
			}
		}, nil, func(p float64) bool { return rng.Float64() < p })
		dl, ol := g.signature(flip)
		fd := make([]byte, len(g.detectors))
		for _, d := range dl {
			fd[d] = 1
		}
		fo := make([]byte, len(g.obs))
		for _, k := range ol {
			fo[k] = 1
		}
		dets = append(dets, fd)
		obs = append(obs, fo)
	}
	return dets, obs, nil
}

// applyClifford applies one gate to the tableau.
func applyClifford(t *engine.Tableau, op ir.Op) {
	q := op.Qubits
	switch op.Kind {
	case ir.OpH:
		t.H(q[0])
	case ir.OpS:
		t.S(q[0])
	case ir.OpSDG:
		t.S(q[0])
		t.S(q[0])
		t.S(q[0])
	case ir.OpX:
		t.X(q[0])
	case ir.OpY:
		t.Y(q[0])
	case ir.OpZ:
		t.Z(q[0])
	case ir.OpCNOT:
		t.CNOT(q[0], q[1])
	case ir.OpCZ:
		t.H(q[1])
		t.CNOT(q[0], q[1])
		t.H(q[1])
	case ir.OpSWAP:
		t.CNOT(q[0], q[1])
		t.CNOT(q[1], q[0])
		t.CNOT(q[0], q[1])
	}
}

func applyPauli(t *engine.Tableau, c pauliChoice) {
	n := 1
	if c.two {
		n = 2
	}
	for k := 0; k < n; k++ {
		switch {
		case c.x[k] == 1 && c.z[k] == 1:
			t.Y(c.q[k])
		case c.x[k] == 1:
			t.X(c.q[k])
		case c.z[k] == 1:
			t.Z(c.q[k])
		}
	}
}

// runTableau executes the circuit once on a stabilizer tableau, with noise
// when noisy is set, and returns the final classical register.
func (g *programQEC) runTableau(rng *rand.Rand, noisy bool) ([]int, error) {
	creg, _, err := g.runTableauBranches(rng, noisy)
	return creg, err
}

// runTableauBranches also returns, for each IF in program order, whether its
// Then branch ran. The branch is read from the recorded (possibly flipped)
// classical register, exactly as the hardware would.
func (g *programQEC) runTableauBranches(rng *rand.Rand, noisy bool) ([]int, []bool, error) {
	var taken []bool
	t := engine.NewTableau(g.nq)
	creg := make([]int, g.nc)
	fault := func(locs []pauliLocation) {
		if !noisy {
			return
		}
		for _, loc := range locs {
			if rng.Float64() < loc.p {
				applyPauli(t, loc.choices[rng.Intn(len(loc.choices))])
			}
		}
	}
	for _, o := range g.ops {
		switch o.kind {
		case ir.OpMEASURE:
			for k, q := range o.q {
				creg[o.cbits[k]] = t.MeasureZ(q, rng)
				if noisy && o.flip[k] > 0 && rng.Float64() < o.flip[k] {
					creg[o.cbits[k]] ^= 1
				}
			}
		case ir.OpRESET:
			for _, q := range o.q {
				if t.MeasureZ(q, rng) == 1 {
					t.X(q)
				}
			}
		case ir.OpIF:
			var ok bool
			if o.wholeReg {
				v := 0
				for i, bit := range creg {
					if bit != 0 && i < 62 {
						v |= 1 << i
					}
				}
				ok = v == o.condEq
			} else if len(o.condBits) == 2 {
				ok = creg[o.condBits[0]] == creg[o.condBits[1]]
			} else {
				ok = creg[o.condBits[0]] == o.condEq
			}
			taken = append(taken, ok)
			branch := o.elseOps
			if ok {
				branch = o.thenOps
			}
			for _, b := range branch {
				if b.Kind == ir.OpBARRIER {
					continue
				}
				applyClifford(t, b)
				if noisy {
					locs, err := gateNoise(b, g.prog)
					if err != nil {
						return nil, nil, err
					}
					fault(locs)
				}
			}
		default:
			applyClifford(t, ir.Op{Kind: o.kind, Qubits: o.q})
			fault(o.noise)
		}
	}
	return creg, taken, nil
}

// parities returns each detector's and observable's parity of creg.
func (g *programQEC) parities(creg []int) []int {
	var par []int
	for _, bits := range append(append([][]int(nil), g.detectors...), g.obs...) {
		v := 0
		for _, b := range bits {
			v ^= creg[b]
		}
		par = append(par, v)
	}
	return par
}

// reference runs the noiseless circuit several times and returns the
// parities, failing if one varies (the annotation is not deterministic).
func (g *programQEC) reference(seed int64) ([]int, error) {
	rng := rand.New(rand.NewSource(seed))
	var ref []int
	for shot := 0; shot < 16; shot++ {
		creg, err := g.runTableau(rng, false)
		if err != nil {
			return nil, err
		}
		par := g.parities(creg)
		if ref == nil {
			ref = par
			continue
		}
		for i := range par {
			if par[i] != ref[i] {
				if i < len(g.detectors) {
					return nil, fmt.Errorf("sdk: DETECTOR %d is not deterministic without noise", i)
				}
				return nil, fmt.Errorf("sdk: OBSERVABLE_INCLUDE %d is not deterministic without noise", i-len(g.detectors))
			}
		}
	}
	return ref, nil
}

func (g *programQEC) checkDeterministic(seed int64) error {
	_, err := g.reference(seed)
	return err
}

// sampleExact draws noisy shots on a stabilizer tableau, one full
// simulation per shot, and returns detection events and observable flips.
func (g *programQEC) sampleExact(ctx context.Context, shots int, seed int64) (dets, obs [][]byte, err error) {
	ref, err := g.reference(seed)
	if err != nil {
		return nil, nil, err
	}
	rng := rand.New(rand.NewSource(seed + 1))
	nd := len(g.detectors)
	for s := 0; s < shots; s++ {
		if s&63 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
		}
		creg, err := g.runTableau(rng, true)
		if err != nil {
			return nil, nil, err
		}
		par := g.parities(creg)
		d := make([]byte, nd)
		o := make([]byte, len(g.obs))
		for i := range par {
			bit := byte(par[i] ^ ref[i])
			if i < nd {
				d[i] = bit
			} else {
				o[i-nd] = bit
			}
		}
		dets = append(dets, d)
		obs = append(obs, o)
	}
	return dets, obs, nil
}

// DetectorErrorModel returns the program's detector error model. The
// program must be a Clifford circuit with Pauli noise and DETECTOR /
// OBSERVABLE_INCLUDE annotations whose parities are deterministic without
// noise (checked on a stabilizer tableau).
func (p *Program) DetectorErrorModel() ([]DEMMechanism, error) {
	g, err := newProgramQEC(p.prog)
	if err != nil {
		return nil, err
	}
	if err := g.checkDeterministic(1); err != nil {
		return nil, err
	}
	if g.noDEM != "" {
		return nil, fmt.Errorf("sdk: this circuit has no fixed detector error model: %s. SampleDetectors still samples it exactly", g.noDEM)
	}
	return g.dem(), nil
}

// SampleDetectors draws noisy shots by Pauli-frame simulation and returns
// each shot's detection events (detector parity flips) and observable flips.
func (p *Program) SampleDetectors(ctx context.Context, shots int, seed int64) (dets, obs [][]byte, err error) {
	g, err := newProgramQEC(p.prog)
	if err != nil {
		return nil, nil, err
	}
	if g.noDEM != "" {
		return g.sampleExact(ctx, shots, seed)
	}
	if err := g.checkDeterministic(1); err != nil {
		return nil, nil, err
	}
	return g.sample(ctx, shots, seed)
}

func programQECFromSpec(ctx context.Context, spec QECSpec) (map[string]any, error) {
	p, err := Parse(spec.Source)
	if err != nil {
		return nil, err
	}
	if g, gerr := newProgramQEC(p.prog); gerr == nil && g.noDEM != "" {
		// No fixed error model: report exact stabilizer-sampled statistics.
		out := map[string]any{"detectors": len(g.detectors), "observables": len(g.obs), "clbits": g.nc, "dem": nil, "no_dem_reason": g.noDEM}
		if spec.Shots > 0 {
			var seed int64 = 1
			if spec.Seed != "" {
				if _, err := fmt.Sscan(spec.Seed, &seed); err != nil {
					return nil, fmt.Errorf("sdk: seed must be a decimal integer")
				}
			}
			dets, obs, err := g.sampleExact(ctx, spec.Shots, seed)
			if err != nil {
				return nil, err
			}
			rates := make([]float64, len(g.detectors))
			flips := make([]float64, len(g.obs))
			for s := range dets {
				for i, b := range dets[s] {
					rates[i] += float64(b) / float64(spec.Shots)
				}
				for i, b := range obs[s] {
					flips[i] += float64(b) / float64(spec.Shots)
				}
			}
			out["sampled"] = map[string]any{"shots": spec.Shots, "method": "exact stabilizer simulation", "detection_rates": rates, "observable_flip_rates": flips}
		}
		return out, nil
	}
	dem, err := p.DetectorErrorModel()
	if err != nil {
		return nil, err
	}
	if len(dem) > 20000 {
		return nil, fmt.Errorf("sdk: detector error model too large to return (%d mechanisms)", len(dem))
	}
	out := map[string]any{"detectors": len(p.prog.Detectors), "observables": len(p.prog.LogicalObservables), "clbits": p.prog.Clbits(), "mechanisms": len(dem), "dem": DEMText(dem)}
	if spec.Shots > 0 {
		var seed int64 = 1
		if spec.Seed != "" {
			if _, err := fmt.Sscan(spec.Seed, &seed); err != nil {
				return nil, fmt.Errorf("sdk: seed must be a decimal integer")
			}
		}
		r, err := p.LogicalErrorRate(ctx, spec.Shots, seed)
		if err != nil {
			return nil, err
		}
		out["decoded"] = map[string]any{"shots": r.Shots, "failures": r.Failures, "logical_error_rate": r.LogicalRate, "ci95": []float64{r.Low, r.High}, "bp_convergence": r.BPConvergence, "decoder": "bp-min-sum+osd-cs"}
	}
	return out, nil
}

// DecodedResult is a logical error estimate for an annotated program.
type DecodedResult struct {
	Shots, Failures int
	LogicalRate     float64
	Low, High       float64 // 95% Wilson interval
	Detectors       int
	Observables     int
	Mechanisms      int
	BPConvergence   float64
	// Method is "fixed-dem", or "branch-conditioned" for circuits whose
	// feed-forward has no fixed error model: each shot is decoded against
	// the detector error model of the circuit it actually executed.
	Method string
	// BranchPatterns counts distinct executed branch patterns (models built).
	BranchPatterns int
	// BranchLogicalChanges counts shots whose executed circuit has a
	// different noiseless logical value than the intended one (an error
	// flipped a condition and the branches differ by more than a Pauli);
	// no decoder can correct these, and they count as failures.
	BranchLogicalChanges int
	// UndecodableShots counts shots whose executed circuit has detectors
	// that are not deterministic, so no model exists; they count as failures.
	UndecodableShots int
}

// resolve returns the circuit actually executed for one branch pattern: each
// IF replaced by the ops of the branch taken, with their gate noise.
func (g *programQEC) resolve(taken []bool) (*programQEC, error) {
	r := &programQEC{nq: g.nq, nc: g.nc, detectors: g.detectors, obs: g.obs, cbitToDet: g.cbitToDet, cbitToObs: g.cbitToObs, prog: g.prog}
	k := 0
	for _, o := range g.ops {
		if o.kind != ir.OpIF {
			r.ops = append(r.ops, o)
			continue
		}
		if k >= len(taken) {
			return nil, fmt.Errorf("sdk: branch pattern shorter than the IFs")
		}
		branch := o.elseOps
		if taken[k] {
			branch = o.thenOps
		}
		k++
		for _, b := range branch {
			if b.Kind == ir.OpBARRIER {
				continue
			}
			noise, err := gateNoise(b, g.prog)
			if err != nil {
				return nil, err
			}
			r.ops = append(r.ops, pop{kind: b.Kind, q: b.Qubits, noise: noise})
		}
	}
	return r, nil
}

// branchReference returns the noiseless detector and observable parities for
// one branch pattern. It first uses noiseless runs of the original circuit
// that took the same branches (so parities that read the measurements which
// chose the branch stay correct); a pattern only errors can produce falls
// back to the resolved circuit's own reference. ok is false when neither is
// deterministic.
func (g *programQEC) branchReference(taken []bool, seed int64) (ref []int, fromOriginal, ok bool) {
	rng := rand.New(rand.NewSource(seed + 7))
	matches := 0
	for try := 0; try < 4096 && matches < 8; try++ {
		creg, tk, err := g.runTableauBranches(rng, false)
		if err != nil || len(tk) != len(taken) {
			return nil, false, false
		}
		same := true
		for i := range tk {
			same = same && tk[i] == taken[i]
		}
		if !same {
			continue
		}
		par := g.parities(creg)
		if ref == nil {
			ref = par
		} else {
			for i := range par {
				if par[i] != ref[i] {
					return nil, false, false
				}
			}
		}
		matches++
	}
	if ref != nil {
		return ref, true, true
	}
	r, err := g.resolve(taken)
	if err != nil {
		return nil, false, false
	}
	rref, err := r.reference(seed)
	if err != nil {
		return nil, false, false
	}
	return rref, false, true
}

// demDecoder builds a BP+OSD decoder and the observable matrix for a DEM.
func demDecoder(dem []DEMMechanism, nd, no int) (*BPDecoder, BitMatrix, error) {
	l := make(BitMatrix, no)
	for i := range l {
		l[i] = make([]byte, len(dem))
	}
	if len(dem) == 0 || nd == 0 {
		return nil, l, nil
	}
	h := make(BitMatrix, nd)
	for i := range h {
		h[i] = make([]byte, len(dem))
	}
	priors := make([]float64, len(dem))
	for j, m := range dem {
		for _, d := range m.Detectors {
			h[d][j] = 1
		}
		for _, k := range m.Observables {
			l[k][j] = 1
		}
		priors[j] = math.Min(math.Max(m.P, 1e-12), 0.49)
	}
	dec, err := newBPDecoderPriors(h, priors, true)
	return dec, l, err
}

// branchConditionedRate decodes each shot against the detector error model
// of the circuit it executed. Models are cached per branch pattern.
func (g *programQEC) branchConditionedRate(ctx context.Context, shots int, seed int64) (*DecodedResult, error) {
	ref, err := g.reference(seed)
	if err != nil {
		return nil, err
	}
	nd := len(g.detectors)
	type model struct {
		ok   bool
		ref  []int
		dec  *BPDecoder
		l    BitMatrix
		mech int
	}
	cache := map[string]*model{}
	res := &DecodedResult{Shots: shots, Detectors: nd, Observables: len(g.obs), Method: "branch-conditioned"}
	rng := rand.New(rand.NewSource(seed + 1))
	converged := 0
	for s := 0; s < shots; s++ {
		if s&63 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		creg, taken, err := g.runTableauBranches(rng, true)
		if err != nil {
			return nil, err
		}
		key := make([]byte, len(taken))
		for i, t := range taken {
			key[i] = '0'
			if t {
				key[i] = '1'
			}
		}
		m := cache[string(key)]
		if m == nil {
			if len(cache) >= 4096 {
				return nil, fmt.Errorf("sdk: more than 4096 distinct branch patterns; branch-conditioned decoding is limited to 4096 models")
			}
			m = &model{}
			if r, err := g.resolve(taken); err != nil {
				return nil, err
			} else if rref, _, ok := g.branchReference(taken, seed); ok {
				dem := r.dem()
				m.ok, m.ref, m.mech = true, rref, len(dem)
				if m.dec, m.l, err = demDecoder(dem, nd, len(g.obs)); err != nil {
					return nil, err
				}
			}
			cache[string(key)] = m
			res.Mechanisms = max(res.Mechanisms, m.mech)
		}
		if !m.ok {
			res.UndecodableShots++
			res.Failures++
			continue
		}
		par := g.parities(creg)
		syn := make([]byte, nd)
		for i := 0; i < nd; i++ {
			syn[i] = byte(par[i] ^ m.ref[i])
		}
		pred := make([]byte, len(g.obs))
		if m.dec != nil && anyBit(syn) {
			r, err := m.dec.Decode(syn)
			if err != nil {
				return nil, err
			}
			if r.Converged {
				converged++
			}
			pred = m.l.MulVec(r.Correction)
		} else {
			converged++
		}
		changed, failed := false, false
		for k := range g.obs {
			if m.ref[nd+k] != ref[nd+k] {
				changed = true
			}
			// corrected outcome versus the intended noiseless value
			if byte(par[nd+k])^pred[k] != byte(ref[nd+k]) {
				failed = true
			}
		}
		if changed {
			res.BranchLogicalChanges++
		}
		if failed {
			res.Failures++
		}
	}
	res.BranchPatterns = len(cache)
	res.LogicalRate = float64(res.Failures) / float64(shots)
	res.Low, res.High = wilson(res.Failures, shots)
	res.BPConvergence = float64(converged) / float64(shots)
	return res, nil
}

// LogicalErrorRate samples the program and decodes every shot with BP+OSD
// on its detector error model; a shot fails when the predicted observable
// flips differ from the sampled ones.
func (p *Program) LogicalErrorRate(ctx context.Context, shots int, seed int64) (*DecodedResult, error) {
	if shots < 1 || shots > 1000000 {
		return nil, fmt.Errorf("sdk: shots must be in 1..1000000")
	}
	g, err := newProgramQEC(p.prog)
	if err != nil {
		return nil, err
	}
	if len(g.obs) == 0 {
		return nil, fmt.Errorf("sdk: a logical error rate needs OBSERVABLE_INCLUDE")
	}
	if err := g.checkDeterministic(seed); err != nil {
		return nil, err
	}
	if g.noDEM != "" {
		return g.branchConditionedRate(ctx, shots, seed)
	}
	dem := g.dem()
	res := &DecodedResult{Shots: shots, Detectors: len(g.detectors), Observables: len(g.obs), Mechanisms: len(dem), Method: "fixed-dem", BranchPatterns: 1}
	dets, obs, err := g.sample(ctx, shots, seed)
	if err != nil {
		return nil, err
	}
	var dec *BPDecoder
	l := make(BitMatrix, len(g.obs))
	for i := range l {
		l[i] = make([]byte, len(dem))
	}
	if len(dem) > 0 && len(g.detectors) > 0 {
		h := make(BitMatrix, len(g.detectors))
		for i := range h {
			h[i] = make([]byte, len(dem))
		}
		priors := make([]float64, len(dem))
		for j, m := range dem {
			for _, d := range m.Detectors {
				h[d][j] = 1
			}
			for _, k := range m.Observables {
				l[k][j] = 1
			}
			priors[j] = math.Min(math.Max(m.P, 1e-12), 0.49)
		}
		if dec, err = newBPDecoderPriors(h, priors, true); err != nil {
			return nil, err
		}
	}
	converged := 0
	for s := range dets {
		if s&63 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		pred := make([]byte, len(g.obs))
		if dec != nil && anyBit(dets[s]) {
			r, err := dec.Decode(dets[s])
			if err != nil {
				return nil, err
			}
			if r.Converged {
				converged++
			}
			pred = l.MulVec(r.Correction)
		} else {
			converged++
		}
		if !equalBits(pred, obs[s]) {
			res.Failures++
		}
	}
	res.LogicalRate = float64(res.Failures) / float64(shots)
	res.Low, res.High = wilson(res.Failures, shots)
	res.BPConvergence = float64(converged) / float64(shots)
	return res, nil
}
