// Copyright 2026 Magnobit, Inc. All rights reserved.

package densitymatrix

import (
	"context"
	"math"
	"math/cmplx"
	"math/rand"
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/simulate"
)

func program(t *testing.T, src string) (*ir.Program, []parser.ObservableDecl) {
	t.Helper()
	c, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return ir.Lower(c), c.Observables
}

// --- independent dense reference -------------------------------------------

// embed builds the full 2^n x 2^n operator of a local 2^k x 2^k operator on
// qubits, by direct basis enumeration (no shared code with the kernels).
func embed(n int, qubits []int, local []complex128) [][]complex128 {
	d := 1 << uint(n)
	k := len(qubits)
	full := make([][]complex128, d)
	for i := range full {
		full[i] = make([]complex128, d)
	}
	mask := 0
	for _, q := range qubits {
		mask |= 1 << uint(q)
	}
	loc := func(x int) int {
		l := 0
		for i, q := range qubits {
			l |= (x >> uint(q) & 1) << uint(i)
		}
		return l
	}
	for i := 0; i < d; i++ {
		for j := 0; j < d; j++ {
			if i&^mask != j&^mask {
				continue
			}
			full[i][j] = local[loc(i)*(1<<uint(k))+loc(j)]
		}
	}
	return full
}

func dense(m *Matrix) [][]complex128 {
	d := 1 << uint(m.N)
	out := make([][]complex128, d)
	for r := 0; r < d; r++ {
		out[r] = make([]complex128, d)
		for c := 0; c < d; c++ {
			out[r][c] = m.At(r, c)
		}
	}
	return out
}

func krausRef(rho [][]complex128, ops [][][]complex128) [][]complex128 {
	d := len(rho)
	out := make([][]complex128, d)
	for i := range out {
		out[i] = make([]complex128, d)
	}
	for _, k := range ops {
		for a := 0; a < d; a++ {
			for b := 0; b < d; b++ {
				var s complex128
				for c := 0; c < d; c++ {
					if k[a][c] == 0 {
						continue
					}
					for e := 0; e < d; e++ {
						s += k[a][c] * rho[c][e] * cmplx.Conj(k[b][e])
					}
				}
				out[a][b] += s
			}
		}
	}
	return out
}

func maxDiff(a, b [][]complex128) float64 {
	m := 0.0
	for i := range a {
		for j := range a[i] {
			m = math.Max(m, cmplx.Abs(a[i][j]-b[i][j]))
		}
	}
	return m
}

func randomState(n int, rng *rand.Rand) *Matrix {
	// mixture of 3 random pure states
	d := 1 << uint(n)
	m := &Matrix{N: n, Data: make([]complex128, d*d)}
	for s := 0; s < 3; s++ {
		amp := make([]complex128, d)
		norm := 0.0
		for i := range amp {
			amp[i] = complex(rng.NormFloat64(), rng.NormFloat64())
			norm += real(amp[i] * cmplx.Conj(amp[i]))
		}
		w := rng.Float64() + 0.1
		p, _ := FromPure(amp)
		p.Scale(w / norm)
		m.Add(p)
	}
	m.Scale(1 / m.Trace())
	return m
}

func randomUnitary(k int, rng *rand.Rand) []complex128 {
	// Gram-Schmidt on a random complex matrix (columns).
	d := 1 << uint(k)
	cols := make([][]complex128, d)
	for j := range cols {
		v := make([]complex128, d)
		for i := range v {
			v[i] = complex(rng.NormFloat64(), rng.NormFloat64())
		}
		for _, u := range cols[:j] {
			var dot complex128
			for i := range v {
				dot += cmplx.Conj(u[i]) * v[i]
			}
			for i := range v {
				v[i] -= dot * u[i]
			}
		}
		n := 0.0
		for _, x := range v {
			n += real(x * cmplx.Conj(x))
		}
		for i := range v {
			v[i] /= complex(math.Sqrt(n), 0)
		}
		cols[j] = v
	}
	u := make([]complex128, d*d)
	for i := 0; i < d; i++ {
		for j := 0; j < d; j++ {
			u[i*d+j] = cols[j][i]
		}
	}
	return u
}

