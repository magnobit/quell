package assurance

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/magnobit/quell/device"
	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/compiler"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/internal/qasmimport"
)

const InteropSchema = "quell-stage7a-conversion-v1"

type InteropDiagnostic struct {
	Category string `json:"category"`
	Message  string `json:"message"`
	Line     int    `json:"line,omitempty"`
	EndLine  int    `json:"end_line,omitempty"`
}

type InteropReport struct {
	Schema           string             `json:"schema"`
	SourceFormat     string             `json:"source_format"`
	TargetFormat     string             `json:"target_format"`
	Compiler         string             `json:"compiler"`
	SourceHash       string             `json:"source_hash"`
	OutputHash       string             `json:"output_hash,omitempty"`
	QASM             string             `json:"qasm,omitempty"`
	Steps            []string           `json:"steps"`
	WireMapping      []int              `json:"wire_mapping,omitempty"`
	ClassicalMapping []int              `json:"classical_mapping,omitempty"`
	Bindings         map[string]float64 `json:"bindings,omitempty"`
	Features         map[string]string  `json:"features"`
	Verification     string             `json:"verification"`
	IRVerification   *Verification      `json:"ir_verification,omitempty"`
	Identity         ExecutionIdentity  `json:"identity"`
	ReplayID         string             `json:"replay_id,omitempty"`
	Diagnostic       *InteropDiagnostic `json:"diagnostic,omitempty"`
	ExporterNS       int64              `json:"exporter_ns"`
}

var interopBitCondition = regexp.MustCompile(`if \((c\[\d+\]) == ([01])\)`)

