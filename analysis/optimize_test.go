// Copyright 2026 Magnobit, Inc. All rights reserved.

package analysis

import (
	"context"
	"math"
	"os"
	"strings"
	"testing"
)

func loadModel(t *testing.T, src string) *Model {
	t.Helper()
	m, err := Load(src)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestGradientOptimizersMatchNelderMead(t *testing.T) {
	src, err := os.ReadFile("../examples/vqe_ansatz.quell")
	if err != nil {
		t.Fatal(err)
	}
	m := loadModel(t, string(src))
	ctx := context.Background()
	nm, err := m.MinimizeContext(ctx, "h", nil, MinOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range []string{OptimizerLBFGS, OptimizerAdam, OptimizerGradientDescent} {
		opt := MinOptions{Optimizer: o, MaxIter: 2000}
		res, err := m.MinimizeContext(ctx, "h", nil, opt)
		if err != nil {
			t.Fatalf("%s: %v", o, err)
		}
		if math.Abs(res.Value-nm.Value) > 1e-6 {
			t.Fatalf("%s: minimum %.10f, Nelder-Mead %.10f (%s)", o, res.Value, nm.Value, res.Reason)
		}
		if !strings.HasSuffix(res.Strategy, "+reverse-adjoint") {
			t.Fatalf("%s: strategy %q, want reverse-adjoint gradients", o, res.Strategy)
		}
	}
}

// Transverse-field Ising chain on 4 qubits with a two-layer ansatz.
const isingSrc = `PARAM a0, a1, a2, a3, b0, b1, b2, b3
observable h = -1 * Z(0) * Z(1) - 1 * Z(1) * Z(2) - 1 * Z(2) * Z(3) - 0.5 * X(0) - 0.5 * X(1) - 0.5 * X(2) - 0.5 * X(3)
RY a0 0
RY a1 1
RY a2 2
RY a3 3
CNOT 0 1
CNOT 1 2
CNOT 2 3
RY b0 0
RY b1 1
RY b2 2
RY b3 3
MEASURE
`

func TestLBFGSOnIsingUsesFewerEvaluations(t *testing.T) {
	m := loadModel(t, isingSrc)
	ctx := context.Background()
	start := map[string]float64{"a0": 0.3, "a1": -0.2, "a2": 0.25, "a3": -0.1, "b0": 0.2, "b1": 0.1, "b2": -0.3, "b3": 0.15}
	nm, err := m.MinimizeContext(ctx, "h", start, MinOptions{MaxIter: 5000})
	if err != nil {
		t.Fatal(err)
	}
	lb, err := m.MinimizeContext(ctx, "h", start, MinOptions{Optimizer: OptimizerLBFGS})
	if err != nil {
		t.Fatal(err)
	}
	if !lb.Converged {
		t.Fatalf("L-BFGS did not converge: %s", lb.Reason)
	}
	if lb.Value > nm.Value+1e-6 {
		t.Fatalf("L-BFGS %.10f worse than Nelder-Mead %.10f", lb.Value, nm.Value)
	}
	if lb.Evaluations >= nm.Evaluations {
		t.Fatalf("L-BFGS used %d evaluations, Nelder-Mead %d", lb.Evaluations, nm.Evaluations)
	}
	// The exact ground energy bounds every variational result from below.
	if e0 := isingGround(); lb.Value < e0-1e-9 {
		t.Fatalf("variational %.10f below ground %.10f", lb.Value, e0)
	}
	t.Logf("Nelder-Mead %.8f in %d evaluations; L-BFGS %.8f in %d; exact ground %.8f", nm.Value, nm.Evaluations, lb.Value, lb.Evaluations, isingGround())
}

// isingGround returns the smallest eigenvalue of the 4-qubit Hamiltonian by
// shifted power iteration on its dense matrix (independent of the simulator).
func isingGround() float64 {
	const n, d = 4, 16
	h := make([][]float64, d)
	for i := range h {
		h[i] = make([]float64, d)
	}
	for x := 0; x < d; x++ {
		for q := 0; q < n-1; q++ {
			if (x>>q&1)^(x>>(q+1)&1) == 0 {
				h[x][x] -= 1
			} else {
				h[x][x] += 1
			}
		}
		for q := 0; q < n; q++ {
			h[x^1<<q][x] -= 0.5
		}
	}
	const shift = 10.0
	v := make([]float64, d)
	for i := range v {
		v[i] = 1
	}
	lambda := 0.0
	for it := 0; it < 20000; it++ {
		w := make([]float64, d)
		for i := 0; i < d; i++ {
			w[i] = shift * v[i]
			for j := 0; j < d; j++ {
				w[i] -= h[i][j] * v[j]
			}
		}
		norm := 0.0
		for _, x := range w {
			norm += x * x
		}
		norm = math.Sqrt(norm)
		for i := range w {
			w[i] /= norm
		}
		v, lambda = w, shift-norm
	}
	return lambda
}

func TestGradientFallbackBudgetAndErrors(t *testing.T) {
	ctx := context.Background()
	// A parameter inside U has no adjoint rule here: auto falls back.
	m := loadModel(t, "PARAM w\nobservable z = Z(0)\nU w 0 0 0\nMEASURE\n")
	res, err := m.MinimizeContext(ctx, "z", map[string]float64{"w": 0.4}, MinOptions{Optimizer: OptimizerLBFGS})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(res.Strategy, "+finite-difference") || math.Abs(res.Value+1) > 1e-6 {
		t.Fatalf("strategy %q value %.10f", res.Strategy, res.Value)
	}
	m2 := loadModel(t, isingSrc)
	res, err = m2.MinimizeContext(ctx, "h", nil, MinOptions{Optimizer: OptimizerAdam, MaxEvaluations: 7})
	if err != nil {
		t.Fatal(err)
	}
	if res.Evaluations > 7 || res.Reason != "evaluation budget" {
		t.Fatalf("budget: %d evaluations, reason %q", res.Evaluations, res.Reason)
	}
	if _, err := m2.MinimizeContext(ctx, "h", nil, MinOptions{Optimizer: "cobyla"}); err == nil {
		t.Fatal("unknown optimizer accepted")
	}
	if _, err := m2.MinimizeContext(ctx, "h", nil, MinOptions{Optimizer: OptimizerLBFGS, Gradient: "spsa"}); err == nil {
		t.Fatal("spsa gradient accepted for optimisation")
	}
}
