// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk_test

import (
	"math"
	"strings"
	"testing"

	"github.com/magnobit/quell/densitymatrix"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/sdk"
	"github.com/magnobit/quell/simulate"
)

// A hand-written 3-qubit repetition code, two rounds, with detectors and a
// logical observable in a classical register wider than the qubits.
const repSrc = `NOISE depolarizing2 0.03 ON CNOT
NOISE bit_flip 0.02 ON X
// data 0 1 2, ancillas 3 4
X 3
X 3
CNOT 0 3
CNOT 1 3
CNOT 1 4
CNOT 2 4
MEASURE 3 -> c[0]
MEASURE 4 -> c[1]
RESET 3
RESET 4
CNOT 0 3
CNOT 1 3
CNOT 1 4
CNOT 2 4
MEASURE 3 -> c[2]
MEASURE 4 -> c[3]
MEASURE 0 -> c[4]
MEASURE 1 -> c[5]
MEASURE 2 -> c[6]
DETECTOR c[0]
DETECTOR c[1]
DETECTOR c[0] c[2]
DETECTOR c[1] c[3]
DETECTOR c[2] c[4] c[5]
DETECTOR c[3] c[5] c[6]
OBSERVABLE_INCLUDE 0 c[4]
`

func TestHandWrittenDetectorsMatchSimulator(t *testing.T) {
	c, err := parser.Parse(repSrc)
	if err != nil {
		t.Fatal(err)
	}
	if c.NumQubits != 5 || c.NumClbits != 7 || len(c.Detectors) != 6 || len(c.LogicalObservables) != 1 {
		t.Fatalf("qubits %d clbits %d detectors %d observables %d", c.NumQubits, c.NumClbits, len(c.Detectors), len(c.LogicalObservables))
	}
	p, err := sdk.Parse(repSrc)
	if err != nil {
		t.Fatal(err)
	}
	dem, err := p.DetectorErrorModel()
	if err != nil {
		t.Fatal(err)
	}
	pred := make([]float64, 6)
	for _, m := range dem {
		for _, d := range m.Detectors {
			pred[d] = pred[d]*(1-m.P) + m.P*(1-pred[d])
		}
	}
	// Exact noisy state-vector trajectories, read through the classical register.
	const shots = 30000
	res, err := simulate.RunProgramOpts(ir.Lower(c), simulate.Options{Shots: shots, Seed: 4, CaptureClassical: true})
	if err != nil {
		t.Fatal(err)
	}
	got := make([]float64, 6)
	for reg, n := range res.ClassicalCounts {
		if len(reg) != 7 {
			t.Fatalf("classical register width %d", len(reg))
		}
		bit := func(k int) int { return int(reg[len(reg)-1-k] - '0') }
		for d, bits := range c.Detectors {
			v := 0
			for _, b := range bits {
				v ^= bit(b)
			}
			got[d] += float64(v*n) / shots
		}
	}
	dets, _, err := p.SampleDetectors(ctx, shots, 9)
	if err != nil {
		t.Fatal(err)
	}
	for d := range pred {
		frame := 0.0
		for s := range dets {
			frame += float64(dets[s][d]) / shots
		}
		tol := 5*math.Sqrt(pred[d]/shots) + 3e-3
		if math.Abs(got[d]-pred[d]) > tol || math.Abs(frame-pred[d]) > tol {
			t.Fatalf("detector %d: DEM %.4f, simulator %.4f, frame sampler %.4f", d, pred[d], got[d], frame)
		}
	}
	r, err := p.LogicalErrorRate(ctx, 20000, 3)
	if err != nil {
		t.Fatal(err)
	}
	if r.LogicalRate <= 0 || r.LogicalRate > 0.05 || r.Detectors != 6 {
		t.Fatalf("logical %+v", r)
	}
}

