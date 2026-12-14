// Copyright 2026 Magnobit, Inc. All rights reserved.

// Package sdk is the public Go API for Quell.
//
// Parse Quell source (or build a circuit with NewCircuit), then sample it on
// a local engine, compute exact expectation values, gradients and
// variational minima, or compile it to another framework's format.
// Everything runs in-process on the CPU; no Python, network or external
// program is needed.
//
//	p, err := sdk.Parse("H 0\nCNOT 0 1\nMEASURE\n")
//	res, err := p.Sample(ctx, sdk.RunOptions{Shots: 1000, Seed: 7})
//	fmt.Println(res.Counts) // map[00:~500 11:~500]
package sdk

import (
	"context"
	"fmt"
	"math"
	"os"
	"slices"
	"sort"

	"github.com/magnobit/quell/analysis"
	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/portable"
)

// Engine names a local simulation engine.
type Engine string

const (
	// StateVector is the default: exact amplitudes, noise as trajectories, up to 24 qubits.
	StateVector Engine = "local-statevector"
	// DensityMatrix is exact with Kraus noise and mid-circuit branching, up to 12 qubits.
	DensityMatrix Engine = "density-matrix"
	// TensorNetwork is a matrix product state for low-entanglement circuits, up to 256 qubits.
	TensorNetwork Engine = "tensor-network"
	// Stabilizer simulates Clifford circuits.
	Stabilizer Engine = "stabilizer"
)

// Engines lists the engines in this build.
func Engines() []Engine { return []Engine{StateVector, DensityMatrix, TensorNetwork, Stabilizer} }

// Program is a parsed and checked Quell program.
type Program struct {
	source string
	circ   *parser.Circuit
	prog   *ir.Program
	model  *analysis.Model // lazily built for exact analysis
}

// Parse parses and checks Quell source.
func Parse(source string) (*Program, error) {
	c, err := parser.Parse(source)
	if err != nil {
		return nil, err
	}
	if err := check.Fail(c); err != nil {
		return nil, err
	}
	return &Program{source: source, circ: c, prog: ir.Lower(c)}, nil
}

// Load reads and parses a .quell file. Files that use `import` need the
// quell CLI, which resolves paths relative to the file.
func Load(path string) (*Program, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(string(raw))
}

// Source returns the program text.
func (p *Program) Source() string { return p.source }

// NumQubits is the register width.
func (p *Program) NumQubits() int { return max(1, p.prog.NumQubits) }

// Params lists unbound symbolic parameters, sorted.
func (p *Program) Params() []string {
	out := ir.UnboundParams(p.prog)
	sort.Strings(out)
	return out
}

// Observables lists declared observable names in source order.
func (p *Program) Observables() []string {
	out := make([]string, 0, len(p.circ.Observables))
	for _, o := range p.circ.Observables {
		out = append(out, o.Name)
	}
	return out
}

// Warnings are non-fatal diagnostics from the parser.
func (p *Program) Warnings() []string { return append([]string(nil), p.circ.Warnings...) }

// RunOptions configures Sample.
type RunOptions struct {
	Shots  int    // default 1000
	Seed   int64  // 0 picks a random seed, reported in the result
	Engine Engine // default StateVector
	// Params binds symbolic parameters.
	Params map[string]float64
	// Observables also computes these named expectation values.
	Observables []string
	// Sampling picks the state-vector sampler: "" (auto), "linear", "cdf",
	// or "batched-trajectories" for fast noisy sampling with Pauli noise.
	Sampling string
}

// Result is the outcome of Sample.
type Result struct {
	Counts        map[string]int     // bitstrings with qubit 0 rightmost
	Probabilities []float64          // exact distribution when the engine provides it
	Expectations  map[string]float64 // requested observables
	Engine        string
	Method        string // execution method, e.g. statevector-batched-trajectories
	Seed          int64
	SeedGenerated bool
}

// MostLikely returns the bitstring with the highest count.
func (r *Result) MostLikely() string {
	best, n := "", -1
	for k, v := range r.Counts {
		if v > n || (v == n && k < best) {
			best, n = k, v
		}
	}
	return best
}

// Sample runs the program and returns measurement counts.
func (p *Program) Sample(ctx context.Context, opt RunOptions) (*Result, error) {
	if opt.Shots == 0 {
		opt.Shots = 1000
	}
	if opt.Engine == "" {
		opt.Engine = StateVector
	}
	if !slices.Contains(Engines(), opt.Engine) {
		return nil, fmt.Errorf("sdk: unknown engine %q (use one of %v)", opt.Engine, Engines())
	}
	device := "local-statevector"
	if opt.Engine == TensorNetwork {
		device = "local-tensor-network"
	}
	target := portable.Target{
		Engine: string(opt.Engine), Device: device, Shots: opt.Shots, Seed: opt.Seed,
		Parameters: opt.Params, Observables: opt.Observables, SamplingStrategy: opt.Sampling,
	}
	exec, err := portable.Run(ctx, p.source, target)
	if err != nil {
		return nil, err
	}
	return &Result{
		Counts: exec.Counts, Probabilities: exec.Probabilities, Expectations: exec.Expectations,
		Engine: exec.ActualEngine, Method: exec.ExecutionMethod, Seed: exec.Seed, SeedGenerated: exec.SeedGenerated,
	}, nil
}

