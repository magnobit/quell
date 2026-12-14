// Copyright 2026 Magnobit, Inc. All rights reserved.

package simulate

import (
	"fmt"
	"math"
	"math/cmplx"
	"math/rand"
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/parser"
)

func randomUnitary(rng *rand.Rand, d int) [][]complex128 {
	u := make([][]complex128, d)
	for i := range u {
		u[i] = make([]complex128, d)
		for j := range u[i] {
			u[i][j] = complex(rng.NormFloat64(), rng.NormFloat64())
		}
	}
	for j := 0; j < d; j++ { // Gram-Schmidt on columns
		for k := 0; k < j; k++ {
			var dot complex128
			for i := 0; i < d; i++ {
				dot += cmplx.Conj(u[i][k]) * u[i][j]
			}
			for i := 0; i < d; i++ {
				u[i][j] -= dot * u[i][k]
			}
		}
		n := 0.0
		for i := 0; i < d; i++ {
			n += math.Pow(cmplx.Abs(u[i][j]), 2)
		}
		for i := 0; i < d; i++ {
			u[i][j] /= complex(math.Sqrt(n), 0)
		}
	}
	return u
}

func matrixLiteral(u [][]complex128) string {
	var rows []string
	for _, r := range u {
		var es []string
		for _, e := range r {
			es = append(es, fmt.Sprintf("(%.17g + %.17gi)", real(e), imag(e)))
		}
		rows = append(rows, "["+strings.Join(es, ", ")+"]")
	}
	return "[" + strings.Join(rows, ",\n  ") + "]"
}

