// Copyright 2026 Magnobit, Inc. All rights reserved.

package ir

// ClassicalWidth is the number of classical bits the program needs: at least
// one per qubit (a bare MEASURE writes c[q]), widened by any MEASURE
// destination or condition bit beyond that. It is computed from the ops, not
// stored, so every copy of a Program agrees on it. A circuit that measures one
// ancilla into many bits needs more classical bits than qubits, and must not
// be given phantom qubits to make room for them.
func (p *Program) ClassicalWidth() int {
	if p == nil {
		return 0
	}
	w := max(1, p.NumQubits, p.NumClbits)
	var walk func([]Op)
	visit := func(op *Op) {
		for _, t := range op.MeasTargets {
			w = max(w, t+1)
		}
		if op.Kind == OpIF || op.Kind == OpWHILE || op.Kind == OpASSERT || op.Kind == OpSWITCH {
			w = max(w, op.CondCbit+1, op.CondRightBit+1)
		}
		if op.Body != nil {
			walk([]Op{*op.Body})
		}
		walk(op.Then)
		walk(op.Else)
		for _, arm := range op.Cases {
			walk(arm.Body)
		}
	}
	walk = func(ops []Op) {
		for i := range ops {
			visit(&ops[i])
		}
	}
	walk(p.Ops)
	return w
}
