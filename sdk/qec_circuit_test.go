// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk_test

import (
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/engine"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/sdk"
)

// Without noise every detector is deterministic: the exported Quell source
// parses, and replaying it on a CHP stabilizer tableau gives detectors and
// observables that are always 0 (X-check outcomes themselves are random).
func TestMemoryCircuitDetectorsDeterministic(t *testing.T) {
	for _, tc := range []struct {
		family         string
		size, rounds   int
		randomOutcomes bool
		basis          string
	}{{"repetition", 3, 3, false, "Z"}, {"steane", 0, 3, true, "Z"}, {"surface", 3, 3, true, "Z"}, {"surface", 5, 2, true, "Z"}, {"hgp-repetition", 3, 2, true, "Z"},
		{"steane", 0, 3, true, "X"}, {"surface", 3, 3, true, "X"}, {"surface", 5, 2, true, "X"}, {"hgp-repetition", 3, 2, true, "X"}} {
		code, err := sdk.QECCode(tc.family, tc.size)
		if err != nil {
			t.Fatal(err)
		}
		e, err := sdk.NewMemoryExperimentWith(code, tc.rounds, 0.001, sdk.MemoryOptions{Basis: tc.basis, Idle: true})
		if err != nil {
			t.Fatal(err)
		}
		src := e.Source()
		if _, err := parser.Parse(src); err != nil {
			t.Fatalf("%s: exported source does not parse: %v", code.Name, err)
		}
		rng := rand.New(rand.NewSource(5))
		seen := map[string]bool{}
		for shot := 0; shot < 30; shot++ {
			tab := engine.NewTableau(e.NumQubits)
			meas := make([]int, e.NumMeas)
			for _, line := range strings.Split(src, "\n") {
				f := strings.Fields(line)
				if len(f) == 0 || strings.HasPrefix(f[0], "//") || f[0] == "BARRIER" || f[0] == "DETECTOR" || f[0] == "OBSERVABLE_INCLUDE" {
					continue
				}
				q, _ := strconv.Atoi(f[1])
				switch f[0] {
				case "RESET":
					if tab.MeasureZ(q, rng) == 1 {
						tab.X(q)
					}
				case "H":
					tab.H(q)
				case "CNOT":
					b, _ := strconv.Atoi(f[2])
					tab.CNOT(q, b)
				case "MEASURE":
					m, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(f[3], "c["), "]"))
					meas[m] = tab.MeasureZ(q, rng)
				default:
					t.Fatalf("unexpected line %q", line)
				}
			}
			seen[fmt.Sprint(meas)] = true
			for d, ms := range e.Detectors {
				par := 0
				for _, m := range ms {
					par ^= meas[m]
				}
				if par != 0 {
					t.Fatalf("%s: detector %d fired without noise", code.Name, d)
				}
			}
			for k, ms := range e.Observables {
				par := 0
				for _, m := range ms {
					par ^= meas[m]
				}
				if par != 0 {
					t.Fatalf("%s: observable %d is 1 without noise", code.Name, k)
				}
			}
		}
		if tc.randomOutcomes && len(seen) < 2 {
			t.Fatalf("%s: X-check outcomes should be random", code.Name)
		}
	}
}

// The frame sampler's detector statistics match the DEM's first-order
// prediction, and every DEM mechanism has at least one detector (distance
// >= 2 at circuit level).
func TestMemoryDEMAgreesWithSampler(t *testing.T) {
	code, _ := sdk.SurfaceCode(3)
	e, err := sdk.NewMemoryExperiment(code, 3, 0.002)
	if err != nil {
		t.Fatal(err)
	}
	dem := e.DetectorErrorModel()
	pred := make([]float64, len(e.Detectors))
	for _, m := range dem {
		if len(m.Detectors) == 0 {
			t.Fatalf("undetectable logical mechanism %+v", m)
		}
		for _, d := range m.Detectors {
			pred[d] = pred[d]*(1-m.P) + m.P*(1-pred[d])
		}
	}
	const shots = 40000
	dets, _, err := e.Sample(ctx, shots, 9)
	if err != nil {
		t.Fatal(err)
	}
	for d := range e.Detectors {
		n := 0
		for s := range dets {
			n += int(dets[s][d])
		}
		got := float64(n) / shots
		if math.Abs(got-pred[d]) > 5*math.Sqrt(pred[d]/shots)+2e-3 {
			t.Fatalf("detector %d: sampled %.4f, DEM %.4f", d, got, pred[d])
		}
	}
	if txt := sdk.DEMText(dem[:1]); len(txt) < 10 || txt[:6] != "error(" {
		t.Fatalf("DEM text %q", txt)
	}
}

