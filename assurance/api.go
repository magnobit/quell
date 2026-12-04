package assurance

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/internal/bench"
	"github.com/magnobit/quell/portable"
)

type Request struct {
	Transition         *bench.Transition `json:"transition,omitempty"`
	ReferenceGradient  string            `json:"reference_gradient,omitempty"`
	ExpectedExecutions int               `json:"expected_executions,omitempty"`
	Project            *ProjectSnapshot  `json:"project,omitempty"`
	Method             string            `json:"method,omitempty"`
	Action             string            `json:"action"`
	Code               string            `json:"code"`
	Candidate          string            `json:"candidate,omitempty"`
	Target             portable.Target   `json:"target"`
	Targets            []portable.Target `json:"targets,omitempty"`
	Tolerance          float64           `json:"tolerance,omitempty"`
	Experiment         *Experiment       `json:"experiment,omitempty"`
	Budget             ErrorRequest      `json:"budget"`
	Gradient           bool              `json:"gradient,omitempty"`
	Calibration        *Benchmark        `json:"calibration,omitempty"`
	Baseline           *Benchmark        `json:"baseline,omitempty"`
	CandidateBenchmark *Benchmark        `json:"candidate_benchmark,omitempty"`
	Strategies         []Strategy        `json:"strategies,omitempty"`
	Objective          string            `json:"objective,omitempty"`
}
type Response struct {
	Schema string `json:"schema"`
	Action string `json:"action"`
	Data   any    `json:"data"`
}

type RegressionTransition = bench.Transition
type CalibrationResult struct {
	PhaseRelativeErrors     map[string]float64 `json:"phase_relative_errors,omitempty"`
	Advice                  Advice             `json:"advice"`
	Measurement             Benchmark          `json:"measurement"`
	RelativePredictionError *float64           `json:"relative_prediction_error,omitempty"`
	Note                    string             `json:"note"`
}

func Execute(ctx context.Context, r Request) (Response, error) {
	out := Response{Schema: "quell-assurance-v1", Action: r.Action}
	if e := ctx.Err(); e != nil {
		return out, e
	}
	var e error
	switch r.Action {
	case "verify":
		if r.Method == "" || r.Method == "unitary" {
			out.Data, e = VerifyIR(ctx, r.Code, r.Candidate, r.Target.Parameters, r.Tolerance)
		} else {
			out.Data, e = VerifyOutputs(ctx, r.Code, r.Candidate, r.Target, r.Method, r.Tolerance)
		}
	case "differential":
		out.Data, e = DifferentialLab(ctx, r.Code, r.Targets, r.Tolerance)
	case "lock":
		if r.Project != nil {
			out.Data, e = LockProject(ctx, *r.Project, r.Target)
		} else {
			out.Data, e = LockExperiment(ctx, r.Code, r.Target)
		}
	case "replay":
		if r.Experiment == nil {
			return out, fmt.Errorf("experiment required")
		}
		out.Data, e = ReplayExperiment(ctx, *r.Experiment)
	case "advise":
		out.Data, e = PerfAdvisor(ctx, r.Code, r.Target, r.Gradient, r.Calibration)
	case "budget":
		if r.Code != "" {
			out.Data, e = ErrorBudgetForSource(ctx, r.Code, r.Target, r.Budget)
		} else {
			out.Data, e = ErrorBudget(r.Budget)
		}
	case "autopilot":
		out.Data, e = AutoPilotWithOptions(ctx, r.Code, r.Target, r.Strategies, r.Objective, SelectionOptions{ExpectedExecutions: r.ExpectedExecutions, Tolerance: r.Tolerance, Accuracy: r.Budget, ReferenceGradient: r.ReferenceGradient})
	case "benchmark":
		if r.Method == "portable" {
			out.Data, e = BenchmarkPortable(ctx, r.Code, r.Target)
		} else {
			out.Data, e = BenchmarkExecution(ctx, r.Code, r.Target)
		}
	case "calibrate":
		advice, err := PerfAdvisor(ctx, r.Code, r.Target, r.Gradient, r.Calibration)
		if err != nil {
			return out, err
		}
		var measured Benchmark
		if r.Method == "portable" || r.Calibration != nil && r.Calibration.Protocol == "quell-assurance-portable-v1" {
			measured, err = BenchmarkPortable(ctx, r.Code, r.Target)
		} else {
			measured, err = BenchmarkExecution(ctx, r.Code, r.Target)
		}
		if err != nil {
			return out, err
		}
		result := CalibrationResult{Advice: advice, Measurement: measured, Note: "held-out same-workload run; empirical error, not out-of-distribution accuracy"}
		result.PhaseRelativeErrors = map[string]float64{}
		for name, prediction := range advice.PredictedPhases {
			if actual, ok := measured.Rows[0].Phases[name]; ok && actual.Median > 0 {
				result.PhaseRelativeErrors[name] = predictionError(prediction.Median, actual.Median)
			}
		}
		if advice.PredictedMS != nil && measured.Rows[0].ExecuteMedianMS > 0 && r.Calibration != nil && r.Calibration.Protocol == measured.Protocol {
			x := predictionError(*advice.PredictedMS, measured.Rows[0].ExecuteMedianMS)
			result.RelativePredictionError = &x
		}
		out.Data = result
	case "regression":
		if r.Baseline == nil || r.CandidateBenchmark == nil {
			return out, fmt.Errorf("baseline and candidate_benchmark required")
		}
		threshold := r.Tolerance
		if threshold == 0 {
			threshold = .2
		}
		if r.Transition != nil {
			out.Data, e = bench.CompareTransition(*r.Baseline, *r.CandidateBenchmark, threshold, *r.Transition)
		} else {
			out.Data, e = bench.CompareSentinel(*r.Baseline, *r.CandidateBenchmark, threshold)
		}
	default:
		return out, fmt.Errorf("unsupported assurance action %q", r.Action)
	}
	if e == nil {
		e = ctx.Err()
	}
	return out, e
}

// Rejected lets CLI callers preserve structured evidence and return a CI error.
func Rejected(r Response) bool {
	switch v := r.Data.(type) {
	case Verification:
		return v.Status == Failed || v.Status == NotEstablished
	case DifferentialReport:
		return v.Status != Tested
	case ReplayReport:
		return v.Status != Tested
	case Selection:
		return v.Status != Tested
	case bench.Sentinel:
		return v.Failed || v.Incomplete
	}
	return false
}
