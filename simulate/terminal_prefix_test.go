package simulate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
)

type m3Fixture struct {
	ID, Source string
	Qubits     int
	Bindings   []map[string]float64
}

const m3Asymmetric = "X 7\nH 0\nCNOT 0 2\nMEASURE 7 0 -> c[1] c[5]\n"

func m3Fixtures(t *testing.T) []m3Fixture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "benchmarks", "cpu-m1", "fixtures.v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct{ Cases []m3Fixture }
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	fixtures := []m3Fixture{{ID: "asymmetric-8", Source: m3Asymmetric, Qubits: 8, Bindings: []map[string]float64{{}}}}
	for _, f := range corpus.Cases {
		switch f.ID {
		case "bell-4", "bell-8", "ghz-8", "qft-16", "rotation-16":
			fixtures = append(fixtures, f)
		}
	}
	return fixtures
}

func m3Program(t *testing.T, source string, bindings map[string]float64) *ir.Program {
	t.Helper()
	circuit, err := parser.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	if err = check.Fail(circuit); err != nil {
		t.Fatal(err)
	}
	bound, err := ir.Bind(ir.Lower(circuit), bindings)
	if err != nil {
		t.Fatal(err)
	}
	return bound
}

func m3Same(a, b *Result) bool {
	return a.Seed == b.Seed && a.SeedGenerated == b.SeedGenerated &&
		a.NumQubits == b.NumQubits && a.Shots == b.Shots &&
		a.Probs == nil && b.Probs == nil && maps.Equal(a.Counts, b.Counts) &&
		maps.Equal(a.ClassicalCounts, b.ClassicalCounts) && maps.Equal(a.JointReadoutCounts, b.JointReadoutCounts)
}

func TestM3TerminalPrefixParity(t *testing.T) {
	out := os.Getenv("QUELL_M3_RAW")
	pairs := 1
	if out != "" {
		pairs = 9
	}
	var samples []map[string]any
	for _, f := range m3Fixtures(t) {
		p := m3Program(t, f.Source, f.Bindings[0])
		for _, shots := range []int{1, 4, 16} {
			t.Run(fmt.Sprintf("%s/%d", f.ID, shots), func(t *testing.T) {
				const seed int64 = 9007199254740993
				for i := 0; i < pairs; i++ {
					results := make([]*Result, 2)
					for lane := 0; lane < 2; lane++ {
						optimized := (lane+i)%2 != 0
						var before, after runtime.MemStats
						if out != "" {
							runtime.ReadMemStats(&before)
						}
						start := time.Now()
						var got *Result
						var err error
						if optimized {
							got, err = RunProgramContext(context.Background(), p, Options{Shots: shots, Seed: seed, CaptureClassical: true})
						} else {
							got, err = runTrajectoryShots(context.Background(), p, shots, f.Qubits, NoiseModel{}, seed, true, false)
						}
						ns := time.Since(start).Nanoseconds()
						if out != "" {
							runtime.ReadMemStats(&after)
						}
						if err != nil {
							t.Fatal(err)
						}
						slot := 0
						if optimized {
							slot = 1
						}
						results[slot] = got
						if out != "" {
							samples = append(samples, map[string]any{"fixture": f.ID, "shots": shots, "pair": i, "optimized": optimized,
								"method": got.ExecutionMethod, "wall_ns": ns, "allocated_bytes": after.TotalAlloc - before.TotalAlloc,
								"allocations": after.Mallocs - before.Mallocs, "counts": got.Counts, "classical": got.ClassicalCounts, "joint": got.JointReadoutCounts})
						}
					}
					if !m3Same(results[0], results[1]) {
						t.Fatalf("seeded outputs differ: %v vs %v", results[0], results[1])
					}
					want := MethodTrajectory
					if shots >= 4 && f.Qubits >= 8 {
						want = MethodTerminalPrefixReuse
					}
					if results[1].ExecutionMethod != want {
						t.Fatalf("method %s want %s", results[1].ExecutionMethod, want)
					}
					if f.ID == "asymmetric-8" {
						for key := range results[1].JointReadoutCounts {
							if key != "10000000/00000010" && key != "10000101/00100010" {
								t.Fatalf("unexpected analytical support: %s", key)
							}
						}
					}
				}
			})
		}
	}
	if out != "" {
		data, err := json.MarshalIndent(samples, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(out, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestM3TerminalPrefixExclusionsAndCancellation(t *testing.T) {
	ctx := context.Background()
	for _, source := range []string{
		"X 7\nH 0\nRESET 0\nMEASURE\n",
		"X 7\nH 0\nMEASURE 0 -> c[1]\nX 0\nMEASURE\n",
		"X 7\nH 0\nMEASURE 0 -> c[1]\nIF c[1]==1 X 0\nMEASURE\n",
	} {
		p := m3Program(t, source, nil)
		got, err := RunProgramContext(ctx, p, Options{Shots: 4, Seed: 42, CaptureClassical: true})
		if err != nil || got.ExecutionMethod != MethodTrajectory {
			t.Fatalf("must retain trajectory: %v %v", got, err)
		}
	}
	p := m3Program(t, m3Asymmetric, nil)
	for _, noise := range []NoiseModel{{BitFlip: .1}, {ReadoutError: .1}} {
		got, err := RunProgramContext(ctx, p, Options{Shots: 4, Seed: 42, CaptureClassical: true, Noise: noise})
		if err != nil || got.ExecutionMethod != MethodTrajectory {
			t.Fatalf("must retain noisy trajectory: %v %v", got, err)
		}
	}
	plan, err := PlanCPU(16, 16, false, 0)
	if err != nil || plan.EstimatedBytes < 2*plan.StatevectorBytes+8*(1<<16) {
		t.Fatalf("prefix plus shot plus probabilities exceeds CPU estimate: %v %v", plan, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	got, err := RunProgramContext(canceled, p, Options{Shots: 4, Seed: 42, CaptureClassical: true})
	if got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-cancel: %v %v", got, err)
	}
	var raw string
	for i := 0; i < 1024; i++ {
		raw += "H 15\n"
	}
	long := m3Program(t, raw+"MEASURE\n", nil)
	deadline, stop := context.WithTimeout(ctx, 3*time.Millisecond)
	defer stop()
	got, err = RunProgramContext(deadline, long, Options{Shots: 16, Seed: 42, CaptureClassical: true})
	if got != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: %v %v", got, err)
	}
}
