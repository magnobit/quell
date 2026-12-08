// Copyright 2026 Magnobit, Inc. All rights reserved.

package densitymatrix

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/simulate"
)

func exactProbs(t *testing.T, src string) ([]float64, *ir.Program) {
	t.Helper()
	c, err := parser.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	p := ir.Lower(c)
	nm, err := FromProgram(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), p, Options{Shots: 1, Seed: 1, Noise: nm})
	if err != nil {
		t.Fatal(err)
	}
	return res.Probabilities, p
}

// A KRAUS amplitude-damping channel matches the built-in exactly, and the
// trajectory sampler agrees with the density matrix.
func TestKrausRuleMatchesBuiltin(t *testing.T) {
	body := "X 0\nH 1\nCNOT 1 0\nRY 0.4 0\nMEASURE\n"
	pu, prog := exactProbs(t, "KRAUS ad = [[[1, 0], [0, sqrt(0.7)]],\n  [[0, sqrt(0.3)], [0, 0]]]\nNOISE ad ON X CNOT AT 0\n"+body)
	pb, _ := exactProbs(t, "NOISE amplitude_damping 0.3 ON X CNOT AT 0\n"+body)
	for k := range pb {
		if math.Abs(pu[k]-pb[k]) > 1e-12 {
			t.Fatalf("%d: kraus %.15f builtin %.15f", k, pu[k], pb[k])
		}
	}
	const shots = 60000
	traj, err := simulate.RunProgramOpts(prog, simulate.Options{Shots: shots, Seed: 21})
	if err != nil {
		t.Fatal(err)
	}
	for x, pr := range pb {
		got := float64(traj.Counts[format(x, 2)]) / shots
		if math.Abs(got-pr) > 5*math.Sqrt(pr*(1-pr)/shots)+1e-4 {
			t.Fatalf("outcome %s: exact %.4f trajectory %.4f", format(x, 2), pr, got)
		}
	}
	if err := simulate.BatchedEligible(prog, simulate.NoiseModel{}); err == nil || !strings.Contains(err.Error(), "KRAUS") {
		t.Fatalf("batched sampler accepted a Kraus rule: %v", err)
	}
}

// A two-qubit Kraus channel (ZZ dephasing after CNOT) equals the mixture.
func TestKrausTwoQubitRule(t *testing.T) {
	probs, prog := exactProbs(t, "KRAUS zz = [[[sqrt(0.8), 0, 0, 0], [0, sqrt(0.8), 0, 0], [0, 0, sqrt(0.8), 0], [0, 0, 0, sqrt(0.8)]],\n"+
		" [[sqrt(0.2), 0, 0, 0], [0, -sqrt(0.2), 0, 0], [0, 0, -sqrt(0.2), 0], [0, 0, 0, sqrt(0.2)]]]\n"+
		"NOISE zz ON CNOT\nH 0\nRY 0.7 1\nCNOT 0 1\nH 0\nMEASURE\n")
	pr, _ := exactProbs(t, "H 0\nRY 0.7 1\nCNOT 0 1\nH 0\nMEASURE\n")
	pz, _ := exactProbs(t, "H 0\nRY 0.7 1\nCNOT 0 1\nZ 0\nZ 1\nH 0\nMEASURE\n")
	for k := range probs {
		if want := 0.8*pr[k] + 0.2*pz[k]; math.Abs(probs[k]-want) > 1e-12 {
			t.Fatalf("%d: %.12f want %.12f", k, probs[k], want)
		}
	}
	const shots = 60000
	traj, err := simulate.RunProgramOpts(prog, simulate.Options{Shots: shots, Seed: 3})
	if err != nil {
		t.Fatal(err)
	}
	for x, p := range probs {
		got := float64(traj.Counts[format(x, 2)]) / shots
		if math.Abs(got-p) > 5*math.Sqrt(p*(1-p)/shots)+1e-4 {
			t.Fatalf("outcome %s: exact %.4f trajectory %.4f", format(x, 2), p, got)
		}
	}
}

func TestKrausRuleErrorsAndRoundTrip(t *testing.T) {
	for _, bad := range []string{
		"KRAUS k = [[[1, 0], [0, 1]], [[0, 1], [0, 0]]]\nNOISE k\nH 0\n", // not trace preserving
		"KRAUS depolarizing = [[[1, 0], [0, 1]]]\nH 0\n",                 // reserved name
		"KRAUS k = [[[1, 0, 0], [0, 1, 0], [0, 0, 1]]]\nH 0\n",           // 3x3
		"KRAUS k = [[[1, 0], [0, 1]]]\nNOISE k ON\nH 0\n",                // empty scope
	} {
		if _, err := parser.Parse(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	// Typed decimals are accepted and renormalised to trace preserving.
	_, p := exactProbs(t, "KRAUS bf = [[[0.9487, 0], [0, 0.9487]], [[0, 0.3162], [0.3162, 0]]]\nNOISE bf AT 0\nH 0\nMEASURE\n")
	r := p.NoiseRules[0]
	if !strings.HasPrefix(r.KrausDecl(), "KRAUS BF = ") || r.String() != "NOISE BF AT 0" {
		t.Fatalf("render: %q %q", r.KrausDecl(), r.String())
	}
	c, err := parser.Parse(r.KrausDecl() + "\n" + r.String() + "\nH 0\nMEASURE\n")
	if err != nil {
		t.Fatal(err)
	}
	if ir.Hash(ir.Lower(c)) != ir.Hash(p) {
		t.Fatal("KRAUS declaration does not round-trip")
	}
	if b := r.TraceDistanceBound(); b < 0.09 || b > 0.5 {
		t.Fatalf("distance bound %.3f", b)
	}
}
