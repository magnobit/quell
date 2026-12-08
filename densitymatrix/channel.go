// Copyright 2026 Magnobit, Inc. All rights reserved.

package densitymatrix

import (
	"fmt"
	"math"
	"math/cmplx"

	"github.com/magnobit/quell/internal/ir"
)

// KrausTolerance is the largest allowed deviation of sum_k K^dagger K from I.
const KrausTolerance = 1e-10

// Channel is a completely positive trace-preserving map on 1 or 2 qubits,
// given by Kraus operators (row-major 2^k x 2^k; for k = 2 the local index is
// bit(first qubit) + 2*bit(second qubit)).
type Channel struct {
	Name   string
	Qubits int
	Kraus  [][]complex128
	super  []complex128 // 4^k x 4^k, local index col + 2^k*row
}

// NewChannel validates Kraus operators and builds the channel.
func NewChannel(name string, qubits int, kraus [][]complex128) (Channel, error) {
	if qubits != 1 && qubits != 2 {
		return Channel{}, fmt.Errorf("densitymatrix: channel %q acts on %d qubits; 1 or 2 are supported", name, qubits)
	}
	d := 1 << uint(qubits)
	if len(kraus) == 0 || len(kraus) > d*d {
		return Channel{}, fmt.Errorf("densitymatrix: channel %q needs 1..%d Kraus operators, got %d", name, d*d, len(kraus))
	}
	sum := make([]complex128, d*d)
	for k, op := range kraus {
		if len(op) != d*d {
			return Channel{}, fmt.Errorf("densitymatrix: channel %q Kraus operator %d has %d entries, want %d", name, k, len(op), d*d)
		}
		for _, v := range op {
			if cmplx.IsNaN(v) || cmplx.IsInf(v) {
				return Channel{}, fmt.Errorf("densitymatrix: channel %q Kraus operator %d is not finite", name, k)
			}
		}
		for i := 0; i < d; i++ {
			for j := 0; j < d; j++ {
				var s complex128
				for r := 0; r < d; r++ {
					s += cmplx.Conj(op[r*d+i]) * op[r*d+j]
				}
				sum[i*d+j] += s
			}
		}
	}
	for i := 0; i < d; i++ {
		for j := 0; j < d; j++ {
			want := complex(0, 0)
			if i == j {
				want = 1
			}
			if cmplx.Abs(sum[i*d+j]-want) > KrausTolerance {
				return Channel{}, fmt.Errorf("densitymatrix: channel %q is not trace preserving (sum K^dagger K deviates from I by %.3g at [%d][%d])", name, cmplx.Abs(sum[i*d+j]-want), i, j)
			}
		}
	}
	c := Channel{Name: name, Qubits: qubits, Kraus: kraus}
	c.super = superOf(d, kraus)
	return c, nil
}

// superOf returns S = sum_k K (x) conj(K) in the local index col + d*row.
// S[(a,b),(c,e)] = sum_k K[a][c] conj(K[b][e]) for rho'[a][b] = sum K rho K^dagger.
func superOf(d int, kraus [][]complex128) []complex128 {
	D := d * d
	s := make([]complex128, D*D)
	for _, k := range kraus {
		for a := 0; a < d; a++ {
			for b := 0; b < d; b++ {
				out := b + d*a
				for c := 0; c < d; c++ {
					for e := 0; e < d; e++ {
						s[out*D+e+d*c] += k[a*d+c] * cmplx.Conj(k[b*d+e])
					}
				}
			}
		}
	}
	return s
}

func matmul(a, b []complex128, n int) []complex128 {
	out := make([]complex128, n*n)
	for i := 0; i < n; i++ {
		for k := 0; k < n; k++ {
			if a[i*n+k] == 0 {
				continue
			}
			for j := 0; j < n; j++ {
				out[i*n+j] += a[i*n+k] * b[k*n+j]
			}
		}
	}
	return out
}

func identity(n int) []complex128 {
	m := make([]complex128, n*n)
	for i := 0; i < n; i++ {
		m[i*n+i] = 1
	}
	return m
}

