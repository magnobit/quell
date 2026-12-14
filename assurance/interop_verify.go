package assurance

import (
	"context"
	"fmt"
	"math"

	"github.com/magnobit/quell/internal/engine"
	"github.com/magnobit/quell/internal/ir"
)

// InteropComparison records numerical evidence from two execution paths.
// Matrix entries are weighted by the probability of their classical branch.
type InteropComparison struct {
	Schema          string                 `json:"schema"`
	Status          Status                 `json:"status"`
	Stage           string                 `json:"stage"`
	Detail          string                 `json:"detail,omitempty"`
	SourceHash      string                 `json:"source_hash"`
	OriginalIR      string                 `json:"original_ir,omitempty"`
	Bindings        map[string]float64     `json:"bindings,omitempty"`
	CandidateHash   string                 `json:"candidate_hash,omitempty"`
	CandidateQASM   string                 `json:"candidate_qasm,omitempty"`
	Identity        *ExecutionIdentity     `json:"identity,omitempty"`
	QiskitVersion   string                 `json:"qiskit_version,omitempty"`
	ImporterVersion string                 `json:"importer_version,omitempty"`
	Qubits          int                    `json:"qubits,omitempty"`
	ClassicalBits   int                    `json:"classical_bits,omitempty"`
	BasisInputs     int                    `json:"basis_inputs,omitempty"`
	Tolerance       float64                `json:"tolerance"`
	MaximumError    *float64               `json:"maximum_error,omitempty"`
	ZeroInputTV     *float64               `json:"zero_input_classical_tv,omitempty"`
	Counterexample  *InteropCounterexample `json:"counterexample,omitempty"`
}

type InteropCounterexample struct {
	InputHighToLow []string   `json:"input_high_to_low"`
	Classical      string     `json:"classical_high_to_low"`
	Row            int        `json:"row"`
	Column         int        `json:"column"`
	Reference      [2]float64 `json:"reference_real_imag"`
	Candidate      [2]float64 `json:"candidate_real_imag"`
	AbsoluteError  float64    `json:"absolute_error"`
}

// VerifyInterop compares Quell IR with the actual OpenQASM export or a supplied
// candidate. The bounded, noiseless instrument keeps both classical outputs
// and the weighted quantum state conditional on each classical output.
func VerifyInterop(ctx context.Context, source string, bindings map[string]float64, candidate *string, tolerance float64) (InteropComparison, error) {
	out := InteropComparison{
		Schema: "quell-interop-verification-v1", Status: NotEstablished,
		Stage: "quell_openqasm_export", SourceHash: sourceID(source), Bindings: bindings,
	}
	if tolerance == 0 {
		tolerance = 1e-9
	}
	out.Tolerance = tolerance
	if !finite(tolerance) || tolerance < 1e-10 || tolerance > 0.1 {
		return out, fmt.Errorf("tolerance must be between 1e-10 and 0.1")
	}
	export, err := ExportInterop(ctx, source, bindings)
	if err != nil {
		out.Detail = err.Error()
		return out, err
	}
	p, err := bound(ctx, source, bindings)
	if err != nil {
		return out, err
	}
	out.OriginalIR = ir.Hash(p)
	out.Identity = &export.Identity
	out.Qubits = p.NumQubits
	bits, err := interopInstrumentWidth(p)
	if err != nil {
		out.Detail = err.Error()
		return out, nil
	}
	out.ClassicalBits = bits
	qasm := export.QASM
	if candidate != nil {
		qasm = *candidate
		out.Stage = "supplied_openqasm"
	}
	if len(qasm) == 0 || len(qasm) > 16<<10 {
		out.Detail = "candidate must contain 1..16384 bytes of OpenQASM"
		return out, nil
	}
	out.CandidateQASM = qasm
	out.CandidateHash = sourceID(qasm)
	actual, rejection, err := engine.QASMInstrument(ctx, qasm, p.NumQubits, bits)
	if err != nil {
		out.Detail = err.Error()
		return out, err
	}
	if rejection != "" {
		out.Detail = rejection
		return out, nil
	}
	expected, err := engine.DensityInstrument(ctx, p, bits)
	if err != nil {
		out.Detail = err.Error()
		return out, err
	}
	if expected.Version != actual.Version {
		return out, fmt.Errorf("Qiskit version changed during comparison")
	}
	out.QiskitVersion = expected.Version
	out.ImporterVersion = actual.ImporterVersion
	out.BasisInputs = len(expected.Inputs)
	compareInteropInstruments(&out, expected, actual)
	return out, ctx.Err()
}

func interopInstrumentWidth(p *ir.Program) (int, error) {
	if p.NumQubits < 1 || p.NumQubits > 2 {
		return 0, fmt.Errorf("instrument supports one or two qubits")
	}
	bits := p.NumQubits
	operations, measurements := len(p.Ops), 0
	for _, op := range p.Ops {
		switch op.Kind {
		case ir.OpMEASURE:
			wires := len(op.Qubits)
			if wires == 0 {
				wires = p.NumQubits
			}
			measurements += wires
			for _, target := range op.MeasTargets {
				bits = max(bits, target+1)
			}
		case ir.OpIF:
			bits = max(bits, op.CondCbit+1)
			for _, branch := range [][]ir.Op{op.Then, op.Else} {
				operations += len(branch)
				for _, child := range branch {
					if child.Kind == ir.OpMEASURE {
						return 0, fmt.Errorf("measurements inside branches are outside this comparison")
					}
				}
			}
			if op.Body != nil {
				operations++
				if op.Body.Kind == ir.OpMEASURE {
					return 0, fmt.Errorf("measurements inside branches are outside this comparison")
				}
			}
		}
	}
	if bits > 4 || operations > 128 || measurements > 8 {
		return 0, fmt.Errorf("instrument limit is four classical bits, 128 operations, and eight measurements")
	}
	return bits, nil
}

func compareInteropInstruments(out *InteropComparison, reference, candidate engine.Instrument) {
	maximum, zeroTV := 0.0, 0.0
	dim := 1 << out.Qubits
	for i, left := range reference.Inputs {
		right := candidate.Inputs[i]
		for bits := 0; bits < 1<<out.ClassicalBits; bits++ {
			record := fmt.Sprintf("%0*b", out.ClassicalBits, bits)
			a, b := left[record], right[record]
			traceDelta := 0.0
			for j := 0; j < dim*dim; j++ {
				var u, v [2]float64
				if len(a) != 0 {
					u = a[j]
				}
				if len(b) != 0 {
					v = b[j]
				}
				if i == 0 && j/dim == j%dim {
					traceDelta += u[0] - v[0]
				}
				delta := math.Hypot(u[0]-v[0], u[1]-v[1])
				maximum = math.Max(maximum, delta)
				if delta > out.Tolerance && out.Counterexample == nil {
					labels := []string{"0", "1", "+", "+i"}
					input := make([]string, out.Qubits)
					for q := range input {
						input[out.Qubits-1-q] = labels[(i>>(2*q))&3]
					}
					out.Counterexample = &InteropCounterexample{
						InputHighToLow: input, Classical: record,
						Row: j / dim, Column: j % dim, Reference: u, Candidate: v, AbsoluteError: delta,
					}
				}
			}
			zeroTV += math.Abs(traceDelta) / 2
		}
	}
	out.MaximumError, out.ZeroInputTV = &maximum, &zeroTV
	out.Status = Tested
	if out.Counterexample != nil {
		out.Status = Failed
	}
}
