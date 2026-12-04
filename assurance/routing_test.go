package assurance

import (
	"context"
	"github.com/magnobit/quell/portable"
	"testing"
)

func TestAutoPilotActualRoutingCandidates(t *testing.T) {
	source := "H 0\nCNOT 0 3\nCNOT 0 1\nMEASURE\n"
	for _, device := range []string{"linear-5", "directed-ring-5"} {
		t.Run(device, func(t *testing.T) {
			out, e := AutoPilot(context.Background(), source, portable.Target{Device: device, Shots: 1024, Seed: 42}, nil, "two-qubit")
			if e != nil || out.Status != Tested || len(out.Candidates) != 12 || out.Selected == nil {
				t.Fatal(out, e)
			}
			total := 0
			for bits, n := range out.Counts {
				if bits != "0000" && bits != "1011" {
					t.Fatal("routed readout changed", out.Counts)
				}
				total += n
			}
			if total != 1024 {
				t.Fatal(total)
			}
			t.Logf("selected %s/%s gates %v counts %v", out.Selected.Level, out.Selected.Router, out.Candidates[0].Metrics, out.Counts)
		})
	}
}