func TestUnitaryKernelMatchesDenseReference(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for _, n := range []int{1, 3, 5, 8} {
		for trial := 0; trial < 6; trial++ {
			k := 1 + trial%3
			if k > n {
				k = n
			}
			qs := rng.Perm(n)[:k]
			u := randomUnitary(k, rng)
			m := randomState(n, rng)
			want := krausRef(dense(m), [][][]complex128{embed(n, qs, u)})
			if err := m.ApplyUnitary(qs, u); err != nil {
				t.Fatal(err)
			}
			if d := maxDiff(dense(m), want); d > 1e-12 {
				t.Fatalf("n=%d qubits=%v: max diff %.3g", n, qs, d)
			}
		}
	}
}

func TestParallelKernelMatchesDenseReference(t *testing.T) {
	// 8 qubits = 65536 entries crosses the parallel threshold.
	rng := rand.New(rand.NewSource(7))
	n := 8
	m := randomState(n, rng)
	ch, err := AmplitudeDamping(0.3)
	if err != nil {
		t.Fatal(err)
	}
	want := krausRef(dense(m), [][][]complex128{embed(n, []int{5}, ch.Kraus[0]), embed(n, []int{5}, ch.Kraus[1])})
	if err := m.ApplyChannel(ch, 5); err != nil {
		t.Fatal(err)
	}
	if d := maxDiff(dense(m), want); d > 1e-12 {
		t.Fatalf("max diff %.3g", d)
	}
}

func TestTwoQubitChannelMatchesDenseReference(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	// Random 2-qubit channel from a random 8x4 isometry split into two Kraus ops.
	u := randomUnitary(3, rng) // 8x8; take first 4 columns as isometry V (8x4)
	k0 := make([]complex128, 16)
	k1 := make([]complex128, 16)
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			k0[i*4+j] = u[i*8+j]
			k1[i*4+j] = u[(i+4)*8+j]
		}
	}
	ch, err := NewChannel("random", 2, [][]complex128{k0, k1})
	if err != nil {
		t.Fatal(err)
	}
	n := 4
	m := randomState(n, rng)
	qs := []int{3, 1}
	want := krausRef(dense(m), [][][]complex128{embed(n, qs, k0), embed(n, qs, k1)})
	if err := m.ApplyChannel(ch, qs...); err != nil {
		t.Fatal(err)
	}
	if d := maxDiff(dense(m), want); d > 1e-12 {
		t.Fatalf("max diff %.3g", d)
	}
	if math.Abs(m.Trace()-1) > 1e-12 {
		t.Fatalf("trace %.15g", m.Trace())
	}
}

func TestKrausValidation(t *testing.T) {
	if _, err := NewChannel("bad", 1, [][]complex128{mat2(1, 0, 0, 0.9)}); err == nil || !strings.Contains(err.Error(), "trace preserving") {
		t.Fatalf("expected trace-preserving error, got %v", err)
	}
	if _, err := NewChannel("bad", 3, [][]complex128{identity(8)}); err == nil {
		t.Fatal("3-qubit channel accepted")
	}
	if _, err := Depolarizing(1.5); err == nil {
		t.Fatal("p > 1 accepted")
	}
	if _, err := AmplitudeDamping(math.NaN()); err == nil {
		t.Fatal("NaN accepted")
	}
}

// --- agreement with Quell's state-vector simulator --------------------------

var noiselessCircuits = []string{
	"H 0\nCNOT 0 1\nMEASURE\n",
	"H 0\nH 1\nH 2\nCCX 0 1 2\nCSWAP 2 0 1\nISWAP 0 2\nMEASURE\n",
	"RX 0.3 0\nRY 1.1 1\nRZ 0.7 2\nU 0.2 0.4 0.9 3\nCRX 0.5 0 3\nCRY 1.3 1 2\nCRZ 2.1 3 0\nP 0.8 1\nSX 2\nT 3\nTDG 0\nS 1\nSDG 2\nSWAP 1 3\nCZ 0 2\nY 1\nZ 3\nX 0\nMEASURE\n",
}

