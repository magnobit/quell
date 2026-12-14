// Copyright 2026 Magnobit, Inc. All rights reserved.

package mps

import (
	"context"
	"fmt"
	"math"
	"math/cmplx"
	"math/rand"
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/simulate"
)

func TestSVD(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for _, sh := range [][2]int{{1, 1}, {4, 4}, {6, 3}, {3, 7}, {16, 16}, {32, 8}, {8, 32}} {
		m, n := sh[0], sh[1]
		for _, rank := range []int{0, 1, 2} {
			a := make([]complex128, m*n)
			if rank == 0 {
				for i := range a {
					a[i] = complex(rng.NormFloat64(), rng.NormFloat64())
				}
			} else { // low rank: sum of `rank` outer products
				for r := 0; r < rank; r++ {
					x := make([]complex128, m)
					y := make([]complex128, n)
					for i := range x {
						x[i] = complex(rng.NormFloat64(), rng.NormFloat64())
					}
					for j := range y {
						y[j] = complex(rng.NormFloat64(), rng.NormFloat64())
					}
					for i := 0; i < m; i++ {
						for j := 0; j < n; j++ {
							a[i*n+j] += x[i] * y[j]
						}
					}
				}
			}
			u, s, vh := svd(a, m, n)
			k := len(s)
			if k != min(m, n) {
				t.Fatalf("%dx%d: k=%d", m, n, k)
			}
			for j := 1; j < k; j++ {
				if s[j] > s[j-1]+1e-12 {
					t.Fatalf("%dx%d: singular values not sorted %v", m, n, s)
				}
			}
			maxErr := 0.0
			for i := 0; i < m; i++ {
				for j := 0; j < n; j++ {
					var v complex128
					for c := 0; c < k; c++ {
						v += u[i*k+c] * complex(s[c], 0) * vh[c*n+j]
					}
					maxErr = math.Max(maxErr, cmplx.Abs(v-a[i*n+j]))
				}
			}
			if maxErr > 1e-10 {
				t.Fatalf("%dx%d rank %d: reconstruction error %.3g", m, n, rank, maxErr)
			}
			// U^dagger U = I and Vh Vh^dagger = I.
			for c1 := 0; c1 < k; c1++ {
				for c2 := 0; c2 < k; c2++ {
					var uu, vv complex128
					for i := 0; i < m; i++ {
						uu += cmplx.Conj(u[i*k+c1]) * u[i*k+c2]
					}
					for j := 0; j < n; j++ {
						vv += vh[c1*n+j] * cmplx.Conj(vh[c2*n+j])
					}
					want := complex(0, 0)
					if c1 == c2 {
						want = 1
					}
					if cmplx.Abs(uu-want) > 1e-10 || cmplx.Abs(vv-want) > 1e-10 {
						t.Fatalf("%dx%d rank %d: not orthonormal at %d,%d: %v %v", m, n, rank, c1, c2, uu, vv)
					}
				}
			}
		}
	}
}

func parse(t *testing.T, src string) (*ir.Program, *parser.Circuit) {
	t.Helper()
	c, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return ir.Lower(c), c
}

func randomCircuit(n, depth int, rng *rand.Rand) string {
	var b strings.Builder
	one := []string{"H", "X", "Y", "Z", "S", "T", "SDG", "TDG", "SX"}
	rot := []string{"RX", "RY", "RZ", "P"}
	two := []string{"CNOT", "CZ", "SWAP", "ISWAP"}
	crot := []string{"CRX", "CRY", "CRZ"}
	fmt.Fprintf(&b, "BARRIER %d\n", n-1)
	for d := 0; d < depth; d++ {
		switch rng.Intn(6) {
		case 0:
			fmt.Fprintf(&b, "%s %d\n", one[rng.Intn(len(one))], rng.Intn(n))
		case 1:
			fmt.Fprintf(&b, "%s %.6f %d\n", rot[rng.Intn(len(rot))], rng.Float64()*6, rng.Intn(n))
		case 2:
			fmt.Fprintf(&b, "U %.4f %.4f %.4f %d\n", rng.Float64()*3, rng.Float64()*3, rng.Float64()*3, rng.Intn(n))
		case 3, 4:
			if n < 2 {
				continue
			}
			p := rng.Perm(n)
			if rng.Intn(2) == 0 {
				fmt.Fprintf(&b, "%s %d %d\n", two[rng.Intn(len(two))], p[0], p[1])
			} else {
				fmt.Fprintf(&b, "%s %.5f %d %d\n", crot[rng.Intn(len(crot))], rng.Float64()*6, p[0], p[1])
			}
		case 5:
			if n < 3 {
				continue
			}
			p := rng.Perm(n)
			if rng.Intn(2) == 0 {
				fmt.Fprintf(&b, "CCX %d %d %d\n", p[0], p[1], p[2])
			} else {
				fmt.Fprintf(&b, "CSWAP %d %d %d\n", p[0], p[1], p[2])
			}
		}
	}
	b.WriteString("MEASURE\n")
	return b.String()
}

