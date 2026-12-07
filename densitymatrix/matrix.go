// Copyright 2026 Magnobit, Inc. All rights reserved.

// Package densitymatrix is Quell's pure-Go density-matrix simulator. It evolves
// mixed states exactly under unitary gates, general Kraus channels, reset and
// measurement, with no external dependency (no Python, no cgo, no GPU).
//
// Layout: an n-qubit density matrix rho is stored row-major in a vector of
// length 4^n, element rho[r][c] at index r<<n | c. Qubit q is bit q of both the
// row and the column index, so in the vector it is bit q (column) and bit q+n
// (row). A unitary U acts as U on the row bits and conj(U) on the column bits;
// a channel acts through its superoperator on both at once.
package densitymatrix

import (
	"fmt"
	"math"
	"runtime"
	"sort"
	"sync"
)

// DefaultMaxQubits bounds a single matrix to 4^12 complex128 entries (256 MiB).
const DefaultMaxQubits = 12

// HardMaxQubits is the largest size this package will allocate (4 GiB per matrix).
const HardMaxQubits = 14

// parallelThreshold is the vector length from which kernels split work across
// goroutines. Below it the scheduling cost outweighs the gain.
const parallelThreshold = 1 << 14

// Matrix is an n-qubit density matrix (possibly unnormalized, e.g. one
// classical branch of a measured program).
type Matrix struct {
	N    int
	Data []complex128
}

// Bytes reports the memory one n-qubit matrix needs.
func Bytes(n int) uint64 { return uint64(16) << (2 * uint(n)) }

// New returns |0...0><0...0| on n qubits.
func New(n int) (*Matrix, error) {
	if n < 1 || n > HardMaxQubits {
		return nil, fmt.Errorf("densitymatrix: %d qubits outside 1..%d", n, HardMaxQubits)
	}
	m := &Matrix{N: n, Data: make([]complex128, 1<<(2*uint(n)))}
	m.Data[0] = 1
	return m, nil
}

// FromPure returns |psi><psi| for a state vector of length 2^n (not normalized here).
func FromPure(amp []complex128) (*Matrix, error) {
	n := 0
	for 1<<uint(n) < len(amp) {
		n++
	}
	if n < 1 || 1<<uint(n) != len(amp) || n > HardMaxQubits {
		return nil, fmt.Errorf("densitymatrix: state length %d is not 2^n with 1 <= n <= %d", len(amp), HardMaxQubits)
	}
	m := &Matrix{N: n, Data: make([]complex128, len(amp)*len(amp))}
	for r, a := range amp {
		row := m.Data[r*len(amp) : (r+1)*len(amp)]
		for c, b := range amp {
			row[c] = a * complex(real(b), -imag(b))
		}
	}
	return m, nil
}

// Clone returns an independent copy.
func (m *Matrix) Clone() *Matrix {
	out := &Matrix{N: m.N, Data: make([]complex128, len(m.Data))}
	copy(out.Data, m.Data)
	return out
}

// At returns rho[r][c].
func (m *Matrix) At(r, c int) complex128 { return m.Data[r<<uint(m.N)|c] }

// Trace returns tr(rho) (the branch weight for an unnormalized matrix).
func (m *Matrix) Trace() float64 {
	d := 1 << uint(m.N)
	t := 0.0
	for i := 0; i < d; i++ {
		t += real(m.Data[i*d+i])
	}
	return t
}

// Purity returns tr(rho^2)/tr(rho)^2.
func (m *Matrix) Purity() float64 {
	t := m.Trace()
	if t == 0 {
		return 0
	}
	s := 0.0
	for _, v := range m.Data {
		s += real(v)*real(v) + imag(v)*imag(v)
	}
	return s / (t * t)
}

// Probabilities returns the computational-basis diagonal (unnormalized when
// the matrix is), length 2^n, qubit 0 = least significant bit.
func (m *Matrix) Probabilities() []float64 {
	d := 1 << uint(m.N)
	p := make([]float64, d)
	for i := range p {
		p[i] = real(m.Data[i*d+i])
	}
	return p
}

// Add accumulates other into m (same size).
func (m *Matrix) Add(other *Matrix) {
	for i, v := range other.Data {
		m.Data[i] += v
	}
}

// Scale multiplies every entry by s.
func (m *Matrix) Scale(s float64) {
	c := complex(s, 0)
	for i := range m.Data {
		m.Data[i] *= c
	}
}

