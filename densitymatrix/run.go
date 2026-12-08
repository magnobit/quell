// Copyright 2026 Magnobit, Inc. All rights reserved.

package densitymatrix

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"
	"time"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
)

// Method is the execution-method label reported in results.
const Method = "density-matrix-exact"

// DefaultMaxBranches matches the branch budget of Quell's earlier density-matrix adapter.
const DefaultMaxBranches = 256

// DefaultMemoryBytes bounds the total memory of all live branches.
const DefaultMemoryBytes = 2 << 30

// pruneWeight drops classical branches whose probability is below this value.
const pruneWeight = 1e-15

// Options configures a run.
type Options struct {
	Shots int   // <= 0 means 1000
	Seed  int64 // 0 asks the simulator to choose and report one
	Noise NoiseModel
	// CaptureClassical records the classical register of every shot
	// (ClassicalCounts / JointReadoutCounts), which forces exact branching on
	// every measurement instead of non-selective dephasing.
	CaptureClassical bool
	Observables      []parser.ObservableDecl
	MaxQubits        int    // 0 means DefaultMaxQubits; at most HardMaxQubits
	MaxBranches      int    // 0 means DefaultMaxBranches
	MemoryBytes      uint64 // 0 means DefaultMemoryBytes
}

// Result is an exact density-matrix run plus samples drawn from it.
type Result struct {
	ExecutionMethod string
	NumQubits       int
	Shots           int
	// Counts are full-register readouts (qubit 0 rightmost), after readout error.
	Counts map[string]int
	// Probabilities is the exact pre-readout distribution of the final register;
	// ReadoutProbabilities includes readout error.
	Probabilities        []float64
	ReadoutProbabilities []float64
	// ClassicalProbabilities is the exact distribution of the classical register
	// (bit 0 rightmost); present only with CaptureClassical.
	ClassicalProbabilities map[string]float64
	ClassicalCounts        map[string]int
	JointReadoutCounts     map[string]int
	Expectations           map[string]float64
	Purity                 float64 // of the branch-averaged final state
	Branches               int
	PhasesNS               map[string]int64
	Seed                   int64
	SeedGenerated          bool
}

type branch struct {
	rho  *Matrix
	creg []int
}

type runner struct {
	ctx      context.Context
	n        int
	clbits   int
	measFlip []ir.NoiseRule // measure_flip rules
	noise    compiled
	classic  bool // measurements must branch on the outcome
	maxB     int
	memBytes uint64
}

