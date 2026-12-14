// Copyright 2026 Magnobit, Inc. All rights reserved.

package analysis

import (
	"context"
	"fmt"
	"math"
)

// Optimizers accepted by MinOptions.Optimizer.
const (
	OptimizerNelderMead      = "nelder-mead"
	OptimizerLBFGS           = "lbfgs"
	OptimizerAdam            = "adam"
	OptimizerGradientDescent = "gradient-descent"
)

// Optimizers lists the accepted optimizer names.
func Optimizers() []string {
	return []string{OptimizerNelderMead, OptimizerLBFGS, OptimizerAdam, OptimizerGradientDescent}
}

// minimizeGradient runs a gradient-based optimizer on the exact local
// expectation. Gradients come from opt.Gradient ("auto" picks reverse-adjoint
// when every parameter sits on supported rotations, else finite difference).
func (m *Model) minimizeGradient(ctx context.Context, name string, start map[string]float64, opt MinOptions) (*MinResult, error) {
	if m.observable(name) == nil {
		return nil, fmt.Errorf("minimize: unknown observable %q", name)
	}
	names := m.Params()
	if len(names) == 0 {
		return nil, fmt.Errorf("minimize: circuit has no PARAM to optimise")
	}
	for key, value := range start {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, fmt.Errorf("minimize: non-finite initial value for %s", key)
		}
	}
	if opt.MaxIter <= 0 {
		opt.MaxIter = 400
	}
	if opt.Tol <= 0 {
		opt.Tol = 1e-9
	}
	gradTol := opt.GradTol
	if gradTol <= 0 {
		gradTol = 1e-7
	}
	if opt.MaxEvaluations < 0 {
		return nil, fmt.Errorf("minimize: evaluation budget must be nonnegative")
	}
	method := opt.Gradient
	if method == "" || method == "auto" {
		method = "finite-difference"
		if _, err := rotationSet(m, names); err == nil {
			method = "reverse-adjoint"
		}
	}
	switch method {
	case "finite-difference", "parameter-shift", "adjoint", "reverse-adjoint":
	default:
		return nil, fmt.Errorf("minimize: gradient method %q is not supported for optimisation (use auto, finite-difference, parameter-shift, adjoint or reverse-adjoint)", method)
	}

	x := make([]float64, len(names))
	for i, n := range names {
		if v, ok := start[n]; ok {
			x[i] = v
		} else {
			x[i] = 0.1
		}
	}
	evals := 0
	exhausted := false
	toMap := func(x []float64) map[string]float64 {
		p := make(map[string]float64, len(names))
		for i, n := range names {
			p[n] = x[i]
		}
		return p
	}
	budget := func(cost int) bool {
		if opt.MaxEvaluations > 0 && evals+cost > opt.MaxEvaluations {
			exhausted = true
			return false
		}
		evals += cost
		return true
	}
	value := func(x []float64) (float64, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		v, err := m.ExpectationContext(ctx, name, toMap(x))
		if err == nil && (math.IsNaN(v) || math.IsInf(v, 0)) {
			err = fmt.Errorf("minimize: non-finite objective")
		}
		return v, err
	}
	gradient := func(x []float64) ([]float64, int, error) {
		res, err := m.DifferentiateContext(ctx, method, name, toMap(x), names, 0)
		if err != nil {
			return nil, 0, err
		}
		g := make([]float64, len(names))
		for i, n := range names {
			g[i] = res.Gradient[n]
		}
		return g, res.Evaluations, nil
	}

	if !budget(1) {
		return nil, fmt.Errorf("minimize: evaluation budget too small")
	}
	fx, err := value(x)
	if err != nil {
		return nil, err
	}
	initial := fx
	g, cost, err := gradient(x)
	if err != nil {
		return nil, err
	}
	evals += cost
	hist := []float64{fx}
	iters := 0
	converged := false
	reason := "iteration cap"

	// L-BFGS memory.
	const mem = 10
	var sList, yList [][]float64
	var rhoList []float64
	// Adam state.
	mt := make([]float64, len(x))
	vt := make([]float64, len(x))
	lr := opt.LearningRate

