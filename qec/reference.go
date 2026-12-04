package qec

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/assurance"
	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/engine"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/portable"
	"github.com/magnobit/quell/simulate"
	"math"
	"math/rand"
	"strings"
)

type Reference struct {
	Status           assurance.Status       `json:"status"`
	Method           string                 `json:"method"`
	Tableau          map[string]float64     `json:"tableau"`
	Dense            map[string]float64     `json:"dense,omitempty"`
	DenseStatus      string                 `json:"dense_status"`
	MaximumError     float64                `json:"maximum_error"`
	PhysicalIdentity assurance.Verification `json:"physical_identity_verification"`
	Advice           *assurance.Advice      `json:"dense_resource_advice,omitempty"`
	ErrorBudget      *assurance.ErrorReport `json:"conditional_preparation_error,omitempty"`
	Meaning          string                 `json:"meaning"`
}

func encodedTableau(ctx context.Context, p Plan) (*engine.Tableau, error) {
	c, e := parser.ParseContext(ctx, p.PreparationSource)
	if e != nil {
		return nil, e
	}
	if e = check.Fail(c); e != nil {
		return nil, e
	}
	program := ir.Lower(c)
	if program.NumQubits != p.Code.N || p.Code.N+1 > 32 {
		return nil, fmt.Errorf("tableau register/capability mismatch")
	}
	t := engine.NewTableau(p.Code.N + 1)
	for _, op := range program.Ops {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		switch op.Kind {
		case ir.OpX:
			t.X(op.Qubits[0])
		case ir.OpZ:
			t.Z(op.Qubits[0])
		case ir.OpH:
			t.H(op.Qubits[0])
		case ir.OpCNOT:
			t.CNOT(op.Qubits[0], op.Qubits[1])
		default:
			return nil, fmt.Errorf("unsupported generated encoding operation %s", op.Kind)
		}
	}
	return t, nil
}

// parityMeasurement executes the recorded ideal shared-ancilla procedure using
// the existing Clifford tableau. Reset uses an actual measurement and feedback.
func parityMeasurement(t *engine.Tableau, p string, ancilla int, rng *rand.Rand) int {
	if t.MeasureZ(ancilla, rng) == 1 {
		t.X(ancilla)
	}
	isX := strings.Contains(p, "X")
	if isX {
		t.H(ancilla)
	}
	for q, a := range p {
		if a == 'X' {
			t.CNOT(ancilla, q)
		} else if a == 'Z' {
			t.CNOT(q, ancilla)
		}
	}
	if isX {
		t.H(ancilla)
	}
	return t.MeasureZ(ancilla, rng)
}
func observable(name, p string) string {
	var terms []string
	for q, a := range p {
		if a != 'I' {
			terms = append(terms, fmt.Sprintf("%c(%d)", a, q))
		}
	}
	return "observable " + name + " = " + strings.Join(terms, " * ") + "\n"
}
func logicalState(p Plan) (string, float64) {
	axis, value := "Z", 1.
	if p.Config.Initial == "one" {
		value = -1
	}
	if p.Config.Initial == "plus" {
		axis = "X"
	}
	for _, op := range p.Config.Operations {
		if (axis == "Z" && op.Kind == "X") || (axis == "X" && op.Kind == "Z") {
			value = -value
		}
	}
	if axis == "X" {
		return p.Code.LogicalX, value
	}
	return p.Code.LogicalZ, value
}
func CheckPreparation(ctx context.Context, p Plan) (*Reference, error) {
	if e := ValidatePlan(ctx, p); e != nil {
		return nil, e
	}
	r := &Reference{Status: assurance.Tested, Method: "encoded stabilizer/logical-eigenstate checks with existing tableau; independent dense reference through 9 data qubits", Tableau: map[string]float64{}, DenseStatus: "NOT_ESTABLISHED: dense preparation validation is bounded to 9 data qubits", Meaning: "ideal encoded preparation only; not noisy decoding, physical fidelity or a logical-error estimate"}
	t, e := encodedTableau(ctx, p)
	if e != nil {
		return nil, e
	}
	rng := rand.New(rand.NewSource(p.Config.Seed))
	checks := append([]Check{}, p.Code.Checks...)
	logical, sign := logicalState(p)
	checks = append(checks, Check{"logical_state", logical})
	want := map[string]float64{}
	var declarations strings.Builder
	var names []string
	for _, s := range checks {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		expect := 1.
		if s.ID == "logical_state" {
			expect = sign
		}
		want[s.ID] = expect
		value := 1. - 2*float64(parityMeasurement(t, s.Pauli, p.Code.N, rng))
		r.Tableau[s.ID] = value
		if value != expect {
			r.Status = assurance.Failed
		}
		declarations.WriteString(observable(s.ID, s.Pauli))
		names = append(names, s.ID)
	}
	r.PhysicalIdentity, e = assurance.VerifyIR(ctx, p.PreparationSource, p.PreparationSource, nil, 1e-10)
	if e != nil {
		return nil, e
	} // canonical identity is not encoding proof
	if p.Code.N <= 9 {
		source := declarations.String() + p.PreparationSource
		prepared, e := simulate.Prepare(source)
		if e != nil {
			return nil, e
		}
		r.Dense, e = prepared.Evaluate(ctx, nil, names, p.Config.MemoryBytes)
		if e != nil {
			return nil, e
		}
		r.DenseStatus = "TESTED_WITH_TOLERANCE"
		for name, value := range r.Dense {
			err := math.Abs(value - want[name])
			r.MaximumError = math.Max(r.MaximumError, err)
			if err > 1e-10 {
				r.Status = assurance.Failed
			}
		}
		advice, e := assurance.PerfAdvisor(ctx, p.PreparationSource, portable.Target{Engine: "local-statevector", Shots: 1, Seed: p.Config.Seed}, false, nil)
		if e != nil {
			return nil, e
		}
		r.Advice = &advice
		budget, e := assurance.ErrorBudgetForSource(ctx, source, portable.Target{Engine: "local-statevector", Observables: names}, assurance.ErrorRequest{FailureProbability: .05, RequestedAbsoluteError: 1e-8})
		if e != nil {
			return nil, e
		}
		r.ErrorBudget = &budget
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return r, nil
}

func DifferentialPreparation(ctx context.Context, p Plan) (assurance.DifferentialReport, error) {
	if e := ValidatePlan(ctx, p); e != nil {
		return assurance.DifferentialReport{}, e
	}
	if p.Code.N > 8 {
		return assurance.DifferentialReport{Status: assurance.NotEstablished, Assumptions: []string{"existing DifferentialLab limit is eight qubits; use separate QEC tableau/dense reference evidence"}}, nil
	}
	r, e := assurance.DifferentialLab(ctx, p.PreparationSource+"MEASURE\n", []portable.Target{{Engine: "local-statevector", Shots: 8192, Seed: p.Config.Seed}, {Engine: "stabilizer", Shots: 8192, Seed: p.Config.Seed}}, 1e-9)
	r.Assumptions = append(r.Assumptions, "ideal preparation only; configured QEC phenomenological noise, injections and syndrome histories are not executed by this physical-circuit comparison")
	return r, e
}
