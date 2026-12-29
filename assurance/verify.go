// Package assurance composes existing compiler, runtime and benchmark APIs.
// Evidence is bounded and never promotes floating-point tests to proofs.
package assurance

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"math/cmplx"
	"slices"
	"strings"

	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/simulate"
)

type Status string

const (
	Proven         Status = "PROVEN"
	Tested         Status = "TESTED_WITH_TOLERANCE"
	Failed         Status = "FAILED"
	NotEstablished Status = "NOT_ESTABLISHED"
)

type Verification struct {
	Backend        string   `json:"backend,omitempty"`
	BackendVersion string   `json:"backend_version,omitempty"`
	ClassicalBits  int      `json:"classical_bits,omitempty"`
	Status         Status   `json:"status"`
	Method         string   `json:"method"`
	OriginalIR     string   `json:"original_ir"`
	CandidateIR    string   `json:"candidate_ir"`
	Tolerance      float64  `json:"tolerance"`
	MaximumError   float64  `json:"maximum_error"`
	BasisInputs    int      `json:"basis_inputs"`
	Assumptions    []string `json:"assumptions"`
}

func digest(v any) (string, error) {
	b, e := json.Marshal(v)
	if e != nil {
		return "", e
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(b)), nil
}
func bound(ctx context.Context, source string, parameters map[string]float64) (*ir.Program, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if len(source) == 0 || len(source) > simulate.MaxPreparedSource {
		return nil, fmt.Errorf("source must contain 1..65536 bytes")
	}
	c, e := parser.ParseContext(ctx, source)
	if e != nil {
		return nil, e
	}
	if e = check.Fail(c); e != nil {
		return nil, e
	}
	p := ir.Lower(c)
	if len(p.Ops) > 2048 {
		return nil, fmt.Errorf("assurance operation limit is 2048")
	}
	for k, v := range parameters {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("non-finite parameter %s", k)
		}
		// Names match as in ir.Bind and portable execution: exactly, or else
		// ignoring case.
		if slices.Contains(p.Params, k) {
			continue
		}
		if !slices.ContainsFunc(p.Params, func(n string) bool { return strings.EqualFold(n, k) }) {
			return nil, fmt.Errorf("unknown parameter %s", k)
		}
		for other := range parameters {
			if other != k && strings.EqualFold(other, k) {
				return nil, fmt.Errorf("duplicate parameter %s", k)
			}
		}
	}
	return ir.Bind(p, parameters)
}

