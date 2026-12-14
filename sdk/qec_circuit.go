// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strconv"
	"strings"
)

// Circuit-level QEC: a Z-basis memory experiment for a CSS code with
// circuit noise, its detectors and logical observables, the detector error
// model (DEM) derived from it by Pauli-frame propagation, Monte Carlo
// sampling of the noisy circuit, and BP+OSD decoding on the DEM.
//
// Layout: data qubits 0..n-1, one ancilla per X check, then one per Z
// check. Each round resets the ancillas, measures every X check (ancilla
// in |+>, CNOT ancilla->data) and every Z check (CNOT data->ancilla), and
// measures the ancillas. The data starts in |0...0> and is measured in Z
// at the end.
//
// Noise (parameter p, "circuit-level depolarizing"): X flip with
// probability p after every reset and before every measurement; one-qubit
// depolarizing p on every data qubit at the start of each round; two-qubit
// depolarizing p (each non-identity Pauli p/15) after every CNOT.

type cop struct {
	kind  byte // 'R' reset, 'H', 'C' cnot, 'M' measure, 'D' dep1, 'E' dep2, 'F' X flip
	a, b  int
	meas  int // measurement index for 'M'
	fault int // fault-location index for noise ops
}

// MemoryExperiment is a noisy syndrome-extraction circuit with its
// detectors and observables.
type MemoryExperiment struct {
	Code        *CSSCode
	Rounds      int
	P           float64
	Basis       string // "Z" or "X"
	Depth       int    // CNOT moments per round
	NumQubits   int
	NumMeas     int
	Detectors   [][]int // measurement indices whose parity is deterministic without noise
	Observables [][]int // measurement indices whose parity is logical Z_k
	ops         []cop
	faults      int
	measToDet   [][]int
	measToObs   [][]int
	faultIdx    []int
}

// NewMemoryExperiment builds a Z-basis memory experiment with rounds of
// syndrome extraction (rounds >= 1) under circuit-level noise p.
func NewMemoryExperiment(code *CSSCode, rounds int, p float64) (*MemoryExperiment, error) {
	return NewMemoryExperimentWith(code, rounds, p, MemoryOptions{})
}

// MemoryOptions selects the memory basis and idle noise.
type MemoryOptions struct {
	// Basis is "Z" (default: data in |0...0>, logical Z observables) or "X"
	// (data in |+...+>, logical X observables).
	Basis string
	// Idle adds one-qubit depolarizing noise p on every qubit that is idle
	// during a CNOT moment. CNOTs are packed into moments as early as their
	// qubits allow, so the schedule's depth sets how much idling there is.
	Idle bool
}

