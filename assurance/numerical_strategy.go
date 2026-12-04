package assurance

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/analysis"
	"github.com/magnobit/quell/internal/bench"
	"github.com/magnobit/quell/portable"
	"github.com/magnobit/quell/simulate"
	"math"
	"sort"
)

type numericalOutcome struct {
	values      map[string]float64
	gradients   map[string]map[string]float64
	evaluations int
}

func selectNumerical(ctx context.Context, source string, target portable.Target, strategies []Strategy, objective string, options SelectionOptions) (Selection, error) {
	out := Selection{Status: NotEstablished, SourceHash: sourceID(source), ActualEngine: "local-statevector", ActualTarget: "go-statevector", Seed: nonzeroSeed(target.Seed), SeedDefaulted: target.Seed == 0, Candidates: []Candidate{}}
	if target.Engine != "" && target.Engine != "local-statevector" || target.Device != "" || target.Router != "" || target.Shots != 0 || target.OptimizationLevel != "" && target.OptimizationLevel != "O0" || len(target.ClassicalRegisters) > 0 || target.SamplingStrategy != "" && target.SamplingStrategy != "auto" {
		return out, fmt.Errorf("numerical strategy selection requires local unrouted exact-observable execution with shots zero")
	}
	if objective == "" {
		objective = "runtime"
	}
	if objective != "runtime" && objective != "memory" && objective != "gradient-evaluations" {
		return out, fmt.Errorf("numerical objective must be runtime, memory or gradient-evaluations")
	}
	if options.ExpectedExecutions == 0 {
		options.ExpectedExecutions = 1
	}
	if options.ExpectedExecutions < 1 || options.ExpectedExecutions > 1000000 {
		return out, fmt.Errorf("invalid expected executions")
	}
	out.ExpectedExecutions = options.ExpectedExecutions
	tolerance := options.Tolerance
	if tolerance == 0 {
		tolerance = 1e-8
	}
	if !finite(tolerance) || tolerance <= 0 || tolerance > 1e-3 {
		return out, fmt.Errorf("invalid numerical comparison tolerance")
	}
	variant, e := portable.Check(ctx, source, target)
	if e != nil {
		return out, e
	}
	if variant.Compatibility.Status == portable.Unsupported || variant.Compatibility.Status == portable.Unknown {
		out.Reason = fmt.Sprint(variant.Compatibility.Reasons)
		return out, nil
	}
	p, e := bound(ctx, source, target.Parameters)
	if e != nil {
		return out, e
	}
	verification, e := verifyPrograms(ctx, p, p, 1e-10)
	if e != nil {
		return out, e
	}
	if verification.Status != Proven && verification.Status != Tested {
		out.Reason = "static noiseless numerical contract not established"
		return out, nil
	}
	plan, e := simulate.PlanCPU(p.NumQubits, 0, true, target.MemoryBytes)
	if e != nil {
		return out, e
	}
	out.EstimatedWorkspaceBytes = plan.EstimatedBytes
	out.Resources = &plan
	out.ResourceScope = "local exact-observable/gradient workspace estimate, not RSS"
	model, e := analysis.Load(source)
	if e != nil {
		return out, e
	}
	if len(model.Params()) > 16 {
		return out, fmt.Errorf("numerical strategy limit is 16 parameters")
	}
	if objective == "gradient-evaluations" && len(model.Params()) == 0 {
		return out, fmt.Errorf("gradient strategy selection requires active parameters")
	}
	if options.ReferenceGradient == "" {
		options.ReferenceGradient = "parameter-shift"
	}
	referenceValues, e := model.EvaluateBatch(ctx, []map[string]float64{target.Parameters}, target.Observables, "")
	if e != nil {
		return out, e
	}
	referenceGradients := map[string]map[string]float64{}
	if objective == "gradient-evaluations" || hasGradient(strategies) {
		for _, name := range target.Observables {
			gradient, e := model.DifferentiateContext(ctx, options.ReferenceGradient, name, target.Parameters, nil, out.Seed)
			if e != nil {
				out.Reason = "explicit reference gradient unavailable: " + e.Error()
				return out, nil
			}
			referenceGradients[name] = gradient.Gradient
		}
	}
	if options.Accuracy.RequestedAbsoluteError > 0 {
		request := options.Accuracy
		if request.Shots != 0 {
			return out, fmt.Errorf("exact-observable numerical strategies do not use sampling confidence as a roundoff guarantee")
		}
		if _, e := ErrorBudgetForSource(ctx, source, target, request); e != nil {
			return out, e
		}
		tolerance = math.Min(tolerance, request.RequestedAbsoluteError)
	}
	if len(strategies) == 0 {
		methods := []string{""}
		if objective == "gradient-evaluations" {
			methods = []string{"reverse-adjoint", "parameter-shift", "finite-difference"}
		}
		for _, method := range methods {
			for _, reuse := range []string{"prepared", "recompile"} {
				strategies = append(strategies, Strategy{Level: "O0", Engine: "local-statevector", Reuse: reuse, GradientMethod: method})
			}
		}
	}
	if len(strategies) > 16 {
		return out, fmt.Errorf("at most 16 numerical strategies")
	}
	strategies = append([]Strategy(nil), strategies...)
	sort.SliceStable(strategies, func(i, j int) bool { a, _ := digest(strategies[i]); b, _ := digest(strategies[j]); return a < b })
	best := -1
	for _, s := range strategies {
		if e := ctx.Err(); e != nil {
			return out, e
		}
		c := Candidate{Strategy: s, Status: NotEstablished, Verification: verification, ActualTarget: "go-statevector"}
		if s.Level != "O0" || s.Engine != "local-statevector" || s.Router != "" || s.Sampling != "" && s.Sampling != "auto" || s.Reuse != "" && s.Reuse != "prepared" && s.Reuse != "recompile" || objective == "gradient-evaluations" && s.GradientMethod == "" {
			c.Reason = "numerical policies support explicit local O0 prepared/recompile strategies and named gradient methods"
			out.Candidates = append(out.Candidates, c)
			continue
		}
		if s.GradientMethod != "" && len(referenceGradients) == 0 {
			c.Reason = "gradient reference unavailable"
			out.Candidates = append(out.Candidates, c)
			continue
		}
		if options.Accuracy.RequestedAbsoluteError > 0 && s.GradientMethod != "" && s.GradientMethod != "finite-difference" {
			c.Reason = "observable evaluation bounds do not establish this gradient method's accumulated error; use finite-difference with explicit derivative/evaluation bounds"
			out.Candidates = append(out.Candidates, c)
			continue
		}
		if options.Accuracy.RequestedAbsoluteError > 0 && s.GradientMethod == "finite-difference" {
			budget := options.Accuracy
			if budget.FiniteDifferenceStep != 0 && budget.FiniteDifferenceStep != analysis.FiniteDifferenceStepSize() {
				c.Reason = "finite-difference budget step differs from actual method"
				out.Candidates = append(out.Candidates, c)
				continue
			}
			budget.FiniteDifferenceStep = analysis.FiniteDifferenceStepSize()
			if _, e := ErrorBudgetForSource(ctx, source, target, budget); e != nil {
				c.Reason = e.Error()
				out.Candidates = append(out.Candidates, c)
				continue
			}
		}
		// Existing prepared program/model objects retain compiler IR. Cold mode
		// actually reconstructs them on every measured evaluation.
		var prepared *simulate.PreparedProgram
		var evaluator *analysis.Model
		prepare := func() error {
			var e error
			if s.GradientMethod == "" && s.Reuse != "recompile" {
				prepared, e = simulate.Prepare(source)
			} else {
				evaluator, e = analysis.Load(source)
			}
			return e
		}
		if e := prepare(); e != nil {
			c.Reason = e.Error()
			out.Candidates = append(out.Candidates, c)
			continue
		}
		var last numericalOutcome
		run := func() error {
			if s.Reuse == "recompile" {
				if e := prepare(); e != nil {
					return e
				}
			}
			last = numericalOutcome{values: map[string]float64{}, gradients: map[string]map[string]float64{}}
			if prepared != nil {
				values, e := prepared.Evaluate(ctx, target.Parameters, target.Observables, target.MemoryBytes)
				if e != nil {
					return e
				}
				last.values = values
			} else {
				points, e := evaluator.EvaluateBatch(ctx, []map[string]float64{target.Parameters}, target.Observables, "")
				if e != nil {
					return e
				}
				last.values = points[0].Expectations
				if s.GradientMethod != "" {
					for _, name := range target.Observables {
						gradient, e := evaluator.DifferentiateContext(ctx, s.GradientMethod, name, target.Parameters, nil, out.Seed)
						if e != nil {
							return e
						}
						last.gradients[name] = gradient.Gradient
						last.evaluations += gradient.Evaluations
					}
				}
			}
			return nil
		}
		if e := run(); e != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			c.Reason = e.Error()
			out.Candidates = append(out.Candidates, c)
			continue
		}
		for _, name := range target.Observables {
			c.NumericalError = math.Max(c.NumericalError, math.Abs(last.values[name]-referenceValues[0].Expectations[name]))
			for parameter, value := range last.gradients[name] {
				if !finite(value) {
					return out, fmt.Errorf("non-finite gradient")
				}
				c.NumericalError = math.Max(c.NumericalError, math.Abs(value-referenceGradients[name][parameter]))
			}
		}
		if c.NumericalError > tolerance {
			c.Status = Failed
			c.Reason = "numerical output differs from explicit reference"
			out.Candidates = append(out.Candidates, c)
			continue
		}
		c.Values = last.values
		c.Gradients = last.gradients
		c.GradientEvaluations = last.evaluations
		c.Status = Tested
		c.Reason = "actual existing numerical method agrees with recorded reference at fixed parameters; empirical comparison, not derivative proof"
		switch objective {
		case "memory":
			c.Score = plan.EstimatedBytes
		case "gradient-evaluations":
			c.Score = uint64(last.evaluations)
		case "runtime":
			prep, e := bench.MeasureContext(ctx, prepare)
			if e != nil {
				return out, e
			}
			measured, e := bench.MeasureContext(ctx, run)
			if e != nil {
				return out, e
			}
			c.PreparationTiming = &prep
			c.ExecutionTiming = &measured
			if prep.MedianMS <= 0 || measured.MedianMS <= 0 || prep.StdMS/prep.MedianMS > .2 || measured.StdMS/measured.MedianMS > .2 {
				c.Status = NotEstablished
				c.Reason = "unstable numerical timing; not ranked"
				out.Candidates = append(out.Candidates, c)
				continue
			}
			c.EstimatedTotalMS = measured.MedianMS * float64(options.ExpectedExecutions)
			if s.Reuse != "recompile" {
				c.EstimatedTotalMS += prep.MedianMS
			}
			c.Score = uint64(c.EstimatedTotalMS * 1e6)
		}
		out.Candidates = append(out.Candidates, c)
		i := len(out.Candidates) - 1
		if best < 0 || c.Score < out.Candidates[best].Score {
			best = i
		}
	}
	if best < 0 {
		return out, nil
	}
	c := out.Candidates[best]
	out.Status = Tested
	out.Selected = &c.Strategy
	out.Target = target
	out.Target.Engine = "local-statevector"
	out.Target.OptimizationLevel = "O0"
	out.Target.Seed = out.Seed
	out.Values = c.Values
	out.Gradients = c.Gradients
	out.Reason = "minimum supported numerical cost among executed candidates; deterministic given recorded evidence; reference gradient " + options.ReferenceGradient + "; error bounds remain conditional on caller assumptions"
	return out, ctx.Err()
}
func hasGradient(strategies []Strategy) bool {
	for _, s := range strategies {
		if s.GradientMethod != "" {
			return true
		}
	}
	return false
}
