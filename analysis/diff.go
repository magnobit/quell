// Copyright 2026 Magnobit, Inc. All rights reserved.

package analysis

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"time"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/simulate"
)

// DiffResult is one gradient evaluation. Method is the rule that ran.
type DiffResult struct {
	DurationNS    int64              `json:"duration_ns"`
	Method        string             `json:"method"`
	Gradient      map[string]float64 `json:"gradient"`
	Evaluations   int                `json:"evaluations"`
	Seed          int64              `json:"seed,omitempty"`
	SeedGenerated bool               `json:"seed_generated,omitempty"`
	Note          string             `json:"note,omitempty"`
}

// Differentiate selects a gradient rule. auto uses parameter-shift when
// every requested parameter sits on one RX, RY, or RZ, and finite difference
// otherwise. The returned Method is the rule that ran.
func (m *Model) Differentiate(method, observable string, params map[string]float64, wrt []string, seed int64) (*DiffResult, error) {
	return m.DifferentiateContext(context.Background(), method, observable, params, wrt, seed)
}

func (m *Model) DifferentiateContext(ctx context.Context, method, observable string, params map[string]float64, wrt []string, seed int64) (*DiffResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	start := time.Now()
	result, err := m.differentiate(ctx, method, observable, params, wrt, seed)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if result != nil {
		result.DurationNS = time.Since(start).Nanoseconds()
	}
	return result, err
}

func (m *Model) differentiate(ctx context.Context, method, observable string, params map[string]float64, wrt []string, seed int64) (*DiffResult, error) {
	if m == nil {
		return nil, fmt.Errorf("gradient: nil circuit")
	}
	if len(wrt) == 0 {
		wrt = m.Params()
	}
	switch method {
	case "", "auto":
		if m.shiftEligible(wrt) == nil {
			return m.DifferentiateContext(ctx, "parameter-shift", observable, params, wrt, seed)
		}
		res, err := m.DifferentiateContext(ctx, "finite-difference", observable, params, wrt, seed)
		if err != nil {
			return nil, err
		}
		res.Method = "finite-difference"
		res.Note = "auto selected finite-difference because parameter-shift does not apply to every requested parameter"
		return res, nil
	case "finite-difference":
		g, err := m.gradientContext(ctx, observable, params, wrt)
		if err != nil {
			return nil, err
		}
		return &DiffResult{Method: "finite-difference", Gradient: g, Evaluations: 2 * len(wrt), Note: "central difference on the exact local expectation"}, nil
	case "parameter-shift":
		return m.parameterShift(ctx, observable, params, wrt)
	case "reverse-adjoint":
		return m.reverseAdjoint(ctx, observable, params, wrt)
	case "adjoint":
		return m.adjoint(ctx, observable, params, wrt)
	case "spsa":
		return m.spsa(ctx, observable, params, wrt, seed, 1)
	default:
		return nil, fmt.Errorf("gradient: unknown method %q", method)
	}
}

func (m *Model) parameterShift(ctx context.Context, observable string, params map[string]float64, wrt []string) (*DiffResult, error) {
	if err := m.shiftEligible(wrt); err != nil {
		return nil, err
	}
	grad := map[string]float64{}
	evals := 0
	const shift = math.Pi / 2
	for _, name := range wrt {
		idxs, err := rotationIndexes(m.prog, name)
		if err != nil {
			return nil, err
		}
		sum := 0.0
		for _, idx := range idxs {
			a, err := m.expectShift(ctx, observable, params, idx, shift)
			if err != nil {
				return nil, err
			}
			b, err := m.expectShift(ctx, observable, params, idx, -shift)
			if err != nil {
				return nil, err
			}
			scale := occurrenceScale(m.prog.Ops[idx], name)
			sum += scale * (a - b) / 2
			evals += 2
			switch m.prog.Ops[idx].Kind {
			case ir.OpCRX, ir.OpCRY, ir.OpCRZ:
				// The generator gaps are 1 and 1/2. The second pair
				// leaves frequency 1 unchanged and corrects frequency 1/2.
				plus, err := m.expectShift(ctx, observable, params, idx, math.Pi)
				if err != nil {
					return nil, err
				}
				minus, err := m.expectShift(ctx, observable, params, idx, -math.Pi)
				if err != nil {
					return nil, err
				}
				sum += scale * (1 - math.Sqrt2) * (plus - minus) / 4
				evals += 2
			}
		}
		grad[name] = sum
	}
	return &DiffResult{Method: "parameter-shift", Gradient: grad, Evaluations: evals, Note: "two expectation evaluations per ordinary rotation and four per controlled rotation"}, nil
}

