package portable

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"testing"
)

func TestPlanReplayRejectsTampering(t *testing.T) {
	ctx := context.Background()
	plan, err := Build(ctx, bell, []Target{{Seed: 42}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Plan
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	result, err := RunPlan(ctx, bell, decoded, 0)
	if err != nil || result.Counts["00"]+result.Counts["11"] != 1000 {
		t.Fatalf("round trip: %v %v", result, err)
	}
	if result, err = RunPlan(ctx, bell+"\n", decoded, 0); err == nil || result != nil {
		t.Fatal("changed source accepted")
	}
	decoded.Variants[0].IR += "modified"
	if result, err = RunPlan(ctx, bell, decoded, 0); err == nil || result != nil {
		t.Fatal("modified IR accepted")
	}
}

func TestMidMeasurementAndPhysicalReset(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		source string
		want   map[string]int
	}{
		{"MEASURE 0\nX 0\nMEASURE\n", map[string]int{"1": 1024}},
		{"H 0\nZ 0\nRESET 0\nMEASURE\n", map[string]int{"0": 1024}},
	} {
		got, err := Run(ctx, tc.source, Target{Shots: 1024, Seed: 42})
		if err != nil || !maps.Equal(got.Counts, tc.want) {
			t.Fatalf("%q: %v %v", tc.source, got, err)
		}
	}
	got, err := Run(ctx, "H 0\nCNOT 0 1\nRESET 0\nMEASURE\n", Target{Shots: 1024, Seed: 42})
	if err != nil || len(got.Counts) != 2 || got.Counts["00"]+got.Counts["10"] != 1024 || got.Counts["00"] < 400 || got.Counts["00"] > 624 {
		t.Fatalf("entangled reset: %v %v", got, err)
	}
}

func TestNativePhaseLowering(t *testing.T) {
	ctx := context.Background()
	src := "H 0\nT 0\nH 0\nMEASURE\n"
	original, err := Run(ctx, src, Target{Shots: 2048, Seed: 42})
	if err != nil {
		t.Fatal(err)
	}
	lowered, err := Run(ctx, src, Target{Device: "directed-ring-5", Shots: 2048, Seed: 42})
	if err != nil || lowered.Variant.Compatibility.Status != RequiresLowering || !maps.Equal(lowered.Counts, original.Counts) {
		t.Fatalf("phase lowering: %v, original %v, error %v", lowered, original.Counts, err)
	}
	if original.Counts["0"] < 1640 || original.Counts["0"] > 1840 {
		t.Fatalf("unexpected X-basis distribution: %v", original.Counts)
	}
}

func TestLocalGraph(t *testing.T) {
	quantum := Node{ID: "bell", Quantum: &QuantumStep{Source: bell, Target: Target{Shots: 64, Seed: 1}}}
	summarize := Node{ID: "summary", DependsOn: []string{"bell"}, Classical: func(_ context.Context, input map[string]json.RawMessage) (json.RawMessage, error) {
		var run Execution
		if err := json.Unmarshal(input["bell"], &run); err != nil {
			return nil, err
		}
		return json.Marshal(run.Counts["00"] + run.Counts["11"])
	}}
	out, err := RunGraph(context.Background(), []Node{summarize, quantum})
	if err != nil || out.Order[0] != "bell" || string(out.Values["summary"]) != "64" {
		t.Fatalf("graph: %v %v", out, err)
	}
	quantum.DependsOn = []string{"summary"}
	if out, err := RunGraph(context.Background(), []Node{summarize, quantum}); out != nil || err == nil {
		t.Fatal("cycle accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	summarize.DependsOn = nil
	summarize.Classical = func(context.Context, map[string]json.RawMessage) (json.RawMessage, error) {
		cancel()
		return json.RawMessage("true"), nil
	}
	if out, err := RunGraph(ctx, []Node{summarize}); out != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled graph: %v %v", out, err)
	}
}
