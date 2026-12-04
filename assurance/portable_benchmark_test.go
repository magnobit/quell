package assurance

import (
	"context"
	"github.com/magnobit/quell/portable"
	"testing"
)

func TestPortableBenchmarkHasResolvedMeasuredTimes(t *testing.T) {
	result, e := BenchmarkPortable(context.Background(), "H 0\nCNOT 0 1\nMEASURE\n", portable.Target{Engine: "local-statevector", Shots: 100000, Seed: 42})
	if e != nil || len(result.Rows) != 1 || result.Rows[0].ExecuteMedianMS <= 0 {
		t.Fatal(result, e)
	}
	for phase, timing := range result.Rows[0].Phases {
		if timing.Median <= 0 {
			t.Fatal("unresolved clock sample labeled measured", phase, timing)
		}
	}
}
