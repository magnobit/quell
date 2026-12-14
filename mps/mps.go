// Copyright 2026 Magnobit, Inc. All rights reserved.

// Package mps is a pure-Go matrix-product-state simulator.
//
// Site i holds qubit i as a tensor A[l][s][r] (bond l, physical s, bond r),
// stored row-major as (l*2+s)*right+r. One site is the orthogonality
// centre; sites to its left are left-isometric and sites to its right are
// right-isometric, so truncating a bond at the centre is locally optimal
// and the discarded weight is an honest error measure.
package mps

import (
	"fmt"
	"math"
	"math/cmplx"
	"math/rand"
)

// DefaultMaxBond caps the bond dimension unless Options say otherwise.
const DefaultMaxBond = 256

// DefaultCutoff drops singular values whose weight (sigma^2 relative to the
// bond's total) is below this.
const DefaultCutoff = 1e-14

// State is an MPS on N qubits.
type State struct {
	N      int
	sites  [][]complex128
	left   []int // bond dimension left of each site (left[0] = 1)
	center int

	maxBond int
	cutoff  float64
	// Discarded is the total discarded weight sum(sigma^2) over all
	// truncations; with normalised kept weights the state fidelity is at
	// least about 1 - Discarded for small values.
	Discarded float64
	// MaxBondSeen is the largest bond dimension that occurred.
	MaxBondSeen int
	// Truncations counts SVDs that dropped nonzero weight.
	Truncations int
	// angle is the sum of Fubini-Study angles asin(sqrt(eps)) of every
	// truncation; by the triangle inequality the angle between the exact
	// and the truncated state is at most this.
	angle float64
}

// FidelityLowerBound returns a rigorous lower bound on |<exact|psi>|^2.
func (s *State) FidelityLowerBound() float64 {
	if s.angle >= math.Pi/2 {
		return 0
	}
	c := math.Cos(s.angle)
	return c * c
}

// New returns |0...0> on n qubits.
func New(n, maxBond int, cutoff float64) (*State, error) {
	if n < 1 {
		return nil, fmt.Errorf("mps: need at least one qubit")
	}
	if maxBond <= 0 {
		maxBond = DefaultMaxBond
	}
	if cutoff < 0 || math.IsNaN(cutoff) {
		return nil, fmt.Errorf("mps: cutoff must be >= 0")
	}
	if cutoff == 0 {
		cutoff = DefaultCutoff
	}
	s := &State{N: n, sites: make([][]complex128, n), left: make([]int, n+1), maxBond: maxBond, cutoff: cutoff, MaxBondSeen: 1}
	for i := range s.sites {
		s.sites[i] = []complex128{1, 0}
	}
	for i := range s.left {
		s.left[i] = 1
	}
	return s, nil
}

func (s *State) dims(i int) (l, r int) { return s.left[i], s.left[i+1] }

// Apply1 applies a 2x2 unitary to qubit q.
func (s *State) Apply1(q int, u []complex128) {
	l, r := s.dims(q)
	a := s.sites[q]
	for x := 0; x < l; x++ {
		for y := 0; y < r; y++ {
			i0, i1 := (x*2)*r+y, (x*2+1)*r+y
			v0, v1 := a[i0], a[i1]
			a[i0], a[i1] = u[0]*v0+u[1]*v1, u[2]*v0+u[3]*v1
		}
	}
}

// Apply2 applies a 4x4 unitary (local index bit(q0) + 2*bit(q1)) to two
// distinct qubits, moving them next to each other with swaps if needed.
func (s *State) Apply2(q0, q1 int, u []complex128) error {
	if q0 == q1 || q0 < 0 || q1 < 0 || q0 >= s.N || q1 >= s.N {
		return fmt.Errorf("mps: invalid qubits %d, %d", q0, q1)
	}
	// Express u with local index bit(lo) + 2*bit(hi).
	lo, hi := q0, q1
	g := u
	if q0 > q1 {
		lo, hi = q1, q0
		g = make([]complex128, 16)
		sw := func(x int) int { return x>>1&1 | (x&1)<<1 }
		for i := 0; i < 4; i++ {
			for j := 0; j < 4; j++ {
				g[i*4+j] = u[sw(i)*4+sw(j)]
			}
		}
	}
	// Bring hi down to lo+1, apply, then move it back.
	for p := hi - 1; p > lo; p-- {
		s.applyAdjacent(p, swapGate)
	}
	s.applyAdjacent(lo, g)
	for p := lo + 1; p < hi; p++ {
		s.applyAdjacent(p, swapGate)
	}
	return nil
}

