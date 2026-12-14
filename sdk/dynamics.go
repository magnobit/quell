// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk

import (
	"context"
	"fmt"
	"math"
	"math/bits"
	"math/cmplx"
	"sort"
	"strconv"
	"strings"
)

// Lowering is sigma- = |0><1| on qubit q (as a PauliSum: (X + iY)/2).
func Lowering(q int) PauliSum { return X(q).Scale(0.5).Add(Y(q).Scale(0.5i)) }

// Raising is sigma+ = |1><0| on qubit q: (X - iY)/2.
func Raising(q int) PauliSum { return X(q).Scale(0.5).Add(Y(q).Scale(-0.5i)) }

// Number is |1><1| on qubit q: (I - Z)/2.
func Number(q int) PauliSum { return Identity().Scale(0.5).Add(Z(q).Scale(-0.5)) }

// EvolveOptions describes a time evolution (hbar = 1).
type EvolveOptions struct {
	Qubits      int
	Hamiltonian PauliSum // must be Hermitian
	// Collapse holds Lindblad jump operators, with rates folded in
	// (e.g. Lowering(0).Scale(complex(math.Sqrt(gamma), 0))). With none,
	// the evolution is the Schrodinger equation on a state vector.
	Collapse []PauliSum
	// Initial is the starting state vector (index bit q = qubit q); nil
	// means |0...0>.
	Initial []complex128
	// Times are the output times, ascending and >= 0.
	Times []float64
	// Observables are evaluated at every output time (Hermitian sums).
	Observables map[string]PauliSum
	// MaxStep bounds the RK4 step; 0 picks 0.02 / (sum of |coefficients|).
	MaxStep float64
}

// EvolveResult holds observables at each output time and the final
// computational-basis probabilities.
type EvolveResult struct {
	Times         []float64
	Expectations  map[string][]float64
	Probabilities []float64 // at the last time
	Steps         int
	Method        string // "schrodinger" or "lindblad"
}

// Limits for the dense solvers.
const (
	MaxSchrodingerQubits = 20
	MaxLindbladQubits    = 8
)

// pauliTerm is a Pauli string as bit masks: P|x> = phase(x)|x ^ flip>.
type pauliTerm struct {
	coeff      complex128
	flip, sign uint64 // flip: X or Y; sign: Y or Z
	nY         int
}

func (t pauliTerm) phase(x uint64) complex128 {
	ph := [4]complex128{1, 1i, -1, -1i}[t.nY%4]
	if bits.OnesCount64(x&t.sign)%2 == 1 {
		ph = -ph
	}
	return ph
}

func compileSum(s PauliSum, n int) ([]pauliTerm, error) {
	var out []pauliTerm
	keys := make([]string, 0, len(s.terms))
	for k := range s.terms {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		t := pauliTerm{coeff: s.terms[key]}
		for q, a := range parseKey(key) {
			if q >= n {
				return nil, fmt.Errorf("sdk: operator acts on qubit %d outside 0..%d", q, n-1)
			}
			bit := uint64(1) << uint(q)
			switch a {
			case 'X':
				t.flip |= bit
			case 'Y':
				t.flip |= bit
				t.sign |= bit
				t.nY++
			case 'Z':
				t.sign |= bit
			}
		}
		out = append(out, t)
	}
	return out, nil
}

func hermitian(s PauliSum) bool {
	for _, v := range s.terms {
		if math.Abs(imag(v)) > 1e-12 {
			return false
		}
	}
	return true
}

// applySum computes out += k * S v for a state vector.
func applySum(out, v []complex128, terms []pauliTerm, k complex128) {
	for _, t := range terms {
		c := k * t.coeff
		for x := range v {
			if v[x] == 0 {
				continue
			}
			y := uint64(x) ^ t.flip
			out[y] += c * t.phase(uint64(x)) * v[x]
		}
	}
}

// expectation <v|S|v> for Hermitian S.
func expectation(v []complex128, terms []pauliTerm) float64 {
	tmp := make([]complex128, len(v))
	applySum(tmp, v, terms, 1)
	var s complex128
	for i := range v {
		s += cmplx.Conj(v[i]) * tmp[i]
	}
	return real(s)
}

