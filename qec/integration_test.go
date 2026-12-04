package qec

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/magnobit/quell/assurance"
	"github.com/magnobit/quell/internal/bench"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestNoisyMultiRoundFramesMatchActualParityCircuits(t *testing.T) {
	for _, d := range []int{3, 5} {
		p, e := Build(context.Background(), Config{Code: "rotated-surface", Parameter: d, Initial: "plus", Rounds: 8, Shots: 4, Seed: 19, Noise: Noise{X: .1, Y: .1, Z: .1, Measurement: .15}})
		if e != nil {
			t.Fatal(e)
		}
		r, e := Run(context.Background(), *p)
		if e != nil {
			t.Fatal(e)
		}
		for _, shot := range r.Shots {
			tableau, e := encodedTableau(context.Background(), *p)
			if e != nil {
				t.Fatal(e)
			}
			rng := rand.New(rand.NewSource(31))
			prevX, prevZ := strings.Repeat("0", p.Code.N), strings.Repeat("0", p.Code.N)
			for _, round := range shot.Rounds {
				for q := 0; q < p.Code.N; q++ {
					if round.ErrorX[q] != prevX[q] {
						tableau.X(q)
					}
					if round.ErrorZ[q] != prevZ[q] {
						tableau.Z(q)
					}
				}
				var actual strings.Builder
				for _, check := range p.Code.Checks {
					actual.WriteByte('0' + byte(parityMeasurement(tableau, check.Pauli, p.Code.N, rng)))
				}
				if actual.String() != round.TrueSyndrome {
					t.Fatalf("d%d shot%d round%d: actual %s frame %s", d, shot.Index, round.Time, actual.String(), round.TrueSyndrome)
				}
				prevX, prevZ = round.ErrorX, round.ErrorZ
			}
		}
	}
}
func TestZeroSyndromeIsNotEvidenceOfLogicalSuccess(t *testing.T) {
	p := planFor(t, "repetition", 3)
	p, e := Build(context.Background(), Config{Code: "repetition", Parameter: 3, Initial: "plus", Rounds: 1, Injections: []Injection{{Round: 1, Shot: 0, Qubit: 0, Pauli: "Z"}}})
	if e != nil {
		t.Fatal(e)
	}
	r, e := Run(context.Background(), *p)
	if e != nil || r.Shots[0].Rounds[0].TrueSyndrome != "00" {
		t.Fatal(r, e)
	}
	tableau, e := encodedTableau(context.Background(), *p)
	if e != nil {
		t.Fatal(e)
	}
	tableau.Z(0)
	if parityMeasurement(tableau, p.Code.LogicalX, p.Code.N, rand.New(rand.NewSource(42))) != 1 {
		t.Fatal("undetected phase error did not flip the actual encoded plus-state logical-X check")
	}
	if r.Shots[0].Residual.AntiLogicalX == nil || !*r.Shots[0].Residual.AntiLogicalX {
		t.Fatal("missing algebraic residual")
	}
}

type pollContext struct {
	context.Context
	polls atomic.Int64
	stop  int64
}

func (c *pollContext) Err() error {
	n := c.polls.Add(1)
	if c.stop > 0 && n >= c.stop {
		return context.Canceled
	}
	return c.Context.Err()
}
func TestMidLoopCooperativeCancellation(t *testing.T) {
	p, e := Build(context.Background(), Config{Code: "rotated-surface", Parameter: 5, Rounds: 128, Shots: 256, MemoryBytes: 128 << 20})
	if e != nil {
		t.Fatal(e)
	}
	counter := &pollContext{Context: context.Background()}
	if e = ValidatePlan(counter, *p); e != nil {
		t.Fatal(e)
	}
	mid := &pollContext{Context: context.Background(), stop: counter.polls.Load() + 64}
	r, e := Run(mid, *p)
	if r != nil || !errors.Is(e, context.Canceled) {
		t.Fatal(r, e)
	}
	t.Logf("canceled after %d context polls beyond plan-validation baseline %d", mid.polls.Load(), counter.polls.Load())
}
func TestConcurrentSyndromeRunsDoNotShareRNG(t *testing.T) {
	p := planFor(t, "repetition", 3)
	want, e := Run(context.Background(), *p)
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := Run(context.Background(), *p)
			if e != nil || r.OutputHash != want.OutputHash {
				t.Error("concurrent deterministic run mismatch", e)
			}
		}()
	}
	wg.Wait()
}
func TestSurface5LockAndRehashedIdentityTamper(t *testing.T) {
	p := planFor(t, "rotated-surface", 5)
	lock, e := Lock(context.Background(), *p)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(lock)
	var restored Experiment
	if e = json.Unmarshal(raw, &restored); e != nil {
		t.Fatal(e)
	}
	if _, e = Replay(context.Background(), restored); e != nil {
		t.Fatal(e)
	}
	restored.Identity.BinaryHash = "changed"
	restored.Checksum = ""
	restored.Checksum, _ = hash(restored)
	if _, e = Replay(context.Background(), restored); e == nil {
		t.Fatal("rehashed executable identity change accepted")
	}
}
func TestQECBenchmarkReusesSentinel(t *testing.T) {
	p := planFor(t, "repetition", 3)
	baseline, e := Measure(context.Background(), *p)
	if e != nil || baseline.Rows[0].ExecuteMedianMS <= 0 {
		t.Fatal(baseline, e)
	}
	candidate := baseline
	candidate.Rows = append([]bench.Row(nil), baseline.Rows...)
	candidate.Rows[0].Correctness = "fail"
	response, e := Execute(context.Background(), Request{Action: "regression", Baseline: &baseline, Candidate: &candidate})
	if e != nil || !Rejected(response) {
		t.Fatal(response, e)
	}
	v := response.Data.(bench.Sentinel)
	if !v.Failed || v.Compared != 1 {
		t.Fatal(v)
	}
	candidate.Protocol = "ordinary-physical-circuit"
	if _, e = Execute(context.Background(), Request{Action: "regression", Baseline: &baseline, Candidate: &candidate}); e == nil {
		t.Fatal("QEC/physical benchmark scopes mixed")
	}
	if _, e = Execute(context.Background(), Request{Action: "reference", Plan: p}); e != nil {
		t.Fatal(e)
	}
	other := planFor(t, "rotated-surface", 3)
	d, e := DifferentialPreparation(context.Background(), *other)
	if e != nil || d.Status != assurance.NotEstablished {
		t.Fatal(d, e)
	}
}