var swapGate = []complex128{1, 0, 0, 0, 0, 0, 1, 0, 0, 1, 0, 0, 0, 0, 0, 1}

// applyAdjacent applies g (local index bit(i) + 2*bit(i+1)) to sites i, i+1.
func (s *State) applyAdjacent(i int, g []complex128) {
	s.moveCenter(i)
	l, m := s.dims(i)
	_, r := s.dims(i + 1)
	a, b := s.sites[i], s.sites[i+1]
	// theta[x][sa][sb][y]
	theta := make([]complex128, l*4*r)
	for x := 0; x < l; x++ {
		for sa := 0; sa < 2; sa++ {
			for k := 0; k < m; k++ {
				av := a[(x*2+sa)*m+k]
				if av == 0 {
					continue
				}
				for sb := 0; sb < 2; sb++ {
					row := b[(k*2+sb)*r : (k*2+sb)*r+r]
					out := theta[((x*2+sa)*2+sb)*r:]
					for y, bv := range row {
						out[y] += av * bv
					}
				}
			}
		}
	}
	// Apply the gate on (sa, sb).
	tmp := make([]complex128, 4)
	for x := 0; x < l; x++ {
		for y := 0; y < r; y++ {
			for in := 0; in < 4; in++ {
				sa, sb := in&1, in>>1
				tmp[in] = theta[((x*2+sa)*2+sb)*r+y]
			}
			for out := 0; out < 4; out++ {
				var v complex128
				for in := 0; in < 4; in++ {
					v += g[out*4+in] * tmp[in]
				}
				sa, sb := out&1, out>>1
				theta[((x*2+sa)*2+sb)*r+y] = v
			}
		}
	}
	// Split: M[(x,sa)][(sb,y)] = U S Vh; keep U at i, S Vh at i+1.
	u, sv, vh := svd(theta, 2*l, 2*r)
	k := s.truncate(sv)
	kk := len(sv)
	na := make([]complex128, 2*l*k)
	for row := 0; row < 2*l; row++ {
		copy(na[row*k:row*k+k], u[row*kk:row*kk+k])
	}
	nb := make([]complex128, k*2*r)
	for j := 0; j < k; j++ {
		sj := complex(sv[j], 0)
		for c := 0; c < 2*r; c++ {
			nb[j*2*r+c] = sj * vh[j*2*r+c]
		}
	}
	s.sites[i], s.sites[i+1] = na, nb
	s.left[i+1] = k
	s.center = i + 1
	if k > s.MaxBondSeen {
		s.MaxBondSeen = k
	}
}

// truncate picks how many singular values to keep, renormalises them in
// place and records the discarded weight.
func (s *State) truncate(sv []float64) int {
	total := 0.0
	for _, x := range sv {
		total += x * x
	}
	if total == 0 {
		return 1
	}
	k := 0
	for k < len(sv) && k < s.maxBond && sv[k]*sv[k] > s.cutoff*total {
		k++
	}
	if k == 0 {
		k = 1
	}
	kept := 0.0
	for _, x := range sv[:k] {
		kept += x * x
	}
	if dropped := (total - kept) / total; dropped > 0 {
		s.Discarded += dropped
		s.angle += math.Asin(math.Sqrt(math.Min(1, dropped)))
		if dropped > 1e-15 {
			s.Truncations++
		}
	}
	scale := math.Sqrt(total / kept)
	for j := 0; j < k; j++ {
		sv[j] *= scale
	}
	return k
}

