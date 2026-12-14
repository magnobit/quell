// Copyright 2026 Magnobit, Inc. All rights reserved.

package simulate

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/magnobit/quell/densitymatrix"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
)

func exactNoisy(t *testing.T, p *ir.Program) []float64 {
	t.Helper()
	nm, err := densitymatrix.FromProgram(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	res, err := densitymatrix.Run(context.Background(), p, densitymatrix.Options{Shots: 1, Seed: 1, Noise: nm})
	if err != nil {
		t.Fatal(err)
	}
	return res.ReadoutProbabilities
}

func tv(counts map[string]int, exact []float64, n, shots int) float64 {
	d := 0.0
	for x, pr := range exact {
		d += math.Abs(float64(counts[fmt.Sprintf("%0*b", n, x)])/float64(shots) - pr)
	}
	return d / 2
}

// Batched trajectories sample the same distribution as exact evolution.
func TestBatchedTrajectoriesExactDistribution(t *testing.T) {
	src := "NOISE depolarizing 0.01\nNOISE depolarizing2 0.03 ON CNOT\nNOISE bit_flip 0.02 ON H AT 1\nNOISE readout 0.01\nH 0\nH 1\nCNOT 0 1\nRY 0.7 2\nCNOT 1 2\nCZ 0 2\nH 1\nMEASURE\n"
	c, err := parser.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	p := ir.Lower(c)
	exact := exactNoisy(t, p)
	const shots = 200000
	res, err := RunProgramOpts(p, Options{Shots: shots, Seed: 9, SamplingStrategy: StrategyBatchedTrajectories})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExecutionMethod != MethodBatchedTrajectories || res.Trajectories < 2 || res.Trajectories >= shots/10 {
		t.Fatalf("method %s, %d trajectories", res.ExecutionMethod, res.Trajectories)
	}
	if d := tv(res.Counts, exact, 3, shots); d > 0.006 {
		t.Fatalf("total variation %.4f from the exact distribution", d)
	}
	// Seeded runs repeat.
	again, _ := RunProgramOpts(p, Options{Shots: shots, Seed: 9, SamplingStrategy: StrategyBatchedTrajectories})
	for k, v := range res.Counts {
		if again.Counts[k] != v {
			t.Fatal("seeded batched runs differ")
		}
	}
}

func TestBatchedTrajectoriesEligibility(t *testing.T) {
	for _, src := range []string{
		"NOISE amplitude_damping 0.1\nH 0\nMEASURE\n",
		"NOISE amplitude_damping 0.1 ON H\nH 0\nMEASURE\n",
		"NOISE depolarizing 0.1\nH 0\nMEASURE 0 -> c[0]\nIF c[0]==1 X 1\nMEASURE\n",
		"NOISE depolarizing 0.1\nH 0\nRESET 0\nMEASURE\n",
	} {
		c, err := parser.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := RunProgramOpts(ir.Lower(c), Options{Shots: 10, Seed: 1, SamplingStrategy: StrategyBatchedTrajectories}); err == nil {
			t.Fatalf("accepted %q", src)
		}
	}
}

// At low noise most shots share a pattern, so batching does far less work.
func TestBatchedTrajectoriesSpeed(t *testing.T) {
	var b strings.Builder
	b.WriteString("NOISE depolarizing 0.0005\nNOISE depolarizing2 0.002 ON CNOT\n")
	n := 12
	for layer := 0; layer < 6; layer++ {
		for q := 0; q < n; q++ {
			fmt.Fprintf(&b, "RY %g %d\n", 0.3+0.1*float64(q+layer), q)
		}
		for q := 0; q+1 < n; q++ {
			fmt.Fprintf(&b, "CNOT %d %d\n", q, q+1)
		}
	}
	b.WriteString("MEASURE\n")
	c, err := parser.Parse(b.String())
	if err != nil {
		t.Fatal(err)
	}
	p := ir.Lower(c)
	const shots = 1000
	t0 := time.Now()
	per, err := RunProgramOpts(p, Options{Shots: shots, Seed: 3})
	if err != nil {
		t.Fatal(err)
	}
	perShot := time.Since(t0)
	t1 := time.Now()
	bat, err := RunProgramOpts(p, Options{Shots: shots, Seed: 3, SamplingStrategy: StrategyBatchedTrajectories})
	if err != nil {
		t.Fatal(err)
	}
	batched := time.Since(t1)
	t.Logf("%d qubits, %d shots: per-shot %v (%s), batched %v with %d distinct trajectories (%.1fx)",
		n, shots, perShot, per.ExecutionMethod, batched, bat.Trajectories, perShot.Seconds()/batched.Seconds())
	if bat.Trajectories > shots/2 {
		t.Fatalf("expected heavy sharing, got %d trajectories for %d shots", bat.Trajectories, shots)
	}
}
