package qec

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
)

func resourceFixture() ResourceRequest { return resourceHandFixture() }

func TestResourceHandDerivedScheduleAndUnion(t *testing.T) {
	r, e := EstimateResources(t.Context(), resourceFixture())
	if e != nil {
		t.Fatal(e)
	}
	// Independent hand schedule: H end3; T outputs8,13/end11,16;
	// CX end22, measure25, reset28. Base path without supply: 18 cycles.
	if r.Counts.Clifford != 3 || r.Counts.T != 2 || r.Counts.TDepth != 1 || r.Counts.Measurements != 1 || r.Counts.Resets != 1 || r.Counts.CriticalPathOperations != 5 || r.CriticalPathCycles != 18 || r.SyndromeCycles != 28 || *r.DurationNS != 28000 {
		t.Fatalf("wrong accounting: %+v", r)
	}
	if r.Physical.TotalPatches != 6 || r.Physical.DataQubits != 54 || r.Physical.MeasurementAncillas != 48 || r.Physical.FactoryPhysicalQubits != 34 || r.Physical.TotalPhysicalQubits != 102 {
		t.Fatal(r.Physical)
	}
	if r.Magic.Supplied != 2 || r.Magic.InputStates != 30 || r.Magic.TotalWaitCycles != 15 || math.Abs(*r.Magic.LeadingOrderOutputError-3.5e-8) > 1e-20 || math.Abs(*r.Budget.ConditionalUnionEstimate-.000170) > 1e-15 || r.Budget.Status != "ASSUMED_WITHIN_TARGET" || r.Budget.PatchCycleOpportunities != 168 {
		t.Fatal(r.Magic, r.Budget)
	}
	if r.Schedule[4].ActivePatchCycles != 12 || len(r.Schedule[4].Dependencies) != 2 {
		t.Fatal(r.Schedule)
	}
	cfg := resourceFixture()
	cfg.Factory.Count = 2
	r, e = EstimateResources(t.Context(), cfg)
	if e != nil || r.SyndromeCycles != 23 || r.Physical.TotalPhysicalQubits != 136 {
		t.Fatal(r, e)
	}
	cfg = resourceFixture()
	cfg.Operations[3].DependsOn = []string{"t0"}
	r, e = EstimateResources(t.Context(), cfg)
	if e != nil || r.Counts.TDepth != 2 {
		t.Fatal(r, e)
	}
}
func TestResourceStructuralLayoutsAndUnknownEvidence(t *testing.T) {
	for _, d := range []int{3, 5, 7, 99} {
		c := resourceFixture()
		c.Distance = d
		c.Architecture = ResourceArchitecture{Model: "algebraic-data-only-v1", Source: "structural data only"}
		c.Factory = nil
		r, e := EstimateResources(t.Context(), c)
		if e != nil || r.Physical.DataPerPatch != uint64(d*d) || r.Physical.MeasurementAncillas != 0 || r.DurationNS != nil || r.Status != "NOT_ESTABLISHED" {
			t.Fatal(r, e)
		}
	}
	c := resourceFixture()
	c.Distance = 0
	r, e := EstimateResources(t.Context(), c)
	if e != nil || r.Physical != nil || r.DurationNS != nil || r.Status != "NOT_ESTABLISHED" {
		t.Fatal(r, e)
	}
	c = resourceFixture()
	c.ErrorModel = nil
	r, e = EstimateResources(t.Context(), c)
	if e != nil || r.Budget.ConditionalUnionEstimate != nil || r.Budget.Status != "NOT_ESTABLISHED" {
		t.Fatal(r, e)
	}
	c = resourceFixture()
	c.Factory.OutputErrorBound = nil
	r, e = EstimateResources(t.Context(), c)
	if e != nil || r.Budget.Status != "NOT_ESTABLISHED" {
		t.Fatal(r, e)
	}
	c = resourceFixture()
	c.Factory = nil
	r, e = EstimateResources(t.Context(), c)
	if e != nil || r.DurationNS != nil || r.Magic.Supplied != 0 {
		t.Fatal(r, e)
	}
	c = resourceFixture()
	c.TargetFailure = 1e-8
	r, e = EstimateResources(t.Context(), c)
	if e != nil || r.Budget.Status != "ASSUMED_EXCEEDS_TARGET" {
		t.Fatal(r, e)
	}
	c = resourceFixture()
	c.Architecture.ExtraPhysicalQubits = 2
	r, e = EstimateResources(t.Context(), c)
	if e != nil || r.Budget.Status != "NOT_ESTABLISHED" {
		t.Fatal(r, e)
	}
}
func TestResourceInvalidAndOverflow(t *testing.T) {
	changes := []func(*ResourceRequest){func(c *ResourceRequest) { c.Factory.InputError = nil }, func(c *ResourceRequest) { c.Factory.StartupCycles = nil }, func(c *ResourceRequest) { c.Schema = "unknown" }, func(c *ResourceRequest) { c.Distance = 4 }, func(c *ResourceRequest) { c.LogicalQubits = 129 }, func(c *ResourceRequest) { c.TargetFailure = math.NaN() }, func(c *ResourceRequest) { c.Operations[0].Kind = "CCX" }, func(c *ResourceRequest) { c.Operations[4].Qubits = []int{0, 0} }, func(c *ResourceRequest) { c.Operations[0].DependsOn = []string{"cx"} }, func(c *ResourceRequest) { c.Operations[1].ID = "h0" }, func(c *ResourceRequest) { delete(c.Architecture.GateSteps, "H") }, func(c *ResourceRequest) { *c.Factory.InputError = .1 }, func(c *ResourceRequest) { c.Factory.Count = 65 }, func(c *ResourceRequest) { c.Factory.Protocol = "simulated-factory" }, func(c *ResourceRequest) { c.Factory.OutputErrorBound = new(float64) }, func(c *ResourceRequest) { c.ErrorModel.PerPatchCycle = nil }, func(c *ResourceRequest) { c.Architecture.CycleNS = 0 }, func(c *ResourceRequest) { c.Architecture.RoutingPatches = 1_000_001 }, func(c *ResourceRequest) { c.Operations = make([]ResourceOperation, 2049) }, func(c *ResourceRequest) {
		c.Distance = 99
		c.Architecture.CycleNS = 1_000_000_000
		for k := range c.Architecture.GateSteps {
			c.Architecture.GateSteps[k] = 1_000_000
		}
	}}
	for i, change := range changes {
		c := resourceFixture()
		change(&c)
		if r, e := EstimateResources(t.Context(), c); e == nil || r != nil {
			t.Fatalf("invalid case %d accepted", i)
		}
	}
	if _, e := quantityMul(safeQuantity, 2); e == nil {
		t.Fatal("multiply overflow")
	}
	if _, e := quantityAdd(safeQuantity, 1); e == nil {
		t.Fatal("add overflow")
	}
}
func TestResourceReplayCancellationAndTampering(t *testing.T) {
	c := resourceFixture()
	r, e := EstimateResources(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(r)
	var saved ResourceEstimate
	if e = json.Unmarshal(raw, &saved); e != nil {
		t.Fatal(e)
	}
	replay, e := ReplayResources(t.Context(), saved)
	if e != nil || replay.Checksum != r.Checksum {
		t.Fatal(e)
	}
	saved.Physical.TotalPhysicalQubits++
	if _, e = ReplayResources(t.Context(), saved); e == nil {
		t.Fatal("tamper accepted")
	}
	saved.Checksum = ""
	saved.Checksum, _ = hash(saved)
	if _, e = ReplayResources(t.Context(), saved); e == nil {
		t.Fatal("rehashed tamper accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r, e := EstimateResources(ctx, c); r != nil || !errors.Is(e, context.Canceled) {
		t.Fatal(r, e)
	}
	if r, e := EstimateResources(&pollContext{Context: context.Background(), stop: 4}, c); r != nil || !errors.Is(e, context.Canceled) {
		t.Fatal("mid-work cancellation", r, e)
	}
	if r, e := ReplayResources(ctx, saved); r != nil || !errors.Is(e, context.Canceled) {
		t.Fatal(r, e)
	}
}
func BenchmarkResourceEstimate(b *testing.B) {
	c := resourceFixture()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, e := EstimateResources(b.Context(), c); e != nil {
			b.Fatal(e)
		}
	}
}