func (m *Model) expectShift(ctx context.Context, observable string, params map[string]float64, index int, delta float64) (float64, error) {
	prog, err := shiftOccurrence(m.prog, params, index, delta)
	if err != nil {
		return 0, err
	}
	sv, err := simulate.EvolveUnitaryContext(ctx, prog)
	if err != nil {
		return 0, err
	}
	return simulate.ExpectationFromStateContext(ctx, sv, m.circ, observable)
}

func shiftOccurrence(p *ir.Program, params map[string]float64, index int, delta float64) (*ir.Program, error) {
	bound, err := ir.Bind(p, params)
	if err != nil {
		return nil, err
	}
	if index < 0 || index >= len(bound.Ops) || len(bound.Ops[index].Args) == 0 {
		return nil, fmt.Errorf("parameter-shift: occurrence %d has no angle", index)
	}
	op := bound.Ops[index]
	op.Args = append([]float64(nil), op.Args...)
	op.Args[0] += delta
	bound.Ops[index] = op
	return bound, nil
}

func (m *Model) adjoint(ctx context.Context, observable string, params map[string]float64, wrt []string) (*DiffResult, error) {
	if err := m.shiftEligible(wrt); err != nil {
		return nil, fmt.Errorf("adjoint: %w", err)
	}
	bound, err := m.bound(params)
	if err != nil {
		return nil, err
	}
	obs := m.observable(observable)
	if obs == nil {
		return nil, fmt.Errorf("adjoint: unknown observable %q", observable)
	}
	grad := map[string]float64{}
	evals := 0
	for _, name := range wrt {
		idxs, err := rotationIndexes(m.prog, name)
		if err != nil {
			return nil, err
		}
		sum := 0.0
		for _, idx := range idxs {
			v, err := simulate.AdjointAtContext(ctx, bound, obs, idx)
			if err != nil {
				return nil, err
			}
			sum += occurrenceScale(m.prog.Ops[idx], name) * v
			evals++
		}
		grad[name] = sum
	}
	return &DiffResult{Method: "adjoint", Gradient: grad, Evaluations: evals, Note: "exact statevector generator derivative per rotation occurrence, including controlled rotations"}, nil
}

// SPSA estimates one simultaneous perturbation. Iterations is the number of
// gradient steps recorded; the returned gradient is the last estimate.
func (m *Model) SPSA(observable string, params map[string]float64, wrt []string, opt SPSAOptions) (*SPSAResult, error) {
	return m.runSPSA(context.Background(), observable, params, wrt, opt, true)
}

