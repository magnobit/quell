// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Standard-library gates are expanded at parse time into exact sequences of
// core gates, so every simulator, analysis and compile target supports them
// without a separate implementation. Each expansion equals the reference
// matrix exactly, including global phase (see simulate/stdgates_test.go).
//
// Qubit order: the first operand is the control (CY, CH, CP) or qubit a.
var stdGateArity = map[string]GateSpec{
	"CY":   {2, 0},
	"CH":   {2, 0},
	"CP":   {2, 1},
	"RXX":  {2, 1},
	"RYY":  {2, 1},
	"RZZ":  {2, 1},
	"SXDG": {1, 0},
	// Multi-controlled X and Z: MCX c1 ... cn target (variadic, n >= 1).
	"MCX": {-1, 0},
	"MCZ": {-1, 0},
}

// maxMultiControls bounds MCX/MCZ: the ancilla-free expansion grows
// roughly 3^n gates.
const maxMultiControls = 8

func init() {
	for name, spec := range stdGateArity {
		GateArity[name] = spec
	}
}

// IsStdGate reports whether name is a standard-library gate expanded at parse time.
func IsStdGate(name string) bool {
	_, ok := stdGateArity[name]
	return ok
}

// expandStdGates replaces standard-library gates, at any nesting depth.
func expandStdGates(insts []Instruction) ([]Instruction, error) {
	var out []Instruction
	for _, inst := range insts {
		if inst.Body != nil {
			body, err := expandStdGates([]Instruction{*inst.Body})
			if err != nil {
				return nil, err
			}
			if len(body) == 1 {
				inst.Body = &body[0]
			} else {
				inst.Body, inst.ThenBody = nil, body
			}
		}
		var err error
		if inst.ThenBody, err = expandStdGates(inst.ThenBody); err != nil {
			return nil, err
		}
		if inst.ElseBody, err = expandStdGates(inst.ElseBody); err != nil {
			return nil, err
		}
		for i := range inst.Cases {
			if inst.Cases[i].Body, err = expandStdGates(inst.Cases[i].Body); err != nil {
				return nil, err
			}
		}
		if !IsStdGate(inst.Gate) {
			out = append(out, inst)
			continue
		}
		seq, err := stdExpansion(inst)
		if err != nil {
			return nil, err
		}
		out = append(out, seq...)
	}
	return out, nil
}