loop:
	for ; iters < opt.MaxIter; iters++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if infNorm(g) < gradTol {
			converged, reason = true, "gradient tolerance"
			break loop
		}
		var next []float64
		var fnext float64
		switch opt.Optimizer {
		case OptimizerLBFGS:
			d := lbfgsDirection(g, sList, yList, rhoList)
			if dot(d, g) >= 0 { // not a descent direction: reset memory
				sList, yList, rhoList = nil, nil, nil
				d = scale(-1, g)
			}
			// Backtracking Armijo line search.
			step := 1.0
			if len(sList) == 0 {
				step = math.Min(1, 1/math.Max(infNorm(g), 1e-12))
			}
			ok := false
			for ls := 0; ls < 30; ls++ {
				cand := axpy(step, d, x)
				if !budget(1) {
					break
				}
				fc, err := value(cand)
				if err != nil {
					return nil, err
				}
				if fc <= fx+1e-4*step*dot(g, d) {
					next, fnext, ok = cand, fc, true
					break
				}
				step /= 2
			}
			if !ok {
				if exhausted {
					reason = "evaluation budget"
				} else {
					converged, reason = true, "line search made no progress"
				}
				break loop
			}
		case OptimizerAdam:
			if lr <= 0 {
				lr = 0.05
			}
			const b1, b2, eps = 0.9, 0.999, 1e-8
			next = make([]float64, len(x))
			t := float64(iters + 1)
			for i := range x {
				mt[i] = b1*mt[i] + (1-b1)*g[i]
				vt[i] = b2*vt[i] + (1-b2)*g[i]*g[i]
				mh := mt[i] / (1 - math.Pow(b1, t))
				vh := vt[i] / (1 - math.Pow(b2, t))
				next[i] = x[i] - lr*mh/(math.Sqrt(vh)+eps)
			}
			if !budget(1) {
				break
			}
			if fnext, err = value(next); err != nil {
				return nil, err
			}
		case OptimizerGradientDescent:
			if lr <= 0 {
				lr = 0.1
			}
			next = axpy(-lr, g, x)
			if !budget(1) {
				break
			}
			if fnext, err = value(next); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("minimize: unknown optimizer %q (use %v)", opt.Optimizer, Optimizers())
		}
		if exhausted {
			reason = "evaluation budget"
			break loop
		}
		gnext, cost, err := gradient(next)
		if err != nil {
			return nil, err
		}
		if opt.MaxEvaluations > 0 && evals+cost > opt.MaxEvaluations {
			// Accept the point but stop: the next gradient is over budget.
			x, fx = next, fnext
			hist = append(hist, fx)
			exhausted, reason = true, "evaluation budget"
			iters++
			break loop
		}
		evals += cost
		if opt.Optimizer == OptimizerLBFGS {
			s := sub(next, x)
			y := sub(gnext, g)
			if sy := dot(s, y); sy > 1e-12 {
				sList, yList, rhoList = append(sList, s), append(yList, y), append(rhoList, 1/sy)
				if len(sList) > mem {
					sList, yList, rhoList = sList[1:], yList[1:], rhoList[1:]
				}
			}
		}
		change := math.Abs(fnext - fx)
		x, fx, g = next, fnext, gnext
		hist = append(hist, fx)
		if opt.Optimizer == OptimizerLBFGS && change < opt.Tol {
			converged, reason = true, "tolerance"
			iters++
			break loop
		}
	}
	return &MinResult{
		Params: toMap(x), Value: fx, Evaluations: evals, Iterations: iters,
		Converged: converged, Strategy: opt.Optimizer + "+" + method, Backend: Backend,
		InitialValue: initial, History: hist, Reason: reason,
	}, nil
}

// rotationSet checks that every parameter is eligible for the adjoint rules.
func rotationSet(m *Model, names []string) (map[int]bool, error) {
	out := map[int]bool{}
	for _, n := range names {
		idx, err := rotationIndexes(m.prog, n)
		if err != nil {
			return nil, err
		}
		for _, i := range idx {
			out[i] = true
		}
	}
	return out, nil
}

// lbfgsDirection is the two-loop recursion: d = -H g.
func lbfgsDirection(g []float64, s, y [][]float64, rho []float64) []float64 {
	q := append([]float64(nil), g...)
	alpha := make([]float64, len(s))
	for i := len(s) - 1; i >= 0; i-- {
		alpha[i] = rho[i] * dot(s[i], q)
		q = axpy(-alpha[i], y[i], q)
	}
	if k := len(s) - 1; k >= 0 {
		q = scale(dot(s[k], y[k])/dot(y[k], y[k]), q)
	}
	for i := range s {
		beta := rho[i] * dot(y[i], q)
		q = axpy(alpha[i]-beta, s[i], q)
	}
	return scale(-1, q)
}

func dot(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func axpy(a float64, x, y []float64) []float64 {
	out := make([]float64, len(y))
	for i := range y {
		out[i] = a*x[i] + y[i]
	}
	return out
}

func scale(a float64, x []float64) []float64 {
	out := make([]float64, len(x))
	for i := range x {
		out[i] = a * x[i]
	}
	return out
}

func sub(a, b []float64) []float64 {
	out := make([]float64, len(a))
	for i := range a {
		out[i] = a[i] - b[i]
	}
	return out
}

func infNorm(x []float64) float64 {
	m := 0.0
	for _, v := range x {
		m = math.Max(m, math.Abs(v))
	}
	return m
}