func TestNoiselessMatchesStateVector(t *testing.T) {
	for _, src := range noiselessCircuits {
		p, _ := program(t, src)
		sv, err := simulate.EvolveUnitary(p)
		if err != nil {
			t.Fatal(err)
		}
		want := sv.Probs()
		res, err := Run(context.Background(), p, Options{Shots: 10, Seed: 1})
		if err != nil {
			t.Fatal(err)
		}
		for x := range want {
			if math.Abs(res.Probabilities[x]-want[x]) > 1e-12 {
				t.Fatalf("%q: P(%d)=%.15g want %.15g", src, x, res.Probabilities[x], want[x])
			}
		}
		if math.Abs(res.Purity-1) > 1e-12 {
			t.Fatalf("%q: purity %.15g", src, res.Purity)
		}
	}
}

// --- analytic noise ---------------------------------------------------------

func TestAnalyticNoise(t *testing.T) {
	cases := []struct {
		src  string
		want map[int]float64
	}{
		// X then depolarizing p: P(1) = 1 - 2p/3.
		{"NOISE depolarizing 0.3\nX 0\nMEASURE\n", map[int]float64{1: 1 - 0.2, 0: 0.2}},
		// X then amplitude damping gamma: P(0) = gamma.
		{"NOISE amplitude_damping 0.25\nX 0\nMEASURE\n", map[int]float64{0: 0.25, 1: 0.75}},
		// Bit flip p after X: P(0) = p.
		{"NOISE bit_flip 0.1\nX 0\nMEASURE\n", map[int]float64{0: 0.1, 1: 0.9}},
		// Phase damping (Z flip) on |+> then H: P(1) = p.
		{"NOISE phase_damping 0.2\nH 0\nH 0\nMEASURE\n", map[int]float64{0: 0.8, 1: 0.2}},
	}
	for _, tc := range cases {
		p, _ := program(t, tc.src)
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
				t.Fatalf("%q: P(%d)=%.15g want %.15g", tc.src, x, res.Probabilities[x], w)
			}
		}
	}
}

func TestReadoutError(t *testing.T) {
	p, _ := program(t, "NOISE readout 0.1\nX 0\nMEASURE\n")
	nm, err := FromProgram(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), p, Options{Shots: 1, Seed: 1, Noise: nm})
	if err != nil {
		t.Fatal(err)
	}
	if res.Probabilities[1] != 1 || math.Abs(res.ReadoutProbabilities[0]-0.1) > 1e-15 {
		t.Fatalf("pre %v post %v", res.Probabilities, res.ReadoutProbabilities)
	}
}

// Exact DM distribution vs Quell's own trajectory simulator, statistically.
func TestMatchesTrajectorySimulator(t *testing.T) {
	srcs := []string{
		"NOISE depolarizing 0.05\nNOISE amplitude_damping 0.04\nNOISE phase_damping 0.03\nNOISE bit_flip 0.02\nH 0\nCNOT 0 1\nCNOT 1 2\nRY 0.7 2\nCZ 2 0\nMEASURE\n",
		"NOISE amplitude_damping 0.1\nNOISE readout 0.05\nX 0\nH 1\nMEASURE 1 -> c[1]\nIF c[1]==1 X 2\nRESET 0\nCNOT 2 0\nMEASURE\n",
	}
	const shots = 40000
	for _, src := range srcs {
		p, _ := program(t, src)
		nm, err := FromProgram(p, 0)
		if err != nil {
			t.Fatal(err)
		}
		res, err := Run(context.Background(), p, Options{Shots: 1, Seed: 1, Noise: nm})
		if err != nil {
			t.Fatal(err)
		}
		traj, err := simulate.RunProgramOpts(p, simulate.Options{Shots: shots, Seed: 11})
		if err != nil {
			t.Fatal(err)
		}
		for x, pr := range res.ReadoutProbabilities {
			got := float64(traj.Counts[format(x, res.NumQubits)]) / shots
			sigma := math.Sqrt(pr*(1-pr)/shots) + 1e-4
			if math.Abs(got-pr) > 5*sigma {
				t.Fatalf("%q: outcome %s exact %.4f trajectory %.4f", src, format(x, res.NumQubits), pr, got)
			}
		}
	}
}

// --- branching, control flow, observables, limits ---------------------------