// operator is a 2^k x 2^k matrix stored as sparse rows. Local index l of the
// k affected bits is sum_i bit(pos_i) << i, with pos sorted as given.
type operator struct {
	dim   int
	cols  [][]int
	vals  [][]complex128
	dense []complex128 // row-major, set when at least half the entries are nonzero
}

func newOperator(dense []complex128) operator {
	dim := int(math.Round(math.Sqrt(float64(len(dense)))))
	op := operator{dim: dim, cols: make([][]int, dim), vals: make([][]complex128, dim)}
	nnz := 0
	for r := 0; r < dim; r++ {
		for c := 0; c < dim; c++ {
			if v := dense[r*dim+c]; v != 0 {
				op.cols[r] = append(op.cols[r], c)
				op.vals[r] = append(op.vals[r], v)
				nnz++
			}
		}
	}
	if 2*nnz >= dim*dim {
		op.dense = append([]complex128(nil), dense...)
	}
	return op
}

// apply applies op to the bits pos of vector v (len a power of two).
// Every base index with all pos bits clear defines one block of 2^k entries.
func apply(v []complex128, pos []int, op operator) {
	k := len(pos)
	dim := 1 << uint(k)
	offsets := make([]int, dim)
	for l := 0; l < dim; l++ {
		for i, p := range pos {
			if l>>uint(i)&1 == 1 {
				offsets[l] |= 1 << uint(p)
			}
		}
	}
	sorted := append([]int(nil), pos...)
	sort.Ints(sorted)
	blocks := len(v) >> uint(k)
	var work func(from, to int)
	switch {
	case dim == 2 && op.dense != nil:
		work = func(from, to int) { work2(v, sorted, offsets, op.dense, from, to) }
	case dim == 4 && op.dense != nil:
		work = func(from, to int) { work4(v, sorted, offsets, op.dense, from, to) }
	case op.dense != nil:
		work = func(from, to int) { workDense(v, sorted, offsets, op.dense, dim, from, to) }
	default:
		work = func(from, to int) { workSparse(v, sorted, offsets, op, from, to) }
	}
	parallel(len(v), blocks, work)
}

// blockBase inserts a zero bit at each sorted position of b, low to high.
func blockBase(b int, sorted []int) int {
	for _, p := range sorted {
		low := b & (1<<uint(p) - 1)
		b = (b^low)<<1 | low
	}
	return b
}

func work2(v []complex128, sorted, off []int, m []complex128, from, to int) {
	m00, m01, m10, m11 := m[0], m[1], m[2], m[3]
	o1 := off[1]
	if len(sorted) == 1 && sorted[0] == 0 {
		for i := 2 * from; i < 2*to; i += 2 {
			a, b := v[i], v[i+1]
			v[i], v[i+1] = m00*a+m01*b, m10*a+m11*b
		}
		return
	}
	for blk := from; blk < to; blk++ {
		i := blockBase(blk, sorted)
		a, b := v[i], v[i+o1]
		v[i], v[i+o1] = m00*a+m01*b, m10*a+m11*b
	}
}

func work4(v []complex128, sorted, off []int, m []complex128, from, to int) {
	var mm [16]complex128
	copy(mm[:], m)
	o1, o2, o3 := off[1], off[2], off[3]
	for blk := from; blk < to; blk++ {
		i := blockBase(blk, sorted)
		a, b, c, d := v[i], v[i+o1], v[i+o2], v[i+o3]
		v[i] = mm[0]*a + mm[1]*b + mm[2]*c + mm[3]*d
		v[i+o1] = mm[4]*a + mm[5]*b + mm[6]*c + mm[7]*d
		v[i+o2] = mm[8]*a + mm[9]*b + mm[10]*c + mm[11]*d
		v[i+o3] = mm[12]*a + mm[13]*b + mm[14]*c + mm[15]*d
	}
}

func workDense(v []complex128, sorted, off []int, m []complex128, dim, from, to int) {
	in := make([]complex128, dim)
	for blk := from; blk < to; blk++ {
		base := blockBase(blk, sorted)
		for l, o := range off {
			in[l] = v[base+o]
		}
		for l, o := range off {
			row := m[l*dim : l*dim+dim]
			var s complex128
			for j, x := range in {
				s += row[j] * x
			}
			v[base+o] = s
		}
	}
}

func workSparse(v []complex128, sorted, off []int, op operator, from, to int) {
	in := make([]complex128, op.dim)
	for blk := from; blk < to; blk++ {
		base := blockBase(blk, sorted)
		for l, o := range off {
			in[l] = v[base+o]
		}
		for l, o := range off {
			var s complex128
			vals := op.vals[l]
			for j, c := range op.cols[l] {
				s += vals[j] * in[c]
			}
			v[base+o] = s
		}
	}
}