func scaled(s float64, m []complex128) []complex128 {
	out := make([]complex128, len(m))
	for i, v := range m {
		out[i] = complex(s, 0) * v
	}
	return out
}

func must(c Channel, err error) Channel {
	if err != nil {
		panic(err)
	}
	return c
}

func checkProbability(name string, p float64) error {
	if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 1 {
		return fmt.Errorf("densitymatrix: %s=%g must be in [0,1]", name, p)
	}
	return nil
}

// Depolarizing applies X, Y or Z each with probability p/3 (Quell's trajectory definition).
func Depolarizing(p float64) (Channel, error) {
	if err := checkProbability("depolarizing", p); err != nil {
		return Channel{}, err
	}
	return NewChannel("depolarizing", 1, [][]complex128{
		scaled(math.Sqrt(1-p), identity(2)),
		scaled(math.Sqrt(p/3), mat2(0, 1, 1, 0)),
		scaled(math.Sqrt(p/3), mat2(0, -1i, 1i, 0)),
		scaled(math.Sqrt(p/3), mat2(1, 0, 0, -1)),
	})
}

// AmplitudeDamping is relaxation toward |0> with probability gamma.
func AmplitudeDamping(gamma float64) (Channel, error) {
	if err := checkProbability("amplitude_damping", gamma); err != nil {
		return Channel{}, err
	}
	return NewChannel("amplitude_damping", 1, [][]complex128{
		mat2(1, 0, 0, complex(math.Sqrt(1-gamma), 0)),
		mat2(0, complex(math.Sqrt(gamma), 0), 0, 0),
	})
}

// PauliFlip applies the Pauli axis ('X', 'Y' or 'Z') with probability p.
func PauliFlip(name string, axis byte, p float64) (Channel, error) {
	if err := checkProbability(name, p); err != nil {
		return Channel{}, err
	}
	var m []complex128
	switch axis {
	case 'X':
		m = mat2(0, 1, 1, 0)
	case 'Y':
		m = mat2(0, -1i, 1i, 0)
	case 'Z':
		m = mat2(1, 0, 0, -1)
	default:
		return Channel{}, fmt.Errorf("densitymatrix: unknown Pauli axis %q", axis)
	}
	return NewChannel(name, 1, [][]complex128{scaled(math.Sqrt(1-p), identity(2)), scaled(math.Sqrt(p), m)})
}

// resetChannel maps any state of one qubit to |0>, discarding the outcome.
var resetChannel = must(NewChannel("reset", 1, [][]complex128{mat2(1, 0, 0, 0), mat2(0, 1, 0, 0)}))

// NoiseModel is applied after every gate. AfterGate channels (1-qubit) act on
// each distinct qubit the gate touched, in list order; TwoQubit channels act on
// the first two qubits of every multi-qubit gate after that. ReadoutError flips
// each final readout bit independently.
type NoiseModel struct {
	AfterGate    []Channel
	TwoQubit     []Channel
	ReadoutError float64
	// Rules are scoped channels applied after AfterGate/TwoQubit, in order.
	Rules []ScopedChannel
}

// ScopedChannel is a channel applied only after the gates and on the
// qubits its rule selects (see parser.NoiseRule).
type ScopedChannel struct {
	Rule    ir.NoiseRule
	Channel Channel // 1-qubit, or 2-qubit for depolarizing2
}

// Depolarizing2 applies one of the 15 non-identity two-qubit Paulis, each
// with probability p/15.
func Depolarizing2(p float64) (Channel, error) {
	if err := checkProbability("depolarizing2", p); err != nil {
		return Channel{}, err
	}
	paulis := [][]complex128{identity(2), mat2(0, 1, 1, 0), mat2(0, -1i, 1i, 0), mat2(1, 0, 0, -1)}
	var kraus [][]complex128
	for k := 0; k < 16; k++ {
		a, b := paulis[k%4], paulis[k/4] // a on the first qubit (local bit 0)
		op := make([]complex128, 16)
		for r := 0; r < 4; r++ {
			for col := 0; col < 4; col++ {
				op[r*4+col] = a[(r&1)*2+(col&1)] * b[(r>>1)*2+(col>>1)]
			}
		}
		w := math.Sqrt(p / 15)
		if k == 0 {
			w = math.Sqrt(1 - p)
		}
		kraus = append(kraus, scaled(w, op))
	}
	return NewChannel("depolarizing2", 2, kraus)
}

