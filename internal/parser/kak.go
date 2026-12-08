// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser

import (
	"fmt"
	"math"
	"math/cmplx"
)

// Two-qubit unitaries by the KAK (Cartan) decomposition:
//
//	U = phase * (B1 (x) A1) * exp(i(a XX + b YY + c ZZ)) * (B2 (x) A2)
//
// with A acting on the first parameter (basis bit 0) and B on the second.
// The interaction part takes three CNOTs (Vatan and Williams 2004), or none
// when a = b = c = 0, so any two-qubit gate costs at most 3 CNOTs.

type mat4 [16]complex128

func (m mat4) mul(o mat4) mat4 {
	var r mat4
	for i := 0; i < 4; i++ {
		for k := 0; k < 4; k++ {
			if m[i*4+k] == 0 {
				continue
			}
			for j := 0; j < 4; j++ {
				r[i*4+j] += m[i*4+k] * o[k*4+j]
			}
		}
	}
	return r
}

func (m mat4) dagger() mat4 {
	var r mat4
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			r[j*4+i] = cmplx.Conj(m[i*4+j])
		}
	}
	return r
}

func (m mat4) transpose() mat4 {
	var r mat4
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			r[j*4+i] = m[i*4+j]
		}
	}
	return r
}

func det4(m mat4) complex128 {
	a := m
	det := complex(1, 0)
	for col := 0; col < 4; col++ {
		p := col
		for r := col + 1; r < 4; r++ {
			if cmplx.Abs(a[r*4+col]) > cmplx.Abs(a[p*4+col]) {
				p = r
			}
		}
		if a[p*4+col] == 0 {
			return 0
		}
		if p != col {
			for j := 0; j < 4; j++ {
				a[p*4+j], a[col*4+j] = a[col*4+j], a[p*4+j]
			}
			det = -det
		}
		det *= a[col*4+col]
		for r := col + 1; r < 4; r++ {
			f := a[r*4+col] / a[col*4+col]
			for j := col; j < 4; j++ {
				a[r*4+j] -= f * a[col*4+j]
			}
		}
	}
	return det
}

// jacobiEigen diagonalises a real symmetric 4x4 matrix: s = V diag(w) V^T.
func jacobiEigen(s [16]float64) (w [4]float64, v [16]float64) {
	a := s
	for i := 0; i < 4; i++ {
		v[i*4+i] = 1
	}
	for sweep := 0; sweep < 100; sweep++ {
		off := 0.0
		for p := 0; p < 4; p++ {
			for q := p + 1; q < 4; q++ {
				off += a[p*4+q] * a[p*4+q]
			}
		}
		if off < 1e-30 {
			break
		}
		for p := 0; p < 4; p++ {
			for q := p + 1; q < 4; q++ {
				if math.Abs(a[p*4+q]) < 1e-300 {
					continue
				}
				theta := (a[q*4+q] - a[p*4+p]) / (2 * a[p*4+q])
				t := math.Copysign(1, theta) / (math.Abs(theta) + math.Sqrt(theta*theta+1))
				c := 1 / math.Sqrt(t*t+1)
				sn := t * c
				for k := 0; k < 4; k++ { // A <- A J
					akp, akq := a[k*4+p], a[k*4+q]
					a[k*4+p], a[k*4+q] = c*akp-sn*akq, sn*akp+c*akq
				}
				for k := 0; k < 4; k++ { // A <- J^T A
					apk, aqk := a[p*4+k], a[q*4+k]
					a[p*4+k], a[q*4+k] = c*apk-sn*aqk, sn*apk+c*aqk
				}
				for k := 0; k < 4; k++ {
					vkp, vkq := v[k*4+p], v[k*4+q]
					v[k*4+p], v[k*4+q] = c*vkp-sn*vkq, sn*vkp+c*vkq
				}
			}
		}
	}
	for i := 0; i < 4; i++ {
		w[i] = a[i*4+i]
	}
	return w, v
}

var magic = func() mat4 {
	s := complex(1/math.Sqrt2, 0)
	return mat4{
		s, 0, 0, 1i * s,
		0, 1i * s, s, 0,
		0, 1i * s, -s, 0,
		s, 0, 0, -1i * s,
	}
}()