func stdExpansion(inst Instruction) ([]Instruction, error) {
	q := inst.Qubits
	name := func(i int) string {
		if i < len(inst.QubitNames) {
			return inst.QubitNames[i]
		}
		return ""
	}
	g := func(gate string, qi ...int) Instruction {
		in := Instruction{Gate: gate, Line: inst.Line}
		for _, i := range qi {
			in.Qubits = append(in.Qubits, q[i])
			in.QubitNames = append(in.QubitNames, name(i))
		}
		return in
	}
	// rot copies the source angle (number or symbolic parameter) unchanged.
	rot := func(gate string, qi int) Instruction {
		in := g(gate, qi)
		in.Args = append([]float64(nil), inst.Args...)
		in.ArgNames = append([]string(nil), inst.ArgNames...)
		in.ArgScale = append([]float64(nil), inst.ArgScale...)
		in.ArgShift = append([]float64(nil), inst.ArgShift...)
		return in
	}
	// scaledRot is the source angle times k (a number or k*(scale*param+shift)).
	scaledRot := func(gate string, k float64, qi int) Instruction {
		in := g(gate, qi)
		if !symbolicArg(inst) {
			in.Args, in.ArgNames = []float64{k * inst.Args[0]}, []string{""}
			return in
		}
		sc, sh := 1.0, 0.0
		if len(inst.ArgScale) > 0 {
			sc, sh = inst.ArgScale[0], inst.ArgShift[0]
		}
		in.Args, in.ArgNames = []float64{0}, []string{inst.ArgNames[0]}
		in.ArgScale, in.ArgShift = []float64{k * sc}, []float64{k * sh}
		return in
	}
	fixed := func(gate string, angle float64, qi int) Instruction {
		in := g(gate, qi)
		in.Args, in.ArgNames = []float64{angle}, []string{""}
		return in
	}
	switch inst.Gate {
	case "MCX", "MCZ":
		if len(q) < 2 {
			return nil, fmt.Errorf("line %d: %s needs at least one control and a target", inst.Line, inst.Gate)
		}
		if len(q)-1 > maxMultiControls {
			return nil, fmt.Errorf("line %d: %s supports at most %d controls", inst.Line, inst.Gate, maxMultiControls)
		}
		seen := map[int]bool{}
		for _, x := range q {
			if seen[x] {
				return nil, fmt.Errorf("line %d: %s has duplicate qubit %d", inst.Line, inst.Gate, x)
			}
			seen[x] = true
		}
		idx := make([]int, len(q))
		for i := range idx {
			idx[i] = i
		}
		var out []Instruction
		target := len(q) - 1
		if inst.Gate == "MCZ" {
			out = append(out, g("H", target))
		}
		// X = e^{i pi/2} RX(pi).
		out = append(out, mcu(g, fixed, idx[:target], target, math.Pi/2, math.Pi)...)
		if inst.Gate == "MCZ" {
			out = append(out, g("H", target))
		}
		return out, nil
	case "SXDG":
		return []Instruction{g("H", 0), g("SDG", 0), g("H", 0)}, nil
	case "CY":
		return []Instruction{g("SDG", 1), g("CNOT", 0, 1), g("S", 1)}, nil
	case "CH":
		return []Instruction{g("S", 1), g("H", 1), g("T", 1), g("CNOT", 0, 1), g("TDG", 1), g("H", 1), g("SDG", 1)}, nil
	case "CP":
		return []Instruction{scaledRot("P", 0.5, 0), g("CNOT", 0, 1), scaledRot("P", -0.5, 1), g("CNOT", 0, 1), scaledRot("P", 0.5, 1)}, nil
	case "RZZ":
		return []Instruction{g("CNOT", 0, 1), rot("RZ", 1), g("CNOT", 0, 1)}, nil
	case "RXX":
		return []Instruction{g("H", 0), g("H", 1), g("CNOT", 0, 1), rot("RZ", 1), g("CNOT", 0, 1), g("H", 0), g("H", 1)}, nil
	case "RYY":
		h := math.Pi / 2
		return []Instruction{fixed("RX", h, 0), fixed("RX", h, 1), g("CNOT", 0, 1), rot("RZ", 1), g("CNOT", 0, 1), fixed("RX", -h, 0), fixed("RX", -h, 1)}, nil
	}
	return nil, fmt.Errorf("line %d: no expansion for %s", inst.Line, inst.Gate)
}

// sameSourceLine reports whether all instructions come from one source line.
func sameSourceLine(insts []Instruction) bool {
	for _, in := range insts[1:] {
		if in.Line != insts[0].Line {
			return false
		}
	}
	return len(insts) > 0
}

func symbolicArg(inst Instruction) bool {
	return len(inst.ArgNames) > 0 && inst.ArgNames[0] != ""
}

// mcu applies e^{i alpha} RX(theta) to target, controlled on every control
// (Barenco et al. 1995, Lemma 7.5): with V^2 = U,
// C^k U = C(V)[c_k] . C^{k-1}X[c_k] . C(V^dagger)[c_k] . C^{k-1}X[c_k] . C^{k-1}V.
// A single control uses P(alpha) on the control and CRX(theta), which is
// exact including phase.
func mcu(g func(string, ...int) Instruction, fixed func(string, float64, int) Instruction, controls []int, target int, alpha, theta float64) []Instruction {
	k := len(controls)
	if k == 1 {
		crx := g("CRX", controls[0], target)
		crx.Args, crx.ArgNames = []float64{theta}, []string{""}
		var out []Instruction
		if alpha != 0 {
			out = append(out, fixed("P", alpha, controls[0]))
		}
		return append(out, crx)
	}
	last := controls[k-1]
	rest := controls[:k-1]
	var out []Instruction
	out = append(out, mcu(g, fixed, []int{last}, target, alpha/2, theta/2)...)
	out = append(out, mcu(g, fixed, rest, last, math.Pi/2, math.Pi)...)
	out = append(out, mcu(g, fixed, []int{last}, target, -alpha/2, -theta/2)...)
	out = append(out, mcu(g, fixed, rest, last, math.Pi/2, math.Pi)...)
	out = append(out, mcu(g, fixed, rest, target, alpha/2, theta/2)...)
	return out
}