func ruleChannel(r ir.NoiseRule) (Channel, error) {
	switch r.Channel {
	case "depolarizing":
		return Depolarizing(r.P)
	case "amplitude_damping":
		return AmplitudeDamping(r.P)
	case "phase_damping", "phase_flip":
		return PauliFlip(r.Channel, 'Z', r.P)
	case "bit_flip":
		return PauliFlip(r.Channel, 'X', r.P)
	case "depolarizing2":
		return Depolarizing2(r.P)
	case ir.KrausChannel:
		q := 1
		if r.TwoQubit() {
			q = 2
		}
		return NewChannel(r.Name, q, r.Kraus)
	}
	return Channel{}, fmt.Errorf("densitymatrix: unknown noise channel %q", r.Channel)
}

// FromProgram maps Quell's built-in noise fields to channels in the same order
// the trajectory simulator applies them: depolarizing, amplitude damping,
// phase damping (Z with probability p), bit flip, phase flip.
func FromProgram(p *ir.Program, phaseFlip float64) (NoiseModel, error) {
	var nm NoiseModel
	add := func(c Channel, err error) error {
		if err != nil {
			return err
		}
		nm.AfterGate = append(nm.AfterGate, c)
		return nil
	}
	if p.NoiseDepolarizing > 0 {
		if err := add(Depolarizing(p.NoiseDepolarizing)); err != nil {
			return nm, err
		}
	}
	if p.NoiseAmplitudeDamping > 0 {
		if err := add(AmplitudeDamping(p.NoiseAmplitudeDamping)); err != nil {
			return nm, err
		}
	}
	if p.NoisePhaseDamping > 0 {
		if err := add(PauliFlip("phase_damping", 'Z', p.NoisePhaseDamping)); err != nil {
			return nm, err
		}
	}
	if p.NoiseBitFlip > 0 {
		if err := add(PauliFlip("bit_flip", 'X', p.NoiseBitFlip)); err != nil {
			return nm, err
		}
	}
	if phaseFlip > 0 {
		if err := add(PauliFlip("phase_flip", 'Z', phaseFlip)); err != nil {
			return nm, err
		}
	}
	for _, r := range p.NoiseRules {
		if r.Channel == ir.MeasureFlipChannel {
			continue // applied to measurement records by the runner
		}
		ch, err := ruleChannel(r)
		if err != nil {
			return nm, err
		}
		nm.Rules = append(nm.Rules, ScopedChannel{Rule: r, Channel: ch})
	}
	if err := checkProbability("readout", p.NoiseReadout); err != nil {
		return nm, err
	}
	nm.ReadoutError = p.NoiseReadout
	return nm, nil
}

// Active reports whether any gate channel is configured.
func (nm NoiseModel) Active() bool {
	return len(nm.AfterGate) > 0 || len(nm.TwoQubit) > 0 || len(nm.Rules) > 0
}

// compiled holds the noise superoperators fused for fast application.
type compiled struct {
	single []complex128 // composed 4x4 superoperator of AfterGate, nil if none
	two    []operator
	rules  []compiledRule
}

type compiledRule struct {
	rule ir.NoiseRule
	op   operator
}

func (nm NoiseModel) compile() (compiled, error) {
	var c compiled
	for _, ch := range nm.AfterGate {
		if ch.Qubits != 1 || ch.super == nil {
			return c, fmt.Errorf("densitymatrix: AfterGate channel %q must be a validated 1-qubit channel", ch.Name)
		}
		if c.single == nil {
			c.single = append([]complex128(nil), ch.super...)
		} else {
			c.single = matmul(ch.super, c.single, 4)
		}
	}
	for _, ch := range nm.TwoQubit {
		if ch.Qubits != 2 || ch.super == nil {
			return c, fmt.Errorf("densitymatrix: TwoQubit channel %q must be a validated 2-qubit channel", ch.Name)
		}
		c.two = append(c.two, newOperator(ch.super))
	}
	for _, sc := range nm.Rules {
		want := 1
		if sc.Rule.TwoQubit() {
			want = 2
		}
		if sc.Channel.Qubits != want || sc.Channel.super == nil {
			return c, fmt.Errorf("densitymatrix: scoped channel %q must be a validated %d-qubit channel", sc.Channel.Name, want)
		}
		c.rules = append(c.rules, compiledRule{sc.Rule, newOperator(sc.Channel.super)})
	}
	return c, nil
}

