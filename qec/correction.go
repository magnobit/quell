package qec

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/assurance"
	"math"
)

type CorrectionOutcome struct {
	Status           string `json:"status"`
	Reason           string `json:"reason"`
	Residual         Frame  `json:"residual"`
	ResidualSyndrome string `json:"residual_syndrome"`
	LogicalX         *bool  `json:"logical_x,omitempty"`
	LogicalZ         *bool  `json:"logical_z,omitempty"`
	Verification     string `json:"verification"`
}

// ApplyCorrection is phase-insensitive Pauli multiplication (XOR of X/Z masks).
func ApplyCorrection(c Code, physical, correction Frame) (Frame, error) {
	if c.N < 1 || c.N > 25 {
		return Frame{}, fmt.Errorf("correction code width outside supported range")
	}
	x, z, e := frameMasks(physical, c.N)
	if e != nil {
		return Frame{}, e
	}
	cx, cz, e := frameMasks(correction, c.N)
	if e != nil {
		return Frame{}, e
	}
	return Frame{maskString(x^cx, c.N), maskString(z^cz, c.N)}, nil
}

// EvaluateCorrection is deliberately separate from Decode. Only this ground-
// truth evaluator receives the simulator's physical frame after decoding.
func EvaluateCorrection(c Code, physical Frame, decoded DecodeResult) (CorrectionOutcome, error) {
	out := CorrectionOutcome{Status: "unestablished", Verification: "post-run Pauli algebra, stabilizer consistency and both logical-observable commutators; not physical state tomography"}
	if decoded.Status != assurance.Tested {
		out.Reason = decoded.Reason
		return out, nil
	}
	if _, e := ValidateCode(context.Background(), c); e != nil {
		return out, e
	}
	codeHash, _ := hash(c)
	if decoded.CodeHash != codeHash {
		return out, fmt.Errorf("correction decoder/code identity mismatch")
	}
	residual, e := ApplyCorrection(c, physical, decoded.Correction)
	if e != nil {
		return out, e
	}
	out.Residual = residual
	x, z, _ := frameMasks(residual, c.N)
	out.ResidualSyndrome = syndrome(c, x, z)
	if !allZero(out.ResidualSyndrome) {
		out.Status = "detected_failure"
		out.Reason = "corrected physical frame is outside the stabilizer code space; logical class undefined"
		return out, nil
	}
	lx, lxz, _ := pauli(c.LogicalX, c.N)
	lzx, lz, _ := pauli(c.LogicalZ, c.N)
	logicalX, logicalZ := anticommutes(x, z, lzx, lz), anticommutes(x, z, lx, lxz)
	out.LogicalX = &logicalX
	out.LogicalZ = &logicalZ
	out.Status = "success"
	out.Reason = "residual is a stabilizer up to global phase, so acts trivially on arbitrary encoded states"
	if logicalX || logicalZ {
		out.Status = "logical_failure"
		out.Reason = "zero residual stabilizer syndrome but nontrivial logical Pauli commutator"
	}
	return out, nil
}
func allZero(s string) bool {
	for _, b := range s {
		if b != '0' {
			return false
		}
	}
	return true
}

type BinomialEstimate struct {
	Trials        int      `json:"trials"`
	KnownFailures int      `json:"known_failures"`
	Unknown       int      `json:"unknown"`
	Rate          *float64 `json:"rate,omitempty"`
	RateLower     float64  `json:"rate_lower"`
	RateUpper     float64  `json:"rate_upper"`
	Confidence    float64  `json:"confidence"`
	Lower         float64  `json:"lower"`
	Upper         float64  `json:"upper"`
	Method        string   `json:"method"`
}
type CorrectionStatistics struct {
	Status           assurance.Status      `json:"status"`
	SamplingBudget   assurance.ErrorReport `json:"sampling_budget"`
	Trials           int                   `json:"trials"`
	Successes        int                   `json:"successes"`
	DetectedFailures int                   `json:"detected_failures"`
	LogicalFailures  int                   `json:"logical_failures"`
	Unestablished    int                   `json:"unestablished"`
	TotalFailure     BinomialEstimate      `json:"total_failure"`
	LogicalX         BinomialEstimate      `json:"logical_x"`
	LogicalZ         BinomialEstimate      `json:"logical_z"`
	Assumptions      []string              `json:"assumptions"`
}
type DecoderMetrics struct {
	Calls                 int    `json:"calls"`
	ElapsedNS             int64  `json:"elapsed_ns"`
	ProcessAllocatedBytes uint64 `json:"process_total_alloc_delta_bytes"`
	Scope                 string `json:"scope"`
}

