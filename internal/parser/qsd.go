// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser

import (
	"fmt"
	"math"
	"math/cmplx"
	"strconv"
	"strings"
)

// Three-qubit unitaries by the quantum Shannon decomposition (Shende,
// Bullock and Markov 2006): a cosine-sine split on the last qubit gives a
// multiplexed RY between two block-diagonal halves; each half A (+) B is
// demultiplexed as (I (x) V)(D (+) D^dagger)(I (x) W), D being a
// multiplexed RZ, and V, W two-qubit unitaries compiled by KAK. That is
// 4 x 3 + 3 x 4 = 24 CNOTs, against hundreds for Givens rotations.

type cmat [][]complex128

func newCmat(n int) cmat {
	m := make(cmat, n)
	for i := range m {
		m[i] = make([]complex128, n)
	}
	return m
}

func (a cmat) mul(b cmat) cmat {
	n := len(a)
	out := newCmat(n)
	for i := 0; i < n; i++ {
		for k := 0; k < n; k++ {
			if a[i][k] == 0 {
				continue
			}
			for j := 0; j < n; j++ {
				out[i][j] += a[i][k] * b[k][j]
			}
		}
	}
	return out
}

func (a cmat) dagger() cmat {
	n := len(a)
	out := newCmat(n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			out[j][i] = cmplx.Conj(a[i][j])
		}
	}
	return out
}

// hermEigen diagonalises a Hermitian matrix by cyclic complex Jacobi:
// h = v diag(w) v^dagger.
func hermEigen(h cmat) ([]float64, cmat) {
	n := len(h)
	a := newCmat(n)
	for i := range h {
		copy(a[i], h[i])
	}
	v := newCmat(n)
	for i := 0; i < n; i++ {
		v[i][i] = 1
	}
	for sweep := 0; sweep < 100; sweep++ {
		off := 0.0
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				off += real(a[p][q])*real(a[p][q]) + imag(a[p][q])*imag(a[p][q])
			}
		}
		if off < 1e-30 {
			break
		}
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				apq := a[p][q]
				r := cmplx.Abs(apq)
				if r < 1e-300 {
					continue
				}
				ph := apq / complex(r, 0) // a[p][q] = r e^{i phi}
				app, aqq := real(a[p][p]), real(a[q][q])
				theta := (aqq - app) / (2 * r)
				t := math.Copysign(1, theta) / (math.Abs(theta) + math.Sqrt(theta*theta+1))
				c := 1 / math.Sqrt(t*t+1)
				s := t * c
				// G acts on columns p, q: G = [[c, s ph], [-s conj(ph), c]].
				gpp, gpq := complex(c, 0), complex(s, 0)*ph
				gqp, gqq := complex(-s, 0)*cmplx.Conj(ph), complex(c, 0)
				for k := 0; k < n; k++ { // A <- A G
					akp, akq := a[k][p], a[k][q]
					a[k][p], a[k][q] = akp*gpp+akq*gqp, akp*gpq+akq*gqq
				}
				for k := 0; k < n; k++ { // A <- G^dagger A
					apk, aqk := a[p][k], a[q][k]
					a[p][k], a[q][k] = cmplx.Conj(gpp)*apk+cmplx.Conj(gqp)*aqk, cmplx.Conj(gpq)*apk+cmplx.Conj(gqq)*aqk
				}
				for k := 0; k < n; k++ {
					vkp, vkq := v[k][p], v[k][q]
					v[k][p], v[k][q] = vkp*gpp+vkq*gqp, vkp*gpq+vkq*gqq
				}
			}
		}
	}
	w := make([]float64, n)
	for i := range w {
		w[i] = real(a[i][i])
	}
	return w, v
}

// completeColumns makes the columns of m flagged bad orthonormal to the
// others (Gram-Schmidt against the standard basis).
func completeColumns(m cmat, bad []bool) {
	n := len(m)
	next := 0
	for j := 0; j < n; j++ {
		if !bad[j] {
			continue
		}
		for ; next < n; next++ {
			col := make([]complex128, n)
			col[next] = 1
			for k := 0; k < n; k++ {
				if bad[k] && k >= j {
					continue
				}
				var dot complex128
				for i := 0; i < n; i++ {
					dot += cmplx.Conj(m[i][k]) * col[i]
				}
				for i := 0; i < n; i++ {
					col[i] -= dot * m[i][k]
				}
			}
			nrm := 0.0
			for _, x := range col {
				nrm += real(x)*real(x) + imag(x)*imag(x)
			}
			if nrm > 1e-6 {
				for i := 0; i < n; i++ {
					m[i][j] = col[i] / complex(math.Sqrt(nrm), 0)
				}
				next++
				break
			}
		}
	}
}