// ExportInterop checks the bounded Stage 7A subset and exports a Qiskit-ready
// OpenQASM 3 candidate. Target import and independent verification are separate.
func ExportInterop(ctx context.Context, source string, bindings map[string]float64) (InteropReport, error) {
	r := InteropReport{Schema: InteropSchema, SourceFormat: "quell-0.10.0", TargetFormat: "openqasm-3", Compiler: "quell-compiler-v1", SourceHash: sourceID(source), Verification: "not_run", Features: map[string]string{}}
	reject := func(category string, line int, err error) (InteropReport, error) {
		r.Diagnostic = &InteropDiagnostic{category, err.Error(), line, line}
		return r, err
	}
	if len(source) > 64<<10 {
		return reject("resource_limit", 0, fmt.Errorf("source exceeds 64 KiB"))
	}
	c, err := parser.ParseContext(ctx, source)
	if err != nil {
		return reject("parse", 0, err)
	}
	if err := check.Fail(c); err != nil {
		return reject("check", 0, err)
	}
	r.Steps = append(r.Steps, "parse_check")
	p := ir.Lower(c)
	if p.NumQubits > 3 || len(p.Ops) > 128 {
		return reject("resource_limit", 0, fmt.Errorf("Stage 7A supports at most 3 qubits and 128 top-level operations"))
	}
	if len(c.Observables) > 0 || len(p.Host) > 0 || len(p.Funcs) > 0 || p.NoiseDepolarizing != 0 || p.NoiseAmplitudeDamping != 0 || p.NoisePhaseDamping != 0 || p.NoiseBitFlip != 0 || p.NoiseReadout != 0 {
		r.Features["program_metadata"] = "rejected"
		return reject("unsupported_operation", 0, fmt.Errorf("host programs, observables and noise are outside Stage 7A"))
	}
	var validate func(ir.Op, bool) error
	validate = func(op ir.Op, nested bool) error {
		switch op.Kind {
		case ir.OpH, ir.OpX, ir.OpY, ir.OpZ, ir.OpCNOT, ir.OpRX, ir.OpRY, ir.OpRZ, ir.OpRESET, ir.OpMEASURE, ir.OpBARRIER:
			r.Features[string(op.Kind)] = "preserved"
		case ir.OpIF:
			if nested || op.CondCbit < 0 || op.CondRightBit >= 0 || (op.CondEq != 0 && op.CondEq != 1) {
				break
			}
			for _, body := range [][]ir.Op{op.Then, op.Else} {
				for _, child := range body {
					if err := validate(child, true); err != nil {
						return err
					}
				}
			}
			if op.Body != nil {
				if err := validate(*op.Body, true); err != nil {
					return err
				}
			}
			r.Features[string(op.Kind)] = "preserved"
		default:
			break
		}
		if r.Features[string(op.Kind)] != "preserved" || op.Kind == ir.OpIF && (nested || op.CondCbit < 0 || op.CondRightBit >= 0 || op.CondEq < 0 || op.CondEq > 1) {
			r.Features[string(op.Kind)] = "rejected"
			return fmt.Errorf("%s is outside the Stage 7A conversion subset", op.Kind)
		}
		return nil
	}
	for i, op := range p.Ops {
		if err := ctx.Err(); err != nil {
			return reject("canceled", 0, err)
		}
		if err := validate(op, false); err != nil {
			return reject("unsupported_operation", c.Instructions[i].Line, err)
		}
	}
	profile := device.Profile{ID: "stage7a-qiskit-import", QubitState: "known", Qubits: 3, Dynamic: true}
	if err := device.CheckProgram(profile, p); err != nil {
		return reject("capability", 0, err)
	}
	r.Steps = append(r.Steps, "check_stage7a_capabilities")
	expected := ir.UnboundParams(p)
	r.Bindings = make(map[string]float64, len(bindings))
	for _, name := range expected {
		v, ok := bindings[name]
		if !ok || math.IsNaN(v) || math.IsInf(v, 0) {
			return reject("parameter_binding", 0, fmt.Errorf("parameter %q requires a finite binding", name))
		}
		r.Bindings[name] = v
	}
	if len(expected) != len(bindings) {
		return reject("parameter_binding", 0, fmt.Errorf("unexpected parameter bindings"))
	}
	if len(expected) > 0 {
		p, err = ir.Bind(p, bindings)
		if err != nil {
			return reject("parameter_binding", 0, err)
		}
		r.Features["symbolic_parameters"] = "lowered"
		r.Steps = append(r.Steps, "bind_radians")
	}
	start := time.Now()
	out, _, err := compiler.CompileProgram(p, compiler.TargetOpenQASM, false)
	if err != nil {
		return reject("export", 0, err)
	}
	r.QASM = strings.Replace(out, "OPENQASM 3;\n", "OPENQASM 3;\ninclude \"stdgates.inc\";\n", 1)
	r.QASM = interopBitCondition.ReplaceAllStringFunc(r.QASM, func(condition string) string {
		fields := interopBitCondition.FindStringSubmatch(condition)
		r.Features["bit_condition_literal"] = "lowered"
		literal := "false"
		if fields[2] == "1" {
			literal = "true"
		}
		return "if (" + fields[1] + " == " + literal + ")"
	})
	r.ExporterNS = time.Since(start).Nanoseconds()
	r.Steps = append(r.Steps, "export_openqasm3_no_optimization")
	if r.Features["MEASURE"] == "" && r.Features["RESET"] == "" && r.Features["IF"] == "" {
		reimported, e := qasmimport.ConvertPreservingReadout(r.QASM)
		if e != nil {
			r.QASM = ""
			return reject("ir_verification", 0, e)
		}
		if len(reimported.Warnings) > 0 {
			r.QASM = ""
			return reject("ir_verification", 0, fmt.Errorf("round-trip import warnings: %v", reimported.Warnings))
		}
		a, e := bound(ctx, reimported.Quell, nil)
		if e != nil {
			r.QASM = ""
			return reject("ir_verification", 0, e)
		}
		result, e := verifyPrograms(ctx, p, a, 1e-12)
		if e != nil {
			r.QASM = ""
			return reject("ir_verification", 0, e)
		}
		r.IRVerification = &result
		if result.Status != Proven && result.Status != Tested {
			r.QASM = ""
			return reject("ir_verification", 0, fmt.Errorf("unitary round trip: %s", result.Status))
		}
		r.Steps = append(r.Steps, "verify_ir_round_trip")
	}
	r.OutputHash = sourceID(r.QASM)
	for i := range p.NumQubits {
		r.WireMapping = append(r.WireMapping, i)
		r.ClassicalMapping = append(r.ClassicalMapping, i)
	}
	r.Identity, err = CurrentExecutionIdentity()
	if err != nil {
		return reject("provenance", 0, err)
	}
	r.ReplayID, err = digest([]any{r.Schema, r.SourceHash, r.OutputHash, r.Bindings, r.Identity})
	return r, err
}