// splitLocal writes l = B (x) A (up to phase) for one-qubit A (bit 0) and B
// (bit 1); kron index (b, a) -> 2b + a.
func splitLocal(l mat4) (a, b mat2) {
	// T[(bo,bi),(ao,ai)] = B[bo][bi] * A[ao][ai]: rank one.
	var t [4][4]complex128
	for bo := 0; bo < 2; bo++ {
		for ao := 0; ao < 2; ao++ {
			for bi := 0; bi < 2; bi++ {
				for ai := 0; ai < 2; ai++ {
					t[bo*2+bi][ao*2+ai] = l[(2*bo+ao)*4+2*bi+ai]
				}
			}
		}
	}
	pi, pj := 0, 0
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			if cmplx.Abs(t[i][j]) > cmplx.Abs(t[pi][pj]) {
				pi, pj = i, j
			}
		}
	}
	for k := 0; k < 4; k++ {
		b[k] = t[k][pj]
		a[k] = t[pi][k] / t[pi][pj]
	}
	norm := func(m mat2) mat2 {
		d := cmplx.Sqrt(m[0]*m[3] - m[1]*m[2])
		for k := range m {
			m[k] /= d
		}
		return m
	}
	return norm(a), norm(b)
}

// kak returns the local factors and interaction coefficients of u.
func kak(u mat4) (a1, b1 mat2, ca, cb, cc float64, a2, b2 mat2, err error) {
	det := det4(u)
	if cmplx.Abs(det) < 1e-9 {
		return a1, b1, 0, 0, 0, a2, b2, fmt.Errorf("matrix is singular")
	}
	root := cmplx.Pow(det, 0.25)
	for k := range u {
		u[k] /= root
	}
	up := magic.dagger().mul(u).mul(magic)
	m := up.transpose().mul(up) // symmetric unitary: real orthogonal eigenvectors
	var p [16]float64
	found := false
	for _, r := range []float64{0.6180339887, 1.4142135623, 0.3141592653, 2.7182818284, 0.1234567891} {
		var s [16]float64
		for k := range s {
			s[k] = real(m[k]) + r*imag(m[k])
		}
		_, p = jacobiEigen(s)
		var pm mat4
		for k := range p {
			pm[k] = complex(p[k], 0)
		}
		d := pm.transpose().mul(m).mul(pm)
		off := 0.0
		for i := 0; i < 4; i++ {
			for j := 0; j < 4; j++ {
				if i != j {
					off = math.Max(off, cmplx.Abs(d[i*4+j]))
				}
			}
		}
		if off < 1e-9 {
			found = true
			break
		}
	}
	if !found {
		return a1, b1, 0, 0, 0, a2, b2, fmt.Errorf("KAK diagonalisation did not converge")
	}
	var pm mat4
	for k := range p {
		pm[k] = complex(p[k], 0)
	}
	if real(det4(pm)) < 0 {
		for i := 0; i < 4; i++ {
			pm[i*4] = -pm[i*4]
		}
	}
	d := pm.transpose().mul(m).mul(pm)
	var th [4]float64
	sum := 0.0
	for k := 0; k < 4; k++ {
		th[k] = cmplx.Phase(d[k*4+k]) / 2
		sum += th[k]
	}
	// det(diag(e^{i th})) must be 1: make sum(th) exactly 0 (shifts by pi
	// flip a sign, by 2pi change nothing).
	th[0] -= math.Pi * math.Round(sum/math.Pi)
	var dinv mat4
	for k := 0; k < 4; k++ {
		dinv[k*4+k] = cmplx.Exp(complex(0, -th[k]))
	}
	k1 := up.mul(pm).mul(dinv)
	l1 := magic.mul(k1).mul(magic.dagger())
	l2 := magic.mul(pm.transpose()).mul(magic.dagger())
	// On magic vector k, XX, YY, ZZ have eigenvalues sx, sy, sz (+-1):
	// th_k = a sx + b sy + c sz. Solve the (consistent) 4x3 system.
	paulis := [3]mat4{
		{0, 0, 0, 1, 0, 0, 1, 0, 0, 1, 0, 0, 1, 0, 0, 0},   // XX
		{0, 0, 0, -1, 0, 0, 1, 0, 0, 1, 0, 0, -1, 0, 0, 0}, // YY
		{1, 0, 0, 0, 0, -1, 0, 0, 0, 0, -1, 0, 0, 0, 0, 1}, // ZZ
	}
	var sg [4][3]float64
	for k := 0; k < 4; k++ {
		for j, pa := range paulis {
			var e complex128
			for r := 0; r < 4; r++ {
				for c := 0; c < 4; c++ {
					e += cmplx.Conj(magic[r*4+k]) * pa[r*4+c] * magic[c*4+k]
				}
			}
			sg[k][j] = real(e)
		}
	}
	var ata [3][3]float64
	var atb [3]float64
	for k := 0; k < 4; k++ {
		for i := 0; i < 3; i++ {
			atb[i] += sg[k][i] * th[k]
			for j := 0; j < 3; j++ {
				ata[i][j] += sg[k][i] * sg[k][j]
			}
		}
	}
	// The sign vectors are orthogonal (A^T A = 4 I).
	ca, cb, cc = atb[0]/ata[0][0], atb[1]/ata[1][1], atb[2]/ata[2][2]
	a1, b1 = splitLocal(l1)
	a2, b2 = splitLocal(l2)
	return a1, b1, ca, cb, cc, a2, b2, nil
}