// normalEigen diagonalises a normal matrix m = v diag(d) v^dagger through
// a Hermitian combination of its Hermitian and anti-Hermitian parts.
func normalEigen(m cmat) ([]complex128, cmat, error) {
	n := len(m)
	md := m.dagger()
	for _, r := range []float64{0.6180339887, 1.4142135623, 0.3141592653, 2.7182818284} {
		h := newCmat(n)
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				h[i][j] = (m[i][j]+md[i][j])/2 + complex(r, 0)*(m[i][j]-md[i][j])/2i
			}
		}
		_, v := hermEigen(h)
		d := v.dagger().mul(m).mul(v)
		ok := true
		for i := 0; i < n && ok; i++ {
			for j := 0; j < n; j++ {
				if i != j && cmplx.Abs(d[i][j]) > 1e-9 {
					ok = false
					break
				}
			}
		}
		if ok {
			out := make([]complex128, n)
			for i := range out {
				out[i] = d[i][i]
			}
			return out, v, nil
		}
	}
	return nil, nil, fmt.Errorf("eigendecomposition did not converge")
}

// muxRotation emits a rotation on target whose angle is alphas[k] for
// control value k = c0 + 2 c1 (uniformly controlled rotation, 4 CNOTs).
func muxRotation(gate string, alphas [4]float64, c0, c1, target string) []string {
	ctl := [4]int{0, 1, 0, 1}
	// angle sign of step j for control value k: X conjugations so far.
	var m [4][4]float64
	for k := 0; k < 4; k++ {
		b := [2]int{k & 1, k >> 1 & 1}
		var flips [2]int
		for j := 0; j < 4; j++ {
			if (flips[0]*b[0]+flips[1]*b[1])%2 == 1 {
				m[k][j] = -1
			} else {
				m[k][j] = 1
			}
			flips[ctl[j]] ^= 1
		}
	}
	// m is a +-1 matrix with orthogonal rows: theta = m^T alpha / 4.
	names := [2]string{c0, c1}
	var out []string
	for j := 0; j < 4; j++ {
		th := 0.0
		for k := 0; k < 4; k++ {
			th += m[k][j] * alphas[k] / 4
		}
		if math.Abs(math.Remainder(th, 4*math.Pi)) > 1e-14 {
			out = append(out, fmt.Sprintf("%s %s %s", gate, fmtAngle(th), target))
		}
		out = append(out, fmt.Sprintf("CNOT %s %s", names[ctl[j]], target))
	}
	return out
}

// decomposeThreeQubit emits u (8x8, basis b0 + 2 b1 + 4 b2) by the quantum
// Shannon decomposition.
func decomposeThreeQubit(u [][]complex128, q0, q1, q2 string) ([]string, error) {
	blk := func(r, c int) cmat {
		m := newCmat(4)
		for i := 0; i < 4; i++ {
			for j := 0; j < 4; j++ {
				m[i][j] = u[4*r+i][4*c+j]
			}
		}
		return m
	}
	u00, u01, u10, u11 := blk(0, 0), blk(0, 1), blk(1, 0), blk(1, 1)
	// SVD of u00 = L0 diag(c) R0 from the eigenvectors of u00^dagger u00.
	w, ev := hermEigen(u00.dagger().mul(u00))
	r0 := ev.dagger()
	c := make([]float64, 4)
	s := make([]float64, 4)
	for i := range c {
		c[i] = math.Sqrt(math.Min(1, math.Max(0, w[i])))
		s[i] = math.Sqrt(math.Max(0, 1-c[i]*c[i]))
	}
	l0, l1, r1 := newCmat(4), newCmat(4), newCmat(4)
	a := u00.mul(ev)
	t := u10.mul(ev)
	badL0, badL1 := make([]bool, 4), make([]bool, 4)
	for j := 0; j < 4; j++ {
		for i := 0; i < 4; i++ {
			if c[j] > 1e-7 {
				l0[i][j] = a[i][j] / complex(c[j], 0)
			}
			if s[j] > 1e-7 {
				l1[i][j] = t[i][j] / complex(s[j], 0)
			}
		}
		badL0[j], badL1[j] = c[j] <= 1e-7, s[j] <= 1e-7
	}
	completeColumns(l0, badL0)
	completeColumns(l1, badL1)
	x01 := l0.dagger().mul(u01)
	x11 := l1.dagger().mul(u11)
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			if s[i] > c[i] {
				r1[i][j] = -x01[i][j] / complex(s[i], 0)
			} else {
				r1[i][j] = x11[i][j] / complex(c[i], 0)
			}
		}
	}
	demux := func(a, b cmat) (v cmat, d []complex128, w cmat, err error) {
		evs, vv, err := normalEigen(a.mul(b.dagger()))
		if err != nil {
			return nil, nil, nil, err
		}
		d = make([]complex128, 4)
		dm := newCmat(4)
		for i, e := range evs {
			d[i] = cmplx.Sqrt(e)
			dm[i][i] = d[i]
		}
		return vv, d, dm.mul(vv.dagger()).mul(b), nil
	}
	vr, dr, wr, err := demux(r0, r1)
	if err != nil {
		return nil, err
	}
	vl, dl, wl, err := demux(l0, l1)
	if err != nil {
		return nil, err
	}
	two := func(m cmat) ([]string, error) { return decomposeTwoQubit([][]complex128(m), q0, q1) }
	phases := func(d []complex128) [4]float64 {
		var al [4]float64
		for k := range al {
			al[k] = -2 * cmplx.Phase(d[k])
		}
		return al
	}
	var out []string
	add := func(lines []string, err error) error {
		if err != nil {
			return err
		}
		out = append(out, lines...)
		return nil
	}
	var ys [4]float64
	for k := range ys {
		ys[k] = 2 * math.Atan2(s[k], c[k])
	}
	steps := []func() ([]string, error){
		func() ([]string, error) { return two(wr) },
		func() ([]string, error) { return muxRotation("RZ", phases(dr), q0, q1, q2), nil },
		func() ([]string, error) { return two(vr) },
		func() ([]string, error) { return muxRotation("RY", ys, q0, q1, q2), nil },
		func() ([]string, error) { return two(wl) },
		func() ([]string, error) { return muxRotation("RZ", phases(dl), q0, q1, q2), nil },
		func() ([]string, error) { return two(vl) },
	}
	for _, st := range steps {
		if err := add(st()); err != nil {
			return nil, err
		}
	}
	// Verify by rebuilding the unitary from the emitted gates.
	got, err := unitaryOfLines(out, []string{q0, q1, q2})
	if err != nil {
		return nil, err
	}
	if dev := phaseDeviation(got, u); dev > 1e-9 {
		return nil, fmt.Errorf("Shannon decomposition is off by %.2g", dev)
	}
	return out, nil
}