func (p *Program) analysisModel() (*analysis.Model, error) {
	if p.model == nil {
		m, err := analysis.Load(p.source)
		if err != nil {
			return nil, err
		}
		p.model = m
	}
	return p.model, nil
}

// Observe returns the exact expectation value of a named observable.
// With Engine DensityMatrix the value includes the program's NOISE channels
// exactly; the default StateVector value is noiseless.
func (p *Program) Observe(ctx context.Context, observable string, params map[string]float64, engine ...Engine) (float64, error) {
	if len(engine) > 0 && engine[0] != "" && engine[0] != StateVector {
		res, err := p.Sample(ctx, RunOptions{Shots: 1, Seed: 1, Engine: engine[0], Params: params, Observables: []string{observable}})
		if err != nil {
			return 0, err
		}
		v, ok := res.Expectations[observable]
		if !ok {
			return 0, fmt.Errorf("sdk: engine %s returned no value for %q", engine[0], observable)
		}
		return v, nil
	}
	m, err := p.analysisModel()
	if err != nil {
		return 0, err
	}
	return m.ExpectationContext(ctx, observable, params)
}

// Gradient returns d<observable>/d(param) for every parameter (or wrt).
// Method is auto, finite-difference, parameter-shift, adjoint,
// reverse-adjoint or spsa; empty means auto.
func (p *Program) Gradient(ctx context.Context, observable string, params map[string]float64, method string, wrt ...string) (map[string]float64, error) {
	m, err := p.analysisModel()
	if err != nil {
		return nil, err
	}
	res, err := m.DifferentiateContext(ctx, method, observable, params, wrt, 1)
	if err != nil {
		return nil, err
	}
	return res.Gradient, nil
}

// MinimizeOptions configures Minimize.
type MinimizeOptions struct {
	Optimizer      string  // nelder-mead (default), lbfgs, adam, gradient-descent
	Gradient       string  // for gradient optimizers: auto (default), finite-difference, parameter-shift, adjoint, reverse-adjoint
	MaxIterations  int     // default 400
	MaxEvaluations int     // 0 means no separate limit
	LearningRate   float64 // adam and gradient-descent
}

// MinimizeResult is the outcome of Minimize.
type MinimizeResult struct {
	Value       float64
	Params      map[string]float64
	Evaluations int
	Iterations  int
	Converged   bool
	Reason      string
	History     []float64
}

// Minimize finds parameters that minimise an observable (VQE-style), starting
// from start (missing parameters start at 0.1).
func (p *Program) Minimize(ctx context.Context, observable string, start map[string]float64, opt MinimizeOptions) (*MinimizeResult, error) {
	m, err := p.analysisModel()
	if err != nil {
		return nil, err
	}
	res, err := m.MinimizeContext(ctx, observable, start, analysis.MinOptions{
		Optimizer: opt.Optimizer, Gradient: opt.Gradient, MaxIter: opt.MaxIterations,
		MaxEvaluations: opt.MaxEvaluations, LearningRate: opt.LearningRate,
	})
	if err != nil {
		return nil, err
	}
	return &MinimizeResult{Value: res.Value, Params: res.Params, Evaluations: res.Evaluations, Iterations: res.Iterations, Converged: res.Converged, Reason: res.Reason, History: res.History}, nil
}

// State returns the exact state vector (index bit q = qubit q) before
// measurement, with params bound.
func (p *Program) State(ctx context.Context, params map[string]float64) ([]complex128, error) {
	m, err := p.analysisModel()
	if err != nil {
		return nil, err
	}
	sv, err := m.StateContext(ctx, params)
	if err != nil {
		return nil, err
	}
	return sv.Amplitudes(), nil
}

// Probabilities returns |amplitude|^2 for every basis state (noiseless).
func (p *Program) Probabilities(ctx context.Context, params map[string]float64) ([]float64, error) {
	amp, err := p.State(ctx, params)
	if err != nil {
		return nil, err
	}
	out := make([]float64, len(amp))
	for i, a := range amp {
		out[i] = real(a)*real(a) + imag(a)*imag(a)
	}
	return out, nil
}

// Targets lists compile targets.
func Targets() []string {
	out := make([]string, 0, len(compile.Targets))
	for _, t := range compile.Targets {
		out = append(out, string(t))
	}
	return out
}

// Compile translates the program to another framework (see Targets), for
// example "openqasm" or "qiskit".
func (p *Program) Compile(target string) (string, error) {
	for _, t := range compile.Targets {
		if string(t) == target {
			return compile.Compile(p.source, t)
		}
	}
	return "", fmt.Errorf("sdk: unknown target %q (use one of %v)", target, Targets())
}

// TotalVariation is half the L1 distance between two count histograms,
// normalised by their shot totals: 0 means identical distributions.
func TotalVariation(a, b map[string]int) float64 {
	na, nb := 0, 0
	for _, v := range a {
		na += v
	}
	for _, v := range b {
		nb += v
	}
	if na == 0 || nb == 0 {
		return math.NaN()
	}
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	d := 0.0
	for k := range keys {
		d += math.Abs(float64(a[k])/float64(na) - float64(b[k])/float64(nb))
	}
	return d / 2
}