// VerifyIR compares compiler-resolved bound quantum IR. Complete basis columns
// share ONE global phase, preventing the per-column phase false-positive.
func VerifyIR(ctx context.Context, original, candidate string, parameters map[string]float64, tolerance float64) (Verification, error) {
	a, e := bound(ctx, original, parameters)
	if e != nil {
		return Verification{}, e
	}
	b, e := bound(ctx, candidate, parameters)
	if e != nil {
		return Verification{}, e
	}
	// Observable declarations are outside quell-ir-v1. Do not let identical
	// gate IR conceal a changed named observable contract.
	observableID := func(source string) (string, error) {
		c, e := parser.ParseContext(ctx, source)
		if e != nil {
			return "", e
		}
		terms := map[string][]parser.ObsTerm{}
		for _, o := range c.Observables {
			terms[o.Name] = o.Terms
		}
		return digest(terms)
	}
	x, e := observableID(original)
	if e != nil {
		return Verification{}, e
	}
	y, e := observableID(candidate)
	if e != nil {
		return Verification{}, e
	}
	if x != y {
		return Verification{Status: NotEstablished, Method: "observable-contract-changed", OriginalIR: ir.Hash(a), CandidateIR: ir.Hash(b), Assumptions: []string{"named observable declarations differ; request observable-output comparison explicitly"}}, nil
	}
	return verifyPrograms(ctx, a, b, tolerance)
}
func verifyPrograms(ctx context.Context, a, b *ir.Program, tolerance float64) (Verification, error) {
	if tolerance == 0 {
		tolerance = 1e-10
	}
	if !finite(tolerance) || tolerance <= 0 || tolerance > 1e-3 {
		return Verification{}, fmt.Errorf("tolerance must be finite in (0, 0.001]")
	}
	out := Verification{Status: NotEstablished, Method: "bounded-full-unitary", OriginalIR: ir.Hash(a), CandidateIR: ir.Hash(b), Tolerance: tolerance, Assumptions: []string{"bound static noiseless quantum IR", "complex128 numerical comparison, not proof", "one common global phase across all basis inputs"}}
	// Retain exact terminal readout destinations as part of the contract.
	strip := func(p *ir.Program) (*ir.Program, string, bool) {
		q := *p
		q.Ops = nil
		var measurements []ir.Op
		terminal := false
		for _, op := range p.Ops {
			if op.Kind == ir.OpMEASURE {
				terminal = true
				measurements = append(measurements, op)
				continue
			}
			if terminal && op.Kind != ir.OpBARRIER {
				return p, "", false
			}
			q.Ops = append(q.Ops, op)
		}
		h, _ := digest(measurements)
		return &q, h, true
	}
	ap, am, ao := strip(a)
	bp, bm, bo := strip(b)
	if !ao || !bo {
		return out, nil
	}
	if am != bm {
		out.Status = Failed
		out.Method = "terminal-readout-contract"
		return out, nil
	}
	a, b = ap, bp
	out.Assumptions = append(out.Assumptions, "terminal measurement destinations and order must be identical")
	// Host execution, dynamic channels and classical measurement destinations
	// require other semantics; never silently strip them to obtain a proof.
	static := func(p *ir.Program) bool {
		if len(p.Host) > 0 || len(p.Funcs) > 0 || ir.HasNoise(p) {
			return false
		}
		for _, o := range p.Ops {
			switch o.Kind {
			case ir.OpMEASURE, ir.OpRESET, ir.OpIF, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT, ir.OpPAR:
				return false
			}
		}
		return true
	}
	if !static(a) || !static(b) {
		out.Assumptions = append(out.Assumptions, "dynamic/noisy/measurement/host equivalence not established by unitary verification")
		return out, nil
	}
	if a.NumQubits != b.NumQubits {
		out.Status = Failed
		out.Method = "register-shape"
		return out, nil
	}
	if out.OriginalIR == out.CandidateIR {
		out.Status = Proven
		out.Method = "canonical-identity"
		out.Assumptions = []string{"identical checked bound static quantum IR; reflexive identity, no numerical proof claim"}
		return out, ctx.Err()
	}
	if a.NumQubits > 6 {
		out.Assumptions = append(out.Assumptions, "full-unitary numerical limit is 6 qubits")
		return out, nil
	}
	phase := complex(1, 0)
	phaseSet := false
	n := max(1, a.NumQubits)
	for column := 0; column < 1<<n; column++ {
		if e := ctx.Err(); e != nil {
			return Verification{}, e
		}
		evolve := func(p *ir.Program) ([]complex128, error) {
			q := *p
			q.Ops = nil
			for k := 0; k < n; k++ {
				if column&(1<<k) != 0 {
					q.Ops = append(q.Ops, ir.Op{Kind: ir.OpX, Qubits: []int{k}})
				}
			}
			q.Ops = append(q.Ops, p.Ops...)
			s, e := simulate.EvolveUnitaryContext(ctx, &q)
			if e != nil {
				return nil, e
			}
			return s.Amplitudes(), nil
		}
		x, e := evolve(a)
		if e != nil {
			return Verification{}, e
		}
		y, e := evolve(b)
		if e != nil {
			return Verification{}, e
		}
		for k := range x {
			if !phaseSet && cmplx.Abs(x[k]) > 1e-8 && cmplx.Abs(y[k]) > 1e-8 {
				phase = y[k] / x[k]
				phase /= complex(cmplx.Abs(phase), 0)
				phaseSet = true
			}
			out.MaximumError = math.Max(out.MaximumError, cmplx.Abs(y[k]-phase*x[k]))
		}
		out.BasisInputs++
	}
	out.Status = Tested
	if out.MaximumError > tolerance {
		out.Status = Failed
	}
	return out, ctx.Err()
}
func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