// equalUpToPhase compares unitaries modulo a global phase.
func equalUpToPhase(a, b [][]complex128) float64 {
	var ph complex128
	for i := range a {
		for j := range a[i] {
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
	for i := range a {
		for j := range a[i] {
			worst = math.Max(worst, cmplx.Abs(a[i][j]-ph*b[i][j]))
		}
	}
	return worst
}

func TestUnitaryDeclarationExact(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	qs := []string{"a", "b", "c"}
	for n := 1; n <= 3; n++ {
		for trial := 0; trial < 6; trial++ {
			u := randomUnitary(rng, 1<<n)
			ops := make([]string, n)
			for k := range ops {
				ops[k] = fmt.Sprint(k)
			}
			src := fmt.Sprintf("UNITARY myu %s = %s\nmyu %s", strings.Join(qs[:n], " "), matrixLiteral(u), strings.Join(ops, " "))
			got := unitaryOf(t, n, src)
			if dev := equalUpToPhase(got, u); dev > 1e-9 {
				t.Fatalf("n=%d trial %d: deviation %.3g", n, trial, dev)
			}
			inv := unitaryOf(t, n, fmt.Sprintf("UNITARY myu %s = %s\nmyu %s\nINV {\nmyu %s\n}", strings.Join(qs[:n], " "), matrixLiteral(u), strings.Join(ops, " "), strings.Join(ops, " ")))
			id := make([][]complex128, 1<<n)
			for i := range id {
				id[i] = make([]complex128, 1<<n)
				id[i][i] = 1
			}
			if dev := equalUpToPhase(inv, id); dev > 1e-9 {
				t.Fatalf("n=%d: U then INV U is not identity (%.3g)", n, dev)
			}
		}
	}
}

// Three-qubit declarations use the Shannon decomposition (at most 24
// CNOTs) and are exact, including permutations such as Toffoli and Fredkin.
func TestUnitaryThreeQubitCNOTCount(t *testing.T) {
	rng := rand.New(rand.NewSource(31))
	count := func(src string) int {
		c, err := parser.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, in := range c.Instructions {
			if in.Gate == "CNOT" {
				n++
			}
		}
		return n
	}
	perm := func(f func(int) int) [][]complex128 {
		m := make([][]complex128, 8)
		for i := range m {
			m[i] = make([]complex128, 8)
		}
		for i := 0; i < 8; i++ {
			m[f(i)][i] = 1
		}
		return m
	}
	cases := [][][]complex128{
		perm(func(i int) int { // Toffoli: controls 0, 1, target 2
			if i&3 == 3 {
				return i ^ 4
			}
			return i
		}),
		perm(func(i int) int { // Fredkin: control 0 swaps 1 and 2
			if i&1 == 1 && (i>>1&1) != (i>>2&1) {
				return i ^ 6
			}
			return i
		}),
	}
	for trial := 0; trial < 20; trial++ {
		cases = append(cases, randomUnitary(rng, 8))
	}
	for k, u := range cases {
		src := "UNITARY g a b c = " + matrixLiteral(u) + "\ng 0 1 2"
		if dev := equalUpToPhase(unitaryOf(t, 3, src), u); dev > 1e-9 {
			t.Fatalf("case %d: deviation %.3g", k, dev)
		}
		if n := count(src); n > 24 {
			t.Fatalf("case %d: %d CNOTs (Shannon decomposition not used)", k, n)
		}
	}
}

// Two-qubit declarations use at most 3 CNOTs (KAK) and are exact.
func TestUnitaryTwoQubitCNOTCount(t *testing.T) {
	rng := rand.New(rand.NewSource(23))
	for trial := 0; trial < 40; trial++ {
		u := randomUnitary(rng, 4)
		src := "UNITARY g a b = " + matrixLiteral(u) + "\ng 0 1"
		if dev := equalUpToPhase(unitaryOf(t, 2, src), u); dev > 1e-9 {
			t.Fatalf("trial %d: deviation %.3g", trial, dev)
		}
		c, err := parser.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		cnots := 0
		for _, in := range c.Instructions {
			if in.Gate == "CNOT" {
				cnots++
			}
		}
		if cnots > 3 {
			t.Fatalf("trial %d: %d CNOTs", trial, cnots)
		}
	}
	// Known gates: CNOT, SWAP, iSWAP, sqrt(SWAP), a local product (0 CNOTs).
	s := 1 / math.Sqrt2
	for _, m := range [][][]complex128{
		{{1, 0, 0, 0}, {0, 0, 0, 1}, {0, 0, 1, 0}, {0, 1, 0, 0}},
		{{1, 0, 0, 0}, {0, 0, 1, 0}, {0, 1, 0, 0}, {0, 0, 0, 1}},
		{{1, 0, 0, 0}, {0, 0, 1i, 0}, {0, 1i, 0, 0}, {0, 0, 0, 1}},
		{{1, 0, 0, 0}, {0, (1 + 1i) / 2, (1 - 1i) / 2, 0}, {0, (1 - 1i) / 2, (1 + 1i) / 2, 0}, {0, 0, 0, 1}},
		{{complex(s, 0), complex(s, 0), 0, 0}, {complex(s, 0), complex(-s, 0), 0, 0}, {0, 0, complex(s, 0), complex(s, 0)}, {0, 0, complex(s, 0), complex(-s, 0)}},
	} {
		src := "UNITARY g a b = " + matrixLiteral(m) + "\ng 0 1"
		if dev := equalUpToPhase(unitaryOf(t, 2, src), m); dev > 1e-9 {
			t.Fatalf("%v: deviation %.3g", m, dev)
		}
	}
	c, _ := parser.Parse("UNITARY g a b = " + matrixLiteral([][]complex128{{complex(s, 0), complex(s, 0), 0, 0}, {complex(s, 0), complex(-s, 0), 0, 0}, {0, 0, complex(s, 0), complex(s, 0)}, {0, 0, complex(s, 0), complex(-s, 0)}}) + "\ng 0 1")
	for _, in := range c.Instructions {
		if in.Gate == "CNOT" {
			t.Fatal("a local product (H on qubit 0) should need no CNOT")
		}
	}
}

func TestUnitaryDeclarationForms(t *testing.T) {
	// Hadamard with an expression, applied to swapped operands; sqrt(iSWAP).
	h := unitaryOf(t, 1, "UNITARY hh q = [[1/sqrt(2), 1/sqrt(2)], [1/sqrt(2), -1/sqrt(2)]]\nhh 0")
	want := unitaryOf(t, 1, "H 0")
	if dev := equalUpToPhase(h, want); dev > 1e-12 {
		t.Fatalf("H: %.3g", dev)
	}
	cs := unitaryOf(t, 2, "UNITARY cs a b = [[1, 0, 0, 0],\n [0, 1, 0, 0],\n [0, 0, 1, 0],\n [0, 0, 0, exp(i*PI/2)]]\ncs 1 0")
	if dev := equalUpToPhase(cs, unitaryOf(t, 2, "CP 1.5707963267948966 0 1")); dev > 1e-12 {
		t.Fatalf("CS: %.3g", dev)
	}
	rng := rand.New(rand.NewSource(5))
	diag := make([][]complex128, 8)
	for i := range diag {
		diag[i] = make([]complex128, 8)
		diag[i][i] = cmplx.Exp(complex(0, rng.Float64()*2*math.Pi))
	}
	if dev := equalUpToPhase(unitaryOf(t, 3, "UNITARY dg a b c = "+matrixLiteral(diag)+"\ndg 0 1 2"), diag); dev > 1e-9 {
		t.Fatalf("diagonal: %.3g", dev)
	}
	// User gates are visible inside gate bodies, FOR and INV.
	nested := unitaryOf(t, 2, "gate hh a {\n H a\n}\ngate two a b {\n hh a\n CNOT a b\n}\ntwo 0 1\nINV {\n two 0 1\n}")
	id := [][]complex128{{1, 0, 0, 0}, {0, 1, 0, 0}, {0, 0, 1, 0}, {0, 0, 0, 1}}
	if dev := equalUpToPhase(nested, id); dev > 1e-12 {
		t.Fatalf("nested user gates: %.3g", dev)
	}
	if _, err := parser.Parse("gate g a {\n g a\n}\ng 0\n"); err == nil || !strings.Contains(err.Error(), "recursive") {
		t.Fatalf("recursive gate: %v", err)
	}
	for _, bad := range []string{
		"UNITARY u a = [[1, 1], [0, 1]]\nu 0",     // not unitary
		"UNITARY u a b = [[1, 0], [0, 1]]\nu 0 1", // wrong size
		"UNITARY H a = [[1, 0], [0, 1]]\nH 0",     // built-in name
		"UNITARY u a = [[1, 0], [0, foo]]\nu 0",   // unknown name
		"UNITARY u a b c d = [[1]]\nu 0 1 2 3",    // too many qubits
	} {
		if _, err := parser.Parse(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