// Run executes a bound program exactly on the density matrix and samples shots.
func Run(ctx context.Context, p *ir.Program, opt Options) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("densitymatrix: nil program")
	}
	if ir.NeedsBind(p) {
		return nil, fmt.Errorf("densitymatrix: circuit has unbound parameters %v", ir.UnboundParams(p))
	}
	n := p.NumQubits
	if n < 1 {
		n = 1
	}
	maxQ := opt.MaxQubits
	if maxQ == 0 {
		maxQ = DefaultMaxQubits
	}
	if maxQ > HardMaxQubits {
		maxQ = HardMaxQubits
	}
	if n > maxQ {
		return nil, fmt.Errorf("densitymatrix: %d qubits exceeds the limit of %d (a density matrix needs %d bytes)", n, maxQ, Bytes(n))
	}
	r := &runner{ctx: ctx, n: n, clbits: p.Clbits(), measFlip: measureFlipRules(p), maxB: opt.MaxBranches, memBytes: opt.MemoryBytes}
	if r.maxB <= 0 {
		r.maxB = DefaultMaxBranches
	}
	if r.memBytes == 0 {
		r.memBytes = DefaultMemoryBytes
	}
	if Bytes(n) > r.memBytes {
		return nil, fmt.Errorf("densitymatrix: one %d-qubit matrix needs %d bytes, over the %d-byte budget", n, Bytes(n), r.memBytes)
	}
	if err := checkProbability("readout", opt.Noise.ReadoutError); err != nil {
		return nil, err
	}
	var err error
	if r.noise, err = opt.Noise.compile(); err != nil {
		return nil, err
	}
	ops := p.Ops
	terminal := false // final full-register MEASURE: realized by the final readout
	if len(ops) > 0 {
		last := ops[len(ops)-1]
		if last.Kind == ir.OpMEASURE && len(last.Qubits) == 0 && len(last.MeasTargets) == 0 {
			terminal = true
			ops = ops[:len(ops)-1]
		}
	}
	r.classic = opt.CaptureClassical || readsClassical(ops)
	shots := opt.Shots
	if shots <= 0 {
		shots = 1000
	}

	started := time.Now()
	rho, err := New(n)
	if err != nil {
		return nil, err
	}
	branches := []branch{{rho: rho, creg: make([]int, p.Clbits())}}
	initialized := time.Now()
	if branches, err = r.exec(branches, ops, 0); err != nil {
		return nil, err
	}
	evolved := time.Now()

	res := &Result{ExecutionMethod: Method, NumQubits: n, Shots: shots, Branches: len(branches)}
	d := 1 << uint(n)
	res.Probabilities = make([]float64, d)
	weights := make([]float64, len(branches))
	diag := make([][]float64, len(branches))
	total := 0.0
	for i, b := range branches {
		diag[i] = b.rho.Probabilities()
		for x, v := range diag[i] {
			res.Probabilities[x] += v
			weights[i] += v
		}
		total += weights[i]
	}
	if math.Abs(total-1) > 1e-8 {
		return nil, fmt.Errorf("densitymatrix: lost trace (%.12g); this indicates an invalid channel", total)
	}
	for x := range res.Probabilities {
		res.Probabilities[x] = clamp01(res.Probabilities[x] / total)
	}
	if len(opt.Observables) > 0 {
		res.Expectations = make(map[string]float64, len(opt.Observables))
		for _, obs := range opt.Observables {
			v := 0.0
			for _, b := range branches {
				for _, term := range obs.Terms {
					axes := make(map[int]byte, len(term.Ops))
					for _, po := range term.Ops {
						if len(po.Axis) != 1 {
							return nil, fmt.Errorf("densitymatrix: observable %q has axis %q", obs.Name, po.Axis)
						}
						if prev, ok := axes[po.Qubit]; ok && prev != po.Axis[0] {
							return nil, fmt.Errorf("densitymatrix: observable %q repeats qubit %d with different axes", obs.Name, po.Qubit)
						}
						axes[po.Qubit] = po.Axis[0]
					}
					e, err := b.rho.ExpectationPauli(axes)
					if err != nil {
						return nil, err
					}
					v += term.Coeff * e
				}
			}
			res.Expectations[obs.Name] = v / total
		}
	}
	res.Purity = purityOfMixture(branches, total)
	observed := time.Now()

	res.ReadoutProbabilities = applyReadout(res.Probabilities, n, opt.Noise.ReadoutError)
	seed, generated := opt.Seed, false
	for seed == 0 {
		seed, generated = rand.Int63(), true
	}
	res.Seed, res.SeedGenerated = seed, generated
	rng := rand.New(rand.NewSource(seed))
	res.Counts = make(map[string]int)
	if opt.CaptureClassical {
		res.ClassicalCounts = map[string]int{}
		res.JointReadoutCounts = map[string]int{}
		res.ClassicalProbabilities = map[string]float64{}
		for i, b := range branches {
			if !terminal {
				res.ClassicalProbabilities[bits(b.creg)] += weights[i] / total
				continue
			}
			for x, v := range diag[i] {
				if v > 0 {
					res.ClassicalProbabilities[bits(withMeasured(b.creg, x, n))] += v / total
				}
			}
		}
	}
	branchCDF := cumulative(weights)
	cdfs := make([][]float64, len(branches))
	for i := range branches {
		cdfs[i] = cumulative(diag[i])
	}
	for s := 0; s < shots; s++ {
		if s&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		bi := pick(branchCDF, rng)
		x := pick(cdfs[bi], rng)
		read := x
		if e := opt.Noise.ReadoutError; e > 0 {
			for q := 0; q < n; q++ {
				if rng.Float64() < e {
					read ^= 1 << uint(q)
				}
			}
		}
		key := format(read, n)
		res.Counts[key]++
		if opt.CaptureClassical {
			creg := branches[bi].creg
			if terminal {
				creg = withMeasured(creg, x, n)
			}
			c := bits(creg)
			res.ClassicalCounts[c]++
			res.JointReadoutCounts[key+"/"+c]++
		}
	}
	finished := time.Now()
	res.PhasesNS = map[string]int64{
		"initialization":       initialized.Sub(started).Nanoseconds(),
		"evolution":            evolved.Sub(initialized).Nanoseconds(),
		"observables":          observed.Sub(evolved).Nanoseconds(),
		"sampling_and_readout": finished.Sub(observed).Nanoseconds(),
	}
	return res, ctx.Err()
}

