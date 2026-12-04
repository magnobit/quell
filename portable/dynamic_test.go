package portable

import (
	"context"
	"maps"
	"testing"
)

func TestRoutingAcrossClassicalBoundaries(t *testing.T) {
	source := "X 0\nCNOT 0 3\nMEASURE 3 -> c[1]\nRESET 0\nIF c[1] == 1 X 2\nCNOT 2 0\nMEASURE\n"
	local, err := Run(context.Background(), source, Target{Shots: 256, Seed: 42})
	if err != nil {
		t.Fatal(err)
	}
	for _, router := range []string{"shortest", "lookahead", "sabre"} {
		routed, err := Run(context.Background(), source, Target{Device: "dynamic-linear-5", Router: router, Shots: 256, Seed: 42})
		if err != nil {
			t.Fatalf("%s: %v", router, err)
		}
		if !maps.Equal(routed.Counts, local.Counts) || routed.Counts["1101"] != 256 {
			t.Fatalf("%s: %v original %v", router, routed.Counts, local.Counts)
		}
		t.Logf("%s logical readout %v", router, routed.Counts)
	}
	for _, device := range []string{"linear-5", "directed-ring-5"} {
		if result, err := Run(context.Background(), source, Target{Device: device, Shots: 8}); err == nil || result != nil {
			t.Fatalf("static %s accepted dynamic source", device)
		}
	}
}
