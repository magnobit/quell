package simulate

import (
	"context"
	"math"
	"testing"
)

func tvd(a, b map[string]int) float64 {
	na, nb := 0, 0
	for _, v := range a {
		na += v
	}
	for _, v := range b {
		nb += v
	}
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	d := 0.0
	for k := range keys {
		d += math.Abs(float64(a[k])/float64(na) - float64(b[k])/float64(nb))
	}
	return d / 2
}

// The terminal fast path must match trajectories in distribution for the
// qubit key, the classical key and their joint, with and without readout
// error.
func TestTerminalSamplingMatchesTrajectories(t *testing.T) {
	srcs := map[string]string{
		"reordered":  "H 0\nRY 1.1 1\nCNOT 0 2\nRX 0.4 2\nMEASURE 0 -> c[2]\nMEASURE 2 -> c[0]\nMEASURE 1\n",
		"partial":    "H 0\nCNOT 0 1\nRY 0.7 2\nMEASURE 1 -> c[0]\nBARRIER\nMEASURE 2 -> c[1]\n",
		"overwrite":  "H 0\nH 1\nMEASURE 0 -> c[0]\nMEASURE 1 -> c[0]\n",
		"twice-same": "RY 0.9 0\nMEASURE 0 -> c[1]\nMEASURE 0 -> c[0]\n",
	}
	const shots = 40000
	for name, src := range srcs {
		for _, readout := range []float64{0, 0.08} {
			p := m3Program(t, src, nil)
			noise := NoiseModel{ReadoutError: readout}
			fast, err := RunProgramContext(context.Background(), p, Options{Shots: shots, Seed: 4, CaptureClassical: true, TerminalSampling: true, Noise: noise})
			if err != nil {
				t.Fatal(err)
			}
			if fast.ExecutionMethod != MethodTerminalMeasurements {
				t.Fatalf("%s: method %s", name, fast.ExecutionMethod)
			}
			slow, err := runTrajectoryShots(context.Background(), p, shots, max(1, p.NumQubits), noise, 9, true, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, view := range []struct {
				label string
				a, b  map[string]int
			}{{"qubit", fast.Counts, slow.Counts}, {"classical", fast.ClassicalCounts, slow.ClassicalCounts}, {"joint", fast.JointReadoutCounts, slow.JointReadoutCounts}} {
				if d := tvd(view.a, view.b); d > 0.02 {
					t.Errorf("%s readout=%g %s tvd %.4f\nfast %v\nslow %v", name, readout, view.label, d, view.a, view.b)
				}
			}
		}
	}
}

// Anything that is not terminal-only still runs per-shot trajectories.
func TestTerminalSamplingFallsBack(t *testing.T) {
	for _, src := range []string{
		"H 0\nMEASURE 0 -> c[0]\nX 1\nMEASURE 1\n",
		"H 0\nMEASURE 0 -> c[0]\nIF c[0]==1 X 1\nMEASURE 1\n",
		"H 0\nRESET 0\nMEASURE\n",
	} {
		p := m3Program(t, src, nil)
		got, err := RunProgramContext(context.Background(), p, Options{Shots: 8, Seed: 1, CaptureClassical: true, TerminalSampling: true})
		if err != nil {
			t.Fatal(err)
		}
		if got.ExecutionMethod == MethodTerminalMeasurements {
			t.Fatalf("%q took the terminal path", src)
		}
	}
	p := m3Program(t, "H 0\nMEASURE 0 -> c[0]\n", nil)
	got, err := RunProgramContext(context.Background(), p, Options{Shots: 8, Seed: 1, CaptureClassical: true, TerminalSampling: true, Noise: NoiseModel{Depolarizing: 0.01}})
	if err != nil {
		t.Fatal(err)
	}
	if got.ExecutionMethod == MethodTerminalMeasurements {
		t.Fatal("gate noise took the terminal path")
	}
}
