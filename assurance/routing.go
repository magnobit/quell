package assurance

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/internal/ir"
)

func verifyRouted(ctx context.Context, original, routed *ir.Program, layout []int) (Verification, error) {
	if len(layout) != original.NumQubits {
		return Verification{}, fmt.Errorf("incomplete routing layout")
	}
	inverse := make([]int, len(layout))
	seen := map[int]bool{}
	for logical, physical := range layout {
		if physical < 0 || physical >= len(layout) || seen[physical] {
			return Verification{}, fmt.Errorf("invalid routing layout permutation")
		}
		seen[physical] = true
		inverse[physical] = logical
	}
	// Compare exact logical-to-classical readout contracts before removing them.
	strip := func(p *ir.Program, physical bool) (*ir.Program, [][2]int, error) {
		q := *p
		q.Ops = nil
		var readouts [][2]int
		terminal := false
		for _, op := range p.Ops {
			if op.Kind == ir.OpMEASURE {
				terminal = true
				qs := op.Qubits
				if len(qs) == 0 {
					qs = make([]int, p.NumQubits)
					for i := range qs {
						qs[i] = i
					}
				}
				for i, bit := range qs {
					logical := bit
					if physical {
						if bit < 0 || bit >= len(inverse) {
							return nil, nil, fmt.Errorf("invalid routed readout")
						}
						logical = inverse[bit]
					}
					dest := logical
					if len(op.MeasTargets) > 0 {
						dest = op.MeasTargets[i]
					}
					readouts = append(readouts, [2]int{logical, dest})
				}
				continue
			}
			if terminal && op.Kind != ir.OpBARRIER {
				return nil, nil, fmt.Errorf("nonterminal measurement not covered by routed unitary evidence")
			}
			q.Ops = append(q.Ops, op)
		}
		return &q, readouts, nil
	}
	a, ar, e := strip(original, false)
	if e != nil {
		return Verification{}, e
	}
	b, br, e := strip(routed, true)
	if e != nil {
		return Verification{}, e
	}
	ah, _ := digest(ar)
	bh, _ := digest(br)
	if ah != bh {
		return Verification{Status: Failed, Method: "routed-classical-readout-contract"}, nil
	}
	perm := append([]int(nil), layout...)
	for logical := range perm {
		physical := perm[logical]
		if physical == logical {
			continue
		}
		other := -1
		for j, p := range perm {
			if p == logical {
				other = j
				break
			}
		}
		if other < 0 {
			return Verification{}, fmt.Errorf("invalid permutation")
		}
		b.Ops = append(b.Ops, ir.Op{Kind: ir.OpSWAP, Qubits: []int{physical, logical}})
		perm[logical], perm[other] = logical, physical
	}
	if len(b.Ops) > 4096 {
		return Verification{Status: NotEstablished, Method: "routed-verification-operation-limit"}, nil
	}
	out, e := verifyPrograms(ctx, a, b, 1e-10)
	out.Method = "layout-aware-complete-unitary"
	out.OriginalIR = ir.Hash(original)
	out.CandidateIR = ir.Hash(routed)
	out.Assumptions = append(out.Assumptions, "final physical layout is unpermuted only inside the verifier; runtime native instructions are unchanged", "logical measurement destinations verified independently")
	return out, e
}
func logicalCounts(ctx context.Context, counts map[string]int, layout []int) (map[string]int, error) {
	if len(layout) == 0 {
		return counts, ctx.Err()
	}
	out := map[string]int{}
	for bits, n := range counts {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if len(bits) != len(layout) {
			return nil, fmt.Errorf("invalid routed sample width")
		}
		word := make([]byte, len(layout))
		for logical, physical := range layout {
			word[len(word)-1-logical] = bits[len(bits)-1-physical]
		}
		out[string(word)] += n
	}
	return out, nil
}
