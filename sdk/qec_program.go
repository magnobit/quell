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
}

func newProgramQEC(p *ir.Program) (*programQEC, error) {
	if len(p.Detectors) == 0 && len(p.LogicalObservables) == 0 {
		return nil, fmt.Errorf("sdk: the program declares no DETECTOR or OBSERVABLE_INCLUDE")
	}
	if p.NoiseAmplitudeDamping > 0 {
		return nil, fmt.Errorf("sdk: amplitude damping is not a Pauli channel; detector error models need Pauli noise")
	}
	g := &programQEC{nq: max(1, p.NumQubits), nc: p.Clbits(), detectors: p.Detectors, obs: p.LogicalObservables}
	one := func(q int, x, z byte, prob float64) pauliChoice {
		return pauliChoice{prob: prob, q: [2]int{q}, x: [2]byte{x}, z: [2]byte{z}}
	}
	dep1 := func(q int, p float64) pauliLocation {
		return pauliLocation{p, []pauliChoice{one(q, 1, 0, p/3), one(q, 1, 1, p/3), one(q, 0, 1, p/3)}}
	}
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
			seen := map[int]bool{}
			for _, q := range op.Qubits {
				if seen[q] {
					continue
				}
				seen[q] = true
				if p.NoiseDepolarizing > 0 {
					po.noise = append(po.noise, dep1(q, p.NoiseDepolarizing))
				}
				if p.NoisePhaseDamping > 0 {
					po.noise = append(po.noise, pauliLocation{p.NoisePhaseDamping, []pauliChoice{one(q, 0, 1, p.NoisePhaseDamping)}})
				}
				if p.NoiseBitFlip > 0 {
					po.noise = append(po.noise, pauliLocation{p.NoiseBitFlip, []pauliChoice{one(q, 1, 0, p.NoiseBitFlip)}})
				}
			}
			for _, r := range p.NoiseRules {
				if r.P <= 0 || r.Channel == ir.MeasureFlipChannel || !r.MatchesGate(string(op.Kind)) {
					continue
				}
				switch r.Channel {
				case "amplitude_damping", ir.KrausChannel:
					return fmt.Errorf("sdk: noise rule %s is not a Pauli channel; detector error models need Pauli noise", r.String())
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
						po.noise = append(po.noise, pauliLocation{r.P, ch})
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
						po.noise = append(po.noise, dep1(q, r.P))
					case "phase_damping", "phase_flip":
						po.noise = append(po.noise, pauliLocation{r.P, []pauliChoice{one(q, 0, 1, r.P)}})
					case "bit_flip":
						po.noise = append(po.noise, pauliLocation{r.P, []pauliChoice{one(q, 1, 0, r.P)}})
					}
				}
			}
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

