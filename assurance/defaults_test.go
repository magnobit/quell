package assurance

import (
	"context"
	"testing"

	"github.com/magnobit/quell/portable"
)

const rotated = "PARAM theta : angle\nH 0\nRY theta 0\nMEASURE"

// Execution accepts Theta for a declared theta, so a lock must too.
func TestLock_AcceptsTheParameterSpellingExecutionAccepts(t *testing.T) {
	target := portable.Target{Engine: "local-statevector", Shots: 16, Seed: 7, Parameters: map[string]float64{"Theta": 0.5}}
	if _, e := portable.Run(context.Background(), rotated, target); e != nil {
		t.Fatal(e)
	}
	lock, e := LockExperiment(context.Background(), rotated, target)
	if e != nil {
		t.Fatal(e)
	}
	if r, e := ReplayExperiment(context.Background(), *lock); e != nil || r.Status != Tested {
		t.Errorf("replay: %+v %v", r, e)
	}
	for _, wrong := range []map[string]float64{{"phi": 1}, {"theta": 1, "Theta": 2}} {
		if _, e := bound(context.Background(), rotated, wrong); e == nil {
			t.Errorf("%v was accepted", wrong)
		}
	}
}

// Naming the built-in simulator is the same as naming no device.
func TestAutoPilot_NamedLocalDevice(t *testing.T) {
	ctx := context.Background()
	const bell = "H 0\nCNOT 0 1\nMEASURE"
	base := portable.Target{Engine: "local-statevector", Shots: 64, Seed: 7}
	want, e := AutoPilot(ctx, bell, base, nil, "")
	if e != nil || want.Status != Tested {
		t.Fatalf("no device: %s %v", want.Status, e)
	}
	base.Device = "local-statevector"
	got, e := AutoPilot(ctx, bell, base, nil, "")
	if e != nil || got.Status != Tested || got.SelectedIR != want.SelectedIR {
		t.Fatalf("named: %s %v %s", got.Status, e, got.Reason)
	}
	if got.Device != "local-statevector" || got.Target.Device != "local-statevector" {
		t.Errorf("the named device is missing from the result: %q %q", got.Device, got.Target.Device)
	}
	if _, e := portable.Run(ctx, bell, got.Target); e != nil {
		t.Errorf("the selected target does not run: %v", e)
	}
	// A device with a coupling map is still routed.
	base.Device = "linear-5"
	if got, e := AutoPilot(ctx, bell, base, nil, ""); e != nil || got.Selected == nil || got.Selected.Router == "" {
		t.Errorf("linear-5: %+v %v", got.Selected, e)
	}
}

// The advisor uses the benchmark it was just given for the same execution.
func TestPerfAdvisor_UsesItsOwnBenchmarks(t *testing.T) {
	ctx := context.Background()
	const bell = "H 0\nCNOT 0 1\nMEASURE"
	measure := map[string]func(context.Context, string, portable.Target) (Benchmark, error){"execution": BenchmarkExecution, "portable": BenchmarkPortable}
	for name, run := range measure {
		for _, target := range []portable.Target{{}, {Engine: "local-statevector"}, {Device: "local-statevector"}, {Engine: "stabilizer"}} {
			target.Shots, target.Seed = 1000, 7
			b, e := run(ctx, bell, target)
			if e != nil {
				t.Fatalf("%s %+v: %v", name, target, e)
			}
			advice, e := PerfAdvisor(ctx, bell, target, false, &b)
			if e != nil || advice.CalibrationRows != 1 || advice.PredictedMS == nil {
				t.Errorf("%s engine %q device %q: %d rows, %v %v", name, target.Engine, target.Device, advice.CalibrationRows, e, advice.Notes)
			}
			other := target
			other.Shots = 999
			if advice, _ := PerfAdvisor(ctx, bell, other, false, &b); advice.CalibrationRows != 0 {
				t.Errorf("%s: a benchmark of other work was used", name)
			}
		}
	}
}