// moveCenter shifts the orthogonality centre to site c by exact QR steps.
func (s *State) moveCenter(c int) {
	for s.center < c {
		i := s.center
		l, r := s.dims(i)
		q, rr, k := qrThin(s.sites[i], 2*l, r) // site = Q (2l x k) R (k x r)
		_, rn := s.dims(i + 1)
		b := s.sites[i+1]
		nb := make([]complex128, k*2*rn)
		for j := 0; j < k; j++ {
			for t := 0; t < r; t++ {
				cv := rr[j*r+t]
				if cv == 0 {
					continue
				}
				for sb := 0; sb < 2; sb++ {
					src := b[(t*2+sb)*rn : (t*2+sb)*rn+rn]
					dst := nb[(j*2+sb)*rn:]
					for y, bv := range src {
						dst[y] += cv * bv
					}
				}
			}
		}
		s.sites[i], s.sites[i+1] = q, nb
		s.left[i+1] = k
		s.center = i + 1
	}
	for s.center > c {
		i := s.center
		l, r := s.dims(i)
		// site^dagger (2r x l) = Q R, so site = R^dagger Q^dagger.
		at := make([]complex128, 2*r*l)
		a := s.sites[i]
		for x := 0; x < l; x++ {
			for j := 0; j < 2*r; j++ {
				at[j*l+x] = cmplx.Conj(a[x*2*r+j])
			}
		}
		q, rr, k := qrThin(at, 2*r, l) // q: 2r x k, rr: k x l
		nb := make([]complex128, k*2*r)
		for j := 0; j < k; j++ {
			for t := 0; t < 2*r; t++ {
				nb[j*2*r+t] = cmplx.Conj(q[t*k+j])
			}
		}
		// prev = A_{i-1} * R^dagger, R^dagger is l x k
		lp, _ := s.dims(i - 1)
		pa := s.sites[i-1]
		na := make([]complex128, lp*2*k)
		for row := 0; row < lp*2; row++ {
			for t := 0; t < l; t++ {
				av := pa[row*l+t]
				if av == 0 {
					continue
				}
				for j := 0; j < k; j++ {
					na[row*k+j] += av * cmplx.Conj(rr[j*l+t])
				}
			}
		}
		s.sites[i-1], s.sites[i] = na, nb
		s.left[i] = k
		s.center = i - 1
	}
}

func nonzero(sv []float64) int {
	if len(sv) == 0 || sv[0] == 0 {
		return 1
	}
	k := 0
	for k < len(sv) && sv[k] > 1e-14*sv[0] {
		k++
	}
	return k
}

// Norm2 returns <psi|psi> by full contraction.
func (s *State) Norm2() float64 {
	return real(s.expect(nil))
}

// ExpectationPauli returns <psi|P|psi> for a Pauli string (qubit -> 'X','Y','Z').
func (s *State) ExpectationPauli(axes map[int]byte) (float64, error) {
	ops := make([][]complex128, s.N)
	for q, a := range axes {
		if q < 0 || q >= s.N {
			return 0, fmt.Errorf("mps: Pauli qubit %d out of range", q)
		}
		switch a {
		case 'X':
			ops[q] = []complex128{0, 1, 1, 0}
		case 'Y':
			ops[q] = []complex128{0, -1i, 1i, 0}
		case 'Z':
			ops[q] = []complex128{1, 0, 0, -1}
		case 'I':
		default:
			return 0, fmt.Errorf("mps: unknown Pauli axis %q", a)
		}
	}
	return real(s.expect(ops)), nil
}

