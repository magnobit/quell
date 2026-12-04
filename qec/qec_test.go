package qec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/magnobit/quell/assurance"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"
)

func planFor(t *testing.T, family string, n int) *Plan {
	t.Helper()
	p, e := Build(context.Background(), Config{Code: family, Parameter: n, Seed: 42})
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func TestCodeStructuresAndDistances(t *testing.T) {
	for _, tc := range []struct {
		f               string
		p, n, d, dx, dz int
	}{{"repetition", 3, 3, 1, 3, 1}, {"repetition", 5, 5, 1, 5, 1}, {"rotated-surface", 3, 9, 3, 3, 3}, {"rotated-surface", 5, 25, 5, 5, 5}} {
		t.Run(fmt.Sprint(tc.f, tc.p), func(t *testing.T) {
			c, e := NewCode(context.Background(), tc.f, tc.p)
			if e != nil || c.N != tc.n || c.Distance != tc.d || c.DX != tc.dx || c.DZ != tc.dz {
				t.Fatal(c, e)
			}
			v, e := ValidateCode(context.Background(), c)
			if e != nil || v.Status != "PROVEN" || v.Rank != c.N-1 {
				t.Fatal(v, e)
			}
			t.Logf("n=%d k=1 d=%d dx=%d dz=%d rank=%d searched=%d", c.N, c.Distance, c.DX, c.DZ, v.Rank, v.DistanceSearches)
		})
	}
}

// Locally numbered fixture for the published checkerboard rotated-CSS
// construction (Tomita-Svore 2014); see Code.References and architecture.
func TestRotatedSurface3ReferenceFixture(t *testing.T) {
	c, e := NewCode(context.Background(), "rotated-surface", 3)
	if e != nil {
		t.Fatal(e)
	}
	want := []string{"XXIXXIIII", "IZZIZZIII", "IIIZZIZZI", "IIIIXXIXX", "IIIIIIXXI", "IXXIIIIII", "ZIIZIIIII", "IIIIIZIIZ"}
	for i, s := range c.Checks {
		if s.Pauli != want[i] {
			t.Fatal(i, s.Pauli, want[i])
		}
	}
	if c.LogicalX != "XIIXIIXII" || c.LogicalZ != "ZZZIIIIII" {
		t.Fatal(c.LogicalX, c.LogicalZ)
	}
}

func TestDistanceSearchRejectsLongRepresentativesOfDistanceOneCode(t *testing.T) {
	c, e := NewCode(context.Background(), "rotated-surface", 3)
	if e != nil {
		t.Fatal(e)
	}
	// Eight fixed ancillary data qubits leave q0 unprotected. The declared
	// weight-three logical representatives still commute/anticommute correctly.
	for i, q := range []int{1, 2, 3, 4, 5, 6, 7, 8} {
		axis := byte('Z')
		if q == 3 || q == 6 {
			axis = 'X'
		}
		c.Checks[i].Pauli = word(9, axis, q)
	}
	if _, e = ValidateCode(context.Background(), c); e == nil || !strings.Contains(e.Error(), "distance claim falsified") {
		t.Fatal("rank/long logical representatives were mistaken for distance proof", e)
	}
}
func TestExtremeAndInvalidNoiseProbabilities(t *testing.T) {
	p, e := Build(context.Background(), Config{Code: "repetition", Parameter: 5, Rounds: 3, Noise: Noise{X: 1, Measurement: 1}})
	if e != nil {
		t.Fatal(e)
	}
	r, e := Run(context.Background(), *p)
	if e != nil {
		t.Fatal(e)
	}
	for i, round := range r.Shots[0].Rounds {
		events := "0000"
		if i == 0 {
			events = "1111"
		}
		if round.TrueSyndrome != "0000" || round.Observed != "1111" || round.DetectionEvents != events {
			t.Fatal(round)
		}
	}
}
func TestInvalidStabilizersAndLogicalClaims(t *testing.T) {
	for _, kind := range []string{"identity", "anticommute", "dependent", "bad-logical", "distance", "width", "axis", "mapping", "duplicate", "parameter", "coordinates"} {
		t.Run(kind, func(t *testing.T) {
			c, e := NewCode(context.Background(), "repetition", 3)
			if e != nil {
				t.Fatal(e)
			}
			switch kind {
			case "identity":
				c.Checks[0].Pauli = "III"
			case "anticommute":
				c.Checks[0].Pauli = "XII"
			case "dependent":
				c.Checks[1].Pauli = c.Checks[0].Pauli
			case "bad-logical":
				c.LogicalX = "XII"
			case "distance":
				c.Distance = 3
				c.DZ = 3
				c.LogicalZ = "ZZZ"
			case "width":
				c.Checks[0].Pauli = "ZZ"
			case "axis":
				c.Checks[0].Pauli = "ZAZ"
			case "mapping":
				c.Data[1].Physical = 0
			case "duplicate":
				c.Checks[1].ID = c.Checks[0].ID
			case "parameter":
				c.Parameter = 5
			case "coordinates":
				c.Data[1].X = 9
			}
			if _, e = ValidateCode(context.Background(), c); e == nil {
				t.Fatal("invalid structure accepted", kind)
			}
		})
	}
}
func TestEncodedPreparationNumerics(t *testing.T) {
	for _, family := range []string{"repetition", "rotated-surface"} {
		for _, n := range []int{3, 5} {
			for _, state := range []string{"zero", "one", "plus"} {
				t.Run(fmt.Sprint(family, n, state), func(t *testing.T) {
					p, e := Build(context.Background(), Config{Code: family, Parameter: n, Initial: state, Seed: 42, Operations: []Operation{{"X", "L0"}, {"Z", "L0"}}})
					if e != nil {
						t.Fatal(e)
					}
					r, e := CheckPreparation(context.Background(), *p)
					if e != nil || r.Status != assurance.Tested || r.MaximumError > 1e-10 {
						t.Fatal(r, e)
					}
					if p.Code.N <= 9 && len(r.Dense) != p.Code.N {
						t.Fatal("missing independent dense logical/code checks", r)
					}
					t.Logf("%s%d %s max error=%g dense=%s", family, n, state, r.MaximumError, r.DenseStatus)
				})
			}
		}
	}
}
func TestKnownRepetitionSyndromesAndTemporalEvents(t *testing.T) {
	for q, want := range []string{"10", "11", "01"} {
		p, e := Build(context.Background(), Config{Code: "repetition", Parameter: 3, Seed: 42, Rounds: 3, Injections: []Injection{{Round: 2, Shot: 0, Qubit: q, Pauli: "X"}}})
		if e != nil {
			t.Fatal(e)
		}
		r, e := Run(context.Background(), *p)
		if e != nil {
			t.Fatal(e)
		}
		rounds := r.Shots[0].Rounds
		if rounds[0].Observed != "00" || rounds[1].Observed != want || rounds[1].DetectionEvents != want || rounds[2].Observed != want || rounds[2].DetectionEvents != "00" {
			t.Fatal(rounds)
		}
		if r.Shots[0].Residual.InCodeSpace {
			t.Fatal("error incorrectly remains in code space")
		}
	}
	p, e := Build(context.Background(), Config{Code: "repetition", Parameter: 3, Rounds: 3, MeasurementFlips: []MeasurementFlip{{Round: 2, Shot: 0, Check: "s0"}}})
	if e != nil {
		t.Fatal(e)
	}
	r, e := Run(context.Background(), *p)
	if e != nil {
		t.Fatal(e)
	}
	rounds := r.Shots[0].Rounds
	if rounds[1].TrueSyndrome != "00" || rounds[1].DetectionEvents != "10" || rounds[2].DetectionEvents != "10" {
		t.Fatal(rounds)
	}
}
func TestEverySinglePauliSyndromeMatchesActualTableau(t *testing.T) {
	for _, family := range []string{"repetition", "rotated-surface"} {
		for _, n := range []int{3, 5} {
			p := planFor(t, family, n)
			for q := 0; q < p.Code.N; q++ {
				for _, axis := range []byte{'X', 'Y', 'Z'} {
					tableau, e := encodedTableau(context.Background(), *p)
					if e != nil {
						t.Fatal(e)
					}
					switch axis {
					case 'X':
						tableau.X(q)
					case 'Y':
						tableau.Y(q)
					case 'Z':
						tableau.Z(q)
					}
					var x, z uint32
					inject(&x, &z, q, axis)
					want := syndrome(p.Code, x, z)
					rng := rand.New(rand.NewSource(42))
					var observed strings.Builder
					for _, check := range p.Code.Checks {
						observed.WriteByte('0' + byte(parityMeasurement(tableau, check.Pauli, p.Code.N, rng)))
					}
					if observed.String() != want {
						t.Fatalf("%s%d %c%d: tableau %s frame %s", family, n, axis, q, observed.String(), want)
					}
				}
			}
		}
	}
}
func TestSeededNoiseAndJSONReplay(t *testing.T) {
	p, e := Build(context.Background(), Config{Code: "repetition", Parameter: 5, Seed: 11, Shots: 8, Rounds: 5, Noise: Noise{X: .1, Y: .05, Z: .02, Measurement: .1}})
	if e != nil {
		t.Fatal(e)
	}
	a, e := Run(context.Background(), *p)
	if e != nil {
		t.Fatal(e)
	}
	b, e := Run(context.Background(), *p)
	if e != nil || a.OutputHash != b.OutputHash || !reflect.DeepEqual(a.Shots, b.Shots) {
		t.Fatal(e)
	}
	lock, e := Lock(context.Background(), *p)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(lock)
	if e != nil {
		t.Fatal(e)
	}
	var restored Experiment
	if e = json.Unmarshal(raw, &restored); e != nil {
		t.Fatal(e)
	}
	if _, e = Replay(context.Background(), restored); e != nil {
		t.Fatal(e)
	}
	restored.Result.Shots[0].Rounds[0].Observed = "forged"
	if _, e = Replay(context.Background(), restored); e == nil {
		t.Fatal("tampered QEC artifact accepted")
	}
}
func TestBoundariesCancellationAndNoPartialSuccess(t *testing.T) {
	for _, config := range []Config{{Code: "rotated-surface", Parameter: 2}, {Code: "repetition", Parameter: 7}, {Code: "qLDPC", Parameter: 3}, {Code: "repetition", Parameter: 3, Decoder: "mwpm"}, {Code: "repetition", Parameter: 3, Engine: "cudaq-gpu"}, {Code: "repetition", Parameter: 3, MemoryBytes: 1}, {Code: "repetition", Parameter: 3, Noise: Noise{X: .8, Y: .3}}, {Code: "repetition", Parameter: 3, Operations: []Operation{{"H", "L0"}}}, {Code: "repetition", Parameter: 3, Injections: []Injection{{Round: 4, Qubit: 0, Pauli: "X"}}}} {
		if _, e := Build(context.Background(), config); e == nil {
			t.Fatal("invalid config accepted", config)
		}
	}
	p := planFor(t, "rotated-surface", 5)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r, e := Run(ctx, *p); r != nil || !errors.Is(e, context.Canceled) {
		t.Fatal(r, e)
	}
	if _, e := Build(ctx, p.Config); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	ctx, deadline := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer deadline()
	if r, e := Run(ctx, *p); r != nil || !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(r, e)
	}
	large, e := Build(context.Background(), Config{Code: "rotated-surface", Parameter: 5, Shots: 256, Rounds: 128, Seed: 42, MemoryBytes: 128 << 20})
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel = context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		r, e := Run(ctx, *large)
		if r != nil {
			done <- fmt.Errorf("partial successful result after cancel")
			return
		}
		done <- e
	}()
	time.Sleep(5 * time.Millisecond)
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation exceeded one second")
	}
	if r, e := Run(context.Background(), *p); e != nil || r == nil {
		t.Fatal("canceled run corrupted plan", e)
	}
}
func TestPlanTamperAndCapabilities(t *testing.T) {
	p := planFor(t, "rotated-surface", 3)
	p.Code.Data[0].X = 99
	if e := ValidatePlan(context.Background(), *p); e == nil {
		t.Fatal("mapping tamper accepted")
	}
	p.Hash = ""
	p.Hash, _ = hash(p)
	if e := ValidatePlan(context.Background(), *p); e == nil {
		t.Fatal("rehashed wrong mapping accepted")
	}
	for _, n := range []int{3, 5} {
		p = planFor(t, "repetition", n)
		d, e := DifferentialPreparation(context.Background(), *p)
		if e != nil || d.Status != assurance.Tested {
			t.Fatal(d, e)
		}
	}
}
func BenchmarkSyndromeRound(b *testing.B) {
	p, e := Build(context.Background(), Config{Code: "rotated-surface", Parameter: 3, Rounds: 16, Shots: 8, Seed: 42, Noise: Noise{X: .01, Y: .01, Z: .01, Measurement: .01}})
	if e != nil {
		b.Fatal(e)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, e := Run(context.Background(), *p); e != nil {
			b.Fatal(e)
		}
	}
}
