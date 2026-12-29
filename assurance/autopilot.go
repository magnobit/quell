package assurance

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/bench"
	"github.com/magnobit/quell/internal/engine"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/portable"
	"github.com/magnobit/quell/simulate"
	"sort"
)

type Strategy struct {
	Sampling       string `json:"sampling_strategy,omitempty"`
	Reuse          string `json:"reuse,omitempty"`
	GradientMethod string `json:"gradient_method,omitempty"`
	Level          string `json:"level"`
	Engine         string `json:"engine"`
	Router         string `json:"router,omitempty"`
}
type Candidate struct {
	Values                map[string]float64            `json:"values,omitempty"`
	Gradients             map[string]map[string]float64 `json:"gradients,omitempty"`
	GradientEvaluations   int                           `json:"gradient_evaluations,omitempty"`
	NumericalError        float64                       `json:"numerical_error"`
	ExecutionTiming       *bench.Measurement            `json:"execution_timing,omitempty"`
	PreparationTiming     *bench.Measurement            `json:"preparation_timing,omitempty"`
	EstimatedTotalMS      float64                       `json:"estimated_total_ms,omitempty"`
	ActualTarget          string                        `json:"actual_target,omitempty"`
	BackendVersion        string                        `json:"backend_version,omitempty"`
	BackendDevice         string                        `json:"backend_device,omitempty"`
	DistributionTV        float64                       `json:"distribution_tv"`
	DistributionThreshold float64                       `json:"distribution_threshold"`
	Routing               *compile.RoutingReport        `json:"routing,omitempty"`
	Strategy              Strategy                      `json:"strategy"`
	Status                Status                        `json:"status"`
	Reason                string                        `json:"reason"`
	IRHash                string                        `json:"ir_hash,omitempty"`
	Metrics               *optimizer.ExplainReport      `json:"metrics,omitempty"`
	Verification          Verification                  `json:"verification"`
	Score                 uint64                        `json:"score"`
}
type Selection struct {
	Target                  portable.Target               `json:"target"`
	Resources               *simulate.CPUPlan             `json:"resources,omitempty"`
	ResourceScope           string                        `json:"resource_scope"`
	Values                  map[string]float64            `json:"values,omitempty"`
	Gradients               map[string]map[string]float64 `json:"gradients,omitempty"`
	ExpectedExecutions      int                           `json:"expected_executions"`
	ActualTarget            string                        `json:"actual_target,omitempty"`
	BackendVersion          string                        `json:"backend_version,omitempty"`
	BackendDevice           string                        `json:"backend_device,omitempty"`
	Device                  string                        `json:"device,omitempty"`
	SourceHash              string                        `json:"source_hash"`
	Seed                    int64                         `json:"seed"`
	SeedDefaulted           bool                          `json:"seed_defaulted"`
	Shots                   int                           `json:"shots"`
	EstimatedWorkspaceBytes uint64                        `json:"estimated_workspace_bytes"`
	Status                  Status                        `json:"status"`
	Candidates              []Candidate                   `json:"candidates"`
	Selected                *Strategy                     `json:"selected,omitempty"`
	SelectedIR              string                        `json:"selected_ir,omitempty"`
	ActualEngine            string                        `json:"actual_engine,omitempty"`
	Counts                  map[string]int                `json:"counts,omitempty"`
	Reason                  string                        `json:"reason"`
}

// AutoPilot's initial policy uses deterministic IR metrics, not noisy latency
// ranking. Unsupported dimensions remain rejected alternatives, never fallback.
func AutoPilot(ctx context.Context, source string, target portable.Target, strategies []Strategy, objective string) (Selection, error) {
	return AutoPilotWithOptions(ctx, source, target, strategies, objective, SelectionOptions{})
}

type SelectionOptions struct {
	ExpectedExecutions int          `json:"expected_executions"`
	Tolerance          float64      `json:"tolerance"`
	Accuracy           ErrorRequest `json:"accuracy"`
	ReferenceGradient  string       `json:"reference_gradient"`
}

func AutoPilotWithOptions(ctx context.Context, source string, target portable.Target, strategies []Strategy, objective string, options SelectionOptions) (Selection, error) {
	named := target.Device
	target = withoutDefaultDevice(target)
	out, e := selectStrategy(ctx, source, target, strategies, objective, options)
	if e == nil {
		out.Device = named
		if out.Selected != nil {
			out.Target.Device = named
		}
	}
	return out, e
}

// withoutDefaultDevice treats naming the built-in simulator like naming no
// device, as portable execution does: it has no coupling map to route for.
func withoutDefaultDevice(target portable.Target) portable.Target {
	if target.Device == engine.LocalStatevector {
		target.Device = ""
	}
	return target
}

