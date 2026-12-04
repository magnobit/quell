package assurance

import (
	"context"
	"github.com/magnobit/quell/portable"
	"math"
	"testing"
)

func TestGradientStrategySelectionUsesRealMethods(t *testing.T) {
	source := "PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\nRY theta 0\n"
	out, e := AutoPilot(context.Background(), source, portable.Target{Engine: "local-statevector", Parameters: map[string]float64{"theta": .3}, Observables: []string{"z"}, Seed: 42}, nil, "gradient-evaluations")
	if e != nil || out.Status != Tested || out.Selected == nil || out.Selected.GradientMethod != "reverse-adjoint" || math.Abs(out.Gradients["z"]["theta"]+2*math.Sin(.6)) > 1e-8 {
		t.Fatal(out, e)
	}
	for _, c := range out.Candidates {
		t.Logf("method %s reuse %s evaluations %d error %g", c.Strategy.GradientMethod, c.Strategy.Reuse, c.GradientEvaluations, c.NumericalError)
	}
}
func TestGradientAccuracyDoesNotReuseObservableRoundoffGuarantee(t *testing.T) {
	source := "PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\nRY theta 0\n"
	if _, e := AutoPilot(context.Background(), source, portable.Target{Engine: "local-statevector", Parameters: map[string]float64{"theta": .3}, Observables: []string{"z"}, Shots: 256}, nil, "gradient-evaluations"); e == nil {
		t.Fatal("sampled gradient request silently became exact execution")
	}
	out, e := AutoPilotWithOptions(context.Background(), source, portable.Target{Engine: "local-statevector", Parameters: map[string]float64{"theta": .3}, Observables: []string{"z"}, Seed: 42}, nil, "gradient-evaluations", SelectionOptions{Accuracy: ErrorRequest{FailureProbability: .05, EvaluationAbsoluteBound: 1e-14, ThirdDerivativeBound: 8, RequestedAbsoluteError: 1e-6}})
	if e != nil || out.Selected == nil || out.Selected.GradientMethod != "finite-difference" {
		t.Fatal(out, e)
	}
	for _, candidate := range out.Candidates {
		if candidate.Strategy.GradientMethod != "finite-difference" && candidate.Status != NotEstablished {
			t.Fatal("observable bound incorrectly certified gradient accumulation", candidate)
		}
	}
}
func TestRuntimeSamplingAndReusePolicy(t *testing.T) {
	source := "H 0\nH 1\nH 2\nH 3\nH 4\nH 5\nMEASURE\n"
	candidates := []Strategy{{Level: "O0", Engine: "local-statevector", Sampling: "linear", Reuse: "prepared"}, {Level: "O0", Engine: "local-statevector", Sampling: "cdf", Reuse: "prepared"}, {Level: "O0", Engine: "local-statevector", Sampling: "cdf", Reuse: "recompile"}}
	out, e := AutoPilotWithOptions(context.Background(), source, portable.Target{Engine: "local-statevector", Shots: 4096, Seed: 42}, candidates, "runtime", SelectionOptions{ExpectedExecutions: 100})
	if e != nil {
		t.Fatal(e)
	}
	if out.Selected != nil {
		best := uint64(math.MaxUint64)
		for _, c := range out.Candidates {
			if c.Status == Tested && c.Score < best {
				best = c.Score
			}
		}
		for _, c := range out.Candidates {
			if c.Strategy == *out.Selected && c.Score != best {
				t.Fatal("wrong measured candidate selected")
			}
		}
		t.Logf("selected sampler %s reuse %s", out.Selected.Sampling, out.Selected.Reuse)
	} else if out.Status != NotEstablished {
		t.Fatal(out)
	}
	for _, c := range out.Candidates {
		if c.ExecutionTiming == nil || c.ExecutionTiming.Iterations < 8 {
			t.Fatal("candidate was not measured", c)
		}
		t.Logf("sampling %s reuse %s median %g variance %g status %s", c.Strategy.Sampling, c.Strategy.Reuse, c.ExecutionTiming.MedianMS, c.ExecutionTiming.StdMS, c.Status)
	}
}
func TestLockCapturesActualOptimizationAndSampling(t *testing.T) {
	source := "H 0\nH 0\nCNOT 0 1\nCNOT 0 1\nMEASURE\n"
	lock, e := LockExperiment(context.Background(), source, portable.Target{Engine: "local-statevector", OptimizationLevel: "O3", SamplingStrategy: "cdf", Shots: 256, Seed: 42})
	if e != nil || lock.Verification.Status != Tested || lock.Execution.Counts["00"] != 256 {
		t.Fatal(lock, e)
	}
	replay, e := ReplayExperiment(context.Background(), *lock)
	if e != nil || replay.Status != Tested {
		t.Fatal(replay, e)
	}
}