func TestTeleportationIsExact(t *testing.T) {
	// Teleport RY(0.9)|0> from qubit 0 to 2 with feed-forward corrections.
	src := "RY 0.9 0\nH 1\nCNOT 1 2\nCNOT 0 1\nH 0\nMEASURE 0 -> c[0]\nMEASURE 1 -> c[1]\nIF c[1]==1 X 2\nIF c[0]==1 Z 2\nMEASURE\n"
	p, _ := program(t, src)
	res, err := Run(context.Background(), p, Options{Shots: 100, Seed: 3})
	if err != nil {
		t.Fatal(err)
	}
	p1 := 0.0
	for x, v := range res.Probabilities {
		if x>>2&1 == 1 {
			p1 += v
		}
	}
	want := math.Pow(math.Sin(0.45), 2)
	if math.Abs(p1-want) > 1e-12 {
		t.Fatalf("P(q2=1)=%.15g want %.15g", p1, want)
	}
	if res.Branches != 4 {
		t.Fatalf("branches=%d want 4", res.Branches)
	}
}

func TestUnreadMeasurementDephasesWithoutBranching(t *testing.T) {
	p, _ := program(t, "H 0\nMEASURE 0\nH 0\nMEASURE\n")
	res, err := Run(context.Background(), p, Options{Shots: 1, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.Branches != 1 || math.Abs(res.Probabilities[0]-0.5) > 1e-12 {
		t.Fatalf("branches=%d probs=%v", res.Branches, res.Probabilities)
	}
}

func TestCaptureClassical(t *testing.T) {
	p, _ := program(t, "H 0\nMEASURE 0 -> c[1]\nMEASURE\n")
	res, err := Run(context.Background(), p, Options{Shots: 2000, Seed: 5, CaptureClassical: true})
	if err != nil {
		t.Fatal(err)
	}
	// One qubit, two classical bits (0.11.0): c[1] keeps the mid-circuit
	// outcome and the terminal MEASURE writes qubit 0 into c[0], so the two
	// bits always agree.
	if p.NumQubits != 1 || p.Clbits() != 2 {
		t.Fatalf("qubits %d clbits %d", p.NumQubits, p.Clbits())
	}
	if math.Abs(res.ClassicalProbabilities["00"]-0.5) > 1e-12 || math.Abs(res.ClassicalProbabilities["11"]-0.5) > 1e-12 {
		t.Fatalf("classical %v", res.ClassicalProbabilities)
	}
	if res.ClassicalCounts["00"]+res.ClassicalCounts["11"] != 2000 {
		t.Fatalf("classical counts %v", res.ClassicalCounts)
	}
}

func TestWhileSwitchAssert(t *testing.T) {
	// Repeat-until-success: measure H|0> until outcome 0 (at most 5 tries).
	src := "H 0\nMEASURE 0 -> c[0]\nWHILE c[0]==1 MAX 5 {\nRESET 0\nH 0\nMEASURE 0 -> c[0]\n}\nMEASURE\n"
	p, _ := program(t, src)
	res, err := Run(context.Background(), p, Options{Shots: 1, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(res.Probabilities[1]-math.Pow(0.5, 6)) > 1e-12 {
		t.Fatalf("P(1)=%.15g want %.15g", res.Probabilities[1], math.Pow(0.5, 6))
	}
	p2, _ := program(t, "H 0\nMEASURE 0 -> c[0]\nASSERT c[0]==0\n")
	if _, err := Run(context.Background(), p2, Options{Shots: 1, Seed: 1}); err == nil || !strings.Contains(err.Error(), "ASSERT") {
		t.Fatalf("expected ASSERT failure, got %v", err)
	}
}

func TestObservables(t *testing.T) {
	p, obs := program(t, "observable zz = Z(0) * Z(1)\nobservable x0 = X(0)\nNOISE depolarizing 0.1\nH 0\nCNOT 0 1\nMEASURE\n")
	nm, err := FromProgram(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), p, Options{Shots: 1, Seed: 1, Noise: nm, Observables: obs})
	if err != nil {
		t.Fatal(err)
	}
	// Bell state with depolarizing after each gate: brute-force reference.
	ref := 0.0
	for x, v := range res.Probabilities {
		if (x&1)^(x>>1&1) == 0 {
			ref += v
		} else {
			ref -= v
		}
	}
	if math.Abs(res.Expectations["zz"]-ref) > 1e-12 {
		t.Fatalf("<ZZ>=%.15g want %.15g", res.Expectations["zz"], ref)
	}
	if math.Abs(res.Expectations["x0"]) > 1e-12 {
		t.Fatalf("<X0>=%.15g want 0", res.Expectations["x0"])
	}
	// Noiseless check of a Y term: <Y0 Y1> on Bell |Phi+> is -1.
	p2, obs2 := program(t, "observable yy = Y(0) * Y(1)\nH 0\nCNOT 0 1\nMEASURE\n")
	res2, err := Run(context.Background(), p2, Options{Shots: 1, Seed: 1, Observables: obs2})
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(res2.Expectations["yy"]+1) > 1e-12 {
		t.Fatalf("<YY>=%.15g want -1", res2.Expectations["yy"])
	}
}

func TestLimitsAndCancellation(t *testing.T) {
	p, _ := program(t, "H 13\nMEASURE\n")
	if _, err := Run(context.Background(), p, Options{Shots: 1}); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("expected qubit-limit error, got %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p2, _ := program(t, "H 0\nMEASURE\n")
	if _, err := Run(ctx, p2, Options{Shots: 1}); err == nil {
		t.Fatal("cancelled run succeeded")
	}
	// Branch budget: 9 read measurements on 9 qubits -> 512 branches > 256.
	var b strings.Builder
	for q := 0; q < 9; q++ {
		b.WriteString("H " + itoa(q) + "\nMEASURE " + itoa(q) + " -> c[" + itoa(q) + "]\n")
	}
	b.WriteString("IF c[0]==1 X 0\n")
	p3, _ := program(t, b.String())
	if _, err := Run(context.Background(), p3, Options{Shots: 1}); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("expected branch-budget error, got %v", err)
	}
}

func itoa(i int) string {
	return string(rune('0' + i))
}

func TestSeedReproducible(t *testing.T) {
	p, _ := program(t, "NOISE depolarizing 0.1\nH 0\nCNOT 0 1\nMEASURE\n")
	nm, _ := FromProgram(p, 0)
	a, _ := Run(context.Background(), p, Options{Shots: 500, Seed: 42, Noise: nm})
	b, _ := Run(context.Background(), p, Options{Shots: 500, Seed: 42, Noise: nm})
	for k, v := range a.Counts {
		if b.Counts[k] != v {
			t.Fatalf("seeded runs differ: %v vs %v", a.Counts, b.Counts)
		}
	}
}

// Noisy multi-qubit gates (fused two-qubit pass and the three-qubit path)
// against the brute-force reference: unitary, then each touched qubit's noise.
func TestNoisyGatesMatchDenseReference(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	dep, _ := Depolarizing(0.07)
	amp, _ := AmplitudeDamping(0.05)
	nm := NoiseModel{AfterGate: []Channel{dep, amp}}
	noise, err := nm.compile()
	if err != nil {
		t.Fatal(err)
	}
	n := 4
	for _, op := range []ir.Op{
		{Kind: ir.OpCNOT, Qubits: []int{3, 1}},
		{Kind: ir.OpCRY, Qubits: []int{0, 2}, Args: []float64{0.8}},
		{Kind: ir.OpISWAP, Qubits: []int{1, 0}},
		{Kind: ir.OpCCX, Qubits: []int{2, 0, 3}},
		{Kind: ir.OpRX, Qubits: []int{2}, Args: []float64{1.3}},
	} {
		m := randomState(n, rng)
		u, qs, err := GateMatrix(op)
		if err != nil {
			t.Fatal(err)
		}
		want := krausRef(dense(m), [][][]complex128{embed(n, qs, u)})
		for _, q := range qs {
			for _, ch := range nm.AfterGate {
				var ks [][][]complex128
				for _, k := range ch.Kraus {
					ks = append(ks, embed(n, []int{q}, k))
				}
				want = krausRef(want, ks)
			}
		}
		if err := m.applyGate(op, noise); err != nil {
			t.Fatal(err)
		}
		if d := maxDiff(dense(m), want); d > 1e-12 {
			t.Fatalf("%s: max diff %.3g", op.Kind, d)
		}
	}
}
