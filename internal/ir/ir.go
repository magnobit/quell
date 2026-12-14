// Copyright 2026 Magnobit, Inc. All rights reserved.

// Package ir defines Quell's backend-independent quantum intermediate
// representation: a flat list of gate operations lowered from the parsed
// Circuit AST. The optimizer (internal/optimizer) and the code generators
// (internal/compiler) both operate on this IR instead of talking to the
// parser AST directly.
package ir

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/magnobit/quell/internal/angleexpr"
	"github.com/magnobit/quell/internal/host"
	"github.com/magnobit/quell/internal/parser"
)

// OpKind identifies a gate or circuit-control operation. Values match the
// uppercase gate names accepted by the parser (see parser.gateArity).
type OpKind string

const (
	OpH       OpKind = "H"
	OpX       OpKind = "X"
	OpY       OpKind = "Y"
	OpZ       OpKind = "Z"
	OpS       OpKind = "S"
	OpT       OpKind = "T"
	OpSDG     OpKind = "SDG"
	OpTDG     OpKind = "TDG"
	OpSX      OpKind = "SX"
	OpRX      OpKind = "RX"
	OpRY      OpKind = "RY"
	OpRZ      OpKind = "RZ"
	OpP       OpKind = "P"
	OpU       OpKind = "U"
	OpCNOT    OpKind = "CNOT"
	OpCZ      OpKind = "CZ"
	OpSWAP    OpKind = "SWAP"
	OpISWAP   OpKind = "ISWAP"
	OpCRX     OpKind = "CRX"
	OpCRY     OpKind = "CRY"
	OpCRZ     OpKind = "CRZ"
	OpCCX     OpKind = "CCX"
	OpCSWAP   OpKind = "CSWAP"
	OpMEASURE OpKind = "MEASURE"
	OpBARRIER OpKind = "BARRIER"
	OpRESET   OpKind = "RESET"
	OpIF      OpKind = "IF"
	OpWHILE   OpKind = "WHILE"
	OpSWITCH  OpKind = "SWITCH"
	OpPAR     OpKind = "PAR"
	OpASSERT  OpKind = "ASSERT"
)

// Op is a single operation in the IR: a gate application or a circuit
// control instruction (MEASURE, BARRIER, RESET, IF, WHILE, SWITCH, PAR, ASSERT),
// with its target qubits and any float arguments (rotation angles / U-gate parameters).
type Op struct {
	Kind     OpKind
	Qubits   []int
	Args     []float64
	ArgNames []string // parallel to Args; non-empty = unbound symbolic param
	// ArgScale and ArgShift (parallel to Args, or nil) make a symbolic angle
	// scale*param + shift. Bind applies them; gradients use the scale.
	ArgScale []float64
	ArgShift []float64
	// IF / WHILE / ASSERT classical condition:
	// CondRightBit < 0: c[CondCbit]==CondEq (CondCbit < 0 means int(c)==CondEq).
	// CondRightBit >= 0: c[CondCbit]==c[CondRightBit].
	CondCbit     int
	CondEq       int
	CondRightBit int
	Body         *Op
	Then         []Op
	Else         []Op
	MaxIter      int
	// SWITCH arms
	Cases []CaseArm
	// MEASURE classical targets (empty → write c[q] for each measured qubit q)
	MeasTargets []int
}

// CaseArm is one SWITCH branch.
type CaseArm struct {
	Value   int
	Default bool
	Body    []Op
}

// HostLocal is an immutable typed host value. It is not an Op and not a PARAM.
// Canonical IR omits it so unused locals do not change target output or the
// quantum canonical form.
type HostLocal struct {
	Name string
	Type string
	Line int
}

// HostFunc is a host function signature. It is not an Op.
// Canonical IR omits it so an unused function does not change quantum output.
type HostFunc struct {
	Name   string
	Params []string
	Ret    string
	Line   int
}

