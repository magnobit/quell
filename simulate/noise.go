// Copyright 2026 Magnobit, Inc. All rights reserved.

package simulate

import (
	"context"
	"fmt"
	"math"
	"math/rand"

	"github.com/magnobit/quell/internal/ir"
)

// NoiseModel is a stochastic (trajectory) noise channel applied during local
// simulation. Ideal for teaching decoherence / readout error — not a full
// density-matrix simulator.
type NoiseModel struct {
	// Depolarizing: after each gated qubit, with probability P apply X, Y, or Z
	// each with equal probability (standard single-qubit depolarizing channel).
	Depolarizing float64
	// AmplitudeDamping: T1-like relaxation toward |0⟩ (stochastic unravelling).
	AmplitudeDamping float64
	// PhaseDamping: T2-like dephasing — with probability P apply Z on the qubit.
	PhaseDamping float64
	// BitFlip: with probability P apply X on the qubit (classical bit-flip
	// channel). Source: `NOISE bit_flip 0.1` or `--noise bit_flip=0.1`.
	BitFlip float64
	// PhaseFlip applies Z with probability P. It is a trajectory channel,
	// available from --noise phase_flip=<p>. It is not a density-matrix evolution.
	PhaseFlip float64
	// ReadoutError: after sampling a bitstring, flip each bit independently
	// with this probability (classical SPAM / readout error).
	ReadoutError float64
	// Rules are scoped channels (NOISE ... ON gates AT qubits), applied
	// after the unscoped channels, in order.
	Rules []ir.NoiseRule
}

// Active reports whether any channel is enabled.
func (n NoiseModel) Active() bool {
	return n.GateNoise() || n.ReadoutError > 0
}

// GateNoise is true when a channel must run during gate application.
func (n NoiseModel) GateNoise() bool {
	return n.Depolarizing > 0 || n.AmplitudeDamping > 0 || n.PhaseDamping > 0 || n.BitFlip > 0 || n.PhaseFlip > 0 || len(n.Rules) > 0
}

// Validate returns an error if parameters are out of [0,1].
func (n NoiseModel) Validate() error {
	check := func(name string, v float64) error {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
			return fmt.Errorf("noise: %s=%g must be in [0,1]", name, v)
		}
		return nil
	}
	if err := check("depolarizing", n.Depolarizing); err != nil {
		return err
	}
	if err := check("amplitude_damping", n.AmplitudeDamping); err != nil {
		return err
	}
	if err := check("phase_damping", n.PhaseDamping); err != nil {
		return err
	}
	if err := check("bit_flip", n.BitFlip); err != nil {
		return err
	}
	if err := check("phase_flip", n.PhaseFlip); err != nil {
		return err
	}
	for _, r := range n.Rules {
		if err := check(r.Channel, r.P); err != nil {
			return err
		}
	}
	return check("readout", n.ReadoutError)
}

// ApplyAfterGate applies configured gate channels to each touched qubit.
func (n NoiseModel) ApplyAfterGate(sv *StateVector, qubits []int, rng *rand.Rand) {
	if !n.GateNoise() || rng == nil {
		return
	}
	seen := map[int]bool{}
	for _, q := range qubits {
		if q < 0 || q >= sv.N || seen[q] {
			continue
		}
		seen[q] = true
		if n.Depolarizing > 0 {
			applyDepolarizing(sv, q, n.Depolarizing, rng)
		}
		if n.AmplitudeDamping > 0 {
			applyAmplitudeDamping(sv, q, n.AmplitudeDamping, rng)
		}
		if n.PhaseDamping > 0 {
			applyPhaseDamping(sv, q, n.PhaseDamping, rng)
		}
		if n.BitFlip > 0 && rng.Float64() < n.BitFlip {
			sv.X(q)
		}
		if n.PhaseFlip > 0 && rng.Float64() < n.PhaseFlip {
			sv.Z(q)
		}
	}
}