// NewMemoryExperimentWith builds a memory experiment with options.
func NewMemoryExperimentWith(code *CSSCode, rounds int, p float64, opt MemoryOptions) (*MemoryExperiment, error) {
	if rounds < 1 || rounds > 100 {
		return nil, fmt.Errorf("sdk: rounds must be in 1..100")
	}
	if p < 0 || p >= 0.5 {
		return nil, fmt.Errorf("sdk: circuit noise p must be in [0, 0.5)")
	}
	basis := strings.ToUpper(opt.Basis)
	if basis == "" {
		basis = "Z"
	}
	if basis != "Z" && basis != "X" {
		return nil, fmt.Errorf("sdk: memory basis must be Z or X")
	}
	n, mx, mz := code.N, len(code.HX), len(code.HZ)
	e := &MemoryExperiment{Code: code, Rounds: rounds, P: p, NumQubits: n + mx + mz, Basis: basis}
	add := func(o cop) {
		if strings.ContainsRune("DEF", rune(o.kind)) {
			o.fault = e.faults
			e.faults++
		}
		e.ops = append(e.ops, o)
	}
	measure := func(q int) int {
		add(cop{kind: 'F', a: q})
		m := e.NumMeas
		add(cop{kind: 'M', a: q, meas: m})
		e.NumMeas++
		return m
	}
	for q := 0; q < n; q++ {
		add(cop{kind: 'R', a: q})
		add(cop{kind: 'F', a: q})
		if basis == "X" {
			add(cop{kind: 'H', a: q})
		}
	}
	// CNOTs of one round in schedule order: (control, target).
	var cnots [][2]int
	if len(code.XSchedule) == mx && len(code.ZSchedule) == mz && mx+mz > 0 {
		for t := 0; t < 4; t++ {
			for j, sl := range code.XSchedule {
				if q := sl[t]; q >= 0 {
					cnots = append(cnots, [2]int{n + j, q})
				}
			}
			for j, sl := range code.ZSchedule {
				if q := sl[t]; q >= 0 {
					cnots = append(cnots, [2]int{q, n + mx + j})
				}
			}
		}
	} else {
		for j, row := range code.HX {
			for q, b := range row {
				if b == 1 {
					cnots = append(cnots, [2]int{n + j, q})
				}
			}
		}
		for j, row := range code.HZ {
			for q, b := range row {
				if b == 1 {
					cnots = append(cnots, [2]int{q, n + mx + j})
				}
			}
		}
	}
	// As-soon-as-possible moments (keeps every qubit's gate order).
	last := make([]int, e.NumQubits)
	var moments [][][2]int
	for _, c := range cnots {
		m := max(last[c[0]], last[c[1]])
		if m == len(moments) {
			moments = append(moments, nil)
		}
		moments[m] = append(moments[m], c)
		last[c[0]], last[c[1]] = m+1, m+1
	}
	e.Depth = len(moments)
	mX := make([][]int, rounds)
	mZ := make([][]int, rounds)
	for r := 0; r < rounds; r++ {
		for q := 0; q < n; q++ {
			add(cop{kind: 'D', a: q})
		}
		for j := 0; j < mx+mz; j++ {
			add(cop{kind: 'R', a: n + j})
			add(cop{kind: 'F', a: n + j})
		}
		for j := range code.HX {
			add(cop{kind: 'H', a: n + j})
		}
		for _, mom := range moments {
			busy := make([]bool, e.NumQubits)
			for _, c := range mom {
				add(cop{kind: 'C', a: c[0], b: c[1]})
				add(cop{kind: 'E', a: c[0], b: c[1]})
				busy[c[0]], busy[c[1]] = true, true
			}
			if opt.Idle {
				for q := 0; q < e.NumQubits; q++ {
					if !busy[q] {
						add(cop{kind: 'D', a: q})
					}
				}
			}
		}
		for j := range code.HX {
			add(cop{kind: 'H', a: n + j})
		}
		for j := range code.HX {
			mX[r] = append(mX[r], measure(n+j))
		}
		for j := range code.HZ {
			mZ[r] = append(mZ[r], measure(n+mx+j))
		}
	}
	final := make([]int, n)
	for q := 0; q < n; q++ {
		if basis == "X" {
			add(cop{kind: 'H', a: q})
		}
		final[q] = measure(q)
	}
	// Checks of the memory basis are deterministic from round 0 and
	// against the final data measurement; the other type only between rounds.
	same, other, mSame, mOther := code.HZ, code.HX, mZ, mX
	logicals := code.LZ
	if basis == "X" {
		same, other, mSame, mOther = code.HX, code.HZ, mX, mZ
		logicals = code.LX
	}
	for j := range same {
		e.Detectors = append(e.Detectors, []int{mSame[0][j]})
	}
	for r := 1; r < rounds; r++ {
		for j := range other {
			e.Detectors = append(e.Detectors, []int{mOther[r-1][j], mOther[r][j]})
		}
		for j := range same {
			e.Detectors = append(e.Detectors, []int{mSame[r-1][j], mSame[r][j]})
		}
	}
	for j, row := range same {
		det := []int{mSame[rounds-1][j]}
		for q, b := range row {
			if b == 1 {
				det = append(det, final[q])
			}
		}
		e.Detectors = append(e.Detectors, det)
	}
	for _, lg := range logicals {
		var obs []int
		for q, b := range lg {
			if b == 1 {
				obs = append(obs, final[q])
			}
		}
		e.Observables = append(e.Observables, obs)
	}
	e.measToDet = make([][]int, e.NumMeas)
	for d, ms := range e.Detectors {
		for _, m := range ms {
			e.measToDet[m] = append(e.measToDet[m], d)
		}
	}
	e.measToObs = make([][]int, e.NumMeas)
	for k, ms := range e.Observables {
		for _, m := range ms {
			e.measToObs[m] = append(e.measToObs[m], k)
		}
	}
	return e, nil
}

