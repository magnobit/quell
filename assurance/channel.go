package assurance

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/internal/engine"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/portable"
	"math"
)

func verifyChannel(ctx context.Context, aSource, bSource string, a, b *ir.Program, target portable.Target, tolerance float64) (Verification, error) {
	out := Verification{Status: NotEstablished, Method: "complete-small-instrument-tomography", OriginalIR: ir.Hash(a), CandidateIR: ir.Hash(b), Tolerance: tolerance, Assumptions: []string{"informationally complete product inputs |0>, |1>, |+>, |+i> span all input operators", "numerical complex128 weighted density matrices for every final classical branch; no mathematical proof", "noiseless input preparation occurs outside the program channel", "branches below 1e-15 are pruned; tolerance floor 1e-10; at most 256 branches"}}
	if target.Engine != "density-matrix" {
		out.Assumptions = append(out.Assumptions, "explicit density-matrix engine required; no fallback")
		return out, nil
	}
	if a.NumQubits != b.NumQubits {
		out.Status = Failed
		return out, nil
	}
	if a.NumQubits < 1 || a.NumQubits > 2 || len(a.Ops) > 128 || len(b.Ops) > 128 || target.Device != "" || target.Router != "" || target.MemoryBytes != 0 || a.NoiseReadout != 0 || b.NoiseReadout != 0 || len(a.Host)+len(a.Funcs)+len(b.Host)+len(b.Funcs) > 0 {
		out.Assumptions = append(out.Assumptions, "supports 1..2 qubits, <=128 operations, no routed device/readout-error/host code or external memory guarantee")
		return out, nil
	}
	if tolerance < 1e-10 {
		return out, fmt.Errorf("instrument numerical tolerance must be at least 1e-10")
	}
	bits := max(1, a.NumQubits)
	eligible := func(p *ir.Program) bool {
		total := len(p.Ops)
		for _, op := range p.Ops {
			switch op.Kind {
			case ir.OpPAR, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT:
				return false
			case ir.OpMEASURE:
				for _, c := range op.MeasTargets {
					bits = max(bits, c+1)
				}
			case ir.OpIF:
				bits = max(bits, max(op.CondCbit, op.CondRightBit)+1)
				children := append(append([]ir.Op{}, op.Then...), op.Else...)
				if op.Body != nil {
					children = append(children, *op.Body)
				}
				total += len(children)
				if total > 128 {
					return false
				}
				for _, child := range children {
					switch child.Kind {
					case ir.OpMEASURE, ir.OpIF, ir.OpPAR, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT:
						return false
					}
				}
			}
		}
		return true
	}
	if !eligible(a) || !eligible(b) || bits > 4 {
		out.Assumptions = append(out.Assumptions, "unsupported nested dynamic operation or classical width exceeds four bits")
		return out, nil
	}
	out.ClassicalBits = bits
	for _, source := range []string{aSource, bSource} {
		v, e := portable.Check(ctx, source, target)
		if e != nil {
			return out, e
		}
		if v.Compatibility.Status == portable.Unsupported || v.Compatibility.Status == portable.Unknown {
			out.Assumptions = append(out.Assumptions, fmt.Sprint(v.Compatibility.Reasons))
			return out, nil
		}
	}
	x, e := engine.DensityInstrument(ctx, a, bits)
	if e != nil {
		if engineMissing(e) {
			out.Assumptions = append(out.Assumptions, "BLOCKED_EXTERNAL: "+e.Error())
			return out, nil
		}
		return out, e
	}
	y, e := engine.DensityInstrument(ctx, b, bits)
	if e != nil {
		if engineMissing(e) {
			out.Assumptions = append(out.Assumptions, "BLOCKED_EXTERNAL: "+e.Error())
			return out, nil
		}
		return out, e
	}
	out.Backend = x.Implementation
	out.BackendVersion = x.Version
	if x.Version != y.Version {
		return out, fmt.Errorf("instrument backend changed during comparison")
	}
	out.BasisInputs = len(x.Inputs)
	for i, left := range x.Inputs {
		if e := ctx.Err(); e != nil {
			return Verification{}, e
		}
		right := y.Inputs[i]
		keys := map[string]bool{}
		for k := range left {
			keys[k] = true
		}
		for k := range right {
			keys[k] = true
		}
		for key := range keys {
			l, r := left[key], right[key]
			for j := 0; j < 1<<(2*a.NumQubits); j++ {
				var u, v [2]float64
				if len(l) > 0 {
					u = l[j]
				}
				if len(r) > 0 {
					v = r[j]
				}
				out.MaximumError = math.Max(out.MaximumError, math.Hypot(u[0]-v[0], u[1]-v[1]))
			}
		}
	}
	out.Status = Tested
	if out.MaximumError > out.Tolerance {
		out.Status = Failed
	}
	return out, ctx.Err()
}
func engineMissing(e error) bool { return portable.ExternalUnavailable(e) }