// ApplyAfterOp applies the unscoped channels to every touched qubit, then
// each scoped rule that matches the gate.
func (n NoiseModel) ApplyAfterOp(sv *StateVector, op ir.Op, rng *rand.Rand) {
	n.ApplyAfterGate(sv, op.Qubits, rng)
	if rng == nil {
		return
	}
	for _, r := range n.Rules {
		if r.P <= 0 || r.Channel == ir.MeasureFlipChannel || !r.MatchesGate(string(op.Kind)) {
			continue
		}
		if r.TwoQubit() {
			if len(op.Qubits) >= 2 && r.OnQubit(op.Qubits[0]) && r.OnQubit(op.Qubits[1]) {
				if r.Channel == ir.KrausChannel {
					applyKraus(sv, []int{op.Qubits[0], op.Qubits[1]}, r.Kraus, rng)
				} else {
					applyDepolarizing2(sv, op.Qubits[0], op.Qubits[1], r.P, rng)
				}
			}
			continue
		}
		seen := map[int]bool{}
		for _, q := range op.Qubits {
			if q < 0 || q >= sv.N || seen[q] || !r.OnQubit(q) {
				continue
			}
			seen[q] = true
			switch r.Channel {
			case "depolarizing":
				applyDepolarizing(sv, q, r.P, rng)
			case "amplitude_damping":
				applyAmplitudeDamping(sv, q, r.P, rng)
			case "phase_damping", "phase_flip":
				if rng.Float64() < r.P {
					sv.Z(q)
				}
			case "bit_flip":
				if rng.Float64() < r.P {
					sv.X(q)
				}
			case ir.KrausChannel:
				applyKraus(sv, []int{q}, r.Kraus, rng)
			}
		}
	}
}

// applyKraus picks Kraus operator k with probability ||K_k psi||^2 and
// applies K_k psi / ||K_k psi|| (one trajectory step of the channel).
// Operators are d*d row-major on qs (basis index sum(bit_j << j)).
func applyKraus(sv *StateVector, qs []int, ops [][]complex128, rng *rand.Rand) {
	d := 1 << len(qs)
	offs := make([]int, d)
	var mask int
	for k := 0; k < d; k++ {
		for j, q := range qs {
			if k>>j&1 == 1 {
				offs[k] |= 1 << q
			}
		}
	}
	for _, q := range qs {
		mask |= 1 << q
	}
	v := make([]complex128, d)
	norms := make([]float64, len(ops))
	total := 0.0
	for k, op := range ops {
		for base := 0; base < sv.dim; base++ {
			if base&mask != 0 {
				continue
			}
			for i := 0; i < d; i++ {
				v[i] = sv.amp[base|offs[i]]
			}
			for i := 0; i < d; i++ {
				var w complex128
				for j := 0; j < d; j++ {
					w += op[i*d+j] * v[j]
				}
				norms[k] += real(w)*real(w) + imag(w)*imag(w)
			}
		}
		total += norms[k]
	}
	r := rng.Float64() * total
	pick := len(ops) - 1
	for k, nk := range norms {
		if r < nk {
			pick = k
			break
		}
		r -= nk
	}
	if norms[pick] <= 0 {
		return
	}
	scale := complex(1/math.Sqrt(norms[pick]), 0)
	op := ops[pick]
	for base := 0; base < sv.dim; base++ {
		if base&mask != 0 {
			continue
		}
		for i := 0; i < d; i++ {
			v[i] = sv.amp[base|offs[i]]
		}
		for i := 0; i < d; i++ {
			var w complex128
			for j := 0; j < d; j++ {
				w += op[i*d+j] * v[j]
			}
			sv.amp[base|offs[i]] = w * scale
		}
	}
}

// applyDepolarizing2 applies, with probability p, one of the 15
// non-identity two-qubit Paulis uniformly at random.
func applyDepolarizing2(sv *StateVector, a, b int, p float64, rng *rand.Rand) {
	if rng.Float64() >= p {
		return
	}
	k := 1 + rng.Intn(15) // Pauli index (pa, pb) in base 4, excluding (I, I)
	pauli := func(q, which int) {
		switch which {
		case 1:
			sv.X(q)
		case 2:
			sv.Y(q)
		case 3:
			sv.Z(q)
		}
	}
	pauli(a, k%4)
	pauli(b, k/4)
}

// ApplyReadout flips bits in a single-shot bitstring with probability ReadoutError.
func (n NoiseModel) ApplyReadout(bitstring string, rng *rand.Rand) string {
	if n.ReadoutError <= 0 || rng == nil || bitstring == "" {
		return bitstring
	}
	b := []byte(bitstring)
	for i := range b {
		if b[i] != '0' && b[i] != '1' {
			continue
		}
		if rng.Float64() < n.ReadoutError {
			if b[i] == '0' {
				b[i] = '1'
			} else {
				b[i] = '0'
			}
		}
	}
	return string(b)
}

// CorruptCounts applies readout error shot-by-shot to an ideal counts map.
func (n NoiseModel) CorruptCounts(counts map[string]int, rng *rand.Rand) map[string]int {
	result, _ := n.corruptCountsContext(context.Background(), counts, rng)
	return result
}