func selectStrategy(ctx context.Context, source string, target portable.Target, strategies []Strategy, objective string, options SelectionOptions) (Selection, error) {
	if len(target.Observables) > 0 {
		return selectNumerical(ctx, source, target, strategies, objective, options)
	}
	out := Selection{Status: NotEstablished, Candidates: []Candidate{}}
	if options.ExpectedExecutions == 0 {
		options.ExpectedExecutions = 1
	}
	if options.ExpectedExecutions < 1 || options.ExpectedExecutions > 1000000 {
		return out, fmt.Errorf("expected executions must be 1..1000000")
	}
	out.ExpectedExecutions = options.ExpectedExecutions
	if options.Accuracy.RequestedAbsoluteError > 0 {
		return out, fmt.Errorf("accuracy-constrained selection requires an explicitly supported bounded observable mode")
	}
	out.Device = target.Device
	if target.Shots == 0 {
		target.Shots = 1000
	}
	out.SourceHash = sourceID(source)
	out.Seed = nonzeroSeed(target.Seed)
	out.SeedDefaulted = target.Seed == 0
	out.Shots = target.Shots
	if objective == "" {
		objective = "two-qubit"
	}
	if objective != "two-qubit" && objective != "depth" && objective != "memory" && objective != "runtime" {
		return out, fmt.Errorf("unsupported objective %q", objective)
	}
	if len(strategies) == 0 {
		levels := []string{"O0", "O1", "O2", "O3"}
		if target.OptimizationLevel != "" {
			levels = []string{target.OptimizationLevel}
		}
		for _, l := range levels {
			methods := []string{""}
			if target.Device != "" {
				methods = []string{"shortest", "lookahead", "sabre"}
				if target.Router != "" {
					methods = []string{target.Router}
				}
			}
			names := []string{"local-statevector", "stabilizer"}
			if target.Device != "" {
				names = []string{"local-statevector"}
			}
			if target.Engine != "" {
				names = []string{target.Engine}
			}
			for _, method := range methods {
				for _, name := range names {
					strategies = append(strategies, Strategy{Level: l, Engine: name, Router: method})
				}
			}
		}
	}
	if len(strategies) > 16 {
		return out, fmt.Errorf("at most 16 candidates")
	}
	p, e := bound(ctx, source, target.Parameters)
	if e != nil {
		return out, e
	}
	plan, e := simulate.PlanCPU(p.NumQubits, max(1, target.Shots), false, target.MemoryBytes)
	if e != nil {
		return out, e
	}
	out.EstimatedWorkspaceBytes = plan.EstimatedBytes
	out.Resources = &plan
	out.ResourceScope = "selected local CPU workspace estimate, not RSS"
	best := -1
	var selected *ir.Program
	var selectedLayout []int
	// Stable canonical ordering ensures caller list order does not decide ties.
	strategies = append([]Strategy(nil), strategies...)
	sort.SliceStable(strategies, func(i, j int) bool { a, _ := digest(strategies[i]); b, _ := digest(strategies[j]); return a < b })
	for _, s := range strategies {
		if e := ctx.Err(); e != nil {
			return out, e
		}
		c := Candidate{Strategy: s, Status: NotEstablished, Verification: Verification{Status: NotEstablished, Method: "not-run", Assumptions: []string{"candidate has not passed selection preflight"}}}
		if s.Sampling == "" {
			s.Sampling = target.SamplingStrategy
			c.Strategy = s
		}
		if s.GradientMethod != "" || (s.Reuse != "" && s.Reuse != "prepared" && s.Reuse != "recompile") || (s.Sampling != "" && s.Sampling != "auto" && s.Sampling != "linear" && s.Sampling != "cdf") || (target.SamplingStrategy != "" && s.Sampling != target.SamplingStrategy) || (target.OptimizationLevel != "" && s.Level != target.OptimizationLevel) || (objective == "runtime" && s.Engine != "local-statevector") {
			c.Reason = "sampling/reuse/optimization constraint conflicts or runtime/gradient policy is unsupported for this candidate"
			out.Candidates = append(out.Candidates, c)
			continue
		}
		contract, known := engine.Describe(s.Engine)
		if !known || s.Engine == "" || s.Engine == "auto" || (target.Device == "" && s.Router != "") || (target.Device != "" && s.Router == "") || (target.Router != "" && s.Router != target.Router) || (target.Engine != "" && target.Engine != s.Engine) || len(target.Observables) > 0 || len(target.ClassicalRegisters) > 0 || (s.Engine != "local-statevector" && (objective == "memory" || target.MemoryBytes > 0)) || (target.Device != "" && (s.Engine == "cudaq" || contract.Processor == "gpu")) {
			c.Reason = "engine/device/router/no-fallback constraints conflict, or external memory/routed accelerator policy is not established"
			out.Candidates = append(out.Candidates, c)
			continue
		}
		q, steps, route, e := compileStrategy(ctx, p, target, s)
		if e != nil {
			c.Reason = e.Error()
			out.Candidates = append(out.Candidates, c)
			continue
		}
		var layout []int
		if route != nil {
			c.Routing = route
			layout = route.FinalLayout
		}
		verification := Verification{}
		if len(layout) > 0 {
			verification, e = verifyRouted(ctx, p, q, layout)
		} else {
			verification, e = verifyPrograms(ctx, p, q, 1e-10)
		}
		if e != nil {
			return out, e
		}
		c.Verification = verification
		if verification.Status != Proven && verification.Status != Tested {
			c.Reason = "candidate verification not established or failed"
			out.Candidates = append(out.Candidates, c)
			continue
		}
		// Execute every accepted candidate, not merely inspect its interface.
		result, e := executeStrategy(ctx, source, q, s.Engine, max(1, target.Shots), nonzeroSeed(target.Seed), s.Sampling)
		if e != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			c.Reason = e.Error()
			if portable.ExternalUnavailable(e) {
				c.Reason = "BLOCKED_EXTERNAL: " + e.Error()
			} else if !expectedEngineRejection(e) {
				c.Status = Failed
			}
			out.Candidates = append(out.Candidates, c)
			continue
		}
		if len(result.Counts) == 0 {
			return out, fmt.Errorf("candidate produced no measurements")
		}
		metrics := optimizer.Report("none", p, steps)
		if c.Routing != nil {
			metrics.DeviceProfile = target.Device
			metrics.Routing = c.Routing
			metrics.Final = optimizer.Report(target.Device, q, nil).Final
		}
		c.Metrics = &metrics
		c.IRHash = ir.Hash(q)
		c.Status = Tested
		c.ActualTarget = result.Target
		c.BackendVersion = result.Version
		c.BackendDevice = result.Device
		c.DistributionTV = result.TV
		c.DistributionThreshold = result.Threshold
		c.Reason = "checked transformation, complete small-unitary evidence or canonical identity, successful CPU execution"
		switch objective {
		case "two-qubit":
			c.Score = uint64(metrics.Final.TwoQubitGates)*1000000 + uint64(metrics.Final.Depth)*1000 + uint64(metrics.Final.GateCount)
		case "depth":
			c.Score = uint64(metrics.Final.Depth)*1000000 + uint64(metrics.Final.GateCount)
		case "memory":
			c.Score = plan.EstimatedBytes
		case "runtime":
			prepare := func() (*ir.Program, error) {
				fresh, e := bound(ctx, source, target.Parameters)
				if e != nil {
					return nil, e
				}
				compiled, _, _, e := compileStrategy(ctx, fresh, target, s)
				if e == nil && ir.Hash(compiled) != ir.Hash(q) {
					return nil, fmt.Errorf("nondeterministic strategy compilation")
				}
				return compiled, e
			}
			prep, e := bench.MeasureContext(ctx, func() error { _, e := prepare(); return e })
			if e != nil {
				return out, e
			}
			measured, e := bench.MeasureContext(ctx, func() error {
				program := q
				if s.Reuse == "recompile" {
					var e error
					program, e = prepare()
					if e != nil {
						return e
					}
				}
				_, e := executeStrategy(ctx, source, program, s.Engine, max(1, target.Shots), nonzeroSeed(target.Seed), s.Sampling)
				return e
			})
			if e != nil {
				return out, e
			}
			c.ExecutionTiming = &measured
			c.PreparationTiming = &prep
			if measured.MedianMS <= 0 || measured.StdMS/measured.MedianMS > .2 || prep.MedianMS <= 0 || prep.StdMS/prep.MedianMS > .2 {
				c.Status = NotEstablished
				c.Reason = "unstable measured timing; candidate not ranked"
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
		if best < 0 || c.Score < out.Candidates[best].Score || (c.Score == out.Candidates[best].Score && s.Level < out.Candidates[best].Strategy.Level) {
			best = i
			selected = q
			selectedLayout = layout
		}
	}
	if best < 0 {
		return out, nil
	}
	chosen := out.Candidates[best]
	out.Status = Tested
	out.Selected = &chosen.Strategy
	out.SelectedIR = chosen.IRHash
	out.ActualEngine = chosen.Strategy.Engine
	out.Target = target
	out.Target.Engine = chosen.Strategy.Engine
	out.Target.OptimizationLevel = chosen.Strategy.Level
	out.Target.SamplingStrategy = chosen.Strategy.Sampling
	out.Target.Router = chosen.Strategy.Router
	out.Target.Seed = out.Seed
	if out.ActualEngine != "local-statevector" {
		out.EstimatedWorkspaceBytes = 0
		out.Resources = nil
		out.ResourceScope = "selected external/tableau workspace is not established by the local dense planner"
	}
	out.ActualTarget = chosen.ActualTarget
	out.BackendVersion = chosen.BackendVersion
	out.BackendDevice = chosen.BackendDevice
	out.Reason = "minimum deterministic " + objective + " score among executed verified candidates; tie by level then canonical strategy identity; no latency/GPU prediction or silent fallback"
	if objective == "runtime" {
		out.Reason = "minimum measured preparation plus expected-execution cost among stable candidates; deterministic given recorded measurements, not invariant to changing machine load"
	}
	result, e := executeStrategy(ctx, source, selected, chosen.Strategy.Engine, max(1, target.Shots), nonzeroSeed(target.Seed), chosen.Strategy.Sampling)
	if e != nil {
		return Selection{}, e
	}
	out.Counts, e = logicalCounts(ctx, result.Counts, selectedLayout)
	if e != nil {
		return Selection{}, e
	}
	return out, ctx.Err()
}
func nonzeroSeed(seed int64) int64 {
	if seed == 0 {
		return 42
	}
	return seed
}