// circuitDistance is an upper bound on the circuit-level distance: the
// weight of a low-weight DEM error that flips the observable and no
// detector, found by BP+OSD with a deep combination sweep.
func circuitDistance(t *testing.T, code *sdk.CSSCode, rounds int) int {
	t.Helper()
	e, err := sdk.NewMemoryExperiment(code, rounds, 0.001)
	if err != nil {
		t.Fatal(err)
	}
	dem := e.DetectorErrorModel()
	nd := len(e.Detectors)
	h := make(sdk.BitMatrix, nd+1)
	for i := range h {
		h[i] = make([]byte, len(dem))
	}
	for j, m := range dem {
		for _, d := range m.Detectors {
			h[d][j] = 1
		}
		for _, k := range m.Observables {
			if k == 0 {
				h[nd][j] = 1
			}
		}
	}
	s := make([]byte, nd+1)
	s[nd] = 1
	dec, err := sdk.NewBPDecoder(h, 0.01, true)
	if err != nil {
		t.Fatal(err)
	}
	dec.OSDOrder, dec.OSDRefine = 60, true
	r, err := dec.Decode(s)
	if err != nil {
		t.Fatal(err)
	}
	w := 0
	for _, b := range r.Correction {
		w += int(b)
	}
	return w
}

// The surface code's layered N/Z schedule keeps the full circuit-level
// distance; swapping the two orders lets hook errors shorten it.
func TestSurfaceScheduleKeepsDistance(t *testing.T) {
	for _, d := range []int{3, 5} {
		code, _ := sdk.SurfaceCode(d)
		if got := circuitDistance(t, code, d); got != d {
			t.Fatalf("d=%d: circuit distance bound %d", d, got)
		}
		swapped := *code
		swap := func(s [][]int) [][]int {
			out := make([][]int, len(s))
			for i, sl := range s {
				out[i] = []int{sl[0], sl[2], sl[1], sl[3]}
			}
			return out
		}
		swapped.XSchedule, swapped.ZSchedule = swap(code.XSchedule), swap(code.ZSchedule)
		if got := circuitDistance(t, &swapped, d); got >= d {
			t.Fatalf("d=%d: swapped orders should lose distance, got %d", d, got)
		}
	}
}

// X-basis memory works below threshold, and with idle noise the layered
// surface-code schedule (depth 4) beats the check-by-check order.
func TestMemoryXBasisAndIdle(t *testing.T) {
	d3, _ := sdk.SurfaceCode(3)
	d5, _ := sdk.SurfaceCode(5)
	x3, err := sdk.MemoryLogicalErrorRateWith(ctx, d3, 3, 0.002, 10000, 1, sdk.MemoryOptions{Basis: "X"})
	if err != nil {
		t.Fatal(err)
	}
	x5, err := sdk.MemoryLogicalErrorRateWith(ctx, d5, 5, 0.002, 10000, 1, sdk.MemoryOptions{Basis: "X"})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("X basis p=0.002: d=3 %.5f/round, d=5 %.5f/round", x3.PerRound, x5.PerRound)
	if x5.PerRound >= x3.PerRound {
		t.Fatalf("X basis: d=5 not better than d=3")
	}
	seq := *d5
	seq.XSchedule, seq.ZSchedule = nil, nil
	lay, err := sdk.MemoryLogicalErrorRateWith(ctx, d5, 5, 0.003, 10000, 2, sdk.MemoryOptions{Idle: true})
	if err != nil {
		t.Fatal(err)
	}
	sq, err := sdk.MemoryLogicalErrorRateWith(ctx, &seq, 5, 0.003, 2000, 2, sdk.MemoryOptions{Idle: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("idle noise p=0.003, d=5: layered depth %d -> %.5f/round; check-by-check depth %d -> %.5f/round", lay.Depth, lay.PerRound, sq.Depth, sq.PerRound)
	if lay.Depth != 4 || sq.Depth <= lay.Depth || lay.PerRound >= sq.PerRound {
		t.Fatalf("layered %+v, sequential %+v", lay, sq)
	}
}

func TestMemoryBelowThreshold(t *testing.T) {
	d3, _ := sdk.SurfaceCode(3)
	d5, _ := sdk.SurfaceCode(5)
	r3, err := sdk.MemoryLogicalErrorRate(ctx, d3, 3, 0.002, 10000, 1)
	if err != nil {
		t.Fatal(err)
	}
	r5, err := sdk.MemoryLogicalErrorRate(ctx, d5, 5, 0.002, 10000, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("p=0.002 circuit-level: d=3 (3 rounds) %.5f/round [%s mechanisms]; d=5 (5 rounds) %.5f/round [%s mechanisms]",
		r3.PerRound, strconv.Itoa(r3.Mechanisms), r5.PerRound, strconv.Itoa(r5.Mechanisms))
	if r5.High >= r3.Low && r5.PerRound >= r3.PerRound {
		t.Fatalf("d=5 not better than d=3: %+v %+v", r3, r5)
	}
}