// Without truncation the MPS state equals the exact state vector.
func TestMatchesStateVectorExactly(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	for _, n := range []int{1, 2, 3, 5, 8, 10} {
		for trial := 0; trial < 4; trial++ {
			src := randomCircuit(n, 40+10*n, rng)
			p, _ := parse(t, src)
			sv, err := simulate.EvolveUnitary(p)
			if err != nil {
				t.Fatal(err)
			}
			want := sv.Amplitudes()
			ops, err := lower(p.Ops, n)
			if err != nil {
				t.Fatal(err)
			}
			st, _ := New(n, 1<<10, 1e-300)
			for _, g := range ops {
				if len(g.q) == 1 {
					st.Apply1(g.q[0], g.u)
				} else if err := st.Apply2(g.q[0], g.q[1], g.u); err != nil {
					t.Fatal(err)
				}
			}
			got, err := st.Dense(1 << 24)
			if err != nil {
				t.Fatal(err)
			}
			for x := range want {
				if cmplx.Abs(got[x]-want[x]) > 1e-10 {
					t.Fatalf("n=%d trial %d: amp[%d]=%v want %v\n%s", n, trial, x, got[x], want[x], src)
				}
			}
			if math.Abs(st.Norm2()-1) > 1e-10 || st.FidelityLowerBound() < 1-1e-12 {
				t.Fatalf("n=%d: norm %v bound %v", n, st.Norm2(), st.FidelityLowerBound())
			}
		}
	}
}

func TestObservablesAndSampling(t *testing.T) {
	src := "observable h = -1.05 * Z(0) + 0.39 * Z(1) + 0.18 * X(0) * X(1) + 0.3 * Y(1) * Y(2)\nRY 0.7 1\nCNOT 1 0\nH 2\nCRY 0.4 2 1\nCSWAP 2 0 1\nMEASURE\n"
	p, c := parse(t, src)
	res, err := Run(context.Background(), p, Options{Shots: 20000, Seed: 3, Observables: c.Observables, Probabilities: true})
	if err != nil {
		t.Fatal(err)
	}
	sv, _ := simulate.EvolveUnitary(p)
	want, err := simulate.ExpectationFromState(sv, c, "h")
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(res.Expectations["h"]-want) > 1e-12 {
		t.Fatalf("<h>=%.15g want %.15g", res.Expectations["h"], want)
	}
	probs := sv.Probs()
	for x, pr := range probs {
		if math.Abs(res.Probabilities[x]-pr) > 1e-12 {
			t.Fatalf("P(%d)=%g want %g", x, res.Probabilities[x], pr)
		}
		got := float64(res.Counts[fmt.Sprintf("%03b", x)]) / 20000
		if math.Abs(got-pr) > 5*math.Sqrt(pr*(1-pr)/20000)+1e-3 {
			t.Fatalf("sampled P(%03b)=%.4f exact %.4f", x, got, pr)
		}
	}
}

func TestLargeGHZ(t *testing.T) {
	var b strings.Builder
	n := 200
	b.WriteString("H 0\n")
	for q := 0; q < n-1; q++ {
		fmt.Fprintf(&b, "CNOT %d %d\n", q, q+1)
	}
	b.WriteString("observable zz = Z(0) * Z(199)\nobservable xall = ")
	terms := make([]string, n)
	for q := range terms {
		terms[q] = fmt.Sprintf("X(%d)", q)
	}
	b.WriteString(strings.Join(terms, " * ") + "\nMEASURE\n")
	p, c := parse(t, b.String())
	res, err := Run(context.Background(), p, Options{Shots: 2000, Seed: 1, Observables: c.Observables})
	if err != nil {
		t.Fatal(err)
	}
	if res.MaxBond != 2 || res.Discarded != 0 {
		t.Fatalf("bond %d discarded %g", res.MaxBond, res.Discarded)
	}
	zeros, ones := strings.Repeat("0", n), strings.Repeat("1", n)
	if res.Counts[zeros]+res.Counts[ones] != 2000 || res.Counts[zeros] < 900 || res.Counts[ones] < 900 {
		t.Fatalf("GHZ counts: %d zeros, %d ones, %d keys", res.Counts[zeros], res.Counts[ones], len(res.Counts))
	}
	if math.Abs(res.Expectations["zz"]-1) > 1e-12 || math.Abs(res.Expectations["xall"]-1) > 1e-10 {
		t.Fatalf("expectations %v", res.Expectations)
	}
}

// With a small bond cap the reported fidelity bound must hold.
func TestTruncationBoundHolds(t *testing.T) {
	rng := rand.New(rand.NewSource(9))
	n := 10
	for trial := 0; trial < 5; trial++ {
		src := randomCircuit(n, 300, rng)
		p, _ := parse(t, src)
		sv, _ := simulate.EvolveUnitary(p)
		exact := sv.Amplitudes()
		ops, _ := lower(p.Ops, n)
		st, _ := New(n, 4, 0)
		for _, g := range ops {
			if len(g.q) == 1 {
				st.Apply1(g.q[0], g.u)
			} else {
				_ = st.Apply2(g.q[0], g.q[1], g.u)
			}
		}
		got, _ := st.Dense(1 << 24)
		var ov complex128
		for x := range exact {
			ov += cmplx.Conj(exact[x]) * got[x]
		}
		f := real(ov * cmplx.Conj(ov))
		bound := st.FidelityLowerBound()
		if st.Truncations == 0 {
			t.Fatalf("expected truncation with bond 4")
		}
		if f < bound-1e-9 {
			t.Fatalf("trial %d: fidelity %.6f below the reported bound %.6f", trial, f, bound)
		}
		if math.Abs(st.Norm2()-1) > 1e-9 {
			t.Fatalf("norm %v", st.Norm2())
		}
	}
}

func TestRejectsUnsupported(t *testing.T) {
	for _, src := range []string{
		"NOISE depolarizing 0.1\nH 0\nMEASURE\n",
		"H 0\nMEASURE 0 -> c[0]\nIF c[0]==1 X 1\nMEASURE\n",
		"H 0\nRESET 0\nMEASURE\n",
	} {
		p, _ := parse(t, src)
		if _, err := Run(context.Background(), p, Options{Shots: 1}); err == nil {
			t.Fatalf("accepted %q", src)
		}
	}
}