// Evolve integrates the Schrodinger or Lindblad equation and reports the
// observables at each requested time.
func Evolve(ctx context.Context, opt EvolveOptions) (*EvolveResult, error) {
	n := opt.Qubits
	if n < 1 || n > MaxSchrodingerQubits {
		return nil, fmt.Errorf("sdk: evolve supports 1..%d qubits", MaxSchrodingerQubits)
	}
	lindblad := len(opt.Collapse) > 0
	if lindblad && n > MaxLindbladQubits {
		return nil, fmt.Errorf("sdk: Lindblad evolution supports at most %d qubits (a density matrix of 4^n entries)", MaxLindbladQubits)
	}
	if !hermitian(opt.Hamiltonian) {
		return nil, fmt.Errorf("sdk: the Hamiltonian must be Hermitian (real coefficients)")
	}
	if len(opt.Times) == 0 {
		return nil, fmt.Errorf("sdk: evolve needs at least one output time")
	}
	for i, t := range opt.Times {
		if math.IsNaN(t) || math.IsInf(t, 0) || t < 0 || (i > 0 && t < opt.Times[i-1]) {
			return nil, fmt.Errorf("sdk: output times must be finite, >= 0 and ascending")
		}
	}
	d := 1 << uint(n)
	psi := make([]complex128, d)
	if opt.Initial == nil {
		psi[0] = 1
	} else {
		if len(opt.Initial) != d {
			return nil, fmt.Errorf("sdk: initial state has %d amplitudes, want %d", len(opt.Initial), d)
		}
		norm := 0.0
		for _, a := range opt.Initial {
			norm += real(a)*real(a) + imag(a)*imag(a)
		}
		if math.Abs(norm-1) > 1e-8 {
			return nil, fmt.Errorf("sdk: initial state is not normalised (norm^2 = %g)", norm)
		}
		copy(psi, opt.Initial)
	}
	H, err := compileSum(opt.Hamiltonian, n)
	if err != nil {
		return nil, err
	}
	obsNames := make([]string, 0, len(opt.Observables))
	obs := map[string][]pauliTerm{}
	for name, o := range opt.Observables {
		if !hermitian(o) {
			return nil, fmt.Errorf("sdk: observable %s must be Hermitian", name)
		}
		if obs[name], err = compileSum(o, n); err != nil {
			return nil, err
		}
		obsNames = append(obsNames, name)
	}
	sort.Strings(obsNames)
	norm := 0.0
	for _, t := range H {
		norm += cmplx.Abs(t.coeff)
	}
	var Ls [][]pauliTerm
	var LdagL PauliSum = PauliSum{terms: map[string]complex128{}}
	for _, L := range opt.Collapse {
		c, err := compileSum(L, n)
		if err != nil {
			return nil, err
		}
		Ls = append(Ls, c)
		LdagL = LdagL.Add(adjointSum(L).Mul(L))
		for _, t := range c {
			norm += cmplx.Abs(t.coeff) * cmplx.Abs(t.coeff)
		}
	}
	step := opt.MaxStep
	if step <= 0 {
		step = 0.02 / math.Max(norm, 1e-9)
	}
	res := &EvolveResult{Times: append([]float64(nil), opt.Times...), Expectations: map[string][]float64{}}

	if !lindblad {
		res.Method = "schrodinger"
		rhs := func(out, v []complex128) {
			clear(out)
			applySum(out, v, H, -1i)
		}
		t := 0.0
		for _, target := range opt.Times {
			k, err := integrate(ctx, psi, &t, target, step, rhs, &res.Steps)
			if err != nil {
				return nil, err
			}
			_ = k
			for _, name := range obsNames {
				res.Expectations[name] = append(res.Expectations[name], expectation(psi, obs[name]))
			}
		}
		res.Probabilities = make([]float64, d)
		for i, a := range psi {
			res.Probabilities[i] = real(a)*real(a) + imag(a)*imag(a)
		}
		return res, nil
	}

	// Lindblad: rho as a d*d row-major matrix.
	res.Method = "lindblad"
	heff := opt.Hamiltonian.Add(LdagL.Scale(-0.5i)) // H - i/2 sum L^dagger L
	Heff, err := compileSum(heff, n)
	if err != nil {
		return nil, err
	}
	var Ldag [][]pauliTerm
	for _, L := range opt.Collapse {
		c, _ := compileSum(adjointSum(L), n)
		Ldag = append(Ldag, c)
	}
	rho := make([]complex128, d*d)
	for r := 0; r < d; r++ {
		for c := 0; c < d; c++ {
			rho[r*d+c] = psi[r] * cmplx.Conj(psi[c])
		}
	}
	tmp := make([]complex128, d*d)
	rhs := func(out, m []complex128) {
		clear(out)
		// -i Heff rho + i rho Heff^dagger
		leftSum(out, m, Heff, d, -1i)
		rightSum(out, m, adjointTerms(Heff), d, 1i)
		for k := range Ls {
			clear(tmp)
			leftSum(tmp, m, Ls[k], d, 1)
			rightSum(out, tmp, Ldag[k], d, 1)
		}
	}
	t := 0.0
	for _, target := range opt.Times {
		if _, err := integrate(ctx, rho, &t, target, step, rhs, &res.Steps); err != nil {
			return nil, err
		}
		for _, name := range obsNames {
			res.Expectations[name] = append(res.Expectations[name], traceSum(rho, obs[name], d))
		}
	}
	res.Probabilities = make([]float64, d)
	for i := 0; i < d; i++ {
		res.Probabilities[i] = real(rho[i*d+i])
	}
	return res, nil
}

