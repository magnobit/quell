package assurance

import (
	"context"
	"errors"
	"github.com/magnobit/quell/portable"
	"math"
	"testing"
	"time"
)

func TestVerifyIRAdversarial(t *testing.T) {
	for _, tc := range []struct {
		name, a, b string
		status     Status
	}{
		{"identity", "H 0\n", "H 0\n", Proven},
		{"algebra", "H 0\nH 0\n", "RZ 0 0\n", Tested},
		{"global-phase", "X 0\nX 0\n", "RX 6.283185307179586 0\n", Tested},
		{"relative-phase-must-fail", "RZ 0 0\n", "Z 0\n", Failed},
		{"incorrect-gate", "X 0\n", "H 0\n", Failed},
		{"terminal-readout", "H 0\nH 0\nMEASURE\n", "RZ 0 0\nMEASURE\n", Tested},
		{"classical-destination", "X 0\nMEASURE 0 -> c[0]\n", "X 0\nMEASURE 0 -> c[1]\n", Failed},
		{"dynamic-channel-not-proof", "RESET 0\n", "RESET 0\n", NotEstablished},
		{"noise-not-unitary", "NOISE bit_flip 0.2\nX 0\n", "NOISE bit_flip 0.2\nX 0\n", NotEstablished},
		{"observable-contract", "observable z = Z(0)\nH 0\n", "observable z = X(0)\nH 0\n", NotEstablished},
		{"bounded", "H 6\nH 6\n", "RZ 0 6\n", NotEstablished},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, e := VerifyIR(context.Background(), tc.a, tc.b, nil, 1e-10)
			if e != nil || r.Status != tc.status {
				t.Fatalf("%+v %v", r, e)
			}
		})
	}
	if _, e := VerifyIR(context.Background(), "INVALID 0", "H 0", nil, 0); e == nil {
		t.Fatal("invalid source accepted")
	}
	if _, e := VerifyIR(context.Background(), "H 0", "H 0", nil, math.NaN()); e == nil {
		t.Fatal("NaN tolerance accepted")
	}
	ctx, c := context.WithCancel(context.Background())
	c()
	if _, e := VerifyIR(ctx, "H 0", "H 0", nil, 0); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestBindingsAndCancellation(t *testing.T) {
	source := "PARAM theta : angle\nRY theta 0\n"
	for _, params := range []map[string]float64{nil, {"wrong": .4}, {"theta": math.Inf(1)}} {
		if _, e := VerifyIR(context.Background(), source, source, params, 0); e == nil {
			t.Fatal("invalid binding accepted", params)
		}
	}
	r, e := VerifyIR(context.Background(), source, source, map[string]float64{"theta": .4}, 0)
	if e != nil || r.Status != Proven {
		t.Fatal(r, e)
	}
	ctx, c := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer c()
	if _, e := Execute(ctx, Request{Action: "benchmark", Code: "H 0"}); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
}
func TestDifferentialCPUAndInapplicable(t *testing.T) {
	targets := []portable.Target{{Engine: "local-statevector", Shots: 4096, Seed: 42}, {Engine: "stabilizer", Shots: 4096, Seed: 42}}
	out, e := DifferentialLab(context.Background(), "H 0\nCNOT 0 1\nMEASURE\n", targets, 0)
	if e != nil || out.Status != Tested || out.Rows[1].TV > out.Rows[1].Threshold {
		t.Fatal(out, e)
	}
	t.Logf("Go/tableau TV %.9g threshold %.9g", out.Rows[1].TV, out.Rows[1].Threshold)
	out, e = DifferentialLab(context.Background(), "RY 0.4 0\nMEASURE\n", targets, 0)
	if e != nil || out.Status != NotEstablished {
		t.Fatal(out, e)
	}
	targets[1].Parameters = map[string]float64{"theta": .5}
	targets[0].Parameters = map[string]float64{"theta": .4}
	if _, e = DifferentialLab(context.Background(), "PARAM theta : angle\nRY theta 0\n", targets, 0); e == nil {
		t.Fatal("different bindings accepted")
	}
	if v := histogramTV(map[string]int{"0": 100}, map[string]int{"1": 100}, 100); v != 1 {
		t.Fatal(v)
	}
}
func TestExperimentLockReplayAndTampering(t *testing.T) {
	source := "PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\nMEASURE\n"
	lock, e := LockExperiment(context.Background(), source, portable.Target{Engine: "local-statevector", Seed: 42, Shots: 128, Parameters: map[string]float64{"theta": .4}, Observables: []string{"z"}})
	if e != nil {
		t.Fatal(e)
	}
	replay, e := ReplayExperiment(context.Background(), *lock)
	if e != nil || replay.Status != Tested {
		t.Fatal(replay, e)
	}
	t.Logf("lock checksum %s output %s", lock.Checksum, replay.OutputHash)
	changed := *lock
	changed.Source += "X 0\n"
	if _, e = ReplayExperiment(context.Background(), changed); e == nil {
		t.Fatal("source tamper accepted")
	}
	changed = *lock
	changed.OutputHash = "sha256:forged"
	changed.Checksum = ""
	changed.Checksum, _ = digest(changed)
	if _, e = ReplayExperiment(context.Background(), changed); e == nil {
		t.Fatal("recorded checksum mismatch accepted")
	}
	changed = *lock
	changed.BinaryHash = "other"
	changed.Checksum = ""
	changed.Checksum, _ = digest(changed)
	if _, e = ReplayExperiment(context.Background(), changed); e == nil {
		t.Fatal("binary mismatch accepted")
	}
}
func TestErrorBudgetAnalyticAndNegative(t *testing.T) {
	r, e := ErrorBudget(ErrorRequest{Shots: 10000, FailureProbability: .05, ObservableL1: 1})
	if e != nil || math.Abs(r.SamplingRadius-math.Sqrt(2*math.Log(40)/10000)) > 1e-14 {
		t.Fatal(r, e)
	}
	h := .01
	r, e = ErrorBudget(ErrorRequest{FailureProbability: .05, ObservableL1: 1, FiniteDifferenceStep: h, ThirdDerivativeBound: 1, EvaluationAbsoluteBound: 1e-14})
	actual := math.Abs((math.Cos(.4+h)-math.Cos(.4-h))/(2*h) + math.Sin(.4))
	if e != nil || actual > r.FiniteDifferenceBound {
		t.Fatal(r, e, actual)
	}
	if _, e = ErrorBudget(ErrorRequest{Shots: 1, FailureProbability: .05, ObservableL1: 1, RequestedAbsoluteError: .001}); e == nil {
		t.Fatal("impossible sampling guarantee accepted")
	}
	if _, e = ErrorBudget(ErrorRequest{FailureProbability: .05, ObservableL1: 1, FiniteDifferenceStep: .01}); e == nil {
		t.Fatal("unknown derivative bound accepted")
	}
	for _, v := range []float64{math.NaN(), math.Inf(1), -1} {
		if _, e = ErrorBudget(ErrorRequest{FailureProbability: v, ObservableL1: 1}); e == nil {
			t.Fatal("invalid probability accepted")
		}
	}
}
func TestPreparedCalibrationAndUnknownModels(t *testing.T) {
	defaults, e := PerfAdvisor(context.Background(), "H 0\n", portable.Target{}, false, nil)
	if e != nil || defaults.CPUWorkspace.SamplingBytes < 256000 {
		t.Fatal("portable default shots were not budgeted", defaults, e)
	}
	target := portable.Target{Engine: "local-statevector", Shots: 64, Seed: 42}
	source := "H 0\nCNOT 0 1\nMEASURE\n"
	report, e := BenchmarkPrepared(context.Background(), source, target)
	if e != nil || report.Rows[0].ExecuteMedianMS <= 0 || report.Rows[0].IterationsPerSample < 8 {
		t.Fatal(report, e)
	}
	advice, e := PerfAdvisor(context.Background(), source, target, false, &report)
	if e != nil || advice.PredictedMS == nil || advice.StatevectorBytes != 64 || advice.DensityMatrixBytes != 256 {
		t.Fatal(advice, e)
	}
	gradientAdvice, e := PerfAdvisor(context.Background(), source, target, true, &report)
	if e != nil || gradientAdvice.PredictedMS != nil || gradientAdvice.CPUWorkspace.GradientScratchBytes != 192 {
		t.Fatal(gradientAdvice, e)
	}
	r, e := Execute(context.Background(), Request{Action: "calibrate", Code: source, Target: target, Calibration: &report})
	if e != nil {
		t.Fatal(e)
	}
	cal := r.Data.(CalibrationResult)
	if cal.RelativePredictionError == nil {
		t.Fatal("missing heldout error")
	}
	t.Logf("prediction %.9g ms heldout %.9g ms relative error %.6g", *advice.PredictedMS, cal.Measurement.Rows[0].ExecuteMedianMS, *cal.RelativePredictionError)
	different, e := PerfAdvisor(context.Background(), "X 0\nMEASURE\n", target, false, &report)
	if e != nil || different.PredictedMS != nil {
		t.Fatal(different, e)
	}
	actualHash := report.Rows[0].BuildHash
	report.Rows[0].BuildHash = "changed-binary"
	different, e = PerfAdvisor(context.Background(), source, target, false, &report)
	if e != nil || different.PredictedMS != nil {
		t.Fatal("dirty binary calibration reused", different, e)
	}
	report.Rows[0].BuildHash = actualHash
	report.Protocol = "different"
	advice, e = PerfAdvisor(context.Background(), source, target, false, &report)
	if e != nil || advice.PredictedMS != nil {
		t.Fatal(advice, e)
	}
	target.MemoryBytes = 1
	if _, e = PerfAdvisor(context.Background(), source, target, true, nil); e == nil {
		t.Fatal("memory limit ignored")
	}
}
func TestAutoPilotVerifiedSelectionAndRejections(t *testing.T) {
	source := "H 0\nH 0\nCNOT 0 1\nCNOT 0 1\nMEASURE\n"
	target := portable.Target{Shots: 64, Seed: 42}
	result, e := AutoPilot(context.Background(), source, target, nil, "two-qubit")
	if e != nil || result.Status != Tested || result.Selected == nil || result.Selected.Level == "O0" || result.Counts["00"] != 64 {
		t.Fatal(result, e)
	}
	t.Logf("selected %s: %s", result.Selected.Level, result.Reason)
	again, e := AutoPilot(context.Background(), source, target, nil, "two-qubit")
	if e != nil || *again.Selected != *result.Selected {
		t.Fatal(again, e)
	}
	result, e = AutoPilot(context.Background(), source, target, []Strategy{{Level: "O3", Engine: "unknown-contract"}}, "depth")
	if e != nil || result.Status != NotEstablished || result.Selected != nil {
		t.Fatal(result, e)
	}
	if _, e = AutoPilot(context.Background(), source, target, nil, "universal-runtime"); e == nil {
		t.Fatal("fabricated runtime policy")
	}
}