// Program is the backend-independent representation of a compiled circuit.
type Program struct {
	NumQubits int
	// NumClbits is the classical register width (0 means NumQubits); see
	// Clbits.
	NumClbits int
	// Detectors and LogicalObservables are QEC annotations (classical bit
	// parities); see parser.Circuit.
	Detectors          [][]int
	LogicalObservables [][]int
	Ops                []Op
	Params             []string
	Host               []HostLocal
	Funcs              []HostFunc
	// Stochastic noise for local simulation (ignored by hardware compile targets).
	NoiseDepolarizing     float64
	NoiseAmplitudeDamping float64
	NoisePhaseDamping     float64
	NoiseBitFlip          float64
	NoiseReadout          float64
	// NoiseRules are scoped local-simulation channels (see parser.NoiseRule).
	NoiseRules []NoiseRule
}

// Lower converts a parsed Circuit into an IR Program.
func Lower(c *parser.Circuit) *Program {
	ops := make([]Op, 0, len(c.Instructions))
	for _, inst := range c.Instructions {
		ops = append(ops, lowerInst(inst))
	}

	nq := c.NumQubits
	if nq < 1 {
		nq = 1
	}

	params := append([]string(nil), c.Params...)
	hp := host.Build(c)
	var hostLocals []HostLocal
	for _, g := range hp.Globals {
		hostLocals = append(hostLocals, HostLocal{Name: g.Name, Type: g.Type, Line: g.Line})
	}
	var funcs []HostFunc
	for _, f := range hp.Funcs {
		hf := HostFunc{Name: f.Name, Ret: f.Ret, Line: f.Line}
		for _, p := range f.Params {
			hf.Params = append(hf.Params, p.Name+":"+p.Type)
		}
		funcs = append(funcs, hf)
	}
	return &Program{
		NumQubits:             nq,
		NumClbits:             max(nq, c.NumClbits),
		Detectors:             copyBitLists(c.Detectors),
		LogicalObservables:    copyBitLists(c.LogicalObservables),
		Ops:                   ops,
		Params:                params,
		Host:                  hostLocals,
		Funcs:                 funcs,
		NoiseDepolarizing:     c.NoiseDepolarizing,
		NoiseAmplitudeDamping: c.NoiseAmplitudeDamping,
		NoisePhaseDamping:     c.NoisePhaseDamping,
		NoiseBitFlip:          c.NoiseBitFlip,
		NoiseReadout:          c.NoiseReadout,
		NoiseRules:            append([]NoiseRule(nil), c.NoiseRules...),
	}
}

func lowerInst(inst parser.Instruction) Op {
	op := Op{
		Kind:         OpKind(inst.Gate),
		Qubits:       append([]int(nil), inst.Qubits...),
		Args:         append([]float64(nil), inst.Args...),
		ArgNames:     append([]string(nil), inst.ArgNames...),
		ArgScale:     append([]float64(nil), inst.ArgScale...),
		ArgShift:     append([]float64(nil), inst.ArgShift...),
		CondCbit:     inst.CondCbit,
		CondEq:       inst.CondEq,
		CondRightBit: inst.CondRightBit,
		MaxIter:      inst.MaxIter,
		MeasTargets:  append([]int(nil), inst.MeasTargets...),
	}
	if inst.Body != nil {
		body := lowerInst(*inst.Body)
		op.Body = &body
	}
	for _, t := range inst.ThenBody {
		op.Then = append(op.Then, lowerInst(t))
	}
	for _, e := range inst.ElseBody {
		op.Else = append(op.Else, lowerInst(e))
	}
	for _, arm := range inst.Cases {
		ca := CaseArm{Value: arm.Value, Default: arm.Default}
		for _, b := range arm.Body {
			ca.Body = append(ca.Body, lowerInst(b))
		}
		op.Cases = append(op.Cases, ca)
	}
	return op
}

