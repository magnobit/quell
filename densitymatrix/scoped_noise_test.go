// Copyright 2026 Magnobit, Inc. All rights reserved.

package densitymatrix

import (
	"context"
	"math"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/simulate"
)

func lowerProgram(c *parser.Circuit) *ir.Program { return ir.Lower(c) }

func TestScopedNoiseParsing(t *testing.T) {
	c, err := parser.Parse("qubit a, b, c\nNOISE bit_flip 0.2 ON X AT b\nNOISE depolarizing2 0.05 ON CNOT\nNOISE phase_flip 0.1\nX a\nMEASURE\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.NoiseRules) != 3 {
		t.Fatalf("rules %v", c.NoiseRules)
	}
	r := c.NoiseRules[0]
	if r.Channel != "bit_flip" || r.P != 0.2 || len(r.Gates) != 1 || r.Gates[0] != "X" || len(r.Qubits) != 1 || r.Qubits[0] != 1 {
		t.Fatalf("rule %+v", r)
	}
	if got := r.String(); got != "NOISE bit_flip 0.2 ON X AT 1" {
		t.Fatalf("String %q", got)
	}
	for _, bad := range []string{
		"NOISE readout 0.1 AT 0\nH 0\n",
		"NOISE bit_flip 0.1 ON CY\nH 0\n",
		"NOISE bit_flip 0.1 ON\nH 0\n",
		"NOISE bit_flip 0.1 AT q\nH 0\n",
		"NOISE bit_flip 0.1 0\nH 0\n",
	} {
		if _, err := parser.Parse(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestScopedNoiseExact(t *testing.T) {
	cases := []struct {
		src  string
		want map[int]float64
	}{
		// bit flip only after X on qubit 1: q1 flips back with p=0.2, q0 untouched.
		{"NOISE bit_flip 0.2 ON X AT 1\nX 0\nX 1\nMEASURE\n", map[int]float64{0b11: 0.8, 0b01: 0.2}},
		// rule on H only: X is noiseless.
		{"NOISE bit_flip 0.3 ON H\nX 0\nMEASURE\n", map[int]float64{1: 1}},
		// two-qubit depolarizing after CNOT on |00>: Paulis with an X or Y
		// on a qubit flip it; 8 of 15 flip q0, 8 of 15 flip q1, 4 flip both.
		{"NOISE depolarizing2 0.3 ON CNOT\nCNOT 0 1\nMEASURE\n", map[int]float64{0b00: 0.7 + 0.3*3/15, 0b01: 0.3 * 4 / 15, 0b10: 0.3 * 4 / 15, 0b11: 0.3 * 4 / 15}},
		// phase_flip scoped: Z after the first H only gives P(1)=p.
		{"NOISE phase_flip 0.25 AT 0\nH 0\nH 0\nMEASURE\n", map[int]float64{0: 0.75, 1: 0.25}},
	}
	for _, tc := range cases {
		c, err := parser.Parse(tc.src)
		if err != nil {
			t.Fatal(err)
		}
		p := lowerProgram(c)
		nm, err := FromProgram(p, 0)
		if err != nil {
			t.Fatal(err)
		}
		res, err := Run(context.Background(), p, Options{Shots: 1, Seed: 1, Noise: nm})
		if err != nil {
			t.Fatal(err)
		}
		for x, w := range tc.want {
			if math.Abs(res.Probabilities[x]-w) > 1e-12 {
				t.Fatalf("%q: P(%b)=%.15g want %.15g (all %v)", tc.src, x, res.Probabilities[x], w, res.Probabilities)
			}
		}
	}
}

// The density-matrix result matches the trajectory simulator statistically.
func TestScopedNoiseMatchesTrajectories(t *testing.T) {
	src := "NOISE depolarizing 0.02\nNOISE amplitude_damping 0.15 ON H AT 0\nNOISE depolarizing2 0.1 ON CNOT\nNOISE bit_flip 0.05 ON RY AT 2\nH 0\nCNOT 0 1\nRY 0.8 2\nCNOT 1 2\nH 0\nMEASURE\n"
	c, err := parser.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	p := lowerProgram(c)
	nm, err := FromProgram(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), p, Options{Shots: 1, Seed: 1, Noise: nm})
	if err != nil {
		t.Fatal(err)
	}
	const shots = 60000
	traj, err := simulate.RunProgramOpts(p, simulate.Options{Shots: shots, Seed: 21})
	if err != nil {
		t.Fatal(err)
	}
	for x, pr := range res.ReadoutProbabilities {
		got := float64(traj.Counts[format(x, res.NumQubits)]) / shots
		if math.Abs(got-pr) > 5*math.Sqrt(pr*(1-pr)/shots)+1e-4 {
			t.Fatalf("outcome %s: exact %.4f trajectory %.4f", format(x, res.NumQubits), pr, got)
		}
	}
}
