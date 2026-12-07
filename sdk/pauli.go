// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk

import (
	"fmt"
	"math"
	"math/cmplx"
	"sort"
	"strconv"
	"strings"
)

// PauliSum is a linear combination of Pauli strings, for building
// Hamiltonians and observables in code:
//
//	h := sdk.Z(0).Mul(sdk.Z(1)).Scale(-1).Add(sdk.X(0).Scale(0.5))
//	c.ObservableSum("h", h)
//
// Products follow the Pauli algebra (XY = iZ), so intermediate sums may
// have complex coefficients; an observable must end up Hermitian.
type PauliSum struct {
	terms map[string]complex128 // canonical key "X0 Z3"; "" is the identity
}

func single(axis byte, q int) PauliSum {
	if q < 0 {
		panic(fmt.Sprintf("sdk: Pauli qubit %d is negative", q))
	}
	return PauliSum{terms: map[string]complex128{string(axis) + strconv.Itoa(q): 1}}
}

// X, Y and Z are single-qubit Pauli operators; Identity is the constant 1.
func X(q int) PauliSum   { return single('X', q) }
func Y(q int) PauliSum   { return single('Y', q) }
func Z(q int) PauliSum   { return single('Z', q) }
func Identity() PauliSum { return PauliSum{terms: map[string]complex128{"": 1}} }

func (a PauliSum) clone() PauliSum {
	out := PauliSum{terms: make(map[string]complex128, len(a.terms))}
	for k, v := range a.terms {
		out.terms[k] = v
	}
	return out
}

// Add returns a + b.
func (a PauliSum) Add(b PauliSum) PauliSum {
	out := a.clone()
	for k, v := range b.terms {
		out.terms[k] += v
	}
	return out.prune()
}

// Sub returns a - b.
func (a PauliSum) Sub(b PauliSum) PauliSum { return a.Add(b.Scale(-1)) }

// Scale multiplies every coefficient by k.
func (a PauliSum) Scale(k complex128) PauliSum {
	out := PauliSum{terms: map[string]complex128{}}
	for key, v := range a.terms {
		out.terms[key] = k * v
	}
	return out.prune()
}

// Mul returns the operator product a*b.
func (a PauliSum) Mul(b PauliSum) PauliSum {
	out := PauliSum{terms: map[string]complex128{}}
	for ka, va := range a.terms {
		for kb, vb := range b.terms {
			phase, key := mulStrings(ka, kb)
			out.terms[key] += va * vb * phase
		}
	}
	return out.prune()
}

func (a PauliSum) prune() PauliSum {
	for k, v := range a.terms {
		if cmplx.Abs(v) < 1e-14 {
			delete(a.terms, k)
		}
	}
	return a
}

func parseKey(key string) map[int]byte {
	out := map[int]byte{}
	for _, f := range strings.Fields(key) {
		q, _ := strconv.Atoi(f[1:])
		out[q] = f[0]
	}
	return out
}

func formatKey(m map[int]byte) string {
	qs := make([]int, 0, len(m))
	for q := range m {
		qs = append(qs, q)
	}
	sort.Ints(qs)
	parts := make([]string, len(qs))
	for i, q := range qs {
		parts[i] = string(m[q]) + strconv.Itoa(q)
	}
	return strings.Join(parts, " ")
}

// pauliProduct: P*Q = phase * R for single-qubit Paulis.
func pauliProduct(p, q byte) (complex128, byte) {
	if p == q {
		return 1, 'I'
	}
	switch string([]byte{p, q}) {
	case "XY":
		return 1i, 'Z'
	case "YX":
		return -1i, 'Z'
	case "YZ":
		return 1i, 'X'
	case "ZY":
		return -1i, 'X'
	case "ZX":
		return 1i, 'Y'
	case "XZ":
		return -1i, 'Y'
	}
	return 0, 'I'
}

func mulStrings(a, b string) (complex128, string) {
	ma, mb := parseKey(a), parseKey(b)
	phase := complex(1, 0)
	for q, pb := range mb {
		if pa, ok := ma[q]; ok {
			ph, r := pauliProduct(pa, pb)
			phase *= ph
			if r == 'I' {
				delete(ma, q)
			} else {
				ma[q] = r
			}
		} else {
			ma[q] = pb
		}
	}
	return phase, formatKey(ma)
}

// Terms returns the number of Pauli strings with nonzero coefficients.
func (a PauliSum) Terms() int { return len(a.terms) }

// Expr renders a Hermitian sum in Quell observable syntax. It fails when a
// coefficient has an imaginary part (the operator is not an observable).
func (a PauliSum) Expr() (string, error) {
	if len(a.terms) == 0 {
		return "0 * I(0)", nil
	}
	keys := make([]string, 0, len(a.terms))
	for k := range a.terms {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	coeffs := make([]float64, len(keys))
	paulis := make([]string, len(keys))
	for i, k := range keys {
		v := a.terms[k]
		if math.Abs(imag(v)) > 1e-12 {
			return "", fmt.Errorf("sdk: term %q has complex coefficient %v; an observable must be Hermitian", k, v)
		}
		coeffs[i] = real(v)
		if k == "" {
			paulis[i] = "I(0)"
			continue
		}
		var fs []string
		for _, f := range strings.Fields(k) {
			fs = append(fs, fmt.Sprintf("%c(%s)", f[0], f[1:]))
		}
		paulis[i] = strings.Join(fs, " * ")
	}
	return pauliExpr(coeffs, paulis), nil
}

// String renders the sum (complex coefficients shown as they are).
func (a PauliSum) String() string {
	if s, err := a.Expr(); err == nil {
		return s
	}
	keys := make([]string, 0, len(a.terms))
	for k := range a.terms {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%v*[%s]", a.terms[k], k)
	}
	return strings.Join(parts, " + ")
}

// ObservableSum declares a named observable from a PauliSum.
func (c *Circuit) ObservableSum(name string, h PauliSum) *Circuit {
	expr, err := h.Expr()
	if err != nil {
		return c.fail("%v", err)
	}
	for key := range h.terms {
		for q := range parseKey(key) {
			if q >= c.n {
				return c.fail("observable %s uses qubit %d outside 0..%d", name, q, c.n-1)
			}
		}
	}
	return c.Observable(name, expr)
}