func (n NoiseModel) corruptCountsContext(ctx context.Context, counts map[string]int, rng *rand.Rand) (map[string]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if n.ReadoutError <= 0 || rng == nil {
		return counts, nil
	}
	out := make(map[string]int)
	for bit, c := range counts {
		for i := 0; i < c; i++ {
			if i&255 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			k := n.ApplyReadout(bit, rng)
			out[k]++
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func applyDepolarizing(sv *StateVector, q int, p float64, rng *rand.Rand) {
	if rng.Float64() >= p {
		return
	}
	switch rng.Intn(3) {
	case 0:
		sv.X(q)
	case 1:
		sv.Y(q)
	default:
		sv.Z(q)
	}
}

func applyPhaseDamping(sv *StateVector, q int, p float64, rng *rand.Rand) {
	// Stochastic Z: teaches T2 dephasing without a full density matrix.
	if rng.Float64() < p {
		sv.Z(q)
	}
}

// applyAmplitudeDamping uses a simple stochastic unravelling:
// with probability γ * P(|1⟩), apply the jump operator that maps the |1⟩
// subspace toward |0⟩ (RESET-like on that qubit). Otherwise apply the
// no-jump Kraus E0 ≈ diag(1, sqrt(1-γ)) as a damping of |1⟩ amplitudes.
func applyAmplitudeDamping(sv *StateVector, q int, gamma float64, rng *rand.Rand) {
	s := 1 << q
	p1 := 0.0
	for i, a := range sv.amp {
		if sv.interrupted(i) {
			return
		}
		if i&s != 0 {
			p1 += real(a)*real(a) + imag(a)*imag(a)
		}
	}
	if p1 <= 0 {
		return
	}
	if rng.Float64() < gamma*p1 {
		scale := 1 / math.Sqrt(p1)
		for i := 0; i < sv.dim; i++ {
			if sv.interrupted(i) {
				return
			}
			if i&s == 0 {
				sv.amp[i] = sv.amp[i|s] * complex(scale, 0)
				sv.amp[i|s] = 0
			}
		}
		return
	}
	scale := math.Sqrt(1 - gamma)
	norm := 0.0
	for i := range sv.amp {
		if sv.interrupted(i) {
			return
		}
		if i&s != 0 {
			sv.amp[i] *= complex(scale, 0)
		}
		a := sv.amp[i]
		norm += real(a)*real(a) + imag(a)*imag(a)
	}
	if norm > 0 {
		inv := 1 / math.Sqrt(norm)
		for i := range sv.amp {
			if sv.interrupted(i) {
				return
			}
			sv.amp[i] *= complex(inv, 0)
		}
	}
}

// ParseNoiseFlag parses CLI forms: "depolarizing=0.01", "readout=0.02", etc.
func ParseNoiseFlag(s string) (NoiseModel, error) {
	var n NoiseModel
	eq := -1
	for i := 0; i < len(s); i++ {
		if s[i] == '=' || s[i] == ':' {
			eq = i
			break
		}
	}
	if eq <= 0 {
		return n, fmt.Errorf("noise: expected name=value, got %q", s)
	}
	name, val := s[:eq], s[eq+1:]
	var f float64
	if _, err := fmt.Sscanf(val, "%f", &f); err != nil {
		return n, fmt.Errorf("noise: bad value %q", val)
	}
	switch name {
	case "depolarizing", "depolarising", "dep":
		n.Depolarizing = f
	case "amplitude_damping", "amplitude-damping", "amp", "t1":
		n.AmplitudeDamping = f
	case "phase_damping", "phase-damping", "dephasing", "t2":
		n.PhaseDamping = f
	case "bit_flip", "bit-flip", "bitflip":
		n.BitFlip = f
	case "phase_flip", "phase-flip", "phaseflip":
		n.PhaseFlip = f
	case "readout", "readout_error", "spam":
		n.ReadoutError = f
	default:
		return n, fmt.Errorf("noise: unknown model %q (depolarizing|amplitude_damping|phase_damping|bit_flip|phase_flip|readout)", name)
	}
	return n, n.Validate()
}

// MergeNoise combines two models (later non-zero fields win when set).
func MergeNoise(a, b NoiseModel) NoiseModel {
	out := a
	if b.Depolarizing > 0 {
		out.Depolarizing = b.Depolarizing
	}
	if b.AmplitudeDamping > 0 {
		out.AmplitudeDamping = b.AmplitudeDamping
	}
	if b.PhaseDamping > 0 {
		out.PhaseDamping = b.PhaseDamping
	}
	if b.BitFlip > 0 {
		out.BitFlip = b.BitFlip
	}
	if b.PhaseFlip > 0 {
		out.PhaseFlip = b.PhaseFlip
	}
	if b.ReadoutError > 0 {
		out.ReadoutError = b.ReadoutError
	}
	out.Rules = append(append([]ir.NoiseRule(nil), a.Rules...), b.Rules...)
	return out
}