// expect contracts <psi| (x)_i op_i |psi>; nil op means identity.
func (s *State) expect(ops [][]complex128) complex128 {
	env := []complex128{1} // env[x*l + x'] with l = left bond
	for i := 0; i < s.N; i++ {
		l, r := s.dims(i)
		a := s.sites[i]
		var op []complex128
		if ops != nil {
			op = ops[i]
		}
		// tmp[x][s'][y'] = sum_x' env[x][x'] * (op A)[x'][s'][y']... do it in two steps.
		// t1[x'][s][y] = sum_s' op[s][s'] A[x'][s'][y]
		t1 := a
		if op != nil {
			t1 = make([]complex128, len(a))
			for x := 0; x < l; x++ {
				for y := 0; y < r; y++ {
					v0, v1 := a[(x*2)*r+y], a[(x*2+1)*r+y]
					t1[(x*2)*r+y] = op[0]*v0 + op[1]*v1
					t1[(x*2+1)*r+y] = op[2]*v0 + op[3]*v1
				}
			}
		}
		// t2[x][s][y] = sum_x' env[x][x'] t1[x'][s][y]
		t2 := make([]complex128, l*2*r)
		for x := 0; x < l; x++ {
			for xp := 0; xp < l; xp++ {
				e := env[x*l+xp]
				if e == 0 {
					continue
				}
				src := t1[xp*2*r : xp*2*r+2*r]
				dst := t2[x*2*r : x*2*r+2*r]
				for j, v := range src {
					dst[j] += e * v
				}
			}
		}
		// next[y][y'] = sum_{x,s} conj(A[x][s][y]) t2[x][s][y']
		next := make([]complex128, r*r)
		for xs := 0; xs < 2*l; xs++ {
			ar := a[xs*r : xs*r+r]
			tr := t2[xs*r : xs*r+r]
			for y, av := range ar {
				if av == 0 {
					continue
				}
				ca := cmplx.Conj(av)
				row := next[y*r : y*r+r]
				for yp, tv := range tr {
					row[yp] += ca * tv
				}
			}
		}
		env = next
	}
	return env[0]
}

// Sample draws one full-register outcome (bit q = qubit q).
func (s *State) Sample(rng *rand.Rand) int {
	s.moveCenter(0)
	vec := []complex128{1}
	x := 0
	for i := 0; i < s.N; i++ {
		l, r := s.dims(i)
		a := s.sites[i]
		var v [2][]complex128
		var p [2]float64
		for b := 0; b < 2; b++ {
			v[b] = make([]complex128, r)
			for k := 0; k < l; k++ {
				c := vec[k]
				if c == 0 {
					continue
				}
				row := a[(k*2+b)*r : (k*2+b)*r+r]
				for y, av := range row {
					v[b][y] += c * av
				}
			}
			p[b] = sqnorm(v[b])
		}
		b := 0
		if rng.Float64()*(p[0]+p[1]) >= p[0] {
			b = 1
		}
		x |= b << uint(i)
		vec = v[b]
		inv := complex(1/math.Sqrt(p[b]), 0)
		for y := range vec {
			vec[y] *= inv
		}
	}
	return x
}

// Dense returns the full state vector (index bit q = qubit q). It refuses
// when 2^N * bond would exceed limit entries.
func (s *State) Dense(limit int) ([]complex128, error) {
	if s.N > 30 {
		return nil, fmt.Errorf("mps: %d qubits is too many for a dense vector", s.N)
	}
	psi := []complex128{1} // psi[x*bond + k]
	for i := 0; i < s.N; i++ {
		l, r := s.dims(i)
		if (1<<uint(i+1))*r > limit {
			return nil, fmt.Errorf("mps: dense vector exceeds %d entries", limit)
		}
		a := s.sites[i]
		size := 1 << uint(i)
		next := make([]complex128, 2*size*r)
		for x := 0; x < size; x++ {
			for k := 0; k < l; k++ {
				c := psi[x*l+k]
				if c == 0 {
					continue
				}
				for b := 0; b < 2; b++ {
					row := a[(k*2+b)*r : (k*2+b)*r+r]
					dst := next[(x|b<<uint(i))*r:]
					for y, av := range row {
						dst[y] += c * av
					}
				}
			}
		}
		psi = next
	}
	return psi, nil
}
