package assurance

import (
	"fmt"
	"math"
)

type ErrorRequest struct {
	Shots                   int     `json:"shots"`
	FailureProbability      float64 `json:"failure_probability"`
	ObservableL1            float64 `json:"observable_l1"`
	RequestedAbsoluteError  float64 `json:"requested_absolute_error"`
	FiniteDifferenceStep    float64 `json:"finite_difference_step"`
	ThirdDerivativeBound    float64 `json:"third_derivative_bound"`
	EvaluationAbsoluteBound float64 `json:"evaluation_absolute_bound"`
	ApproximationBound      float64 `json:"approximation_bound"`
	NoiseBiasBound          float64 `json:"noise_bias_bound"`
}
type ErrorReport struct {
	SourceModel           *SourceErrorModel `json:"source_model,omitempty"`
	Status                Status            `json:"status"`
	SamplingRadius        float64           `json:"sampling_radius"`
	FiniteDifferenceBound float64           `json:"finite_difference_bound"`
	TotalConditionalBound float64           `json:"total_conditional_bound"`
	Kind                  string            `json:"kind"`
	Assumptions           []string          `json:"assumptions"`
}

// ErrorBudget applies Hoeffding to IID outcomes bounded by +/- ObservableL1.
// Derivative and systematic bounds are conditional caller assumptions, not
// compiler-certified roundoff or unknown physical noise guarantees.
func ErrorBudget(r ErrorRequest) (ErrorReport, error) {
	for _, v := range []float64{r.FailureProbability, r.ObservableL1, r.RequestedAbsoluteError, r.FiniteDifferenceStep, r.ThirdDerivativeBound, r.EvaluationAbsoluteBound, r.ApproximationBound, r.NoiseBiasBound} {
		if !finite(v) || v < 0 {
			return ErrorReport{}, fmt.Errorf("bounds must be finite and nonnegative")
		}
	}
	if r.Shots < 0 || r.Shots > 100000000 || r.FailureProbability <= 0 || r.FailureProbability >= 1 || r.ObservableL1 <= 0 {
		return ErrorReport{}, fmt.Errorf("require 0<failure_probability<1, positive observable_l1, bounded shots")
	}
	if r.RequestedAbsoluteError > 0 && r.EvaluationAbsoluteBound == 0 {
		return ErrorReport{Status: NotEstablished}, fmt.Errorf("a requested guarantee requires an explicit numerical evaluation-error bound; roundoff is not established automatically")
	}
	out := ErrorReport{Status: Tested, Kind: "conditional-bound-with-statistical-confidence", Assumptions: []string{"IID bounded samples, no autocorrelation; fixed observable/outcome score chosen before sampling", "caller-supplied derivative, numerical, approximation and noise bounds are assumptions, not established by Quell"}}
	if r.Shots > 0 {
		out.SamplingRadius = r.ObservableL1 * math.Sqrt(2*math.Log(2/r.FailureProbability)/float64(r.Shots))
	}
	out.TotalConditionalBound = out.SamplingRadius + r.EvaluationAbsoluteBound + r.ApproximationBound + r.NoiseBiasBound
	if r.FiniteDifferenceStep > 0 {
		if r.ThirdDerivativeBound <= 0 {
			return out, fmt.Errorf("central difference requires a positive third derivative bound")
		}
		h := r.FiniteDifferenceStep
		out.FiniteDifferenceBound = r.ThirdDerivativeBound*h*h/6 + r.EvaluationAbsoluteBound/h
		out.TotalConditionalBound += out.FiniteDifferenceBound
	}
	if !finite(out.TotalConditionalBound) {
		return out, fmt.Errorf("bound overflows")
	}
	if r.RequestedAbsoluteError > 0 && out.TotalConditionalBound > r.RequestedAbsoluteError {
		out.Status = Failed
		return out, fmt.Errorf("requested error %.6g cannot be established: conditional bound %.6g", r.RequestedAbsoluteError, out.TotalConditionalBound)
	}
	return out, nil
}