// readsClassical reports whether any operation reads the classical register.
func readsClassical(ops []ir.Op) bool {
	for _, op := range ops {
		switch op.Kind {
		case ir.OpIF, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT:
			return true
		}
		if readsClassical(op.Then) || readsClassical(op.Else) {
			return true
		}
		if op.Body != nil && readsClassical([]ir.Op{*op.Body}) {
			return true
		}
		for _, arm := range op.Cases {
			if readsClassical(arm.Body) {
				return true
			}
		}
	}
	return false
}

func (r *runner) exec(branches []branch, ops []ir.Op, depth int) ([]branch, error) {
	if depth > 128 {
		return nil, fmt.Errorf("densitymatrix: control-flow nesting exceeds 128")
	}
	var err error
	for _, op := range ops {
		if err := r.ctx.Err(); err != nil {
			return nil, err
		}
		if len(branches) == 0 {
			return branches, nil
		}
		if branches, err = r.step(branches, op, depth); err != nil {
			return nil, err
		}
		if branches, err = r.merge(branches); err != nil {
			return nil, err
		}
	}
	return branches, nil
}

func (r *runner) step(branches []branch, op ir.Op, depth int) ([]branch, error) {
	switch op.Kind {
	case ir.OpBARRIER:
		return branches, nil
	case ir.OpPAR:
		return r.exec(branches, op.Then, depth+1)
	case ir.OpMEASURE:
		return r.measure(branches, op)
	case ir.OpRESET:
		if len(op.Qubits) != 1 || op.Qubits[0] < 0 || op.Qubits[0] >= r.n {
			return nil, fmt.Errorf("densitymatrix: invalid reset operand")
		}
		for _, b := range branches {
			if err := b.rho.ApplyChannel(resetChannel, op.Qubits[0]); err != nil {
				return nil, err
			}
		}
		return branches, nil
	case ir.OpIF:
		var yes, no []branch
		for _, b := range branches {
			ok, err := evalCond(b.creg, op)
			if err != nil {
				return nil, err
			}
			if ok {
				yes = append(yes, b)
			} else {
				no = append(no, b)
			}
		}
		then := op.Then
		if len(then) == 0 && op.Body != nil {
			then = []ir.Op{*op.Body}
		}
		if len(yes) > 0 && len(then) == 0 {
			return nil, fmt.Errorf("densitymatrix: IF missing body")
		}
		yes, err := r.exec(yes, then, depth+1)
		if err != nil {
			return nil, err
		}
		no, err = r.exec(no, op.Else, depth+1)
		if err != nil {
			return nil, err
		}
		return append(yes, no...), nil
	case ir.OpWHILE:
		if op.MaxIter < 1 {
			return nil, fmt.Errorf("densitymatrix: WHILE requires MaxIter >= 1")
		}
		active, done := branches, []branch(nil)
		for i := 0; i < op.MaxIter && len(active) > 0; i++ {
			var cont []branch
			for _, b := range active {
				ok, err := evalCond(b.creg, op)
				if err != nil {
					return nil, err
				}
				if ok {
					cont = append(cont, b)
				} else {
					done = append(done, b)
				}
			}
			var err error
			if active, err = r.exec(cont, op.Then, depth+1); err != nil {
				return nil, err
			}
		}
		return append(done, active...), nil
	case ir.OpSWITCH:
		groups := map[int][]branch{}
		var order []int
		for _, b := range branches {
			v, err := switchDisc(b.creg, op)
			if err != nil {
				return nil, err
			}
			if _, ok := groups[v]; !ok {
				order = append(order, v)
			}
			groups[v] = append(groups[v], b)
		}
		var out []branch
		for _, v := range order {
			var body, fallback []ir.Op
			matched := false
			for _, arm := range op.Cases {
				if arm.Default {
					fallback = arm.Body
				} else if arm.Value == v && !matched {
					body, matched = arm.Body, true
				}
			}
			if !matched {
				body = fallback
			}
			res, err := r.exec(groups[v], body, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, res...)
		}
		return out, nil
	case ir.OpASSERT:
		failed := 0.0
		for _, b := range branches {
			ok, err := evalCond(b.creg, op)
			if err != nil {
				return nil, err
			}
			if !ok {
				failed += b.rho.Trace()
			}
		}
		if failed > 1e-12 {
			return nil, fmt.Errorf("densitymatrix: ASSERT fails with probability %.6g: %s", failed, formatCond(op))
		}
		return branches, nil
	}
	for _, b := range branches {
		if err := b.rho.applyGate(op, r.noise); err != nil {
			return nil, err
		}
	}
	return branches, nil
}

