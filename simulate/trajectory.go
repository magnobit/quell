package simulate

import (
	"context"
	"fmt"
	"math/rand"

	"github.com/magnobit/quell/internal/ir"
)

// applyMeasureFlips flips the classical result of each measured qubit with
// the probability of the measure_flip rules covering it (measurement error:
// the state has already collapsed to the true outcome).
func applyMeasureFlips(op ir.Op, creg []int, n int, rules []ir.NoiseRule, rng *rand.Rand) {
	if creg == nil || rng == nil {
		return
	}
	qs := op.Qubits
	if len(qs) == 0 {
		qs = make([]int, n)
		for i := range qs {
			qs[i] = i
		}
	}
	for _, r := range rules {
		if r.Channel != ir.MeasureFlipChannel || r.P <= 0 {
			continue
		}
		for i, q := range qs {
			if !r.OnQubit(q) {
				continue
			}
			dst := q
			if i < len(op.MeasTargets) {
				dst = op.MeasTargets[i]
			}
			if dst >= 0 && dst < len(creg) && rng.Float64() < r.P {
				creg[dst] ^= 1
			}
		}
	}
}

// One dispatcher for top-level and nested operations prevents nonunitary
// operations from falling through the pure-state gate implementation.
func applyTrajectory(ctx context.Context, sv *StateVector, op ir.Op, creg []int, noise NoiseModel, rng *rand.Rand, shot, depth int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if depth > 128 {
		return fmt.Errorf("simulate: control-flow nesting exceeds 128")
	}
	body := func(ops []ir.Op) error {
		for _, child := range ops {
			if err := applyTrajectory(ctx, sv, child, creg, noise, rng, shot, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	switch op.Kind {
	case ir.OpMEASURE:
		if err := applyMeasure(sv, op, creg, sv.N, rng); err != nil {
			return err
		}
		applyMeasureFlips(op, creg, sv.N, noise.Rules, rng)
	case ir.OpRESET:
		if len(op.Qubits) != 1 {
			return fmt.Errorf("simulate: invalid reset operand")
		}
		return sv.ResetWithRNG(op.Qubits[0], rng)
	case ir.OpIF:
		ok, err := evalCond(creg, op)
		if err != nil {
			return err
		}
		if ok {
			if len(op.Then) > 0 {
				return body(op.Then)
			}
			if op.Body != nil {
				return body([]ir.Op{*op.Body})
			}
			return fmt.Errorf("simulate: IF missing body")
		}
		return body(op.Else)
	case ir.OpWHILE:
		if op.MaxIter < 1 {
			return fmt.Errorf("simulate: WHILE requires MaxIter >= 1")
		}
		for i := 0; i < op.MaxIter; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			ok, err := evalCond(creg, op)
			if err != nil {
				return err
			}
			if !ok {
				break
			}
			if err := body(op.Then); err != nil {
				return err
			}
		}
	case ir.OpSWITCH:
		value, err := switchDisc(creg, op)
		if err != nil {
			return err
		}
		var fallback []ir.Op
		for _, arm := range op.Cases {
			if arm.Default {
				fallback = arm.Body
			} else if arm.Value == value {
				return body(arm.Body)
			}
		}
		return body(fallback)
	case ir.OpPAR:
		return body(op.Then)
	case ir.OpASSERT:
		ok, err := evalCond(creg, op)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("simulate: ASSERT failed (shot %d): %s", shot, formatCond(op))
		}
	case ir.OpBARRIER:
	default:
		if err := apply(sv, op); err != nil {
			return err
		}
		noise.ApplyAfterOp(sv, op, rng)
	}
	return sv.executionError()
}