// integrate advances y from *t to target with RK4 steps of at most step.
func integrate(ctx context.Context, y []complex128, t *float64, target, step float64, f func(out, y []complex128), steps *int) (int, error) {
	span := target - *t
	if span <= 0 {
		return 0, nil
	}
	m := int(math.Ceil(span / step))
	if *steps+m > 5_000_000 {
		return 0, fmt.Errorf("sdk: evolution needs more than 5,000,000 steps; raise MaxStep or shorten the times")
	}
	h := span / float64(m)
	n := len(y)
	k1, k2, k3, k4, w := make([]complex128, n), make([]complex128, n), make([]complex128, n), make([]complex128, n), make([]complex128, n)
	hc := complex(h, 0)
	for s := 0; s < m; s++ {
		if s&255 == 0 {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
		}
		f(k1, y)
		for i := range w {
			w[i] = y[i] + hc/2*k1[i]
		}
		f(k2, w)
		for i := range w {
			w[i] = y[i] + hc/2*k2[i]
		}
		f(k3, w)
		for i := range w {
			w[i] = y[i] + hc*k3[i]
		}
		f(k4, w)
		for i := range y {
			y[i] += hc / 6 * (k1[i] + 2*k2[i] + 2*k3[i] + k4[i])
		}
	}
	*steps += m
	*t = target
	return m, nil
}

// adjointSum returns S^dagger (conjugate coefficients; Pauli strings are Hermitian).
func adjointSum(s PauliSum) PauliSum {
	out := PauliSum{terms: map[string]complex128{}}
	for k, v := range s.terms {
		out.terms[k] = cmplx.Conj(v)
	}
	return out
}

func adjointTerms(ts []pauliTerm) []pauliTerm {
	out := make([]pauliTerm, len(ts))
	for i, t := range ts {
		t.coeff = cmplx.Conj(t.coeff)
		out[i] = t
	}
	return out
}

// leftSum: out += k * S m, with (P m)[r][c] = phase(r^flip) m[r^flip][c].
func leftSum(out, m []complex128, ts []pauliTerm, d int, k complex128) {
	for _, t := range ts {
		c := k * t.coeff
		for r := 0; r < d; r++ {
			src := uint64(r) ^ t.flip
			ph := c * t.phase(src)
			row := m[int(src)*d : int(src)*d+d]
			dst := out[r*d : r*d+d]
			for col, v := range row {
				dst[col] += ph * v
			}
		}
	}
}

// rightSum: out += k * m S, with (m P)[r][c] = m[r][c^flip] phase(c).
func rightSum(out, m []complex128, ts []pauliTerm, d int, k complex128) {
	for _, t := range ts {
		ck := k * t.coeff
		for c := 0; c < d; c++ {
			src := int(uint64(c) ^ t.flip)
			ph := ck * t.phase(uint64(c))
			for r := 0; r < d; r++ {
				out[r*d+c] += m[r*d+src] * ph
			}
		}
	}
}

// traceSum is tr(S rho) for Hermitian S.
func traceSum(rho []complex128, ts []pauliTerm, d int) float64 {
	var s complex128
	for _, t := range ts {
		for r := 0; r < d; r++ {
			// (P rho)[r][r] = phase(r^flip) rho[r^flip][r]
			src := uint64(r) ^ t.flip
			s += t.coeff * t.phase(src) * rho[int(src)*d+r]
		}
	}
	return real(s)
}