// Source renders the noiseless circuit as Quell, ancilla measurements
// first and final data measurements last, each into its own classical bit
// c[m] (m = measurement index used by Detectors and Observables), followed
// by its DETECTOR and OBSERVABLE_INCLUDE annotations. Add NOISE lines and
// use Program.DetectorErrorModel / LogicalErrorRate to study other noise.
func (e *MemoryExperiment) Source() string {
	var b strings.Builder
	fmt.Fprintf(&b, "// %s %s-basis memory experiment, %d round(s); detectors and observables index c[]\n", e.Code.Name, e.Basis, e.Rounds)
	fmt.Fprintf(&b, "BARRIER %d\n", e.NumQubits-1)
	for _, o := range e.ops {
		switch o.kind {
		case 'R':
			fmt.Fprintf(&b, "RESET %d\n", o.a)
		case 'H':
			fmt.Fprintf(&b, "H %d\n", o.a)
		case 'C':
			fmt.Fprintf(&b, "CNOT %d %d\n", o.a, o.b)
		case 'M':
			fmt.Fprintf(&b, "MEASURE %d -> c[%d]\n", o.a, o.meas)
		}
	}
	for _, d := range e.Detectors {
		b.WriteString("DETECTOR")
		for _, m := range d {
			fmt.Fprintf(&b, " c[%d]", m)
		}
		b.WriteByte('\n')
	}
	for k, ob := range e.Observables {
		fmt.Fprintf(&b, "OBSERVABLE_INCLUDE %d", k)
		for _, m := range ob {
			fmt.Fprintf(&b, " c[%d]", m)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// frame is a Pauli frame on all qubits.
type frame struct{ x, z []byte }

func (e *MemoryExperiment) newFrame() frame {
	return frame{make([]byte, e.NumQubits), make([]byte, e.NumQubits)}
}

// propagate runs ops[from:] on f; inject(op) may add Paulis at noise ops.
// It returns the flipped measurement indices' detector and observable sets
// via flipDet / flipObs (XOR accumulations).
func (e *MemoryExperiment) propagate(f frame, from int, inject func(o cop, f frame), flipDet, flipObs []byte) {
	for _, o := range e.ops[from:] {
		switch o.kind {
		case 'R':
			f.x[o.a], f.z[o.a] = 0, 0
		case 'H':
			f.x[o.a], f.z[o.a] = f.z[o.a], f.x[o.a]
		case 'C':
			f.x[o.b] ^= f.x[o.a]
			f.z[o.a] ^= f.z[o.b]
		case 'M':
			if f.x[o.a] == 1 {
				for _, d := range e.measToDet[o.meas] {
					flipDet[d] ^= 1
				}
				for _, k := range e.measToObs[o.meas] {
					flipObs[k] ^= 1
				}
			}
		default:
			if inject != nil {
				inject(o, f)
			}
		}
	}
}

// pauliComponents lists the Pauli choices of a noise op with their
// probabilities: (qubit, x, z) triples.
type pauliChoice struct {
	prob float64
	q    [2]int
	x, z [2]byte
	two  bool
}

func (e *MemoryExperiment) choices(o cop) []pauliChoice {
	p := e.P
	switch o.kind {
	case 'F':
		return []pauliChoice{{prob: p, q: [2]int{o.a}, x: [2]byte{1}}}
	case 'D':
		return []pauliChoice{
			{prob: p / 3, q: [2]int{o.a}, x: [2]byte{1}},
			{prob: p / 3, q: [2]int{o.a}, x: [2]byte{1}, z: [2]byte{1}},
			{prob: p / 3, q: [2]int{o.a}, z: [2]byte{1}},
		}
	}
	var out []pauliChoice
	for k := 1; k < 16; k++ {
		pa, pb := k%4, k/4 // 0 I, 1 X, 2 Y, 3 Z
		xa, za := byte(0), byte(0)
		xb, zb := byte(0), byte(0)
		if pa == 1 || pa == 2 {
			xa = 1
		}
		if pa == 2 || pa == 3 {
			za = 1
		}
		if pb == 1 || pb == 2 {
			xb = 1
		}
		if pb == 2 || pb == 3 {
			zb = 1
		}
		out = append(out, pauliChoice{prob: p / 15, q: [2]int{o.a, o.b}, x: [2]byte{xa, xb}, z: [2]byte{za, zb}, two: true})
	}
	return out
}

// DEMMechanism is one independent error mechanism of the detector error model.
type DEMMechanism struct {
	P           float64
	Detectors   []int
	Observables []int
}

// DetectorErrorModel enumerates every single fault, propagates it to the
// detectors and observables it flips, and merges faults with the same
// signature (p = p1(1-p2) + p2(1-p1)). Faults that flip nothing are dropped.
func (e *MemoryExperiment) DetectorErrorModel() []DEMMechanism {
	merged := map[string]*DEMMechanism{}
	var order []string
	nd, no := len(e.Detectors), len(e.Observables)
	for i, o := range e.ops {
		if o.kind != 'D' && o.kind != 'E' && o.kind != 'F' {
			continue
		}
		for _, ch := range e.choices(o) {
			f := e.newFrame()
			nq := 1
			if ch.two {
				nq = 2
			}
			for k := 0; k < nq; k++ {
				f.x[ch.q[k]] ^= ch.x[k]
				f.z[ch.q[k]] ^= ch.z[k]
			}
			fd, fo := make([]byte, nd), make([]byte, no)
			e.propagate(f, i+1, nil, fd, fo)
			var dets, obs []int
			for d, b := range fd {
				if b == 1 {
					dets = append(dets, d)
				}
			}
			for k, b := range fo {
				if b == 1 {
					obs = append(obs, k)
				}
			}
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
	out := make([]DEMMechanism, 0, len(order))
	for _, k := range order {
		out = append(out, *merged[k])
	}
	return out
}

// Sample runs shots of the noisy circuit by Pauli-frame simulation
// (each fault location independently, each Pauli choice disjoint) and
// returns, per shot, the detector and observable flips.
func (e *MemoryExperiment) Sample(ctx context.Context, shots int, seed int64) (dets, obs [][]byte, err error) {
	rng := rand.New(rand.NewSource(seed))
	nd, no := len(e.Detectors), len(e.Observables)
	chs := make([][]pauliChoice, len(e.ops))
	for i, o := range e.ops {
		if o.kind == 'D' || o.kind == 'E' || o.kind == 'F' {
			chs[i] = e.choices(o)
		}
	}
	f := e.newFrame()
	for s := 0; s < shots; s++ {
		if s&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
		}
		for q := range f.x {
			f.x[q], f.z[q] = 0, 0
		}
		fd, fo := make([]byte, nd), make([]byte, no)
		e.propagate(f, 0, func(o cop, f frame) {
			if rng.Float64() >= e.P {
				return
			}
			list := chs[e.faultOp(o.fault)]
			c := list[rng.Intn(len(list))] // choices of one location are equally likely
			nq := 1
			if c.two {
				nq = 2
			}
			for k := 0; k < nq; k++ {
				f.x[c.q[k]] ^= c.x[k]
				f.z[c.q[k]] ^= c.z[k]
			}
		}, fd, fo)
		dets = append(dets, fd)
		obs = append(obs, fo)
	}
	return dets, obs, nil
}

func (e *MemoryExperiment) faultOp(fault int) int {
	if e.faultIdx == nil {
		e.faultIdx = make([]int, e.faults)
		for i, o := range e.ops {
			if o.kind == 'D' || o.kind == 'E' || o.kind == 'F' {
				e.faultIdx[o.fault] = i
			}
		}
	}
	return e.faultIdx[fault]
}

// MemoryResult is a circuit-level logical error estimate.
type MemoryResult struct {
	Code          string
	Rounds        int
	P             float64
	Shots         int
	Failures      int
	LogicalRate   float64 // per experiment (all rounds)
	PerRound      float64 // 1 - (1 - LogicalRate)^(1/rounds)
	Low, High     float64 // 95% Wilson interval on LogicalRate
	Detectors     int
	Mechanisms    int
	BPConvergence float64
	Basis         string
	Depth         int // CNOT moments per round
}

// MemoryLogicalErrorRate samples the noisy memory experiment and decodes
// each shot with BP+OSD on its detector error model.
func MemoryLogicalErrorRate(ctx context.Context, code *CSSCode, rounds int, p float64, shots int, seed int64) (*MemoryResult, error) {
	return MemoryLogicalErrorRateWith(ctx, code, rounds, p, shots, seed, MemoryOptions{})
}

// MemoryLogicalErrorRateWith is MemoryLogicalErrorRate with options.
func MemoryLogicalErrorRateWith(ctx context.Context, code *CSSCode, rounds int, p float64, shots int, seed int64, opt MemoryOptions) (*MemoryResult, error) {
	if shots < 1 || shots > 1000000 {
		return nil, fmt.Errorf("sdk: shots must be in 1..1000000")
	}
	if p <= 0 {
		return nil, fmt.Errorf("sdk: circuit noise p must be > 0")
	}
	e, err := NewMemoryExperimentWith(code, rounds, p, opt)
	if err != nil {
		return nil, err
	}
	dem := e.DetectorErrorModel()
	h := make(BitMatrix, len(e.Detectors))
	for i := range h {
		h[i] = make([]byte, len(dem))
	}
	l := make(BitMatrix, len(e.Observables))
	for i := range l {
		l[i] = make([]byte, len(dem))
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
	if err != nil {
		return nil, err
	}
	dets, obs, err := e.Sample(ctx, shots, seed)
	if err != nil {
		return nil, err
	}
	res := &MemoryResult{Code: code.Name, Rounds: rounds, P: p, Shots: shots, Detectors: len(e.Detectors), Mechanisms: len(dem), Basis: e.Basis, Depth: e.Depth}
	converged := 0
	for s := range dets {
		if s&63 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		pred := make([]byte, len(e.Observables))
		if anyBit(dets[s]) {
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
	res.PerRound = 1 - math.Pow(1-res.LogicalRate, 1/float64(rounds))
	res.Low, res.High = wilson(res.Failures, shots)
	res.BPConvergence = float64(converged) / float64(shots)
	return res, nil
}

func memoryFromSpec(ctx context.Context, code *CSSCode, spec QECSpec, out map[string]any) (map[string]any, error) {
	p := spec.P
	if p == 0 {
		p = 0.001
	}
	if spec.Circuit {
		e, err := NewMemoryExperimentWith(code, spec.Rounds, p, MemoryOptions{Basis: spec.Basis, Idle: spec.Idle})
		if err != nil {
			return nil, err
		}
		dem := e.DetectorErrorModel()
		if len(dem) > 20000 {
			return nil, fmt.Errorf("sdk: detector error model too large to return (%d mechanisms)", len(dem))
		}
		out["circuit"] = map[string]any{"source": e.Source(), "qubits": e.NumQubits, "measurements": e.NumMeas, "detectors": e.Detectors, "observables": e.Observables, "dem": DEMText(dem)}
	}
	if spec.NoOSD {
		return nil, fmt.Errorf("sdk: memory experiments always decode with BP+OSD")
	}
	if spec.P == 0 && !spec.Circuit {
		return nil, fmt.Errorf("sdk: a memory experiment needs p > 0")
	}
	if spec.P == 0 {
		return out, nil
	}
	shots := spec.Shots
	if shots == 0 {
		shots = 10000
	}
	var seed int64 = 1
	if spec.Seed != "" {
		var err error
		if seed, err = strconv.ParseInt(spec.Seed, 10, 64); err != nil {
			return nil, fmt.Errorf("sdk: seed must be a decimal integer")
		}
	}
	r, err := MemoryLogicalErrorRateWith(ctx, code, spec.Rounds, spec.P, shots, seed, MemoryOptions{Basis: spec.Basis, Idle: spec.Idle})
	if err != nil {
		return nil, err
	}
	out["memory"] = map[string]any{"rounds": r.Rounds, "p": r.P, "shots": r.Shots, "failures": r.Failures, "logical_error_rate": r.LogicalRate, "per_round": r.PerRound, "ci95": []float64{r.Low, r.High}, "detectors": r.Detectors, "mechanisms": r.Mechanisms, "bp_convergence": r.BPConvergence, "decoder": "bp-min-sum+osd-cs", "noise": "circuit-level depolarizing", "basis": r.Basis, "idle": spec.Idle, "depth": r.Depth}
	return out, nil
}

// newBPDecoderPriors is NewBPDecoder with one prior per bit.
func newBPDecoderPriors(h BitMatrix, priors []float64, osd bool) (*BPDecoder, error) {
	d, err := NewBPDecoder(h, 0.01, osd)
	if err != nil {
		return nil, err
	}
	if len(priors) != h.cols() {
		return nil, fmt.Errorf("sdk: %d priors for %d bits", len(priors), h.cols())
	}
	copy(d.Priors, priors)
	return d, nil
}

// DEMText renders the model in a Stim-like text form:
// "error(p) D0 D3 L0" per mechanism.
func DEMText(dem []DEMMechanism) string {
	var b strings.Builder
	for _, m := range dem {
		b.WriteString("error(" + strconv.FormatFloat(m.P, 'g', 6, 64) + ")")
		ds := append([]int(nil), m.Detectors...)
		sort.Ints(ds)
		for _, d := range ds {
			fmt.Fprintf(&b, " D%d", d)
		}
		for _, k := range m.Observables {
			fmt.Fprintf(&b, " L%d", k)
		}
		b.WriteByte('\n')
	}
	return b.String()
}