func (m *Model) runSPSA(ctx context.Context, observable string, params map[string]float64, wrt []string, opt SPSAOptions, trackObjective bool) (*SPSAResult, error) {
	if len(wrt) == 0 {
		wrt = m.Params()
	}
	if opt.Iterations <= 0 {
		opt.Iterations = 4
	}
	if opt.Iterations > 50 {
		return nil, fmt.Errorf("spsa: iteration budget %d exceeds the local cap of 50", opt.Iterations)
	}
	if opt.A <= 0 {
		opt.A = 0.2
	}
	if opt.C <= 0 {
		opt.C = 0.1
	}
	if opt.Alpha <= 0 {
		opt.Alpha = 0.602
	}
	if opt.Gamma <= 0 {
		opt.Gamma = 0.101
	}
	seed, generated := opt.Seed, false
	if seed == 0 {
		seed = rand.Int63()
		if seed == 0 {
			seed = 1
		}
		generated = true
	}
	rng := rand.New(rand.NewSource(seed))
	point := cloneParams(params)
	for _, name := range wrt {
		if _, ok := point[name]; !ok {
			point[name] = 0.1
		}
	}
	res := &SPSAResult{Method: "spsa", Seed: seed, SeedGenerated: generated, Params: cloneParams(point)}
	for k := 1; k <= opt.Iterations; k++ {
		ck := opt.C / math.Pow(float64(k), opt.Gamma)
		ak := opt.A / math.Pow(float64(k), opt.Alpha)
		delta := map[string]float64{}
		plus := cloneParams(point)
		minus := cloneParams(point)
		for _, name := range wrt {
			sign := 1.0
			if rng.Intn(2) == 0 {
				sign = -1
			}
			delta[name] = sign
			plus[name] = point[name] + ck*sign
			minus[name] = point[name] - ck*sign
		}
		fp, err := m.ExpectationContext(ctx, observable, plus)
		if err != nil {
			return nil, err
		}
		fm, err := m.ExpectationContext(ctx, observable, minus)
		if err != nil {
			return nil, err
		}
		res.Evaluations += 2
		grad := map[string]float64{}
		for _, name := range wrt {
			grad[name] = (fp - fm) / (2 * ck * delta[name])
			point[name] -= ak * grad[name]
		}
		if trackObjective {
			value, err := m.ExpectationContext(ctx, observable, point)
			if err != nil {
				return nil, err
			}
			res.History = append(res.History, value)
			res.Evaluations++
			res.Value = value
		}
		res.Gradient = grad
	}
	res.Params = point
	return res, nil
}

func (m *Model) spsa(ctx context.Context, observable string, params map[string]float64, wrt []string, seed int64, iterations int) (*DiffResult, error) {
	run, err := m.runSPSA(ctx, observable, params, wrt, SPSAOptions{Iterations: iterations, Seed: seed}, false)
	if err != nil {
		return nil, err
	}
	return &DiffResult{Method: run.Method, Gradient: run.Gradient, Evaluations: run.Evaluations, Seed: run.Seed, SeedGenerated: run.SeedGenerated, Note: "simultaneous perturbation stochastic approximation; this is an estimate, not an exact derivative"}, nil
}

// SPSAOptions controls one SPSA run.
type SPSAOptions struct {
	Iterations int
	Seed       int64
	A, C       float64
	Alpha      float64
	Gamma      float64
}

// SPSAResult keeps the last point, the last gradient estimate, and the
// objective values that were measured.
type SPSAResult struct {
	Method        string             `json:"method"`
	Params        map[string]float64 `json:"params"`
	Gradient      map[string]float64 `json:"gradient"`
	Value         float64            `json:"value"`
	History       []float64          `json:"history"`
	Evaluations   int                `json:"evaluations"`
	Seed          int64              `json:"seed"`
	SeedGenerated bool               `json:"seed_generated"`
}

func (m *Model) shiftEligible(wrt []string) error {
	for _, name := range wrt {
		if _, err := rotationIndexes(m.prog, name); err != nil {
			return err
		}
	}
	return nil
}