// parallel splits [0, blocks) across goroutines when the vector is large.
func parallel(size, blocks int, work func(from, to int)) {
	workers := runtime.GOMAXPROCS(0)
	if size < parallelThreshold || workers < 2 || blocks < 2 {
		work(0, blocks)
		return
	}
	if workers > blocks {
		workers = blocks
	}
	var wg sync.WaitGroup
	chunk := (blocks + workers - 1) / workers
	for from := 0; from < blocks; from += chunk {
		to := from + chunk
		if to > blocks {
			to = blocks
		}
		wg.Add(1)
		go func(from, to int) {
			defer wg.Done()
			work(from, to)
		}(from, to)
	}
	wg.Wait()
}

// ApplyUnitary applies U (row-major 2^k x 2^k, local index sum bit(qubits[i])<<i)
// as rho -> U rho U^dagger.
func (m *Matrix) ApplyUnitary(qubits []int, u []complex128) error {
	if err := m.checkQubits(qubits, len(u)); err != nil {
		return err
	}
	rows := make([]int, len(qubits))
	for i, q := range qubits {
		rows[i] = q + m.N
	}
	conj := make([]complex128, len(u))
	for i, v := range u {
		conj[i] = complex(real(v), -imag(v))
	}
	apply(m.Data, rows, newOperator(u))
	apply(m.Data, qubits, newOperator(conj))
	return nil
}

// applySuper applies a superoperator S on qubits (row-major, dimension 4^k).
// Its local index is col + 2^k*row, col/row being the local indices of the qubits.
func (m *Matrix) applySuper(qubits []int, s operator) {
	pos := make([]int, 0, 2*len(qubits))
	pos = append(pos, qubits...)
	for _, q := range qubits {
		pos = append(pos, q+m.N)
	}
	apply(m.Data, pos, s)
}

func (m *Matrix) checkQubits(qubits []int, entries int) error {
	k := len(qubits)
	if k < 1 || k > 3 || entries != 1<<(2*uint(k)) {
		return fmt.Errorf("densitymatrix: operator of %d entries does not fit %d qubit(s)", entries, k)
	}
	seen := 0
	for _, q := range qubits {
		if q < 0 || q >= m.N || seen>>uint(q)&1 == 1 {
			return fmt.Errorf("densitymatrix: invalid qubit operands %v for %d qubits", qubits, m.N)
		}
		seen |= 1 << uint(q)
	}
	return nil
}

// project keeps only the block where qubit q reads bit, in place (unnormalized).
func (m *Matrix) project(q, bit int) {
	n := uint(m.N)
	rb, cb := 1<<(uint(q)+n), 1<<uint(q)
	want := bit == 1
	for i := range m.Data {
		if (i&rb != 0) != want || (i&cb != 0) != want {
			m.Data[i] = 0
		}
	}
}

// dephase applies the non-selective measurement channel on qubit q.
func (m *Matrix) dephase(q int) {
	n := uint(m.N)
	rb, cb := 1<<(uint(q)+n), 1<<uint(q)
	for i := range m.Data {
		if (i&rb != 0) != (i&cb != 0) {
			m.Data[i] = 0
		}
	}
}

// ExpectationPauli returns Re tr(P rho) for the Pauli string given as per-qubit
// axes ('I','X','Y','Z'). P|r> = i^{nY} (-1)^{|r & (y|z)|} |r xor (x|y)>.
func (m *Matrix) ExpectationPauli(axes map[int]byte) (float64, error) {
	var flip, sign, ny int
	for q, a := range axes {
		if q < 0 || q >= m.N {
			return 0, fmt.Errorf("densitymatrix: Pauli qubit %d out of range", q)
		}
		switch a {
		case 'I':
		case 'X':
			flip |= 1 << uint(q)
		case 'Y':
			flip |= 1 << uint(q)
			sign |= 1 << uint(q)
			ny++
		case 'Z':
			sign |= 1 << uint(q)
		default:
			return 0, fmt.Errorf("densitymatrix: unknown Pauli axis %q", a)
		}
	}
	phase := []complex128{1, 1i, -1, -1i}[ny%4]
	d := 1 << uint(m.N)
	var t complex128
	for r := 0; r < d; r++ {
		v := m.Data[r*d+(r^flip)]
		if popcount(r&sign)%2 == 1 {
			v = -v
		}
		t += v
	}
	return real(phase * t), nil
}

func popcount(x int) int {
	c := 0
	for x != 0 {
		x &= x - 1
		c++
	}
	return c
}
