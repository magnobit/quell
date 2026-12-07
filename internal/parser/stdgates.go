// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser

import (
	"fmt"
	"math"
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
}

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
		return in
	}
	fixed := func(gate string, angle float64, qi int) Instruction {
		in := g(gate, qi)
		in.Args, in.ArgNames = []float64{angle}, []string{""}
		return in
	}
	symbolic := len(inst.ArgNames) > 0 && inst.ArgNames[0] != ""
	switch inst.Gate {
	case "SXDG":
		return []Instruction{g("H", 0), g("SDG", 0), g("H", 0)}, nil
	case "CY":
		return []Instruction{g("SDG", 1), g("CNOT", 0, 1), g("S", 1)}, nil
	case "CH":
		return []Instruction{g("S", 1), g("H", 1), g("T", 1), g("CNOT", 0, 1), g("TDG", 1), g("H", 1), g("SDG", 1)}, nil
	case "CP":
		if symbolic {
			return nil, fmt.Errorf("line %d: CP needs a numeric angle; for a symbolic parameter %q use CRZ %s plus P on the control (half angle)", inst.Line, inst.ArgNames[0], inst.ArgNames[0])
		}
		t := inst.Args[0]
		return []Instruction{fixed("P", t/2, 0), g("CNOT", 0, 1), fixed("P", -t/2, 1), g("CNOT", 0, 1), fixed("P", t/2, 1)}, nil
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
