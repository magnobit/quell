package assurance

import (
	"context"
	"github.com/magnobit/quell/portable"
	"testing"
)

func TestAutoPilotSelectsActuallyOptimizedBoundEngine(t *testing.T) {
	source := "PARAM theta : angle\nRY theta 0\nMEASURE\n"
	out, e := AutoPilot(context.Background(), source, portable.Target{Engine: "stabilizer", Shots: 256, Seed: 42, Parameters: map[string]float64{"theta": 0}}, nil, "two-qubit")
	if e != nil || out.Status != Tested || out.ActualEngine != "stabilizer" || out.ActualTarget != "go-clifford-tableau" || out.Counts["0"] != 256 || out.Selected.Level == "O0" {
		t.Fatal(out, e)
	}
	t.Logf("selected %s %s for zero-angle bound program", out.Selected.Level, out.ActualTarget)
	out, e = AutoPilot(context.Background(), source, portable.Target{Engine: "stabilizer", Shots: 256, Seed: 42, Parameters: map[string]float64{"theta": .4}}, nil, "two-qubit")
	if e != nil || out.Selected != nil || out.Status != NotEstablished {
		t.Fatal("non-Clifford engine must not silently fall back", out, e)
	}
}
