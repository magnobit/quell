// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk_test

import (
	"math"
	"testing"

	"github.com/magnobit/quell/sdk"
)

func times(n int, dt float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = float64(i+1) * dt
	}
	return out
}

// Rabi oscillation: H = (Omega/2) X from |0> gives <Z>(t) = cos(Omega t).
func TestEvolveRabi(t *testing.T) {
	omega := 2.3
	ts := times(20, 0.15)
	res, err := sdk.Evolve(ctx, sdk.EvolveOptions{Qubits: 1, Hamiltonian: sdk.X(0).Scale(complex(omega/2, 0)), Times: ts,
		Observables: map[string]sdk.PauliSum{"z": sdk.Z(0)}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Method != "schrodinger" {
		t.Fatal(res.Method)
	}
	for i, tt := range ts {
		if math.Abs(res.Expectations["z"][i]-math.Cos(omega*tt)) > 1e-8 {
			t.Fatalf("t=%g: <Z>=%.10f want %.10f", tt, res.Expectations["z"][i], math.Cos(omega*tt))
		}
	}
}

// T1 decay: L = sqrt(gamma) sigma- from |1> gives <Z>(t) = 1 - 2 e^{-gamma t};
// T2 dephasing: L = sqrt(gamma/2) Z from |+> gives <X>(t) = e^{-gamma t}.
func TestEvolveLindblad(t *testing.T) {
	gamma := 0.8
	ts := times(10, 0.3)
	one := []complex128{0, 1}
	res, err := sdk.Evolve(ctx, sdk.EvolveOptions{Qubits: 1, Hamiltonian: sdk.Z(0).Scale(0.4), Initial: one,
		Collapse: []sdk.PauliSum{sdk.Lowering(0).Scale(complex(math.Sqrt(gamma), 0))}, Times: ts,
		Observables: map[string]sdk.PauliSum{"z": sdk.Z(0)}})
	if err != nil {
		t.Fatal(err)
	}
	for i, tt := range ts {
		want := 1 - 2*math.Exp(-gamma*tt)
		if math.Abs(res.Expectations["z"][i]-want) > 1e-7 {
			t.Fatalf("T1 t=%g: <Z>=%.10f want %.10f", tt, res.Expectations["z"][i], want)
		}
	}
	plus := []complex128{complex(1/math.Sqrt2, 0), complex(1/math.Sqrt2, 0)}
	res, err = sdk.Evolve(ctx, sdk.EvolveOptions{Qubits: 1, Hamiltonian: sdk.PauliSum{}, Initial: plus,
		Collapse: []sdk.PauliSum{sdk.Z(0).Scale(complex(math.Sqrt(gamma/2), 0))}, Times: ts,
		Observables: map[string]sdk.PauliSum{"x": sdk.X(0)}})
	if err != nil {
		t.Fatal(err)
	}
	for i, tt := range ts {
		if math.Abs(res.Expectations["x"][i]-math.Exp(-gamma*tt)) > 1e-7 {
			t.Fatalf("T2 t=%g: <X>=%.10f want %.10f", tt, res.Expectations["x"][i], math.Exp(-gamma*tt))
		}
	}
	tot := 0.0
	for _, p := range res.Probabilities {
		tot += p
	}
	if math.Abs(tot-1) > 1e-9 {
		t.Fatalf("trace %.12f", tot)
	}
}

// Schrodinger and Lindblad (with no effective dissipation) agree, and the
// Trotter circuit converges to the same answer.
func TestEvolveMatchesTrotterAndLindblad(t *testing.T) {
	J, h, T := 1.0, 0.7, 1.2
	H := sdk.Z(0).Mul(sdk.Z(1)).Scale(complex(-J, 0)).Add(sdk.Z(1).Mul(sdk.Z(2)).Scale(complex(-J, 0))).
		Add(sdk.X(0).Add(sdk.X(1)).Add(sdk.X(2)).Scale(complex(-h, 0)))
	mz := sdk.Z(0).Add(sdk.Z(1)).Add(sdk.Z(2)).Scale(complex(1.0/3, 0))
	sch, err := sdk.Evolve(ctx, sdk.EvolveOptions{Qubits: 3, Hamiltonian: H, Times: []float64{T}, Observables: map[string]sdk.PauliSum{"mz": mz}})
	if err != nil {
		t.Fatal(err)
	}
	lin, err := sdk.Evolve(ctx, sdk.EvolveOptions{Qubits: 3, Hamiltonian: H, Times: []float64{T}, Observables: map[string]sdk.PauliSum{"mz": mz},
		Collapse: []sdk.PauliSum{sdk.Z(0).Scale(1e-9)}})
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(sch.Expectations["mz"][0]-lin.Expectations["mz"][0]) > 1e-7 {
		t.Fatalf("schrodinger %.10f lindblad %.10f", sch.Expectations["mz"][0], lin.Expectations["mz"][0])
	}
	c, err := sdk.TrotterIsing(3, J, h, T, 600)
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.Program()
	if err != nil {
		t.Fatal(err)
	}
	trot, err := p.Observe(ctx, "mz", nil)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(trot-sch.Expectations["mz"][0]) > 2e-3 {
		t.Fatalf("trotter %.6f vs exact %.6f", trot, sch.Expectations["mz"][0])
	}
}

func TestEvolveErrors(t *testing.T) {
	if _, err := sdk.Evolve(ctx, sdk.EvolveOptions{Qubits: 1, Hamiltonian: sdk.X(0).Scale(1i), Times: []float64{1}}); err == nil {
		t.Fatal("non-Hermitian H accepted")
	}
	if _, err := sdk.Evolve(ctx, sdk.EvolveOptions{Qubits: 9, Hamiltonian: sdk.X(0), Collapse: []sdk.PauliSum{sdk.Z(0)}, Times: []float64{1}}); err == nil {
		t.Fatal("9-qubit Lindblad accepted")
	}
	if _, err := sdk.Evolve(ctx, sdk.EvolveOptions{Qubits: 1, Hamiltonian: sdk.X(0), Times: []float64{1, 0.5}}); err == nil {
		t.Fatal("descending times accepted")
	}
	if _, err := sdk.Evolve(ctx, sdk.EvolveOptions{Qubits: 1, Hamiltonian: sdk.X(3), Times: []float64{1}}); err == nil {
		t.Fatal("out-of-range qubit accepted")
	}
}