func rzMat(t float64) mat2 {
	return mat2{cmplx.Exp(complex(0, -t/2)), 0, 0, cmplx.Exp(complex(0, t/2))}
}

func mat2mul(x, y mat2) mat2 {
	return mat2{x[0]*y[0] + x[1]*y[2], x[0]*y[1] + x[1]*y[3], x[2]*y[0] + x[3]*y[2], x[2]*y[1] + x[3]*y[3]}
}

// decomposeTwoQubit emits u (4x4, basis 2*bit(q1) + bit(q0)) with at most 3 CNOTs.
func decomposeTwoQubit(u [][]complex128, q0, q1 string) ([]string, error) {
	var m mat4
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			m[i*4+j] = u[i][j]
		}
	}
	a1, b1, ca, cb, cc, a2, b2, err := kak(m)
	if err != nil {
		return nil, err
	}
	one := func(g mat2, q string) []string { return ctrlGate(g, nil, q) }
	// Multiples of pi/2 make the interaction local: exp(i k pi/2 PP) = (i PP)^k.
	quarter := func(x float64) (int, bool) {
		k := math.Round(x / (math.Pi / 2))
		return int(k), math.Abs(x-k*math.Pi/2) < 1e-12
	}
	kx, okx := quarter(ca)
	ky, oky := quarter(cb)
	kz, okz := quarter(cc)
	if okx && oky && okz {
		q := mat2{1, 0, 0, 1}
		for k, p := range []mat2{{0, 1, 1, 0}, {0, -1i, 1i, 0}, {1, 0, 0, -1}} {
			if []int{kx, ky, kz}[k]%2 != 0 {
				q = mat2mul(q, p)
			}
		}
		return append(one(mat2mul(a1, mat2mul(q, a2)), q0), one(mat2mul(b1, mat2mul(q, b2)), q1)...), nil
	}
	// exp(i(a XX + b YY + c ZZ)) on (t = q0, u = q1):
	//   RZ(pi/2) u; CNOT u t; RZ(pi/2 - 2c) t; RY(pi/2 - 2a) u; CNOT t u;
	//   RY(2b - pi/2) u; CNOT u t; RZ(-pi/2) t
	var out []string
	out = append(out, one(a2, q0)...)
	out = append(out, one(mat2mul(rzMat(math.Pi/2), b2), q1)...)
	out = append(out, fmt.Sprintf("CNOT %s %s", q1, q0))
	out = append(out, fmt.Sprintf("RZ %s %s", fmtAngle(math.Pi/2-2*cc), q0))
	out = append(out, fmt.Sprintf("RY %s %s", fmtAngle(math.Pi/2-2*ca), q1))
	out = append(out, fmt.Sprintf("CNOT %s %s", q0, q1))
	out = append(out, fmt.Sprintf("RY %s %s", fmtAngle(2*cb-math.Pi/2), q1))
	out = append(out, fmt.Sprintf("CNOT %s %s", q1, q0))
	out = append(out, one(mat2mul(a1, rzMat(-math.Pi/2)), q0)...)
	out = append(out, one(b1, q1)...)
	return out, nil
}
