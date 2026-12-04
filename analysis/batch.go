package analysis

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/magnobit/quell/simulate"
)

type BatchPoint struct {
	Expectations map[string]float64     `json:"expectations,omitempty"`
	Gradients    map[string]*DiffResult `json:"gradients,omitempty"`
}

// EvaluateBatch reuses the checked model and evolves each point once for exact
// expectations. Each requested gradient uses the existing differentiation rule.
func (m *Model) EvaluateBatch(ctx context.Context, sets []map[string]float64, names []string, method string) ([]BatchPoint, error) {
	if m == nil || len(sets) < 1 || len(sets) > 1000 || len(names) < 1 || len(names) > 16 {
		return nil, fmt.Errorf("batch: requires 1..1000 points and 1..16 observables")
	}
	if m.PrefixOnly() {
		return nil, fmt.Errorf("batch: mid-circuit measurement is unsupported")
	}
	if _, err := simulate.PlanCPU(m.prog.NumQubits, 0, method != "", 0); err != nil {
		return nil, err
	}
	allowed := map[string]string{}
	for _, name := range m.Params() {
		allowed[strings.ToLower(name)] = name
	}
	for _, name := range names {
		if m.observable(name) == nil {
			return nil, fmt.Errorf("batch: unknown observable %q", name)
		}
	}
	out := make([]BatchPoint, len(sets))
	for i, values := range sets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		params := make(map[string]float64, len(values))
		for k, v := range values {
			name, ok := allowed[strings.ToLower(k)]
			if !ok || math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, fmt.Errorf("batch point %d: invalid parameter %q", i, k)
			}
			if _, ok := params[name]; ok {
				return nil, fmt.Errorf("batch point %d: duplicate parameter %q", i, k)
			}
			params[name] = v
		}
		state, err := m.StateContext(ctx, params)
		if err != nil {
			return nil, fmt.Errorf("batch point %d: %w", i, err)
		}
		point := BatchPoint{Expectations: map[string]float64{}}
		if method != "" {
			point.Gradients = map[string]*DiffResult{}
		}
		for _, name := range names {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			value, err := simulate.ExpectationFromStateContext(ctx, state, m.circ, name)
			if err != nil {
				return nil, err
			}
			point.Expectations[name] = value
			if method != "" {
				result, err := m.DifferentiateContext(ctx, method, name, params, nil, 1)
				if err != nil {
					return nil, err
				}
				point.Gradients[name] = result
			}
		}
		out[i] = point
	}
	return out, nil
}
