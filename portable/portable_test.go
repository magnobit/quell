package portable

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/magnobit/quell/compile"
)

const bell = "H 0\nCNOT 0 1\nMEASURE\n"

func TestCompatibilityAndIdentity(t *testing.T) {
	targets := []Target{
		{Seed: 42},
		{Device: "directed-ring-5"},
		{Engine: "absent"},
		{MemoryBytes: 1},
		{Engine: "cuquantum"},
	}
	ctx := context.Background()
	first, err := Build(ctx, bell, targets)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Build(ctx, bell, targets)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(first)
	b, _ := json.Marshal(second)
	if string(a) != string(b) || first.Schema != Schema || first.Language != compile.LanguageVersion || first.IRSchema != "quell-ir-v1" {
		t.Fatalf("unstable plan or incorrect identity: %s", a)
	}
	for i, want := range []Status{Supported, RequiresLowering, Unknown, Unsupported, Supported} {
		got := first.Variants[i]
		if got.Compatibility.Status != want || (got.IR != "") != (i < 2 || i == 4) {
			t.Fatalf("variant %d: %#v", i, got)
		}
	}
	if first.Variants[0].IRHash != first.OriginalIRHash || first.Variants[1].IRHash == first.OriginalIRHash {
		t.Fatal("expected routed and original identities")
	}
}

func TestRejectsUnsafeFeatures(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		source string
		target Target
		code   string
	}{
		{"H 0\nMEASURE\nX 0\n", Target{Engine: "stabilizer"}, "measurement_semantics_unsupported"},
		{"X 0\nRESET 0\nMEASURE\n", Target{Device: "linear-5"}, "device_dynamic_unsupported"},
		{"T 0\nMEASURE\n", Target{Engine: "stabilizer"}, "engine_operation_unsupported"},
		{"T 0\nMEASURE\n", Target{Engine: "cudaq", Seed: 1}, "engine_operation_unsupported"},
		{bell, Target{Shots: 100001}, "engine_shot_limit"},
	} {
		got, err := Check(ctx, tc.source, tc.target)
		if err != nil || got.Compatibility.Status != Unsupported || !slices.ContainsFunc(got.Compatibility.Reasons, func(reason Reason) bool { return reason.Code == tc.code }) {
			t.Errorf("%q: %#v %v", tc.source, got.Compatibility, err)
		}
		run, err := Run(ctx, tc.source, tc.target)
		if run != nil || err == nil || !strings.Contains(err.Error(), tc.code) {
			t.Errorf("failed open: %#v %v", run, err)
		}
	}
}

func TestReplayAndRoutedClassicalOrder(t *testing.T) {
	ctx := context.Background()
	original, err := Run(ctx, bell, Target{Shots: 1024})
	if err != nil || !original.SeedGenerated || original.Seed == 0 {
		t.Fatalf("generated seed: %v %v", original, err)
	}
	replay, err := Run(ctx, bell, Target{Shots: 1024, Seed: original.Seed})
	if err != nil || !maps.Equal(original.Counts, replay.Counts) || replay.SeedGenerated ||
		len(replay.Counts) != 2 || replay.Counts["00"]+replay.Counts["11"] != 1024 {
		t.Fatalf("replay: %v %v", replay, err)
	}
	const fixture = "H 0\nH 0\nCNOT 0 3\nH 3\nH 3\nX 3\nMEASURE\n"
	for _, router := range []string{"shortest", "lookahead", "sabre"} {
		for _, device := range []string{"linear-5", "directed-linear-5", "directed-ring-5"} {
			got, err := Run(ctx, fixture, Target{Device: device, Router: router, Shots: 64, Seed: 42})
			if err != nil {
				t.Fatalf("%s/%s: %v", router, device, err)
			}
			if got.Counts["1000"] != 64 || len(got.Counts) != 1 || len(got.Variant.LogicalToPhysical) != 4 {
				t.Fatalf("%s/%s: counts %v layout %v", router, device, got.Counts, got.Variant.LogicalToPhysical)
			}
		}
	}
}

func TestCanceledReturnsNoResult(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if result, err := Build(ctx, bell, []Target{{}}); result != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("build: %v %v", result, err)
	}
	if result, err := Run(ctx, bell, Target{}); result != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("run: %v %v", result, err)
	}
}

func TestSeededStabilizerCanonicalBitOrder(t *testing.T) {
	result, err := Run(context.Background(), "X 0\nCNOT 1 0\nMEASURE\n", Target{Engine: "stabilizer", Shots: 17, Seed: 1})
	if err != nil || result.Counts["01"] != 17 || result.ActualEngine != "stabilizer" {
		t.Fatalf("asymmetric circuit: %v %v", result, err)
	}
}
