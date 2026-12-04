package simulate

import (
	"context"
	"fmt"
	"math/cmplx"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
)

// ReverseAdjoint evaluates selected rotation occurrences with one forward
// evolution and one reverse traversal. It holds three statevectors.
func ReverseAdjoint(p *ir.Program, obs *parser.ObservableDecl, selected map[int]bool) (map[int]float64, error) {
	return ReverseAdjointContext(context.Background(), p, obs, selected)
}

func ReverseAdjointContext(ctx context.Context, p *ir.Program, obs *parser.ObservableDecl, selected map[int]bool) (map[int]float64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil || obs == nil || ir.NeedsBind(p) || p.NumQubits > maxQubits || p.NumQubits < 0 {
		return nil, fmt.Errorf("adjoint: invalid or unbound program")
	}
	n := max(1, p.NumQubits)
	end := len(p.Ops)
	for i, op := range p.Ops {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if op.Kind == ir.OpMEASURE {
			end = min(end, i)
			continue
		}
		if end < i && op.Kind != ir.OpBARRIER {
			return nil, fmt.Errorf("adjoint: mid-circuit measurement")
		}
		for _, q := range op.Qubits {
			if q < 0 || q >= n {
				return nil, fmt.Errorf("adjoint: invalid qubit %d", q)
			}
		}
		if _, err := inverseAdjointOp(op); err != nil {
			return nil, err
		}
	}
	for i := range selected {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if i < 0 || i >= end {
			return nil, fmt.Errorf("adjoint: invalid rotation index %d", i)
		}
		switch p.Ops[i].Kind {
		case ir.OpRX, ir.OpRY, ir.OpRZ, ir.OpCRX, ir.OpCRY, ir.OpCRZ:
		default:
			return nil, fmt.Errorf("adjoint: unsupported generator %s", p.Ops[i].Kind)
		}
	}
	psi := newExecutionState(ctx, n)
	for _, op := range p.Ops[:end] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := apply(psi, op); err != nil {
			return nil, err
		}
	}
	lambda := newExecutionState(ctx, n)
	clear(lambda.amp)
	part := newExecutionState(ctx, n)
	for _, term := range obs.Terms {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		copy(part.amp, psi.amp)
		for _, op := range term.Ops {
			if op.Qubit < 0 || op.Qubit >= n {
				return nil, fmt.Errorf("adjoint: invalid observable qubit %d", op.Qubit)
			}
			switch op.Axis {
			case "X":
				part.X(op.Qubit)
			case "Y":
				part.Y(op.Qubit)
			case "Z":
				part.Z(op.Qubit)
			default:
				return nil, fmt.Errorf("adjoint: unsupported observable %s", op.Axis)
			}
		}
		for i, a := range part.amp {
			if i&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			lambda.amp[i] += complex(term.Coeff, 0) * a
		}
	}
	gradient := make(map[int]float64, len(selected))
	for i := end - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		op := p.Ops[i]
		if selected[i] {
			copy(part.amp, psi.amp)
			target := op.Qubits[len(op.Qubits)-1]
			switch op.Kind {
			case ir.OpRX, ir.OpCRX:
				part.X(target)
			case ir.OpRY, ir.OpCRY:
				part.Y(target)
			case ir.OpRZ, ir.OpCRZ:
				part.Z(target)
			}
			var dot complex128
			for k, a := range part.amp {
				if k&4095 == 0 {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
				}
				if len(op.Qubits) == 2 && k&(1<<op.Qubits[0]) == 0 {
					continue
				}
				dot += cmplx.Conj(lambda.amp[k]) * a
			}
			gradient[i] = imag(dot)
		}
		inv, _ := inverseAdjointOp(op)
		count := 1
		if op.Kind == ir.OpSX || op.Kind == ir.OpISWAP {
			count = 3
		}
		for range count {
			if err := apply(psi, inv); err != nil {
				return nil, err
			}
			if err := apply(lambda, inv); err != nil {
				return nil, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return gradient, nil
}

func inverseAdjointOp(op ir.Op) (ir.Op, error) {
	switch op.Kind {
	case ir.OpH, ir.OpX, ir.OpY, ir.OpZ, ir.OpCNOT, ir.OpCZ, ir.OpSWAP, ir.OpCCX, ir.OpCSWAP, ir.OpBARRIER:
	case ir.OpS:
		op.Kind = ir.OpSDG
	case ir.OpSDG:
		op.Kind = ir.OpS
	case ir.OpT:
		op.Kind = ir.OpTDG
	case ir.OpTDG:
		op.Kind = ir.OpT
	case ir.OpSX, ir.OpISWAP:
	case ir.OpRX, ir.OpRY, ir.OpRZ, ir.OpCRX, ir.OpCRY, ir.OpCRZ, ir.OpP:
		if len(op.Args) != 1 {
			return op, fmt.Errorf("adjoint: invalid %s angle", op.Kind)
		}
		op.Args = []float64{-op.Args[0]}
	case ir.OpU:
		if len(op.Args) != 3 {
			return op, fmt.Errorf("adjoint: invalid U angles")
		}
		op.Args = []float64{-op.Args[0], -op.Args[2], -op.Args[1]}
	default:
		return op, fmt.Errorf("adjoint: %s is outside the unitary sweep", op.Kind)
	}
	return op, nil
}
