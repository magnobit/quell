// Copyright 2026 Magnobit, Inc. All rights reserved.

package analysis

import (
	"math"
	"testing"
)

func TestParameterShiftMatchesAnalytic(t *testing.T) {
	m := mustLoad(t, "PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\nMEASURE\n")
	theta := 0.4
	got, err := m.Differentiate("parameter-shift", "z", map[string]float64{"theta": theta}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := -math.Sin(theta)
	if math.Abs(got.Gradient["theta"]-want) > 1e-9 {
		t.Fatalf("shift %v want %v", got.Gradient["theta"], want)
	}
	adj, err := m.Differentiate("adjoint", "z", map[string]float64{"theta": theta}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(adj.Gradient["theta"]-want) > 1e-8 {
		t.Fatalf("adjoint %v want %v", adj.Gradient["theta"], want)
	}
	fd, err := m.Differentiate("finite-difference", "z", map[string]float64{"theta": theta}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(fd.Gradient["theta"]-want) > 1e-6 {
		t.Fatalf("finite difference %v", fd.Gradient["theta"])
	}
}

func TestParameterShiftSumsRepeatedAndDistinct(t *testing.T) {
	theta := 0.3
	repeated := mustLoad(t, "PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\nRY theta 0\nMEASURE\n")
	got, err := repeated.Differentiate("parameter-shift", "z", map[string]float64{"theta": theta}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := -2 * math.Sin(2*theta)
	if math.Abs(got.Gradient["theta"]-want) > 1e-8 || got.Evaluations != 4 {
		t.Fatalf("repeated shift %+v want %v", got, want)
	}
	adj, err := repeated.Differentiate("adjoint", "z", map[string]float64{"theta": theta}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(adj.Gradient["theta"]-want) > 1e-8 {
		t.Fatalf("repeated adjoint %v", adj.Gradient["theta"])
	}
	two := mustLoad(t, "PARAM a : angle\nPARAM b : angle\nobservable z = Z(0)\nRY a 0\nRY b 0\nMEASURE\n")
	vec, err := two.Differentiate("parameter-shift", "z", map[string]float64{"a": 0.2, "b": 0.5}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	shared := -math.Sin(0.7)
	if math.Abs(vec.Gradient["a"]-shared) > 1e-8 || math.Abs(vec.Gradient["b"]-shared) > 1e-8 {
		t.Fatalf("two-parameter gradient %+v", vec.Gradient)
	}
}

func TestParameterShiftRejectsUncoveredGate(t *testing.T) {
	m := mustLoad(t, "PARAM theta : angle\nobservable z = Z(0)\nP theta 0\nMEASURE\n")
	if _, err := m.Differentiate("parameter-shift", "z", map[string]float64{"theta": 0.2}, nil, 0); err == nil {
		t.Fatal("phase gate must not use the Pauli rotation shift")
	}
}

func TestSPSARepeatsWithSeed(t *testing.T) {
	m := mustLoad(t, "PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\nMEASURE\n")
	a, err := m.SPSA("z", map[string]float64{"theta": 0.3}, nil, SPSAOptions{Iterations: 3, Seed: 11})
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.SPSA("z", map[string]float64{"theta": 0.3}, nil, SPSAOptions{Iterations: 3, Seed: 11})
	if err != nil {
		t.Fatal(err)
	}
	if a.Seed != 11 || a.SeedGenerated || len(a.History) != 3 || a.Params["theta"] != b.Params["theta"] {
		t.Fatalf("%+v %+v", a, b)
	}
	final, err := m.Expectation("z", a.Params)
	if err != nil || math.Abs(final-a.Value) > 1e-10 || a.History[2] != a.Value || a.Evaluations != 9 {
		t.Fatalf("history does not describe the updated point: %+v, expected %g, %v", a, final, err)
	}

	gen, err := m.SPSA("z", map[string]float64{"theta": 0.3}, nil, SPSAOptions{Iterations: 1, Seed: 0})
	if err != nil {
		t.Fatal(err)
	}
	if gen.Seed == 0 || !gen.SeedGenerated {
		t.Fatalf("generated seed missing: %+v", gen)
	}
}

func TestQAOAOneEdgeImproves(t *testing.T) {
	src, err := QAOAMaxCutSource(2, [][2]int{{0, 1}})
	if err != nil {
		t.Fatal(err)
	}
	m := mustLoad(t, src)
	res, err := m.Minimize("cost", map[string]float64{"gamma": 0.4, "beta": 0.4}, MinOptions{MaxIter: 40, Tol: 1e-6})
	if err != nil {
		t.Fatal(err)
	}
	if res.Value > -0.4 {
		t.Fatalf("qaoa cost did not reach the antiferromagnetic regime: %v", res.Value)
	}
	if len(res.History) == 0 || res.Reason == "" {
		t.Fatalf("missing convergence record: %+v", res)
	}
}

func TestQAOADepthTwoTriangle(t *testing.T) {
	src, err := QAOAMaxCutDepthSource(3, [][2]int{{0, 1}, {1, 2}, {0, 2}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	m := mustLoad(t, src)
	res, err := m.Minimize("cost", map[string]float64{"gamma0": 0.6, "beta0": -0.5, "gamma1": 0.3, "beta1": 0.3}, MinOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(res.Value+0.5) > 1e-5 {
		t.Fatalf("triangle: %+v", res)
	}
	t.Logf("depth 2 triangle energy %.8f after %d evaluations (%s)", res.Value, res.Evaluations, res.Reason)
}