// unitaryOfLines multiplies out a gate list over named qubits (basis index
// sum(bit_k << k)); it understands the gates the decompositions emit.
func unitaryOfLines(lines []string, qs []string) (cmat, error) {
	n := len(qs)
	d := 1 << n
	idx := map[string]int{}
	for i, q := range qs {
		idx[q] = i
	}
	u := newCmat(d)
	for i := 0; i < d; i++ {
		u[i][i] = 1
	}
	apply1 := func(m mat2, q int) {
		for col := 0; col < d; col++ {
			for i := 0; i < d; i++ {
				if i>>q&1 == 0 {
					j := i | 1<<q
					a, b := u[i][col], u[j][col]
					u[i][col], u[j][col] = m[0]*a+m[1]*b, m[2]*a+m[3]*b
				}
			}
		}
	}
	for _, line := range lines {
		f := strings.Fields(line)
		ang := func(k int) float64 { v, _ := strconv.ParseFloat(f[k], 64); return v }
		switch f[0] {
		case "U":
			th, ph, la := ang(1), ang(2), ang(3)
			cs, sn := math.Cos(th/2), math.Sin(th/2)
			apply1(mat2{complex(cs, 0), -cmplx.Exp(complex(0, la)) * complex(sn, 0), cmplx.Exp(complex(0, ph)) * complex(sn, 0), cmplx.Exp(complex(0, ph+la)) * complex(cs, 0)}, idx[f[4]])
		case "RZ":
			apply1(rzMat(ang(1)), idx[f[2]])
		case "RY":
			cs, sn := math.Cos(ang(1)/2), math.Sin(ang(1)/2)
			apply1(mat2{complex(cs, 0), complex(-sn, 0), complex(sn, 0), complex(cs, 0)}, idx[f[2]])
		case "P":
			apply1(mat2{1, 0, 0, cmplx.Exp(complex(0, ang(1)))}, idx[f[2]])
		case "X":
			apply1(mat2{0, 1, 1, 0}, idx[f[1]])
		case "CNOT":
			c, t := idx[f[1]], idx[f[2]]
			for col := 0; col < d; col++ {
				for i := 0; i < d; i++ {
					if i>>c&1 == 1 && i>>t&1 == 0 {
						j := i | 1<<t
						u[i][col], u[j][col] = u[j][col], u[i][col]
					}
				}
			}
		default:
			return nil, fmt.Errorf("unexpected gate %q", f[0])
		}
	}
	return u, nil
}

func phaseDeviation(a cmat, b [][]complex128) float64 {
	var ph complex128
	for i := range b {
		for j := range b[i] {
			if cmplx.Abs(b[i][j]) > 0.1 {
				ph = a[i][j] / b[i][j]
				break
			}
		}
		if ph != 0 {
			break
		}
	}
	worst := 0.0
	for i := range b {
		for j := range b[i] {
			worst = math.Max(worst, cmplx.Abs(a[i][j]-ph*b[i][j]))
		}
	}
	return worst
}
