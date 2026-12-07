// Copyright 2026 Magnobit, Inc. All rights reserved.

package mps

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"time"

	"github.com/magnobit/quell/densitymatrix"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
)

// Method is the execution-method label reported in results.
const Method = "mps"

// HardMaxQubits bounds the register size the engine accepts.
const HardMaxQubits = 1024

// DenseLimit is the largest dense vector (entries) built for exact probabilities.
const DenseLimit = 1 << 22

// Options configures a run.
type Options struct {
	Shots       int     // <= 0 means 1000
	Seed        int64   // 0 asks the simulator to choose and report one
	MaxBond     int     // 0 means DefaultMaxBond
	Cutoff      float64 // 0 means DefaultCutoff
	Observables []parser.ObservableDecl
	// Probabilities asks for the exact distribution when the register is
	// small enough (2^n * bond <= DenseLimit); otherwise it is omitted.
	Probabilities bool
}

// Result is one MPS run.
type Result struct {
	ExecutionMethod string
	NumQubits       int
	Shots           int
	Counts          map[string]int
	Probabilities   []float64 // nil unless requested and small enough
	Expectations    map[string]float64
	MaxBond         int     // largest bond dimension reached
	Discarded       float64 // total discarded weight from truncation (0 = exact)
	// FidelityLowerBound bounds |<exact|mps>|^2 from below (1 = exact).
	FidelityLowerBound float64
	Truncations        int
	PhasesNS           map[string]int64
	Seed               int64
	SeedGenerated      bool
}

// Run evolves a bound, noiseless program with terminal measurement.
func Run(ctx context.Context, p *ir.Program, opt Options) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("mps: nil program")
	}
	if ir.NeedsBind(p) {
		return nil, fmt.Errorf("mps: circuit has unbound parameters %v", ir.UnboundParams(p))
	}
	if p.NoiseDepolarizing != 0 || p.NoiseAmplitudeDamping != 0 || p.NoisePhaseDamping != 0 || p.NoiseBitFlip != 0 || p.NoiseReadout != 0 {
		return nil, fmt.Errorf("mps: noise channels are not supported; use the density-matrix or statevector engine")
	}
	n := p.NumQubits
	if n < 1 {
		n = 1
	}
	if n > HardMaxQubits {
		return nil, fmt.Errorf("mps: %d qubits exceeds the limit of %d", n, HardMaxQubits)
	}
	gates, err := lower(p.Ops, n)
	if err != nil {
		return nil, err
	}
	started := time.Now()
	st, err := New(n, opt.MaxBond, opt.Cutoff)
	if err != nil {
		return nil, err
	}
	for i, g := range gates {
		if i&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if len(g.q) == 1 {
			st.Apply1(g.q[0], g.u)
		} else if err := st.Apply2(g.q[0], g.q[1], g.u); err != nil {
			return nil, err
		}
	}
	evolved := time.Now()
	res := &Result{ExecutionMethod: Method, NumQubits: n, MaxBond: st.MaxBondSeen, Discarded: st.Discarded, FidelityLowerBound: st.FidelityLowerBound(), Truncations: st.Truncations}
	if len(opt.Observables) > 0 {
		res.Expectations = map[string]float64{}
		for _, obs := range opt.Observables {
			v := 0.0
			for _, term := range obs.Terms {
				axes := map[int]byte{}
				for _, po := range term.Ops {
					if len(po.Axis) != 1 {
						return nil, fmt.Errorf("mps: observable %q has axis %q", obs.Name, po.Axis)
					}
					if prev, ok := axes[po.Qubit]; ok && prev != po.Axis[0] {
						return nil, fmt.Errorf("mps: observable %q repeats qubit %d with different axes", obs.Name, po.Qubit)
					}
					axes[po.Qubit] = po.Axis[0]
				}
				e, err := st.ExpectationPauli(axes)
				if err != nil {
					return nil, err
				}
				v += term.Coeff * e
			}
			res.Expectations[obs.Name] = v
		}
	}
	if opt.Probabilities {
		if psi, err := st.Dense(DenseLimit); err == nil {
			res.Probabilities = make([]float64, len(psi))
			for i, a := range psi {
				res.Probabilities[i] = real(a)*real(a) + imag(a)*imag(a)
			}
		}
	}
	observed := time.Now()
	shots := opt.Shots
	if shots <= 0 {
		shots = 1000
	}
	seed, generated := opt.Seed, false
	for seed == 0 {
		seed, generated = rand.Int63(), true
	}
	res.Shots, res.Seed, res.SeedGenerated = shots, seed, generated
	rng := rand.New(rand.NewSource(seed))
	res.Counts = map[string]int{}
	if err := st.sampleCounts(ctx, rng, shots, res.Counts); err != nil {
		return nil, err
	}
	finished := time.Now()
	res.PhasesNS = map[string]int64{
		"evolution":   evolved.Sub(started).Nanoseconds(),
		"observables": observed.Sub(evolved).Nanoseconds(),
		"sampling":    finished.Sub(observed).Nanoseconds(),
	}
	return res, ctx.Err()
}