// ParsePauliTerms builds a PauliSum from transport terms such as
// {"re": 0.5, "ops": "X0 Z1"} (empty ops is the identity).
func ParsePauliTerms(terms []PauliTermJSON) (PauliSum, error) {
	out := PauliSum{terms: map[string]complex128{}}
	for _, t := range terms {
		m := map[int]byte{}
		for _, f := range strings.Fields(strings.ToUpper(t.Ops)) {
			if len(f) < 2 || !strings.ContainsRune("IXYZ", rune(f[0])) {
				return out, fmt.Errorf("sdk: Pauli factor %q must look like X0, Y3, Z1", f)
			}
			q, err := strconv.Atoi(f[1:])
			if err != nil || q < 0 {
				return out, fmt.Errorf("sdk: Pauli factor %q has a bad qubit", f)
			}
			if f[0] == 'I' {
				continue
			}
			if _, dup := m[q]; dup {
				return out, fmt.Errorf("sdk: Pauli term %q repeats qubit %d", t.Ops, q)
			}
			m[q] = f[0]
		}
		out = out.Add(PauliSum{terms: map[string]complex128{formatKey(m): complex(t.Re, t.Im)}})
	}
	return out, nil
}

// PauliTermJSON is one term of a PauliSum in transport form.
type PauliTermJSON struct {
	Re  float64 `json:"re"`
	Im  float64 `json:"im,omitempty"`
	Ops string  `json:"ops"` // e.g. "X0 Z1"; empty is the identity
}

// EvolveSpec is the transport form of EvolveOptions (Python, JavaScript).
type EvolveSpec struct {
	Qubits        int                        `json:"qubits"`
	Hamiltonian   []PauliTermJSON            `json:"hamiltonian"`
	Collapse      [][]PauliTermJSON          `json:"collapse,omitempty"`
	Initial       [][2]float64               `json:"initial,omitempty"`        // amplitudes as [re, im]
	InitialSource string                     `json:"initial_source,omitempty"` // or a Quell program's final state
	InitialParams map[string]float64         `json:"initial_params,omitempty"`
	Times         []float64                  `json:"times"`
	Observables   map[string][]PauliTermJSON `json:"observables,omitempty"`
	MaxStep       float64                    `json:"max_step,omitempty"`
}

// EvolveFromSpec runs Evolve from its transport form.
func EvolveFromSpec(ctx context.Context, spec EvolveSpec) (*EvolveResult, error) {
	h, err := ParsePauliTerms(spec.Hamiltonian)
	if err != nil {
		return nil, err
	}
	opt := EvolveOptions{Qubits: spec.Qubits, Hamiltonian: h, Times: spec.Times, MaxStep: spec.MaxStep, Observables: map[string]PauliSum{}}
	for _, l := range spec.Collapse {
		ps, err := ParsePauliTerms(l)
		if err != nil {
			return nil, err
		}
		opt.Collapse = append(opt.Collapse, ps)
	}
	for name, terms := range spec.Observables {
		ps, err := ParsePauliTerms(terms)
		if err != nil {
			return nil, err
		}
		opt.Observables[name] = ps
	}
	switch {
	case spec.InitialSource != "" && len(spec.Initial) > 0:
		return nil, fmt.Errorf("sdk: give initial or initial_source, not both")
	case spec.InitialSource != "":
		p, err := Parse(spec.InitialSource)
		if err != nil {
			return nil, err
		}
		if p.NumQubits() > spec.Qubits {
			return nil, fmt.Errorf("sdk: initial program uses %d qubits, evolution has %d", p.NumQubits(), spec.Qubits)
		}
		amp, err := p.State(ctx, spec.InitialParams)
		if err != nil {
			return nil, err
		}
		full := make([]complex128, 1<<uint(spec.Qubits))
		copy(full, amp) // higher qubits start in |0>
		opt.Initial = full
	case len(spec.Initial) > 0:
		opt.Initial = make([]complex128, len(spec.Initial))
		for i, a := range spec.Initial {
			opt.Initial[i] = complex(a[0], a[1])
		}
	}
	return Evolve(ctx, opt)
}
