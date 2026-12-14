// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk_test

import (
	"fmt"
	"math"
	"math/cmplx"
	"testing"

	"github.com/magnobit/quell/sdk"
)

// QFT|x> must equal sum_y e^{2 pi i x y / N} |y> / sqrt(N).
func TestQFTMatchesDFT(t *testing.T) {
	n := 4
	N := 1 << n
	for _, inverse := range []bool{false, true} {
		for x := 0; x < N; x++ {
			c := sdk.NewCircuit(n)
			for q := 0; q < n; q++ {
				if x>>q&1 == 1 {
					c.X(q)
				}
			}
			p, err := sdk.QFT(c, n, inverse).Program()
			if err != nil {
				t.Fatal(err)
			}
			amp, err := p.State(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			sign := 1.0
			if inverse {
				sign = -1
			}
			for y := 0; y < N; y++ {
				want := cmplx.Exp(complex(0, sign*2*math.Pi*float64(x*y)/float64(N))) / complex(math.Sqrt(float64(N)), 0)
				if cmplx.Abs(amp[y]-want) > 1e-12 {
					t.Fatalf("inverse=%v x=%d y=%d: %v want %v", inverse, x, y, amp[y], want)
				}
			}
		}
	}
}

func TestPhaseEstimationExact(t *testing.T) {
	for _, phi := range []float64{0.25, 0.625, 0.8125} {
		c, err := sdk.PhaseEstimation(4, phi)
		if err != nil {
			t.Fatal(err)
		}
		p, _ := c.Program()
		res, err := p.Sample(ctx, sdk.RunOptions{Shots: 200, Seed: 1})
		if err != nil {
			t.Fatal(err)
		}
		k := int(math.Round(phi * 16))
		// counting qubits 0..3 are the rightmost 4 bits; qubit 4 (target) stays 1
		want := fmt.Sprintf("1%04b", k)
		if res.Counts[want] != 200 {
			t.Fatalf("phi=%g: counts %v, want all %s", phi, res.Counts, want)
		}
	}
}

func TestGroverFindsMarked(t *testing.T) {
	for _, tc := range []struct {
		n      int
		marked []int
	}{{2, []int{3}}, {3, []int{5}}, {4, []int{9}}, {5, []int{6, 25}}} {
		c, err := sdk.Grover(tc.n, tc.marked, 0)
		if err != nil {
			t.Fatal(err)
		}
		p, err := c.Program()
		if err != nil {
			t.Fatal(err)
		}
		probs, err := p.Probabilities(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		hit := 0.0
		for x, pr := range probs {
			data := x & (1<<tc.n - 1)
			anc := x >> tc.n
			if anc != 0 && pr > 1e-12 {
				t.Fatalf("n=%d: ancillas not returned to |0> (state %d, p=%g)", tc.n, x, pr)
			}
			for _, m := range tc.marked {
				if data == m {
					hit += pr
				}
			}
		}
		if hit < 0.8 {
			t.Fatalf("n=%d marked=%v: success probability %.3f", tc.n, tc.marked, hit)
		}
	}
}

func TestQAOAMaxCutOptimises(t *testing.T) {
	c, err := sdk.QAOAMaxCut(4, [][2]int{{0, 1}, {1, 2}, {2, 3}, {3, 0}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.Program()
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.Minimize(ctx, "cost", map[string]float64{"gamma0": 0.4, "beta0": 0.3, "gamma1": 0.2, "beta1": 0.1}, sdk.MinimizeOptions{Optimizer: "lbfgs"})
	if err != nil {
		t.Fatal(err)
	}
	// Ring of 4: best cut 4 edges -> cost -2. Depth-2 QAOA gets close.
	if res.Value > -1.5 {
		t.Fatalf("QAOA cost %.4f, want below -1.5", res.Value)
	}
}

// First-order Trotter converges to exact evolution (Taylor series of e^{-iHt}).
func TestTrotterIsingConverges(t *testing.T) {
	J, h, T := 1.0, 0.7, 1.2
	c, err := sdk.TrotterIsing(2, J, h, T, 400)
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.Program()
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.Observe(ctx, "mz", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Exact: H = -J Z0Z1 - h (X0 + X1) on 2 qubits, |00> start.
	H := make([][]complex128, 4)
	for i := range H {
		H[i] = make([]complex128, 4)
	}
	for x := 0; x < 4; x++ {
		zz := 1.0
		if (x&1)^(x>>1&1) == 1 {
			zz = -1
		}
		H[x][x] += complex(-J*zz, 0)
		H[x^1][x] += complex(-h, 0)
		H[x^2][x] += complex(-h, 0)
	}
	psi := []complex128{1, 0, 0, 0}
	term := append([]complex128(nil), psi...)
	out := append([]complex128(nil), psi...)
	for k := 1; k < 60; k++ {
		next := make([]complex128, 4)
		for i := 0; i < 4; i++ {
			for j := 0; j < 4; j++ {
				next[i] += H[i][j] * term[j]
			}
			next[i] *= complex(0, -T) / complex(float64(k), 0)
		}
		term = next
		for i := range out {
			out[i] += term[i]
		}
	}
	exact := 0.0
	for x, a := range out {
		z := 0.0
		for q := 0; q < 2; q++ {
			if x>>q&1 == 0 {
				z += 0.5
			} else {
				z -= 0.5
			}
		}
		exact += z * real(a*cmplx.Conj(a))
	}
	if math.Abs(got-exact) > 2e-3 {
		t.Fatalf("Trotter <mz> %.6f, exact %.6f", got, exact)
	}
}

func TestLibraryByName(t *testing.T) {
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"ghz", map[string]any{"n": 5.0}},
		{"qft", map[string]any{"n": 3.0, "inverse": true}},
		{"grover", map[string]any{"n": 3.0, "marked": []any{5.0}}},
		{"qaoa-maxcut", map[string]any{"n": 3.0, "edges": []any{[]any{0.0, 1.0}, []any{1.0, 2.0}}, "p": 1.0}},
		{"hardware-efficient", map[string]any{"n": 3.0, "layers": 2.0}},
		{"phase-estimation", map[string]any{"bits": 3.0, "phi": 0.375}},
		{"trotter-ising", map[string]any{"n": 3.0, "t": 0.5, "steps": 5.0}},
	} {
		c, err := sdk.Library(tc.name, tc.args)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if _, err := c.Program(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
	if _, err := sdk.Library("nope", nil); err == nil {
		t.Fatal("unknown circuit accepted")
	}
}

func TestPauliAlgebra(t *testing.T) {
	// XY = iZ, so (XY + YX) = 0 and XY - YX = 2iZ (not Hermitian).
	if s := sdk.X(0).Mul(sdk.Y(0)).Add(sdk.Y(0).Mul(sdk.X(0))); s.Terms() != 0 {
		t.Fatalf("XY+YX = %v", s)
	}
	if _, err := sdk.X(0).Mul(sdk.Y(0)).Expr(); err == nil {
		t.Fatal("non-Hermitian iZ accepted as observable")
	}
	// (Z0 + X1)^2 = 2 I + 2 Z0 X1.
	a := sdk.Z(0).Add(sdk.X(1))
	sq := a.Mul(a)
	expr, err := sq.Expr()
	if err != nil {
		t.Fatal(err)
	}
	if expr != "2 * I(0) + 2 * X(1) * Z(0)" && expr != "2 * I(0) + 2 * Z(0) * X(1)" {
		t.Fatalf("(Z0+X1)^2 = %s", expr)
	}
	// Using a PauliSum observable gives the same value as the string form.
	h := sdk.Z(0).Mul(sdk.Z(1)).Scale(-1).Add(sdk.X(0).Scale(0.5)).Add(sdk.Identity().Scale(0.25))
	p, err := sdk.NewCircuit(2).ObservableSum("h", h).RY(0.7, 0).CNOT(0, 1).MeasureAll().Program()
	if err != nil {
		t.Fatal(err)
	}
	q, err := sdk.NewCircuit(2).Observable("h", "-1 * Z(0) * Z(1) + 0.5 * X(0) + 0.25 * I(0)").RY(0.7, 0).CNOT(0, 1).MeasureAll().Program()
	if err != nil {
		t.Fatal(err)
	}
	v1, _ := p.Observe(ctx, "h", nil)
	v2, _ := q.Observe(ctx, "h", nil)
	if math.Abs(v1-v2) > 1e-12 {
		t.Fatalf("PauliSum %.12f vs string %.12f", v1, v2)
	}
}