// Measurement errors: the DEM, the frame sampler, the state-vector
// trajectories and the exact density matrix agree on detector rates.
func TestMeasureFlipDetectors(t *testing.T) {
	src := "NOISE measure_flip 0.05 AT 3 4\n" + repSrc
	c, err := parser.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := sdk.Parse(src)
	dem, err := p.DetectorErrorModel()
	if err != nil {
		t.Fatal(err)
	}
	pred := make([]float64, 6)
	for _, m := range dem {
		for _, d := range m.Detectors {
			pred[d] = pred[d]*(1-m.P) + m.P*(1-pred[d])
		}
	}
	const shots = 30000
	res, err := simulate.RunProgramOpts(ir.Lower(c), simulate.Options{Shots: shots, Seed: 6, CaptureClassical: true})
	if err != nil {
		t.Fatal(err)
	}
	exact, err := densitymatrix.Run(ctx, ir.Lower(c), densitymatrix.Options{Shots: 1, Seed: 1, CaptureClassical: true, Noise: mustNoise(t, ir.Lower(c))})
	if err != nil {
		t.Fatal(err)
	}
	rate := func(dist func(yield func(reg string, w float64))) []float64 {
		out := make([]float64, 6)
		dist(func(reg string, w float64) {
			bit := func(k int) int { return int(reg[len(reg)-1-k] - '0') }
			for d, bits := range c.Detectors {
				v := 0
				for _, b := range bits {
					v ^= bit(b)
				}
				out[d] += float64(v) * w
			}
		})
		return out
	}
	traj := rate(func(y func(string, float64)) {
		for reg, n := range res.ClassicalCounts {
			y(reg, float64(n)/shots)
		}
	})
	dm := rate(func(y func(string, float64)) {
		for reg, w := range exact.ClassicalProbabilities {
			y(reg, w)
		}
	})
	for d := range pred {
		// The DEM is first order in each fault; the density matrix is exact.
		if math.Abs(dm[d]-pred[d]) > 2e-3 || math.Abs(traj[d]-dm[d]) > 5*math.Sqrt(dm[d]/shots)+2e-3 {
			t.Fatalf("detector %d: DEM %.4f, density matrix %.4f, trajectories %.4f", d, pred[d], dm[d], traj[d])
		}
	}
	if _, err := parser.Parse("NOISE measure_flip 0.1 ON H\nH 0\n"); err == nil {
		t.Fatal("measure_flip accepted ON")
	}
}

// Feed-forward: teleport |0> from qubit 0 to qubit 2 with classically
// controlled X and Z corrections; the teleported bit is a deterministic
// detector. DEM, frame sampler and state-vector trajectories agree.
func TestFeedForwardDetectors(t *testing.T) {
	src := `NOISE depolarizing 0.02 ON H CNOT
NOISE measure_flip 0.03 AT 0 1
H 1
CNOT 1 2
CNOT 0 1
H 0
MEASURE 0 -> c[0]
MEASURE 1 -> c[1]
IF c[1] == 1 {
  X 2
}
IF c[0] == 1 {
  Z 2
}
MEASURE 2 -> c[2]
DETECTOR c[2]
OBSERVABLE_INCLUDE 0 c[2]
`
	p, err := sdk.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	dem, err := p.DetectorErrorModel()
	if err != nil {
		t.Fatal(err)
	}
	pred := 0.0
	for _, m := range dem {
		if len(m.Detectors) == 1 {
			pred = pred*(1-m.P) + m.P*(1-pred)
		}
	}
	c, _ := parser.Parse(src)
	const shots = 40000
	res, err := simulate.RunProgramOpts(ir.Lower(c), simulate.Options{Shots: shots, Seed: 8, CaptureClassical: true})
	if err != nil {
		t.Fatal(err)
	}
	got := 0.0
	for reg, n := range res.ClassicalCounts {
		if reg[len(reg)-3] == '1' {
			got += float64(n) / shots
		}
	}
	dets, _, err := p.SampleDetectors(ctx, shots, 2)
	if err != nil {
		t.Fatal(err)
	}
	frame := 0.0
	for _, d := range dets {
		frame += float64(d[0]) / shots
	}
	if math.Abs(got-pred) > 5*math.Sqrt(pred/shots)+2e-3 || math.Abs(frame-pred) > 5*math.Sqrt(pred/shots)+2e-3 {
		t.Fatalf("teleported bit error: DEM %.4f, simulator %.4f, frame sampler %.4f", pred, got, frame)
	}
	for _, tc := range []struct{ src, want string }{
		{"NOISE depolarizing 0.01\nMEASURE 0 -> c[0]\nIF c[0] == 1 {\n X 1\n}\nMEASURE 1 -> c[1]\nDETECTOR c[1]\n", "no fixed detector error model"},
		{"X 1\nMEASURE 0 -> c[0]\nIF c[0] == 1 {\n H 1\n}\nMEASURE 1 -> c[1]\nDETECTOR c[1]\n", "no fixed detector error model"},
		{"MEASURE 0 -> c[0]\nIF c[0] == 1 {\n RX 0.2 1\n}\nMEASURE 1 -> c[1]\nDETECTOR c[1]\n", "Clifford"},
	} {
		p, err := sdk.Parse(tc.src)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.DetectorErrorModel(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%q: %v", tc.src, err)
		}
	}
}

