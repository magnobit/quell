// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk_test

import (
	"math"
	"math/cmplx"
	"testing"

	"github.com/magnobit/quell/sdk"
)

func TestUnitaryBuilder(t *testing.T) {
	// sqrt(X) twice is X; an iSWAP-like 2-qubit matrix; inverse cancels.
	sx := [][]complex128{{(1 + 1i) / 2, (1 - 1i) / 2}, {(1 - 1i) / 2, (1 + 1i) / 2}}
	p, err := sdk.NewCircuit(1).Unitary(sx, 0).Unitary(sx, 0).Program()
	if err != nil {
		t.Fatal(err)
	}
	amp, err := p.State(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cmplx.Abs(amp[1]) < 1-1e-12 {
		t.Fatalf("sqrt(X)^2 |0> = %v", amp)
	}
	s := 1 / math.Sqrt2
	// |0>|0> -> (|00> + i|11>)/sqrt2 for this matrix on qubits (1, 0).
	m := [][]complex128{{complex(s, 0), 0, 0, complex(0, s)}, {0, 1, 0, 0}, {0, 0, 1, 0}, {complex(0, s), 0, 0, complex(s, 0)}}
	c := sdk.NewCircuit(2).Unitary(m, 1, 0)
	p, err = c.Program()
	if err != nil {
		t.Fatal(err)
	}
	amp, _ = p.State(ctx, nil)
	if math.Abs(cmplx.Abs(amp[0])-s) > 1e-12 || cmplx.Abs(amp[3]/amp[0]-1i) > 1e-12 { // up to global phase
		t.Fatalf("state %v", amp)
	}
	p, err = sdk.NewCircuit(2).Unitary(m, 0, 1).Inverse(func(b *sdk.Circuit) { b.Unitary(m, 0, 1) }).Program()
	if err != nil {
		t.Fatal(err)
	}
	amp, _ = p.State(ctx, nil)
	if math.Abs(cmplx.Abs(amp[0])-1) > 1e-12 {
		t.Fatalf("U U^dagger |00> = %v", amp)
	}
	// Custom Kraus amplitude damping (gamma = 0.36) after X: P(1) = 0.64.
	g := 0.36
	ad := [][][]complex128{{{1, 0}, {0, complex(math.Sqrt(1-g), 0)}}, {{0, complex(math.Sqrt(g), 0)}, {0, 0}}}
	kp, err := sdk.NewCircuit(1).KrausNoise(ad, []string{"X"}, nil).X(0).MeasureAll().Program()
	if err != nil {
		t.Fatal(err)
	}
	res, err := kp.Sample(ctx, sdk.RunOptions{Engine: "density-matrix", Shots: 1, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(res.Probabilities[1]-0.64) > 1e-12 {
		t.Fatalf("kraus P(1) = %v", res.Probabilities)
	}
	if _, err := sdk.NewCircuit(1).Unitary([][]complex128{{1, 1}, {0, 1}}, 0).Program(); err == nil {
		t.Fatal("non-unitary accepted")
	}
}