func wilson(k, n int) (float64, float64) {
	if n == 0 {
		return 0, 1
	}
	z := 1.959963984540054
	count := float64(n)
	p := float64(k) / count
	den := 1 + z*z/count
	center := (p + z*z/(2*count)) / den
	radius := z * math.Sqrt(p*(1-p)/count+z*z/(4*count*count)) / den
	return math.Max(0, center-radius), math.Min(1, center+radius)
}
func EstimateBinomial(failures, unknown, trials int) (BinomialEstimate, error) {
	if trials < 1 || failures < 0 || unknown < 0 || failures+unknown > trials {
		return BinomialEstimate{}, fmt.Errorf("invalid binomial failure/trial counts")
	}
	lower, _ := wilson(failures, trials)
	_, upper := wilson(failures+unknown, trials)
	out := BinomialEstimate{Trials: trials, KnownFailures: failures, Unknown: unknown, RateLower: float64(failures) / float64(trials), RateUpper: float64(failures+unknown) / float64(trials), Confidence: .95, Lower: lower, Upper: upper, Method: "nominal 95% Wilson score interval; approximate binomial coverage; unknown trials conservatively span failed/not-failed"}
	if unknown == 0 {
		point := out.RateLower
		out.Rate = &point
	}
	return out, nil
}
func visibleInput(p Plan, shot Shot) DecodeInput {
	input := DecodeInput{Schema: "quell-qec-decoder-input-v1", Code: p.Code.Family, Parameter: p.Code.Parameter, Decoder: p.Config.Decoder, Options: *p.Config.Decoding, Noise: p.Config.Noise, FinalSyndrome: shot.FinalSyndrome}
	for _, round := range shot.Rounds {
		input.Rounds = append(input.Rounds, VisibleRound{round.Time, round.Observed, round.DetectionEvents})
	}
	return input
}
func correctShot(ctx context.Context, p Plan, shot *Shot, metrics *DecoderMetrics) error {
	decoded, e := Decode(ctx, visibleInput(p, *shot))
	if e != nil {
		return e
	}
	shot.Decoded = decoded
	metrics.Calls++
	metrics.ElapsedNS += decoded.ElapsedNS
	metrics.ProcessAllocatedBytes += decoded.ProcessAllocatedBytes
	final := shot.Rounds[len(shot.Rounds)-1]
	outcome, e := EvaluateCorrection(p.Code, Frame{final.ErrorX, final.ErrorZ}, *decoded)
	if e != nil {
		return e
	}
	shot.Correction = &outcome
	return nil
}
func summarizeCorrections(shots []Shot) (*CorrectionStatistics, error) {
	s := &CorrectionStatistics{Trials: len(shots), Assumptions: []string{"independent Monte Carlo trials conditional on the declared IID phenomenological channel and any fixed injected-fault scenario", "perfect extra final syndrome readout and known initial code syndrome; not a circuit-level threshold or hardware claim", "logical failure is evaluated after actual correction using hidden ground truth only in the evaluator", "all trials are retained; bounded/unreachable decoder cases stay unknown and are not discarded from denominators", "Wilson score coverage is nominal/approximate, not an exact finite-sample coverage guarantee"}}
	x, z := 0, 0
	for _, shot := range shots {
		if shot.Correction == nil {
			return nil, fmt.Errorf("missing corrected trial")
		}
		switch shot.Correction.Status {
		case "success":
			s.Successes++
		case "logical_failure":
			s.LogicalFailures++
		case "detected_failure":
			s.DetectedFailures++
		case "unestablished":
			s.Unestablished++
		default:
			return nil, fmt.Errorf("unknown correction status")
		}
		if shot.Correction.LogicalX != nil && *shot.Correction.LogicalX {
			x++
		}
		if shot.Correction.LogicalZ != nil && *shot.Correction.LogicalZ {
			z++
		}
	}
	var e error
	s.Status = assurance.Tested
	if s.Unestablished > 0 {
		s.Status = assurance.NotEstablished
	}
	s.SamplingBudget, e = assurance.ErrorBudget(assurance.ErrorRequest{Shots: s.Trials, FailureProbability: .05, ObservableL1: .5})
	if e != nil {
		return nil, e
	}
	s.SamplingBudget.Assumptions = append(s.SamplingBudget.Assumptions, "applied to a centered Bernoulli failure indicator I-.5; unknown trial identification bounds remain separate")
	s.TotalFailure, e = EstimateBinomial(s.LogicalFailures+s.DetectedFailures, s.Unestablished, s.Trials)
	if e != nil {
		return nil, e
	}
	s.LogicalX, e = EstimateBinomial(x, s.Unestablished+s.DetectedFailures, s.Trials)
	if e != nil {
		return nil, e
	}
	s.LogicalZ, e = EstimateBinomial(z, s.Unestablished+s.DetectedFailures, s.Trials)
	return s, e
}