// A feed-forward branch built from non-Pauli Clifford gates (H S S H = X),
// with noise on those conditional gates, has no fixed DEM; exact stabilizer
// sampling must agree with state-vector trajectories.
func TestCliffordFeedForwardExactSampling(t *testing.T) {
	src := `NOISE depolarizing 0.03 ON H S
NOISE depolarizing2 0.02 ON CNOT
H 0
CNOT 0 3
MEASURE 0 -> c[0]
IF c[0] == 1 {
  H 1
  S 1
  S 1
  H 1
}
CNOT 1 2
MEASURE 1 -> c[1]
MEASURE 2 -> c[2]
MEASURE 3 -> c[3]
DETECTOR c[0] c[1]
DETECTOR c[1] c[2]
DETECTOR c[0] c[3]
OBSERVABLE_INCLUDE 0 c[1] c[2]
`
	p, err := sdk.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DetectorErrorModel(); err == nil || !strings.Contains(err.Error(), "no fixed detector error model") {
		t.Fatalf("expected no-DEM error, got %v", err)
	}
	const shots = 40000
	dets, _, err := p.SampleDetectors(ctx, shots, 5)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := parser.Parse(src)
	res, err := simulate.RunProgramOpts(ir.Lower(c), simulate.Options{Shots: shots, Seed: 12, CaptureClassical: true})
	if err != nil {
		t.Fatal(err)
	}
	for d, bits := range c.Detectors {
		exact, traj := 0.0, 0.0
		for s := range dets {
			exact += float64(dets[s][d]) / shots
		}
		for reg, n := range res.ClassicalCounts {
			v := 0
			for _, b := range bits {
				v ^= int(reg[len(reg)-1-b] - '0')
			}
			traj += float64(v*n) / shots
		}
		if exact < 0.003 || math.Abs(exact-traj) > 5*math.Sqrt(traj/shots)+2e-3 {
			t.Fatalf("detector %d: exact stabilizer %.4f, trajectories %.4f", d, exact, traj)
		}
	}
}

