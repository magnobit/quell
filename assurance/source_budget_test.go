package assurance

import (
	"context"
	"github.com/magnobit/quell/portable"
	"math"
	"strconv"
	"testing"
)

func TestDerivedSourceAccuracyModels(t *testing.T) {
	target := portable.Target{Engine: "local-statevector", Observables: []string{"z"}}
	request := ErrorRequest{FailureProbability: .05, ObservableL1: 1, RequestedAbsoluteError: 1e-8}
	if _, e := ErrorBudgetForSource(context.Background(), "observable x = X(0)\nH 0\nMEASURE\n", portable.Target{Engine: "local-statevector", Observables: []string{"x"}}, ErrorRequest{Shots: 1000, ObservableL1: 1, FailureProbability: .05}); e == nil {
		t.Fatal("Z-basis shots incorrectly certified X-observable uncertainty")
	}
	out, e := ErrorBudgetForSource(context.Background(), "observable z = Z(0)\nH 0\nH 0\n", target, request)
	if e != nil || !out.SourceModel.NumericalEstablished || out.SourceModel.NumericalBound <= 0 || out.TotalConditionalBound > 1e-8 {
		t.Fatal(out, e)
	}
	t.Logf("H-H observable numerical model bound %.12g", out.SourceModel.NumericalBound)
	if _, e = ErrorBudgetForSource(context.Background(), "observable z = Z(0)\nRY 0.4 0\n", target, request); e == nil {
		t.Fatal("uncertified trigonometric error guarantee accepted")
	}
	request.RequestedAbsoluteError = 0
	request.EvaluationAbsoluteBound = 1e-14
	for _, tc := range []struct {
		channel    string
		p, minimum float64
	}{{"bit_flip", .2, .4}, {"amplitude_damping", .3, .6}, {"readout", .2, .4}} {
		source := "observable z = Z(0)\nNOISE " + tc.channel + " " + strconv.FormatFloat(tc.p, 'g', -1, 64) + "\nX 0\n"
		out, e = ErrorBudgetForSource(context.Background(), source, target, request)
		if e != nil || out.SourceModel.NoiseBiasBound+1e-14 < tc.minimum || out.SourceModel.NoiseBiasBound > 2.00000000001 {
			t.Fatal(tc, out, e)
		}
		t.Logf("%s declared-noise bias bound %.12g", tc.channel, out.SourceModel.NoiseBiasBound)
	}
	if math.IsNaN(out.TotalConditionalBound) {
		t.Fatal(out)
	}
}