// sampleCounts draws shots full-register outcomes (qubit 0 rightmost).
// Shots are split between the two outcomes of each qubit by a binomial draw
// and the branches are followed recursively, so outcomes that share a prefix
// share its work. This is exactly multinomial sampling from the state.
func (s *State) sampleCounts(ctx context.Context, rng *rand.Rand, shots int, counts map[string]int) error {
	s.moveCenter(0)
	buf := make([]byte, s.N)
	var walk func(i int, vec []complex128, k int) error
	steps := 0
	walk = func(i int, vec []complex128, k int) error {
		if k == 0 {
			return nil
		}
		if i == s.N {
			counts[string(buf)] += k
			return nil
		}
		if steps++; steps&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		l, r := s.dims(i)
		a := s.sites[i]
		v0 := make([]complex128, r)
		v1 := make([]complex128, r)
		for x := 0; x < l; x++ {
			c := vec[x]
			if c == 0 {
				continue
			}
			r0 := a[(x*2)*r : (x*2)*r+r]
			r1 := a[(x*2+1)*r : (x*2+1)*r+r]
			for y := 0; y < r; y++ {
				v0[y] += c * r0[y]
				v1[y] += c * r1[y]
			}
		}
		p0, p1 := sqnorm(v0), sqnorm(v1)
		k0 := binomial(rng, k, p0/(p0+p1))
		buf[s.N-1-i] = '0'
		if k0 > 0 {
			if err := walk(i+1, scaleVec(v0, p0), k0); err != nil {
				return err
			}
		}
		buf[s.N-1-i] = '1'
		if k-k0 > 0 {
			if err := walk(i+1, scaleVec(v1, p1), k-k0); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(0, []complex128{1}, shots)
}

// binomial draws from Binomial(n, p) exactly (n Bernoulli trials for small
// n, else by inverse transform on the exact pmf).
func binomial(rng *rand.Rand, n int, p float64) int {
	if p <= 0 {
		return 0
	}
	if p >= 1 {
		return n
	}
	if n <= 64 {
		k := 0
		for i := 0; i < n; i++ {
			if rng.Float64() < p {
				k++
			}
		}
		return k
	}
	// Inverse transform starting from the mode, using the pmf recurrence.
	u := rng.Float64()
	q := 1 - p
	logp, logq := math.Log(p), math.Log(q)
	mode := int(float64(n+1) * p)
	if mode > n {
		mode = n
	}
	lg := func(x int) float64 { v, _ := math.Lgamma(float64(x) + 1); return v }
	pm := math.Exp(lg(n) - lg(mode) - lg(n-mode) + float64(mode)*logp + float64(n-mode)*logq)
	// Accumulate outward from the mode, alternating sides.
	lo, hi := mode, mode
	plo, phi := pm, pm
	acc := pm
	if u < acc {
		return mode
	}
	for lo > 0 || hi < n {
		if hi < n {
			phi *= float64(n-hi) / float64(hi+1) * p / q
			hi++
			acc += phi
			if u < acc {
				return hi
			}
		}
		if lo > 0 {
			plo *= float64(lo) / float64(n-lo+1) * q / p
			lo--
			acc += plo
			if u < acc {
				return lo
			}
		}
	}
	return mode
}

func scaleVec(v []complex128, p float64) []complex128 {
	inv := complex(1/math.Sqrt(p), 0)
	for i := range v {
		v[i] *= inv
	}
	return v
}

type gate struct {
	q []int
	u []complex128
}

// lower turns IR ops into 1- and 2-qubit gates. Three-qubit gates use exact
// decompositions; measurement must be terminal and full-register.
func lower(ops []ir.Op, n int) ([]gate, error) {
	var out []gate
	for i, op := range ops {
		switch op.Kind {
		case ir.OpBARRIER:
			continue
		case ir.OpMEASURE:
			if i != len(ops)-1 || len(op.MeasTargets) > 0 {
				return nil, fmt.Errorf("mps: only a terminal MEASURE is supported; use the statevector or density-matrix engine for mid-circuit measurement")
			}
			if len(op.Qubits) != 0 && len(op.Qubits) != n {
				return nil, fmt.Errorf("mps: terminal MEASURE must cover every qubit")
			}
			continue
		case ir.OpRESET, ir.OpIF, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT:
			return nil, fmt.Errorf("mps: %s is not supported; use the statevector or density-matrix engine", op.Kind)
		case ir.OpPAR:
			inner, err := lower(op.Then, n)
			if err != nil {
				return nil, err
			}
			out = append(out, inner...)
			continue
		case ir.OpCCX:
			seq, err := lower(toffoli(op.Qubits[0], op.Qubits[1], op.Qubits[2]), n)
			if err != nil {
				return nil, err
			}
			out = append(out, seq...)
			continue
		case ir.OpCSWAP:
			c, a, b := op.Qubits[0], op.Qubits[1], op.Qubits[2]
			seq := append([]ir.Op{{Kind: ir.OpCNOT, Qubits: []int{b, a}}}, toffoli(c, a, b)...)
			seq = append(seq, ir.Op{Kind: ir.OpCNOT, Qubits: []int{b, a}})
			lowered, err := lower(seq, n)
			if err != nil {
				return nil, err
			}
			out = append(out, lowered...)
			continue
		}
		u, qs, err := densitymatrix.GateMatrix(op)
		if err != nil {
			return nil, fmt.Errorf("mps: %w", err)
		}
		for _, q := range qs {
			if q < 0 || q >= n {
				return nil, fmt.Errorf("mps: qubit %d out of range", q)
			}
		}
		if len(qs) > 2 {
			return nil, fmt.Errorf("mps: %s on %d qubits has no decomposition", op.Kind, len(qs))
		}
		out = append(out, gate{q: append([]int(nil), qs...), u: u})
	}
	return out, nil
}

// toffoli is the exact 6-CNOT decomposition (controls a, b; target c).
func toffoli(a, b, c int) []ir.Op {
	g := func(k ir.OpKind, q ...int) ir.Op { return ir.Op{Kind: k, Qubits: q} }
	return []ir.Op{
		g(ir.OpH, c), g(ir.OpCNOT, b, c), g(ir.OpTDG, c), g(ir.OpCNOT, a, c), g(ir.OpT, c),
		g(ir.OpCNOT, b, c), g(ir.OpTDG, c), g(ir.OpCNOT, a, c), g(ir.OpT, b), g(ir.OpT, c),
		g(ir.OpH, c), g(ir.OpCNOT, a, b), g(ir.OpT, a), g(ir.OpTDG, b), g(ir.OpCNOT, a, b),
	}
}