func rotationIndexes(p *ir.Program, name string) ([]int, error) {
	if p == nil {
		return nil, fmt.Errorf("parameter-shift: nil program")
	}
	var found []int
	for i, op := range p.Ops {
		uses := false
		for _, arg := range op.ArgNames {
			if arg == name {
				uses = true
				continue
			}
			for _, dep := range ir.ArgParamNames(arg) {
				if dep == name {
					// The shift rule below assumes the angle is exactly the
					// parameter; an expression like theta/2 needs the chain rule.
					return nil, fmt.Errorf("parameter-shift: %s appears inside the expression %q on %s; only a bare parameter angle is supported", name, arg, op.Kind)
				}
			}
		}
		if !uses {
			continue
		}
		switch op.Kind {
		case ir.OpRX, ir.OpRY, ir.OpRZ, ir.OpCRX, ir.OpCRY, ir.OpCRZ:
			found = append(found, i)
		default:
			return nil, fmt.Errorf("parameter-shift: %s on %s has no shift rule implemented", name, op.Kind)
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("parameter-shift: %s is not a PARAM of this circuit", name)
	}
	return found, nil
}

func (m *Model) observable(name string) *parser.ObservableDecl {
	for i := range m.circ.Observables {
		if m.circ.Observables[i].Name == name {
			return &m.circ.Observables[i]
		}
	}
	return nil
}

// QAOAMaxCutSource is a depth-1 MaxCut QAOA circuit for a small undirected graph.
// The cost layer is CNOT, RZ(gamma), CNOT on each edge. The mixer is RX(beta).
func QAOAMaxCutSource(n int, edges [][2]int) (string, error) {
	return QAOAMaxCutDepthSource(n, edges, 1)
}

// QAOAMaxCutDepthSource builds bounded independent mixer and cost layers.
func QAOAMaxCutDepthSource(n int, edges [][2]int, depth int) (string, error) {
	if depth < 1 || depth > 4 {
		return "", fmt.Errorf("qaoa: depth must be in 1..4")
	}
	if n < 2 || n > 8 {
		return "", fmt.Errorf("qaoa: qubit count %d is outside the local example range 2..8", n)
	}
	var src string
	names := func(layer int) (string, string) {
		if depth == 1 {
			return "gamma", "beta"
		}
		return fmt.Sprintf("gamma%d", layer), fmt.Sprintf("beta%d", layer)
	}
	for layer := range depth {
		g, b := names(layer)
		src += fmt.Sprintf("PARAM %s : angle\nPARAM %s : angle\n", g, b)
	}
	src += "observable cost = "
	seen := map[[2]int]bool{}

	for i, e := range edges {
		if e[0] < 0 || e[1] < 0 || e[0] >= n || e[1] >= n || e[0] == e[1] {
			return "", fmt.Errorf("qaoa: edge %v is outside 0..%d", e, n-1)
		}
		key := [2]int{min(e[0], e[1]), max(e[0], e[1])}
		if seen[key] {
			return "", fmt.Errorf("qaoa: duplicate edge %v", e)
		}
		seen[key] = true
		if i > 0 {
			src += " + "
		}
		src += fmt.Sprintf("0.5 * Z(%d) * Z(%d)", e[0], e[1])
	}
	if len(edges) == 0 {
		return "", fmt.Errorf("qaoa: graph has no edges")
	}
	src += "\n"
	for q := 0; q < n; q++ {
		src += fmt.Sprintf("H %d\n", q)
	}
	for layer := range depth {
		g, b := names(layer)
		for _, e := range edges {
			src += fmt.Sprintf("CNOT %d %d\nRZ %s %d\nCNOT %d %d\n", e[0], e[1], g, e[1], e[0], e[1])
		}
		for q := 0; q < n; q++ {
			src += fmt.Sprintf("RX %s %d\n", b, q)
		}
	}

	src += "MEASURE\n"
	return src, nil
}

func (m *Model) reverseAdjoint(ctx context.Context, observable string, params map[string]float64, wrt []string) (*DiffResult, error) {
	p, err := m.bound(params)
	if err != nil {
		return nil, err
	}
	indices := make(map[string][]int, len(wrt))
	selected := map[int]bool{}
	for _, name := range wrt {
		set, err := rotationIndexes(m.prog, name)
		if err != nil {
			return nil, err
		}
		indices[name] = set
		for _, i := range set {
			selected[i] = true
		}
	}
	values, err := simulate.ReverseAdjointContext(ctx, p, m.observable(observable), selected)
	if err != nil {
		return nil, err
	}
	out := make(map[string]float64, len(indices))
	for name, set := range indices {
		for _, i := range set {
			out[name] += occurrenceScale(m.prog.Ops[i], name) * values[i]
		}
	}
	return &DiffResult{Method: "reverse-adjoint", Gradient: out, Evaluations: 1, Note: "one forward evolution and one joint reverse sweep"}, nil
}

// occurrenceScale is d(angle)/d(param) for a rotation whose angle is
// scale*param + shift (chain rule for angle expressions).
func occurrenceScale(op ir.Op, name string) float64 {
	for j, n := range op.ArgNames {
		if n == name {
			return op.ArgScaleAt(j)
		}
	}
	return 1
}