// IF over the whole classical register: exact sampling must match
// state-vector trajectories, and the DEM must explain why it has none.
// c[1] is always 1, so IF c == 3 copies the random c[0] into c[4].
func TestWholeRegisterIFExactSampling(t *testing.T) {
	src := `NOISE depolarizing 0.04 ON H X
NOISE depolarizing2 0.02 ON CNOT
H 0
CNOT 0 2
X 1
MEASURE 0 -> c[0]
MEASURE 1 -> c[1]
IF c == 3 {
  X 4
}
MEASURE 2 -> c[2]
MEASURE 4 -> c[4]
DETECTOR c[0] c[2]
DETECTOR c[1]
OBSERVABLE_INCLUDE 0 c[0] c[4]
`
	p, err := sdk.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DetectorErrorModel(); err == nil || !strings.Contains(err.Error(), "whole classical register") {
		t.Fatalf("expected whole-register explanation, got %v", err)
	}
	const shots = 40000
	dets, obs, err := p.SampleDetectors(ctx, shots, 9)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := parser.Parse(src)
	res, err := simulate.RunProgramOpts(ir.Lower(c), simulate.Options{Shots: shots, Seed: 21, CaptureClassical: true})
	if err != nil {
		t.Fatal(err)
	}
	rate := func(bits []int, ref int) float64 {
		r := 0.0
		for reg, n := range res.ClassicalCounts {
			v := ref
			for _, b := range bits {
				v ^= int(reg[len(reg)-1-b] - '0')
			}
			r += float64(v*n) / shots
		}
		return r
	}
	check := func(what string, exact, traj float64) {
		if exact < 0.003 || math.Abs(exact-traj) > 5*math.Sqrt(traj/shots)+2e-3 {
			t.Fatalf("%s: exact stabilizer %.4f, trajectories %.4f", what, exact, traj)
		}
	}
	refs := []int{0, 1} // noiseless parities: c0^c2 = 0, c1 = 1
	for d, bits := range c.Detectors {
		e := 0.0
		for s := range dets {
			e += float64(dets[s][d]) / shots
		}
		check("detector", e, rate(bits, refs[d]))
	}
	e := 0.0
	for s := range obs {
		e += float64(obs[s][0]) / shots
	}
	check("observable", e, rate(c.LogicalObservables[0], 0))
}

// Branch-conditioned decoding: a conditional logical flip written as H S S H
// (exactly X, but not a Pauli in the IR) has no fixed error model; written as
// X it does. With identical noise the two circuits are physically the same,
// so the branch-conditioned decoder must match the fixed-model decoder.
func TestBranchConditionedDecodingMatchesFixedModel(t *testing.T) {
	circuit := func(flip string) string {
		return `NOISE depolarizing2 0.02 ON CNOT
NOISE measure_flip 0.01 AT 3 4
H 5
MEASURE 5 -> c[0]
IF c[0] == 1 {
` + flip + `}
CNOT 0 3
CNOT 1 3
CNOT 1 4
CNOT 2 4
MEASURE 3 -> c[1]
MEASURE 4 -> c[2]
RESET 3
RESET 4
CNOT 0 3
CNOT 1 3
CNOT 1 4
CNOT 2 4
MEASURE 3 -> c[3]
MEASURE 4 -> c[4]
MEASURE 0 -> c[5]
MEASURE 1 -> c[6]
MEASURE 2 -> c[7]
DETECTOR c[1]
DETECTOR c[2]
DETECTOR c[1] c[3]
DETECTOR c[2] c[4]
DETECTOR c[3] c[5] c[6]
DETECTOR c[4] c[6] c[7]
OBSERVABLE_INCLUDE 0 c[0] c[5]
`
	}
	hssh := "  H 0\n  S 0\n  S 0\n  H 0\n  H 1\n  S 1\n  S 1\n  H 1\n  H 2\n  S 2\n  S 2\n  H 2\n"
	pauli := "  X 0\n  X 1\n  X 2\n"
	cl, err := sdk.Parse(circuit(hssh))
	if err != nil {
		t.Fatal(err)
	}
	px, err := sdk.Parse(circuit(pauli))
	if err != nil {
		t.Fatal(err)
	}
	const shots = 30000
	a, err := cl.LogicalErrorRate(ctx, shots, 4)
	if err != nil {
		t.Fatal(err)
	}
	b, err := px.LogicalErrorRate(ctx, shots, 4)
	if err != nil {
		t.Fatal(err)
	}
	if a.Method != "branch-conditioned" || b.Method != "fixed-dem" {
		t.Fatalf("methods: %s, %s", a.Method, b.Method)
	}
	if a.BranchPatterns != 2 || a.UndecodableShots != 0 || a.BranchLogicalChanges != 0 {
		t.Fatalf("branch-conditioned stats: %+v", a)
	}
	se := math.Sqrt((a.LogicalRate*(1-a.LogicalRate) + b.LogicalRate*(1-b.LogicalRate)) / shots)
	if a.LogicalRate == 0 || math.Abs(a.LogicalRate-b.LogicalRate) > 5*se+1e-3 {
		t.Fatalf("branch-conditioned %.4f vs fixed model %.4f", a.LogicalRate, b.LogicalRate)
	}
	// Decoding must beat taking the raw observable.
	_, obs, err := cl.SampleDetectors(ctx, shots, 4)
	if err != nil {
		t.Fatal(err)
	}
	raw := 0.0
	for s := range obs {
		raw += float64(obs[s][0]) / shots
	}
	if !(a.LogicalRate < raw) {
		t.Fatalf("decoding (%.4f) did not improve on the raw observable (%.4f)", a.LogicalRate, raw)
	}
	t.Logf("branch-conditioned %.4f, fixed model %.4f, undecoded %.4f", a.LogicalRate, b.LogicalRate, raw)

	// Noise on the conditional gates themselves: still decodable per branch.
	noisy, err := sdk.Parse("NOISE depolarizing 0.01 ON H S\n" + circuit(hssh))
	if err != nil {
		t.Fatal(err)
	}
	n, err := noisy.LogicalErrorRate(ctx, shots, 6)
	if err != nil {
		t.Fatal(err)
	}
	_, nobs, err := noisy.SampleDetectors(ctx, shots, 6)
	if err != nil {
		t.Fatal(err)
	}
	nraw := 0.0
	for s := range nobs {
		nraw += float64(nobs[s][0]) / shots
	}
	if n.UndecodableShots != 0 || !(n.LogicalRate < nraw/2) {
		t.Fatalf("noisy conditional gates: decoded %.4f, undecoded %.4f, %+v", n.LogicalRate, nraw, n)
	}
	t.Logf("noisy branch gates: decoded %.4f, undecoded %.4f", n.LogicalRate, nraw)
}