func (r *runner) measure(branches []branch, op ir.Op) ([]branch, error) {
	qs := op.Qubits
	if len(qs) == 0 {
		qs = make([]int, r.n)
		for i := range qs {
			qs[i] = i
		}
	}
	for i, q := range qs {
		if q < 0 || q >= r.n {
			return nil, fmt.Errorf("densitymatrix: MEASURE qubit %d out of range", q)
		}
		dst := q
		if i < len(op.MeasTargets) {
			dst = op.MeasTargets[i]
		}
		if dst < 0 || dst >= r.clbits {
			return nil, fmt.Errorf("densitymatrix: MEASURE target c[%d] out of range", dst)
		}
		if !r.classic {
			for _, b := range branches {
				b.rho.dephase(q)
			}
			continue
		}
		var next []branch
		for i, b := range branches {
			// Enforce the budgets before allocating the clone, not after.
			if live := len(next) + len(branches) - i + 1; live > r.maxB || uint64(live)*Bytes(r.n) > r.memBytes {
				next = combine(next)
				live = len(next) + len(branches) - i + 1
				if live > r.maxB {
					return nil, fmt.Errorf("densitymatrix: more than %d classical branches exceed the budget of %d", r.maxB, r.maxB)
				}
				if uint64(live)*Bytes(r.n) > r.memBytes {
					return nil, fmt.Errorf("densitymatrix: %d branches of %d qubits need %d bytes, over the %d-byte budget", live, r.n, uint64(live)*Bytes(r.n), r.memBytes)
				}
			}
			one := b.rho.Clone()
			b.rho.project(q, 0)
			one.project(q, 1)
			flip := r.flipProbability(q)
			for bit, rho := range []*Matrix{b.rho, one} {
				if rho.Trace() <= pruneWeight {
					continue
				}
				if flip > 0 { // the record shows the wrong bit with probability flip
					wrong := rho.Clone()
					wrong.Scale(flip)
					rho.Scale(1 - flip)
					creg := append([]int(nil), b.creg...)
					creg[dst] = 1 - bit
					next = append(next, branch{rho: wrong, creg: creg})
				}
				creg := append([]int(nil), b.creg...)
				creg[dst] = bit
				next = append(next, branch{rho: rho, creg: creg})
			}
		}
		var err error
		if branches, err = r.merge(next); err != nil {
			return nil, err
		}
	}
	return branches, nil
}

func measureFlipRules(p *ir.Program) []ir.NoiseRule {
	var out []ir.NoiseRule
	for _, r := range p.NoiseRules {
		if r.Channel == ir.MeasureFlipChannel && r.P > 0 {
			out = append(out, r)
		}
	}
	return out
}

// flipProbability combines the measure_flip rules on qubit q (independent
// flips: an odd number of them shows the wrong bit).
func (r *runner) flipProbability(q int) float64 {
	p := 0.0
	for _, rule := range r.measFlip {
		if rule.OnQubit(q) {
			p = p*(1-rule.P) + rule.P*(1-p)
		}
	}
	return p
}

// combine sums branches with equal classical registers.
func combine(branches []branch) []branch {
	index := map[string]int{}
	out := branches[:0:0]
	for _, b := range branches {
		key := bits(b.creg)
		if i, ok := index[key]; ok {
			out[i].rho.Add(b.rho)
			continue
		}
		index[key] = len(out)
		out = append(out, b)
	}
	return out
}