// feedForward accepts IF on one classical bit (c[k] == v) or on two
// (c[a] == c[b]) whose branches apply only Pauli gates without noise.
func (g *programQEC) feedForward(op ir.Op, p *ir.Program) (pop, error) {
	po := pop{kind: ir.OpIF, condEq: op.CondEq, diffX: make([]byte, g.nq), diffZ: make([]byte, g.nq)}
	switch {
	case op.CondCbit < 0:
		return po, fmt.Errorf("sdk: IF on the whole classical register is not supported in detector error models; test single bits (IF c[k] == 1)")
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
	noisy := p.NoiseDepolarizing > 0 || p.NoisePhaseDamping > 0 || p.NoiseBitFlip > 0
	for _, branch := range [][]ir.Op{po.thenOps, po.elseOps} {
		for _, b := range branch {
			switch b.Kind {
			case ir.OpBARRIER:
				continue
			case ir.OpX, ir.OpY, ir.OpZ:
			default:
				return po, fmt.Errorf("sdk: IF branches may only apply Pauli gates (X, Y, Z) in detector error models, found %s", b.Kind)
			}
			hit := noisy
			for _, r := range p.NoiseRules {
				if r.P > 0 && r.Channel != ir.MeasureFlipChannel && r.MatchesGate(string(b.Kind)) && r.OnQubit(b.Qubits[0]) {
					hit = true
				}
			}
			if hit {
				return po, fmt.Errorf("sdk: noise acts on the conditional %s; scope NOISE with ON so it skips gates inside IF (their execution depends on measurement results)", b.Kind)
			}
			q := b.Qubits[0]
			if b.Kind == ir.OpX || b.Kind == ir.OpY {
				po.diffX[q] ^= 1
			}
			if b.Kind == ir.OpZ || b.Kind == ir.OpY {
				po.diffZ[q] ^= 1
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

// checkDeterministic runs the noiseless circuit on a stabilizer tableau
// several times and fails if a detector or observable parity varies.
func (g *programQEC) checkDeterministic(seed int64) error {
	rng := rand.New(rand.NewSource(seed))
	var ref []int
	for shot := 0; shot < 16; shot++ {
		t := engine.NewTableau(g.nq)
		creg := make([]int, g.nc)
		for _, o := range g.ops {
			switch o.kind {
			case ir.OpH:
				t.H(o.q[0])
			case ir.OpS:
				t.S(o.q[0])
			case ir.OpSDG:
				t.S(o.q[0])
				t.S(o.q[0])
				t.S(o.q[0])
			case ir.OpX:
				t.X(o.q[0])
			case ir.OpY:
				t.Y(o.q[0])
			case ir.OpZ:
				t.Z(o.q[0])
			case ir.OpCNOT:
				t.CNOT(o.q[0], o.q[1])
			case ir.OpCZ:
				t.H(o.q[1])
				t.CNOT(o.q[0], o.q[1])
				t.H(o.q[1])
			case ir.OpSWAP:
				t.CNOT(o.q[0], o.q[1])
				t.CNOT(o.q[1], o.q[0])
				t.CNOT(o.q[0], o.q[1])
			case ir.OpMEASURE:
				for k, q := range o.q {
					creg[o.cbits[k]] = t.MeasureZ(q, rng)
				}
			case ir.OpRESET:
				for _, q := range o.q {
					if t.MeasureZ(q, rng) == 1 {
						t.X(q)
					}
				}
			case ir.OpIF:
				var ok bool
				if len(o.condBits) == 2 {
					ok = creg[o.condBits[0]] == creg[o.condBits[1]]
				} else {
					ok = creg[o.condBits[0]] == o.condEq
				}
				branch := o.elseOps
				if ok {
					branch = o.thenOps
				}
				for _, b := range branch {
					switch b.Kind {
					case ir.OpX:
						t.X(b.Qubits[0])
					case ir.OpY:
						t.Y(b.Qubits[0])
					case ir.OpZ:
						t.Z(b.Qubits[0])
					}
				}
			}
		}
		var par []int
		for _, bits := range append(append([][]int(nil), g.detectors...), g.obs...) {
			v := 0
			for _, b := range bits {
				v ^= creg[b]
			}
			par = append(par, v)
		}
		if ref == nil {
			ref = par
			continue
		}
		for i := range par {
			if par[i] != ref[i] {
				if i < len(g.detectors) {
					return fmt.Errorf("sdk: DETECTOR %d is not deterministic without noise", i)
				}
				return fmt.Errorf("sdk: OBSERVABLE_INCLUDE %d is not deterministic without noise", i-len(g.detectors))
			}
		}
	}
	return nil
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
	return g.dem(), nil
}

// SampleDetectors draws noisy shots by Pauli-frame simulation and returns
// each shot's detection events (detector parity flips) and observable flips.
func (p *Program) SampleDetectors(ctx context.Context, shots int, seed int64) (dets, obs [][]byte, err error) {
	g, err := newProgramQEC(p.prog)
	if err != nil {
		return nil, nil, err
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
	dem := g.dem()
	res := &DecodedResult{Shots: shots, Detectors: len(g.detectors), Observables: len(g.obs), Mechanisms: len(dem)}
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
