// Copyright 2026 Magnobit, Inc. All rights reserved.

package densitymatrix

import (
	"fmt"
	"math"
	"math/cmplx"

	"github.com/magnobit/quell/internal/ir"
)

// Gate matrices use the same conventions as simulate.StateVector. For gates on
// several qubits the local basis index is sum_i bit(op.Qubits[i]) << i.

func mat2(a, b, c, d complex128) []complex128 { return []complex128{a, b, c, d} }

// GateMatrix returns the unitary of a gate op and the qubits it acts on.
func GateMatrix(op ir.Op) ([]complex128, []int, error) {
	q, a := op.Qubits, op.Args
	need := func(nq, na int) error {
		if len(q) < nq {
			return fmt.Errorf("densitymatrix: gate %s needs %d qubit(s), got %d", op.Kind, nq, len(q))
		}
		if len(a) < na {
			return fmt.Errorf("densitymatrix: gate %s needs %d angle arg(s), got %d", op.Kind, na, len(a))
		}
		return nil
	}
	one := func(m []complex128) ([]complex128, []int, error) {
		if err := need(1, 0); err != nil {
			return nil, nil, err
		}
		return m, q[:1], nil
	}
	angle := func(f func(float64) []complex128) ([]complex128, []int, error) {
		if err := need(1, 1); err != nil {
			return nil, nil, err
		}
		return f(a[0]), q[:1], nil
	}
	ctl := func(f func(float64) []complex128) ([]complex128, []int, error) {
		if err := need(2, 1); err != nil {
			return nil, nil, err
		}
		return controlled(f(a[0])), q[:2], nil
	}
	h := complex(math.Sqrt2/2, 0)
	switch op.Kind {
	case ir.OpH:
		return one(mat2(h, h, h, -h))
	case ir.OpX:
		return one(mat2(0, 1, 1, 0))
	case ir.OpY:
		return one(mat2(0, -1i, 1i, 0))
	case ir.OpZ:
		return one(mat2(1, 0, 0, -1))
	case ir.OpS:
		return one(mat2(1, 0, 0, 1i))
	case ir.OpSDG:
		return one(mat2(1, 0, 0, -1i))
	case ir.OpT:
		return one(mat2(1, 0, 0, cmplx.Exp(complex(0, math.Pi/4))))
	case ir.OpTDG:
		return one(mat2(1, 0, 0, cmplx.Exp(complex(0, -math.Pi/4))))
	case ir.OpSX:
		return one(mat2(complex(0.5, 0.5), complex(0.5, -0.5), complex(0.5, -0.5), complex(0.5, 0.5)))
	case ir.OpRX:
		return angle(rx)
	case ir.OpRY:
		return angle(ry)
	case ir.OpRZ:
		return angle(rz)
	case ir.OpP:
		return angle(func(p float64) []complex128 { return mat2(1, 0, 0, cmplx.Exp(complex(0, p))) })
	case ir.OpU:
		if err := need(1, 3); err != nil {
			return nil, nil, err
		}
		ct, st := complex(math.Cos(a[0]/2), 0), complex(math.Sin(a[0]/2), 0)
		return mat2(ct, -cmplx.Exp(complex(0, a[2]))*st, cmplx.Exp(complex(0, a[1]))*st, cmplx.Exp(complex(0, a[1]+a[2]))*ct), q[:1], nil
	case ir.OpCRX:
		return ctl(rx)
	case ir.OpCRY:
		return ctl(ry)
	case ir.OpCRZ:
		return ctl(rz)
	case ir.OpCNOT:
		if err := need(2, 0); err != nil {
			return nil, nil, err
		}
		return controlled(mat2(0, 1, 1, 0)), q[:2], nil
	case ir.OpCZ:
		if err := need(2, 0); err != nil {
			return nil, nil, err
		}
		return controlled(mat2(1, 0, 0, -1)), q[:2], nil
	case ir.OpSWAP:
		if err := need(2, 0); err != nil {
			return nil, nil, err
		}
		return permutation(2, func(l int) (int, complex128) { return l>>1&1 | (l&1)<<1, 1 }), q[:2], nil
	case ir.OpISWAP:
		if err := need(2, 0); err != nil {
			return nil, nil, err
		}
		return permutation(2, func(l int) (int, complex128) {
			if l == 1 || l == 2 {
				return 3 - l, 1i
			}
			return l, 1
		}), q[:2], nil
	case ir.OpCCX:
		if err := need(3, 0); err != nil {
			return nil, nil, err
		}
		return permutation(3, func(l int) (int, complex128) {
			if l&3 == 3 {
				return l ^ 4, 1
			}
			return l, 1
		}), q[:3], nil
	case ir.OpCSWAP:
		if err := need(3, 0); err != nil {
			return nil, nil, err
		}
		return permutation(3, func(l int) (int, complex128) {
			if l&1 == 1 {
				return 1 | (l>>2&1)<<1 | (l>>1&1)<<2, 1
			}
			return l, 1
		}), q[:3], nil
	}
	return nil, nil, fmt.Errorf("densitymatrix: unsupported gate %q", op.Kind)
}

func rx(t float64) []complex128 {
	c, s := complex(math.Cos(t/2), 0), complex(0, -math.Sin(t/2))
	return mat2(c, s, s, c)
}

func ry(t float64) []complex128 {
	c, s := complex(math.Cos(t/2), 0), complex(math.Sin(t/2), 0)
	return mat2(c, -s, s, c)
}

func rz(t float64) []complex128 {
	return mat2(cmplx.Exp(complex(0, -t/2)), 0, 0, cmplx.Exp(complex(0, t/2)))
}

// controlled returns the 2-qubit unitary that applies u to local bit 1 when
// local bit 0 (the first listed qubit, the control) is set.
func controlled(u []complex128) []complex128 {
	m := make([]complex128, 16)
	m[0*4+0], m[2*4+2] = 1, 1 // control bit clear: |00>, |10> unchanged
	// control set: local states 1 (target 0) and 3 (target 1)
	m[1*4+1], m[1*4+3] = u[0], u[1]
	m[3*4+1], m[3*4+3] = u[2], u[3]
	return m
}

// permutation builds a k-qubit monomial matrix: input l maps to output f(l) with phase.
func permutation(k int, f func(int) (int, complex128)) []complex128 {
	d := 1 << uint(k)
	m := make([]complex128, d*d)
	for l := 0; l < d; l++ {
		out, ph := f(l)
		m[out*d+l] = ph
	}
	return m
}