// applyRules applies the scoped channels that match op (same order as the
// trajectory simulator: rule by rule, qubit by qubit).
func (m *Matrix) applyRules(op ir.Op, qs []int, rules []compiledRule) {
	for _, r := range rules {
		if !r.rule.MatchesGate(string(op.Kind)) {
			continue
		}
		if r.rule.TwoQubit() {
			if len(qs) >= 2 && r.rule.OnQubit(qs[0]) && r.rule.OnQubit(qs[1]) {
				m.applySuper(qs[:2], r.op)
			}
			continue
		}
		seen := map[int]bool{}
		for _, q := range qs {
			if !seen[q] && r.rule.OnQubit(q) {
				seen[q] = true
				m.applySuper([]int{q}, r.op)
			}
		}
	}
}

// ApplyChannel applies a validated channel to the given qubits.
func (m *Matrix) ApplyChannel(ch Channel, qubits ...int) error {
	if ch.super == nil || len(qubits) != ch.Qubits {
		return fmt.Errorf("densitymatrix: channel %q needs %d qubit(s) and must come from NewChannel", ch.Name, ch.Qubits)
	}
	if err := m.checkQubits(qubits, 1<<(2*uint(ch.Qubits))); err != nil {
		return err
	}
	m.applySuper(qubits, newOperator(ch.super))
	return nil
}

// applyGate applies one gate followed by its noise. A 1-qubit gate and the
// 1-qubit noise are fused into one superoperator pass.
func (m *Matrix) applyGate(op ir.Op, noise compiled) error {
	u, qs, err := GateMatrix(op)
	if err != nil {
		return err
	}
	if err := m.checkQubits(qs, len(u)); err != nil {
		return err
	}
	if len(qs) == 1 {
		s := superOf(2, [][]complex128{u})
		if noise.single != nil {
			s = matmul(noise.single, s, 4)
		}
		m.applySuper(qs, newOperator(s))
		m.applyRules(op, qs, noise.rules)
		return nil
	}
	if len(qs) == 2 {
		// One fused pass: (N (x) N) . (U (x) conj U) on the 4 row/column bits.
		s := superOf(4, [][]complex128{u})
		if noise.single != nil {
			s = matmul(tensorSuper(noise.single), s, 16)
		}
		m.applySuper(qs, newOperator(s))
		for _, t := range noise.two {
			m.applySuper(qs, t)
		}
		m.applyRules(op, qs, noise.rules)
		return nil
	}
	if err := m.ApplyUnitary(qs, u); err != nil {
		return err
	}
	if noise.single != nil {
		s := newOperator(noise.single)
		for _, q := range qs {
			m.applySuper([]int{q}, s)
		}
	}
	for _, s := range noise.two {
		m.applySuper(qs[:2], s)
	}
	m.applyRules(op, qs, noise.rules)
	return nil
}

// tensorSuper lifts a 1-qubit superoperator (index col + 2*row) to both qubits
// of a 2-qubit superoperator (index col + 4*row, col = c0 + 2*c1).
func tensorSuper(n []complex128) []complex128 {
	out := make([]complex128, 256)
	for c := 0; c < 4; c++ {
		for r := 0; r < 4; r++ {
			for c2 := 0; c2 < 4; c2++ {
				for r2 := 0; r2 < 4; r2++ {
					a := n[(c2&1+2*(r2&1))*4+c&1+2*(r&1)]
					b := n[(c2>>1+2*(r2>>1))*4+c>>1+2*(r>>1)]
					out[(c2+4*r2)*16+c+4*r] = a * b
				}
			}
		}
	}
	return out
}