// merge combines branches and enforces the branch and memory budgets.
func (r *runner) merge(branches []branch) ([]branch, error) {
	out := combine(branches)
	if len(out) > r.maxB {
		return nil, fmt.Errorf("densitymatrix: %d classical branches exceed the budget of %d", len(out), r.maxB)
	}
	if uint64(len(out))*Bytes(r.n) > r.memBytes {
		return nil, fmt.Errorf("densitymatrix: %d branches of %d qubits need %d bytes, over the %d-byte budget", len(out), r.n, uint64(len(out))*Bytes(r.n), r.memBytes)
	}
	return out, nil
}

func evalCond(creg []int, op ir.Op) (bool, error) {
	if op.CondRightBit >= 0 {
		if op.CondCbit < 0 || op.CondCbit >= len(creg) || op.CondRightBit >= len(creg) {
			return false, fmt.Errorf("densitymatrix: condition bit out of range")
		}
		return creg[op.CondCbit] == creg[op.CondRightBit], nil
	}
	if op.CondCbit < 0 {
		return registerValue(creg) == op.CondEq, nil
	}
	if op.CondCbit >= len(creg) {
		return false, fmt.Errorf("densitymatrix: condition c[%d] out of range", op.CondCbit)
	}
	return creg[op.CondCbit] == op.CondEq, nil
}

func switchDisc(creg []int, op ir.Op) (int, error) {
	if op.CondCbit < 0 {
		return registerValue(creg), nil
	}
	if op.CondCbit >= len(creg) {
		return 0, fmt.Errorf("densitymatrix: SWITCH c[%d] out of range", op.CondCbit)
	}
	return creg[op.CondCbit], nil
}

func registerValue(creg []int) int {
	v := 0
	for i, b := range creg {
		if b != 0 {
			v |= 1 << uint(i)
		}
	}
	return v
}

func formatCond(op ir.Op) string {
	if op.CondRightBit >= 0 {
		return fmt.Sprintf("c[%d]==c[%d]", op.CondCbit, op.CondRightBit)
	}
	if op.CondCbit < 0 {
		return fmt.Sprintf("c==%d", op.CondEq)
	}
	return fmt.Sprintf("c[%d]==%d", op.CondCbit, op.CondEq)
}

// bits renders a classical register with bit 0 rightmost.
func bits(creg []int) string {
	var b strings.Builder
	for i := len(creg) - 1; i >= 0; i-- {
		b.WriteByte(byte('0' + creg[i]))
	}
	return b.String()
}

func withMeasured(creg []int, x, n int) []int {
	out := append([]int(nil), creg...)
	for q := 0; q < n && q < len(out); q++ { // c[q] <- qubit q; wider bits are kept
		out[q] = x >> uint(q) & 1
	}
	return out
}

func format(x, n int) string {
	b := make([]byte, n)
	for q := 0; q < n; q++ {
		b[n-1-q] = byte('0' + x>>uint(q)&1)
	}
	return string(b)
}

func applyReadout(p []float64, n int, e float64) []float64 {
	out := append([]float64(nil), p...)
	if e <= 0 {
		return out
	}
	tmp := make([]float64, len(out))
	for q := 0; q < n; q++ {
		f := 1 << uint(q)
		for x := range out {
			tmp[x] = (1-e)*out[x] + e*out[x^f]
		}
		out, tmp = tmp, out
	}
	return out
}

func cumulative(w []float64) []float64 {
	c := make([]float64, len(w))
	s := 0.0
	for i, v := range w {
		if v > 0 {
			s += v
		}
		c[i] = s
	}
	return c
}

func pick(cdf []float64, rng *rand.Rand) int {
	total := cdf[len(cdf)-1]
	u := rng.Float64() * total
	i := sort.Search(len(cdf), func(i int) bool { return cdf[i] > u })
	if i == len(cdf) {
		i = len(cdf) - 1
	}
	return i
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func purityOfMixture(branches []branch, total float64) float64 {
	if len(branches) == 1 {
		return branches[0].rho.Purity()
	}
	sum := branches[0].rho.Clone()
	for _, b := range branches[1:] {
		sum.Add(b.rho)
	}
	sum.Scale(1 / total)
	return sum.Purity()
}
