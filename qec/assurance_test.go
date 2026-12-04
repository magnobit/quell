package qec

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/magnobit/quell/internal/bench"
	"testing"
)

func labSweep() SweepRequest {
	return SweepRequest{Schema: "quell-qec-sweep-request-v1", Cases: []Config{{Code: "repetition", Parameter: 3, Decoder: "repetition-reference-v1", Rounds: 3, Shots: 8, Seed: 42, Noise: Noise{X: .02, Measurement: .01}}, {Code: "repetition", Parameter: 5, Decoder: "repetition-mwpm-v1", Rounds: 3, Shots: 8, Seed: 42, Noise: Noise{X: .02, Measurement: .01}}, {Code: "rotated-surface", Parameter: 3, Decoder: "surface-mwpm-v1", Rounds: 3, Shots: 8, Seed: 42, Noise: Noise{X: .01, Y: .01, Z: .01, Measurement: .01}}, {Code: "rotated-surface", Parameter: 5, Decoder: "surface-mwpm-v1", Rounds: 3, Shots: 8, Seed: 42, Noise: Noise{X: .01, Y: .01, Z: .01, Measurement: .01}}}}
}
func TestQECIndependentAssuranceReferences(t *testing.T) {
	checks, e := ReferenceAudit(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	sum := 0
	for _, c := range checks {
		if c.Status != "TESTED" {
			t.Fatal(c)
		}
		sum += c.Cases
	}
	if sum != 1636 {
		t.Fatal(sum)
	}
	if _, e = resourceAudit(t.Context()); e != nil {
		t.Fatal(e)
	}
}
func TestQECSweepOrderedReplayAndLimits(t *testing.T) {
	req := labSweep()
	r, e := Sweep(t.Context(), req)
	if e != nil {
		t.Fatal(e)
	}
	if len(r.Cases) != 4 || r.Cases[0].Config.Parameter != 3 || r.Cases[1].Config.Parameter != 5 || r.Cases[3].Config.Parameter != 5 {
		t.Fatal(r)
	}
	replay, e := ReplaySweep(t.Context(), *r)
	if e != nil || replay.Checksum != r.Checksum {
		t.Fatal(e)
	}
	r.Cases[0].Statistics.LogicalFailures++
	r.Checksum = ""
	r.Checksum, _ = hash(r)
	if _, e = ReplaySweep(t.Context(), *r); e == nil {
		t.Fatal("rehashed sweep tamper accepted")
	}
	for _, cfg := range []SweepRequest{{Schema: "unknown", Cases: req.Cases}, {Schema: req.Schema, Cases: make([]Config, 17)}, {Schema: req.Schema, Cases: []Config{{Code: "repetition", Parameter: 3}}}, {Schema: req.Schema, Cases: []Config{{Code: "repetition", Parameter: 3, Decoder: "surface-mwpm-v1"}}}} {
		if _, e = Sweep(t.Context(), cfg); e == nil {
			t.Fatal("invalid sweep accepted")
		}
	}
	large := labSweep()
	biased := labSweep()
	biased.Cases[0].Injections = []Injection{{Round: 1, Shot: 0, Qubit: 0, Pauli: "X"}}
	if _, e = Sweep(t.Context(), biased); e == nil {
		t.Fatal("heterogeneous trials mislabeled as IID sweep")
	}
	for i := range large.Cases {
		large.Cases[i].Shots = 256
		large.Cases[i].Rounds = 8
	}
	if _, e = Sweep(t.Context(), large); e == nil {
		t.Fatal("aggregate sweep guard bypass")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r, e := Sweep(ctx, req); r != nil || !errors.Is(e, context.Canceled) {
		t.Fatal(r, e)
	}
	if r, e := Sweep(&pollContext{Context: context.Background(), stop: 8}, req); r != nil || !errors.Is(e, context.Canceled) {
		t.Fatal("partial sweep on cancel", r, e)
	}
}
func TestQECAssuranceReplayAndRehashedEvidence(t *testing.T) {
	req := AssuranceRequest{Schema: "quell-qec-assurance-request-v1", Sweep: labSweep(), PreparationEvidence: true}
	req.Sweep.Cases = req.Sweep.Cases[:1]
	res := resourceHandFixture()
	req.Resources = &res
	a, e := Assure(t.Context(), req)
	if e != nil {
		t.Fatal(e)
	}
	if a.Resources.Physical.TotalPhysicalQubits != 102 || len(a.Checks) < 10 {
		t.Fatal(a)
	}
	raw, _ := json.Marshal(a)
	var saved AssuranceArtifact
	if e = json.Unmarshal(raw, &saved); e != nil {
		t.Fatal(e)
	}
	fresh, e := ReplayAssurance(t.Context(), saved)
	if e != nil || fresh.SemanticHash != a.SemanticHash {
		t.Fatal(e)
	}
	saved.Checks[0].Detail = "fabricated reference"
	saved.SemanticHash, _ = assuranceSemantic(saved)
	saved.Checksum = ""
	saved.Checksum, _ = hash(saved)
	if _, e = ReplayAssurance(t.Context(), saved); e == nil {
		t.Fatal("rehashed fabricated assurance accepted")
	}
	var bad AssuranceArtifact
	var omitted AssuranceArtifact
	json.Unmarshal(raw, &omitted)
	omitted.Experiments[0].PhysicalPreparation = nil
	omitted.Experiments[0].PhysicalLockStatus = "fabricated hardware verification"
	omitted.Experiments[0].Checksum = ""
	omitted.Experiments[0].Checksum, _ = hash(omitted.Experiments[0])
	omitted.SemanticHash, _ = assuranceSemantic(omitted)
	omitted.Checksum = ""
	omitted.Checksum, _ = hash(omitted)
	if _, e = ReplayAssurance(t.Context(), omitted); e == nil {
		t.Fatal("rehashed omitted/fabricated physical evidence accepted")
	}
	json.Unmarshal(raw, &bad)
	bad.Experiments[0].Result.Shots[0].Decoded.Correction.X = "111"
	bad.Checksum = ""
	bad.Checksum, _ = hash(bad)
	if _, e = ReplayAssurance(t.Context(), bad); e == nil {
		t.Fatal("nested corrected result tamper accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if a, e = Assure(ctx, req); a != nil || !errors.Is(e, context.Canceled) {
		t.Fatal(a, e)
	}
}
func TestQECPhaseProfileAndSentinel(t *testing.T) {
	req := labSweep().Cases[0]
	req.Shots = 1
	req.Rounds = 1
	p, e := Profile(t.Context(), req, resourceHandFixture())
	if e != nil {
		t.Fatal(e)
	}
	if len(p.Benchmark.Rows) != 6 || len(p.Memory) != 6 {
		t.Fatal(p)
	}
	base := p.Benchmark
	candidate := base
	candidate.Rows = append([]bench.Row(nil), base.Rows...)
	candidate.Rows[0].Correctness = "failed"
	v, e := Execute(t.Context(), Request{Action: "regression", Baseline: &base, Candidate: &candidate})
	if e != nil || !v.Data.(bench.Sentinel).Failed {
		t.Fatal(v, e)
	}
	candidate = base
	candidate.Protocol = "different"
	if _, e = Execute(t.Context(), Request{Action: "regression", Baseline: &base, Candidate: &candidate}); e == nil {
		t.Fatal("incompatible profile accepted")
	}
	for _, m := range p.Memory {
		if m.Calls != 32 || m.BytesPerCall == 0 || m.AllocationsPerCall == 0 {
			t.Fatal(m)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r, e := Profile(ctx, req, resourceHandFixture()); r != nil || !errors.Is(e, context.Canceled) {
		t.Fatal(r, e)
	}
}
