package assurance

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/portable"
	"math"
)

type SourceErrorModel struct {
	NumericalEstablished bool     `json:"numerical_established_under_model"`
	NumericalBound       float64  `json:"numerical_bound"`
	NoiseEstablished     bool     `json:"source_noise_model_established"`
	NoiseBiasBound       float64  `json:"noise_bias_bound"`
	GateTargets          int      `json:"gate_targets"`
	Assumptions          []string `json:"assumptions"`
}

// ErrorBudgetForSource derives conservative source-specific contributions.
// The floating-point envelope is conditional on the stated arithmetic model;
// it is not a machine-checked certificate or a physical-noise assertion.
func ErrorBudgetForSource(ctx context.Context, source string, target portable.Target, request ErrorRequest) (ErrorReport, error) {
	for _, v := range []float64{request.FailureProbability, request.ObservableL1, request.RequestedAbsoluteError, request.FiniteDifferenceStep, request.ThirdDerivativeBound, request.EvaluationAbsoluteBound, request.ApproximationBound, request.NoiseBiasBound} {
		if !finite(v) || v < 0 {
			return ErrorReport{}, fmt.Errorf("source error bounds must be finite and nonnegative")
		}
	}
	p, e := bound(ctx, source, target.Parameters)
	if e != nil {
		return ErrorReport{}, e
	}
	if p.NumQubits > 24 {
		return ErrorReport{}, fmt.Errorf("source numerical model is bounded to 24 qubits")
	}
	model := &SourceErrorModel{NumericalEstablished: true, NoiseEstablished: true, Assumptions: []string{"IEEE binary64 round-to-nearest model, no overflow; conservative underflow allowance", "H/SX arithmetic envelope and exact signed-permutation gates only; no automatic transcendental-function error certificate", "expectation reduction uses a conservative gamma-k model with represented real coefficients", "noise bound composes declared source CPTP channels by trace-distance contractivity, not device calibration"}}
	hadamardLike := 0
	terminal := false
	for _, op := range p.Ops {
		if op.Kind == ir.OpMEASURE {
			terminal = true
			continue
		}
		if op.Kind == ir.OpBARRIER {
			continue
		}
		if terminal {
			model.NumericalEstablished = false
			model.NoiseEstablished = false
		}
		switch op.Kind {
		case ir.OpH, ir.OpSX:
			hadamardLike++
		case ir.OpX, ir.OpY, ir.OpZ, ir.OpS, ir.OpSDG, ir.OpCNOT, ir.OpCZ, ir.OpSWAP, ir.OpISWAP, ir.OpCCX, ir.OpCSWAP:
		default:
			model.NumericalEstablished = false
		}
		switch op.Kind {
		case ir.OpIF, ir.OpRESET, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT, ir.OpPAR:
			model.NoiseEstablished = false
			model.NumericalEstablished = false
		}
		model.GateTargets += len(op.Qubits)
	}
	noiseActive := ir.HasNoise(p)
	if len(p.Host)+len(p.Funcs) > 0 {
		model.NumericalEstablished = false
	}
	if noiseActive || target.Engine != "" && target.Engine != "local-statevector" || target.Device != "" || target.OptimizationLevel != "" && target.OptimizationLevel != "O0" {
		model.NumericalEstablished = false
	}
	if target.Device != "" || target.OptimizationLevel != "" && target.OptimizationLevel != "O0" {
		model.NoiseEstablished = false
	}
	circuit, e := parser.ParseContext(ctx, source)
	if e != nil {
		return ErrorReport{}, e
	}
	terms := 1
	norm := request.ObservableL1
	for _, name := range target.Observables {
		found := false
		for _, obs := range circuit.Observables {
			if obs.Name != name {
				continue
			}
			found = true
			if request.Shots > 0 {
				for _, term := range obs.Terms {
					for _, op := range term.Ops {
						if op.Axis != "Z" {
							return ErrorReport{Status: NotEstablished, SourceModel: model}, fmt.Errorf("sampling uncertainty for non-diagonal observables requires a validated measurement-basis plan; use exact mode with shots zero")
						}
					}
				}
			}
			sum := 0.
			for _, term := range obs.Terms {
				sum += math.Abs(term.Coeff)
			}
			norm = math.Max(norm, sum*(1+float64(len(obs.Terms))*4*math.Ldexp(1, -53)))
			terms = max(terms, len(obs.Terms))
		}
		if !found {
			return ErrorReport{}, fmt.Errorf("unknown observable %s", name)
		}
	}
	request.ObservableL1 = norm
	if model.NumericalEstablished {
		u := math.Ldexp(1, -53)
		stateError := 2*math.Expm1(float64(hadamardLike)*math.Log1p(32*u)) + float64(len(p.Ops))*1e-300
		operations := float64(16*(uint64(1)<<max(1, p.NumQubits)) + uint64(4*terms+16))
		gamma := 2 * operations * u / (1 - operations*u)
		model.NumericalBound = norm * (2*stateError + stateError*stateError + 4*gamma*(1+stateError)*(1+stateError))
		request.EvaluationAbsoluteBound = math.Max(request.EvaluationAbsoluteBound, model.NumericalBound)
	}
	if model.NoiseEstablished {
		g := p.NoiseAmplitudeDamping
		amplitude := g/(1+math.Sqrt(1-g)) + g/2
		perTarget := p.NoiseDepolarizing + p.NoiseBitFlip + p.NoisePhaseDamping + amplitude
		for _, r := range p.NoiseRules {
			// Conservative: every scoped rule is charged on every gate target.
			if r.Channel == "amplitude_damping" {
				perTarget += r.P/(1+math.Sqrt(1-r.P)) + r.P/2
			} else {
				perTarget += r.P
			}
		}
		traceDistance := float64(model.GateTargets)*perTarget + float64(max(1, p.NumQubits))*p.NoiseReadout
		traceDistance = math.Min(1, traceDistance*(1+32*math.Ldexp(1, -53)*float64(model.GateTargets+max(1, p.NumQubits))))
		model.NoiseBiasBound = 2 * norm * traceDistance
		request.NoiseBiasBound = math.Max(request.NoiseBiasBound, model.NoiseBiasBound)
	}
	out, e := ErrorBudget(request)
	out.SourceModel = model
	if !model.NoiseEstablished && noiseActive && request.NoiseBiasBound == 0 {
		out.Status = NotEstablished
		if request.RequestedAbsoluteError > 0 {
			return out, fmt.Errorf("dynamic/compiled source noise bias not established")
		}
		out.Assumptions = append(out.Assumptions, "unknown source-noise contribution prevents a complete error bound")
	}
	if !model.NumericalEstablished {
		if request.EvaluationAbsoluteBound == 0 {
			out.Status = NotEstablished
		}
		out.Assumptions = append(out.Assumptions, "automatic numerical certificate unavailable for this source/engine; any evaluation bound is a caller assumption")
	}
	return out, e
}
