// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
)

// allQubits marks an ALL operand until the circuit width is known.
const allQubits = math.MinInt32

var sliceRe = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\[(\d+)\.\.(\d+)\]$`)

func registerGroup(reg QubitRegister, lo, hi int) ([]int, []string) {
	qs := make([]int, 0, hi-lo+1)
	names := make([]string, 0, hi-lo+1)
	for i := lo; i <= hi; i++ {
		qs = append(qs, reg.Base+i)
		names = append(names, reg.Name+"["+strconv.Itoa(i)+"]")
	}
	return qs, names
}

type gateCall struct {
	qubits []int
	names  []string
}

// broadcastOperands turns operand groups into gate applications:
//   - MEASURE and BARRIER take every listed qubit (ALL means the whole register);
//   - a single-qubit gate (or RESET) applies to each qubit of its one operand;
//   - a k-qubit gate pairs its operands element-wise; single qubits repeat,
//     and every multi-qubit operand must have the same length.
func broadcastOperands(gate string, spec GateSpec, groups [][]int, names [][]string, line int) ([]gateCall, error) {
	wide, hasAll := false, false
	for _, g := range groups {
		if len(g) > 1 {
			wide = true
		}
		if len(g) == 1 && g[0] == allQubits {
			hasAll = true
		}
	}
	flat := func() gateCall {
		var c gateCall
		for i, g := range groups {
			c.qubits = append(c.qubits, g...)
			c.names = append(c.names, names[i]...)
		}
		return c
	}
	if hasAll {
		if len(groups) != 1 || (spec.Qubits != 1 && spec.Qubits != -1) {
			return nil, fmt.Errorf("line %d: ALL works alone with a single-qubit gate, RESET, MEASURE or BARRIER", line)
		}
		return []gateCall{flat()}, nil
	}
	if !wide || spec.Qubits == -1 {
		return []gateCall{flat()}, nil
	}
	if spec.Qubits == 1 {
		if len(groups) != 1 {
			return []gateCall{flat()}, nil // the arity check reports it
		}
		calls := make([]gateCall, len(groups[0]))
		for i, q := range groups[0] {
			calls[i] = gateCall{[]int{q}, []string{names[0][i]}}
		}
		return calls, nil
	}
	if len(groups) != spec.Qubits {
		return nil, fmt.Errorf("line %d: %s takes %d qubit operands, got %d", line, gate, spec.Qubits, len(groups))
	}
	n := 0
	for _, g := range groups {
		if len(g) > 1 {
			if n != 0 && len(g) != n {
				return nil, fmt.Errorf("line %d: %s operands have different lengths (%d and %d)", line, gate, n, len(g))
			}
			n = len(g)
		}
	}
	calls := make([]gateCall, n)
	for i := 0; i < n; i++ {
		for j, g := range groups {
			k := 0
			if len(g) > 1 {
				k = i
			}
			calls[i].qubits = append(calls[i].qubits, g[k])
			calls[i].names = append(calls[i].names, names[j][k])
		}
	}
	return calls, nil
}

// expandAll resolves ALL operands once the circuit width nq is known.
func expandAll(insts []Instruction, nq int) []Instruction {
	var out []Instruction
	for _, inst := range insts {
		if inst.Body != nil {
			body := expandAll([]Instruction{*inst.Body}, nq)
			if len(body) == 1 {
				inst.Body = &body[0]
			} else {
				inst.Body, inst.ThenBody = nil, body
			}
		}
		inst.ThenBody = expandAll(inst.ThenBody, nq)
		inst.ElseBody = expandAll(inst.ElseBody, nq)
		for i := range inst.Cases {
			inst.Cases[i].Body = expandAll(inst.Cases[i].Body, nq)
		}
		if len(inst.Qubits) != 1 || inst.Qubits[0] != allQubits {
			out = append(out, inst)
			continue
		}
		switch inst.Gate {
		case "MEASURE", "BARRIER":
			inst.Qubits, inst.QubitNames = nil, nil
			out = append(out, inst)
		default:
			for q := 0; q < nq; q++ {
				c := inst
				c.Qubits = []int{q}
				c.QubitNames = []string{strconv.Itoa(q)}
				c.Args = append([]float64(nil), inst.Args...)
				c.ArgNames = append([]string(nil), inst.ArgNames...)
				out = append(out, c)
			}
		}
	}
	return out
}