func mustNoise(t *testing.T, p *ir.Program) densitymatrix.NoiseModel {
	t.Helper()
	nm, err := densitymatrix.FromProgram(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	return nm
}

func TestAnnotatedSourceAndErrors(t *testing.T) {
	code, _ := sdk.SurfaceCode(3)
	e, err := sdk.NewMemoryExperiment(code, 3, 0.001)
	if err != nil {
		t.Fatal(err)
	}
	src := "NOISE depolarizing2 0.004 ON CNOT\n" + e.Source()
	if !strings.Contains(src, "DETECTOR c[") || !strings.Contains(src, "OBSERVABLE_INCLUDE 0 c[") {
		t.Fatal("memory source lacks annotations")
	}
	p, err := sdk.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	r, err := p.LogicalErrorRate(ctx, 5000, 1)
	if err != nil {
		t.Fatal(err)
	}
	if r.Detectors != len(e.Detectors) || r.LogicalRate > 0.02 {
		t.Fatalf("annotated memory: %+v", r)
	}
	for _, tc := range []struct{ src, want string }{
		{"H 0\nMEASURE 0 -> c[0]\nDETECTOR c[0]\n", "not deterministic"},
		{"RX 0.3 0\nMEASURE 0 -> c[0]\nDETECTOR c[0]\n", "not supported"},
		{"NOISE amplitude_damping 0.1\nX 0\nMEASURE 0 -> c[0]\nDETECTOR c[0]\n", "Pauli"},
		{"X 0\nMEASURE 0\n", "no DETECTOR"},
	} {
		p, err := sdk.Parse(tc.src)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.DetectorErrorModel(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%q: %v", tc.src, err)
		}
	}
	for _, bad := range []string{"DETECTOR\nH 0\n", "DETECTOR 3\nH 0\n", "OBSERVABLE_INCLUDE c[0]\nH 0\n", "OBSERVABLE_INCLUDE 99 c[0]\nH 0\n"} {
		if _, err := parser.Parse(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
