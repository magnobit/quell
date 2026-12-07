// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk_test

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/magnobit/quell/sdk"
)

var ctx = context.Background()

func TestParseAndSampleOnEveryEngine(t *testing.T) {
	p, err := sdk.Parse("H 0\nCNOT 0 1\nMEASURE\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.NumQubits() != 2 {
		t.Fatalf("qubits %d", p.NumQubits())
	}
	for _, e := range sdk.Engines() {
		res, err := p.Sample(ctx, sdk.RunOptions{Shots: 2000, Seed: 7, Engine: e})
		if err != nil {
			t.Fatalf("%s: %v", e, err)
		}
		if res.Counts["00"]+res.Counts["11"] != 2000 || res.Counts["00"] < 850 || res.Counts["11"] < 850 {
			t.Fatalf("%s: counts %v", e, res.Counts)
		}
		if res.Engine != string(e) || res.Seed != 7 {
			t.Fatalf("%s: engine %q seed %d", e, res.Engine, res.Seed)
		}
	}
	if _, err := p.Sample(ctx, sdk.RunOptions{Engine: "gpu"}); err == nil {
		t.Fatal("unknown engine accepted")
	}
}

func TestBuilderMatchesSource(t *testing.T) {
	c := sdk.NewCircuit(3).H(0).CNOT(0, 1).CNOT(1, 2).MeasureAll()
	p, err := c.Program()
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.Sample(ctx, sdk.RunOptions{Shots: 500, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.Counts["000"]+res.Counts["111"] != 500 {
		t.Fatalf("GHZ counts %v", res.Counts)
	}
	// Errors surface at Program(), not as panics.
	if _, err := sdk.NewCircuit(2).H(5).Program(); err == nil {
		t.Fatal("out-of-range qubit accepted")
	}
	if _, err := sdk.NewCircuit(2).CNOT(1, 1).Program(); err == nil {
		t.Fatal("duplicate qubit accepted")
	}
	if _, err := sdk.NewCircuit(2).RX("1bad", 0).Program(); err == nil {
		t.Fatal("bad parameter name accepted")
	}
}

func TestObserveGradientMinimize(t *testing.T) {
	c := sdk.NewCircuit(2).
		Observable("h", "-1.05 * Z(0) + 0.39 * Z(1) + 0.18 * X(0) * X(1)").
		X(0).RY("theta", 1).CNOT(1, 0).MeasureAll()
	p, err := c.Program()
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Params(); len(got) != 1 || got[0] != "theta" {
		t.Fatalf("params %v", got)
	}
	e, err := p.Observe(ctx, "h", map[string]float64{"theta": 0.7})
	if err != nil {
		t.Fatal(err)
	}
	g, err := p.Gradient(ctx, "h", map[string]float64{"theta": 0.7}, "reverse-adjoint")
	if err != nil {
		t.Fatal(err)
	}
	h := 1e-6
	ep, _ := p.Observe(ctx, "h", map[string]float64{"theta": 0.7 + h})
	em, _ := p.Observe(ctx, "h", map[string]float64{"theta": 0.7 - h})
	if math.Abs(g["theta"]-(ep-em)/(2*h)) > 1e-6 {
		t.Fatalf("gradient %.10f vs finite difference %.10f", g["theta"], (ep-em)/(2*h))
	}
	nm, err := p.Minimize(ctx, "h", nil, sdk.MinimizeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	lb, err := p.Minimize(ctx, "h", nil, sdk.MinimizeOptions{Optimizer: "lbfgs"})
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(nm.Value-lb.Value) > 1e-6 || lb.Value > e {
		t.Fatalf("nelder-mead %.10f lbfgs %.10f start %.10f", nm.Value, lb.Value, e)
	}
}

func TestNoisyObserveOnDensityMatrix(t *testing.T) {
	p, err := sdk.NewCircuit(1).Observable("z", "Z(0)").Noise("depolarizing", 0.3).X(0).MeasureAll().Program()
	if err != nil {
		t.Fatal(err)
	}
	ideal, err := p.Observe(ctx, "z", nil)
	if err != nil {
		t.Fatal(err)
	}
	noisy, err := p.Observe(ctx, "z", nil, sdk.DensityMatrix)
	if err != nil {
		t.Fatal(err)
	}
	// After X then depolarizing p: <Z> = -(1 - 4p/3).
	if math.Abs(ideal+1) > 1e-12 || math.Abs(noisy+(1-0.4)) > 1e-12 {
		t.Fatalf("ideal %.12f noisy %.12f", ideal, noisy)
	}
}

func TestStateCompileAndControlFlow(t *testing.T) {
	p, err := sdk.NewCircuit(1).H(0).Program()
	if err != nil {
		t.Fatal(err)
	}
	amp, err := p.State(ctx, nil)
	if err != nil || len(amp) != 2 || math.Abs(real(amp[0])-1/math.Sqrt2) > 1e-12 {
		t.Fatalf("state %v %v", amp, err)
	}
	q, err := sdk.Parse("H 0\nCNOT 0 1\nMEASURE\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range sdk.Targets() {
		out, err := q.Compile(target)
		if err != nil || strings.TrimSpace(out) == "" {
			t.Fatalf("%s: %v", target, err)
		}
	}
	if _, err := q.Compile("nope"); err == nil {
		t.Fatal("unknown target accepted")
	}
	// Teleport-style feed-forward built with If.
	tp, err := sdk.NewCircuit(2).X(0).MeasureInto(0, 0).If(0, 1, func(b *sdk.Circuit) { b.X(1) }).MeasureAll().Program()
	if err != nil {
		t.Fatal(err)
	}
	res, err := tp.Sample(ctx, sdk.RunOptions{Shots: 100, Seed: 3})
	if err != nil {
		t.Fatal(err)
	}
	if res.Counts["11"] != 100 {
		t.Fatalf("feed-forward counts %v", res.Counts)
	}
}

func TestLargeTensorNetwork(t *testing.T) {
	c := sdk.NewCircuit(60).H(0)
	for q := 0; q < 59; q++ {
		c.CNOT(q, q+1)
	}
	p, err := c.Observable("ends", "Z(0) * Z(59)").MeasureAll().Program()
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.Sample(ctx, sdk.RunOptions{Shots: 200, Seed: 1, Engine: sdk.TensorNetwork, Observables: []string{"ends"}})
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(res.Expectations["ends"]-1) > 1e-12 || len(res.Counts) != 2 {
		t.Fatalf("expectation %v, %d outcomes", res.Expectations, len(res.Counts))
	}
	if sdk.TotalVariation(map[string]int{"0": 1}, map[string]int{"0": 1}) != 0 {
		t.Fatal("TV of identical histograms")
	}
}