// parseExpPauli reads EXP_PAULI theta WORD q0 q1 ... (one qubit per letter
// of WORD in I, X, Y, Z) and expands exp(-i theta/2 P) exactly: basis
// change, CNOT parity ladder, RZ(theta), ladder back, basis change back.
// EXP_PAULI theta ZZ a b equals RZZ theta a b.
func parseExpPauli(tokens []string, named map[string]int, paramSet map[string]bool, line int) ([]Instruction, error) {
	if len(tokens) < 4 {
		return nil, fmt.Errorf("line %d: use EXP_PAULI theta WORD q0 q1 ... (e.g. EXP_PAULI theta XZY 0 1 2)", line)
	}
	angle := Instruction{Gate: "RZ", Line: line}
	tok := tokens[1]
	switch f, ok := evalAngle(tok); {
	case ok:
		angle.Args, angle.ArgNames = []float64{f}, []string{""}
	case isIdent(tok) && !isGateName(tok):
		angle.Args, angle.ArgNames = []float64{0}, []string{tok}
		paramSet[tok] = true
	default:
		a, err := parseAffine(tok)
		if err != nil {
			return nil, fmt.Errorf("line %d: EXP_PAULI angle: %v", line, err)
		}
		if a.name == "" {
			angle.Args, angle.ArgNames = []float64{a.shift}, []string{""}
		} else {
			angle.Args, angle.ArgNames = []float64{0}, []string{a.name}
			if a.scale != 1 || a.shift != 0 {
				angle.ArgScale, angle.ArgShift = []float64{a.scale}, []float64{a.shift}
			}
			paramSet[a.name] = true
		}
	}
	word := strings.ToUpper(tokens[2])
	qtoks := tokens[3:]
	if len(word) != len(qtoks) {
		return nil, fmt.Errorf("line %d: EXP_PAULI word %s has %d letters but %d qubits", line, word, len(word), len(qtoks))
	}
	type factor struct {
		axis byte
		q    int
		name string
	}
	var fs []factor
	seen := map[int]bool{}
	for i, t := range qtoks {
		t = strings.TrimRight(t, ",")
		q, ok := named[t]
		if !ok {
			n, err := strconv.Atoi(t)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("line %d: EXP_PAULI qubit %q is not a qubit", line, t)
			}
			q = n
		}
		if seen[q] {
			return nil, fmt.Errorf("line %d: EXP_PAULI repeats qubit %d", line, q)
		}
		seen[q] = true
		switch word[i] {
		case 'I':
		case 'X', 'Y', 'Z':
			fs = append(fs, factor{word[i], q, t})
		default:
			return nil, fmt.Errorf("line %d: EXP_PAULI letter %q must be I, X, Y or Z", line, word[i])
		}
	}
	if len(fs) == 0 {
		return nil, nil // exp(-i theta/2 I) is a global phase
	}
	g := func(gate string, qs ...int) Instruction {
		in := Instruction{Gate: gate, Line: line}
		for _, q := range qs {
			in.Qubits = append(in.Qubits, q)
			in.QubitNames = append(in.QubitNames, strconv.Itoa(q))
		}
		return in
	}
	rx := func(a float64, q int) Instruction {
		in := g("RX", q)
		in.Args, in.ArgNames = []float64{a}, []string{""}
		return in
	}
	var out []Instruction
	for _, f := range fs {
		switch f.axis {
		case 'X':
			out = append(out, g("H", f.q))
		case 'Y':
			out = append(out, rx(math.Pi/2, f.q))
		}
	}
	for i := 0; i+1 < len(fs); i++ {
		out = append(out, g("CNOT", fs[i].q, fs[i+1].q))
	}
	last := fs[len(fs)-1].q
	angle.Qubits, angle.QubitNames = []int{last}, []string{strconv.Itoa(last)}
	out = append(out, angle)
	for i := len(fs) - 2; i >= 0; i-- {
		out = append(out, g("CNOT", fs[i].q, fs[i+1].q))
	}
	for _, f := range fs {
		switch f.axis {
		case 'X':
			out = append(out, g("H", f.q))
		case 'Y':
			out = append(out, rx(-math.Pi/2, f.q))
		}
	}
	return out, nil
}