// UnboundParams returns symbolic angle names still present in the program.
func UnboundParams(p *Program) []string {
	seen := map[string]bool{}
	var out []string
	var walk func([]Op)
	walk = func(ops []Op) {
		for _, op := range ops {
			for _, expr := range op.ArgNames {
				for _, name := range ArgParamNames(expr) {
					if !seen[name] {
						seen[name] = true
						out = append(out, name)
					}
				}
			}
			if op.Body != nil {
				walk([]Op{*op.Body})
			}
			if len(op.Then) > 0 {
				walk(op.Then)
			}
			if len(op.Else) > 0 {
				walk(op.Else)
			}
			for _, arm := range op.Cases {
				walk(arm.Body)
			}
		}
	}
	walk(p.Ops)
	return out
}

// ArgParamNames returns the parameter names an ArgNames entry depends on.
// An entry is either a bare PARAM name ("theta") or an angle expression over
// PARAM names ("theta/2", "-(gamma*0.5)"). Empty means a concrete angle.
func ArgParamNames(expr string) []string {
	if expr == "" {
		return nil
	}
	if names, ok := angleexpr.Idents(expr); ok && len(names) > 0 {
		return names
	}
	return []string{expr}
}

// lookupParam finds a bound value by exact name, then case-insensitively.
func lookupParam(values map[string]float64, name string) (float64, bool) {
	if v, ok := values[name]; ok {
		return v, true
	}
	for k, v := range values {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return 0, false
}

// Bind substitutes symbolic angle parameters with concrete floats.
// Returns a deep copy with ArgNames cleared. Errors if any name is missing.
func Bind(p *Program, values map[string]float64) (*Program, error) {
	if p == nil {
		return nil, fmt.Errorf("ir: nil program")
	}
	out := &Program{
		NumQubits:             p.NumQubits,
		NumClbits:             p.NumClbits,
		Detectors:             copyBitLists(p.Detectors),
		LogicalObservables:    copyBitLists(p.LogicalObservables),
		Params:                nil,
		Host:                  append([]HostLocal(nil), p.Host...),
		Funcs:                 append([]HostFunc(nil), p.Funcs...),
		NoiseDepolarizing:     p.NoiseDepolarizing,
		NoiseAmplitudeDamping: p.NoiseAmplitudeDamping,
		NoisePhaseDamping:     p.NoisePhaseDamping,
		NoiseBitFlip:          p.NoiseBitFlip,
		NoiseReadout:          p.NoiseReadout,
		NoiseRules:            append([]NoiseRule(nil), p.NoiseRules...),
	}
	ops, err := bindOps(p.Ops, values)
	if err != nil {
		return nil, err
	}
	out.Ops = ops
	return out, nil
}

func bindOps(ops []Op, values map[string]float64) ([]Op, error) {
	out := make([]Op, len(ops))
	for i, op := range ops {
		cp := op
		cp.Qubits = append([]int(nil), op.Qubits...)
		cp.Args = append([]float64(nil), op.Args...)
		if len(op.ArgNames) > 0 {
			names := make([]string, len(op.ArgNames))
			for j, name := range op.ArgNames {
				if name == "" {
					continue
				}
				var missing string
				v, ok := angleexpr.EvalVars(name, func(ident string) (float64, bool) {
					if fv, ok := lookupParam(values, ident); ok {
						return fv, true
					}
					if missing == "" {
						missing = ident
					}
					return 0, false
				})
				if !ok {
					if missing == "" {
						return nil, fmt.Errorf("ir: cannot evaluate angle expression %q", name)
					}
					return nil, fmt.Errorf("ir: unbound parameter %q — pass --param %s=<radians>", missing, missing)
				}
				if j >= len(cp.Args) {
					cp.Args = append(cp.Args, 0)
				}
				cp.Args[j] = op.ArgScaleAt(j)*v + op.ArgShiftAt(j)
				names[j] = ""
			}
			cp.ArgNames = nil
			cp.ArgScale, cp.ArgShift = nil, nil
		}
		if op.Body != nil {
			bodyOps, err := bindOps([]Op{*op.Body}, values)
			if err != nil {
				return nil, err
			}
			cp.Body = &bodyOps[0]
		}
		if len(op.Then) > 0 {
			thenOps, err := bindOps(op.Then, values)
			if err != nil {
				return nil, err
			}
			cp.Then = thenOps
		}
		if len(op.Else) > 0 {
			elseOps, err := bindOps(op.Else, values)
			if err != nil {
				return nil, err
			}
			cp.Else = elseOps
		}
		if len(op.Cases) > 0 {
			cp.Cases = make([]CaseArm, len(op.Cases))
			for j, arm := range op.Cases {
				cp.Cases[j] = CaseArm{Value: arm.Value, Default: arm.Default}
				if len(arm.Body) > 0 {
					body, err := bindOps(arm.Body, values)
					if err != nil {
						return nil, err
					}
					cp.Cases[j].Body = body
				}
			}
		}
		if len(op.MeasTargets) > 0 {
			cp.MeasTargets = append([]int(nil), op.MeasTargets...)
		}
		out[i] = cp
	}
	return out, nil
}

// NeedsBind reports whether the program still has symbolic angles.
func NeedsBind(p *Program) bool {
	return len(UnboundParams(p)) > 0
}

// ArgScaleAt is the multiplier of argument j's parameter (1 when plain).
func (op Op) ArgScaleAt(j int) float64 {
	if j < len(op.ArgScale) {
		return op.ArgScale[j]
	}
	return 1
}

// ArgShiftAt is the constant added to argument j's scaled parameter.
func (op Op) ArgShiftAt(j int) float64 {
	if j < len(op.ArgShift) {
		return op.ArgShift[j]
	}
	return 0
}

// ArgLabel renders argument j: a number, a parameter name, or an
// expression such as 0.5*theta+0.785398.
func (op Op) ArgLabel(j int) string {
	if j >= len(op.ArgNames) || op.ArgNames[j] == "" {
		if j < len(op.Args) {
			return strconv.FormatFloat(op.Args[j], 'g', 6, 64)
		}
		return "?"
	}
	name, k, b := op.ArgNames[j], op.ArgScaleAt(j), op.ArgShiftAt(j)
	if !IsPlainParam(name) && (k != 1 || b != 0) {
		name = "(" + name + ")" // a general expression keeps its own precedence
	}
	out := name
	switch k {
	case 1:
	case -1:
		out = "-" + name
	default:
		out = strconv.FormatFloat(k, 'g', 6, 64) + "*" + name
	}
	if b > 0 {
		out += "+" + strconv.FormatFloat(b, 'g', 6, 64)
	} else if b < 0 {
		out += strconv.FormatFloat(b, 'g', 6, 64)
	}
	return out
}

// NoiseRule is a scoped local-simulation noise channel.
type NoiseRule = parser.NoiseRule

// Clbits is the classical register width.
func (p *Program) Clbits() int { return p.ClassicalWidth() }

func copyBitLists(in [][]int) [][]int {
	if in == nil {
		return nil
	}
	out := make([][]int, len(in))
	for i, l := range in {
		out[i] = append([]int(nil), l...)
	}
	return out
}

// MeasureFlipChannel is the Channel of a measurement-error rule.
const MeasureFlipChannel = parser.MeasureFlipChannel

// KrausChannel is the Channel of a user-declared KRAUS rule.
const KrausChannel = parser.KrausChannel

// HasGateNoise reports whether any channel acts after gates (unscoped
// NOISE fields or scoped rules).
func HasGateNoise(p *Program) bool {
	return p.NoiseDepolarizing != 0 || p.NoiseAmplitudeDamping != 0 || p.NoisePhaseDamping != 0 || p.NoiseBitFlip != 0 || len(p.NoiseRules) > 0
}

// HasNoise reports whether the program has any local-simulation noise,
// readout error included.
func HasNoise(p *Program) bool { return HasGateNoise(p) || p.NoiseReadout != 0 }

// IsPlainParam reports whether an ArgNames entry is a bare PARAM name rather
// than a general angle expression such as theta*gamma. Consumers that need
// d(angle)/d(param) = ArgScale (gradients, CUDA-Q observe slots) accept only
// plain names.
func IsPlainParam(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}
