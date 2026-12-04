package portable

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/magnobit/quell/analysis"
	"github.com/magnobit/quell/simulate"
)

type HybridEvaluation struct {
	Parameters map[string]float64 `json:"parameters"`
	Value      float64            `json:"value"`
	GraphID    string             `json:"graph_id"`
	DurationNS int64              `json:"duration_ns"`
}

type HybridResult struct {
	Schema             string                    `json:"schema"`
	Prepared           simulate.PreparedMetadata `json:"prepared"`
	Optimization       *analysis.MinResult       `json:"optimization"`
	Evaluations        []HybridEvaluation        `json:"evaluations"`
	EstimatedWorkspace simulate.CPUPlan          `json:"estimated_workspace"`
	ActualEngine       string                    `json:"actual_engine"`
	DurationNS         int64                     `json:"duration_ns"`
}

// HybridMinimize prepares once and routes every objective through a three-task
// local DAG. The shared Nelder-Mead optimizer supplies the classical update.
func HybridMinimize(ctx context.Context, source, observable string, start map[string]float64, opt analysis.MinOptions, memory uint64) (*HybridResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opt.MaxEvaluations == 0 {
		opt.MaxEvaluations = 128
	}
	if opt.MaxEvaluations < 1 || opt.MaxEvaluations > 512 {
		return nil, fmt.Errorf("hybrid evaluation budget must be 1..512")
	}
	prepared, err := simulate.Prepare(source)
	if err != nil {
		return nil, err
	}
	model, err := analysis.Load(source)
	if err != nil {
		return nil, err
	}
	for name := range start {
		if !slices.Contains(model.Params(), name) {
			return nil, fmt.Errorf("hybrid unknown initial parameter %q", name)
		}
	}
	plan, err := simulate.PlanCPU(prepared.Metadata().Qubits, 0, true, memory)
	if err != nil {
		return nil, err
	}
	result := &HybridResult{Schema: "quell-local-hybrid-v1", Prepared: prepared.Metadata(), EstimatedWorkspace: plan, ActualEngine: "local-statevector"}
	started := time.Now()
	evaluate := func(ctx context.Context, values map[string]float64) (float64, error) {
		inputs := TypedTask[any, map[string]float64]("parameters", nil, func(context.Context, map[string]any) (map[string]float64, error) { return maps.Clone(values), nil })
		quantum := Node{ID: "quantum", DependsOn: []string{"parameters"}, Timeout: 10 * time.Second, MemoryBytes: plan.EstimatedBytes, Quantum: &QuantumStep{Prepared: prepared, Target: Target{Observables: []string{observable}}, ParametersObjectFrom: "parameters"}}
		collect := TypedTask[Execution, float64]("objective", []string{"quantum"}, func(_ context.Context, input map[string]Execution) (float64, error) {
			value, ok := input["quantum"].Expectations[observable]
			if !ok {
				return 0, fmt.Errorf("missing quantum observable")
			}
			return value, nil
		})
		graph, err := RunGraphWithOptions(ctx, []Node{inputs, quantum, collect}, GraphOptions{Workers: 1, MemoryBytes: plan.BudgetBytes, Deterministic: true})
		if err != nil {
			return 0, err
		}
		var value float64
		if err := json.Unmarshal(graph.Values["objective"], &value); err != nil {
			return 0, err
		}
		result.Evaluations = append(result.Evaluations, HybridEvaluation{maps.Clone(values), value, graph.ID, graph.DurationNS})
		return value, nil
	}
	result.Optimization, err = model.MinimizeWithEvaluatorContext(ctx, observable, start, opt, evaluate)
	if err != nil {
		return nil, err
	}
	result.Optimization.Backend = result.ActualEngine
	result.DurationNS = time.Since(started).Nanoseconds()
	return result, nil
}
