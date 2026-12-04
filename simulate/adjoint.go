// Copyright 2026 Magnobit, Inc. All rights reserved.

package simulate

import (
	"context"
	"fmt"
	"math/cmplx"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
)

// AdjointAt is the exact generator derivative of the rotation at index on a
// pure statevector. The program must already be bound. It accepts terminal measurement and rejects
// mid-circuit measurement, reset, and classical control.
func AdjointAt(p *ir.Program, obs *parser.ObservableDecl, idx int) (float64, error) {
	return AdjointAtContext(context.Background(), p, obs, idx)
}

func AdjointAtContext(ctx context.Context, p *ir.Program, obs *parser.ObservableDecl, idx int) (float64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if p == nil || obs == nil {
		return 0, fmt.Errorf("adjoint: nil program or observable")
	}
	if idx < 0 || idx >= len(p.Ops) {
		return 0, fmt.Errorf("adjoint: rotation index %d is outside the circuit", idx)
	}
	measured := false
	for i, op := range p.Ops {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		switch op.Kind {
		case ir.OpMEASURE:
			if i <= idx {
				return 0, fmt.Errorf("adjoint: rotation follows measurement")
			}
			measured = true
		case ir.OpBARRIER:
			continue
		default:
			if measured {
				return 0, fmt.Errorf("adjoint: mid-circuit measurement")
			}
		case ir.OpRESET, ir.OpIF, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT, ir.OpPAR:
			return 0, fmt.Errorf("adjoint: %s is not a pure-state rotation", op.Kind)
		}
	}
	op := p.Ops[idx]
	controlled := false
	var pauli func(*StateVector, int)
	switch op.Kind {
	case ir.OpRX, ir.OpCRX:
		pauli = func(sv *StateVector, q int) { sv.X(q) }
	case ir.OpRY, ir.OpCRY:
		pauli = func(sv *StateVector, q int) { sv.Y(q) }
	case ir.OpRZ, ir.OpCRZ:
		pauli = func(sv *StateVector, q int) { sv.Z(q) }
	default:
		return 0, fmt.Errorf("adjoint: %s is not a supported generator", op.Kind)
	}
	arity := 1
	if op.Kind == ir.OpCRX || op.Kind == ir.OpCRY || op.Kind == ir.OpCRZ {
		controlled, arity = true, 2
	}
	if len(op.Qubits) != arity {
		return 0, fmt.Errorf("adjoint: operation %d has incorrect rotation arity", idx)
	}
	n := p.NumQubits
	if n < 1 {
		n = 1
	}
	if n > maxQubits {
		return 0, fmt.Errorf("adjoint: %d qubits exceeds the local limit of %d", n, maxQubits)
	}
	psi := newExecutionState(ctx, n)
	dpsi := newExecutionState(ctx, n)
	for _, q := range op.Qubits {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if q < 0 || q >= n {
			return 0, fmt.Errorf("adjoint: invalid qubit %d", q)
		}
	}
	for i, gate := range p.Ops {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if gate.Kind == ir.OpMEASURE {
			break
		}
		if err := apply(psi, gate); err != nil {
			return 0, err
		}
		if i < idx {
			continue
		}
		if i == idx {
			copy(dpsi.amp, psi.amp)
			pauli(dpsi, gate.Qubits[arity-1])
			for k := range dpsi.amp {
				if k&4095 == 0 {
					if err := ctx.Err(); err != nil {
						return 0, err
					}
				}
				// A controlled rotation has generator |1><1| tensor Pauli/2.
				if controlled && k&(1<<gate.Qubits[0]) == 0 {
					dpsi.amp[k] = 0
				} else {
					dpsi.amp[k] *= complex(0, -0.5)
				}
			}
			continue
		}
		if err := apply(dpsi, gate); err != nil {
			return 0, err
		}
	}
	part := newExecutionState(ctx, n)
	var dot complex128
	for _, term := range obs.Terms {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		copy(part.amp, psi.amp)
		for _, pa := range term.Ops {
			switch pa.Axis {
			case "X":
				part.X(pa.Qubit)
			case "Y":
				part.Y(pa.Qubit)
			case "Z":
				part.Z(pa.Qubit)
			}
		}
		for k := range part.amp {
			if k&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return 0, err
				}
			}
			dot += complex(term.Coeff, 0) * cmplx.Conj(dpsi.amp[k]) * part.amp[k]
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return 2 * real(dot), nil
}
