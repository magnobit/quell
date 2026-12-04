// Copyright 2026 Magnobit, Inc. All rights reserved.

package optimizer

import (
	"fmt"
	"strings"
	"time"

	"github.com/magnobit/quell/internal/ir"
)

// Step is one optimizer pass for quell inspect --explain.
// Target is "none" for language-level passes. A device id means the pass
// saw that device profile. It is never a compile --target language name.
type Step struct {
	Name           string
	GatesBefore    int
	GatesAfter     int
	DepthBefore    int
	DepthAfter     int
	Notes          []string
	Target         string
	TwoQubitBefore int
	TwoQubitAfter  int
	SwapBefore     int
	SwapAfter      int
	Elapsed        time.Duration
	Skipped        string
}

// Explain runs the conservative passes and records gate count and depth.
func Explain(p *ir.Program) []Step {
	steps, _ := explainPasses(p, "none")
	return steps
}

// Final is the program after the language-level explain passes.
func Final(p *ir.Program) *ir.Program {
	_, out := explainPasses(p, "none")
	return out
}

func explainPasses(p *ir.Program, target string) ([]Step, *ir.Program) {
	if p == nil {
		p = &ir.Program{}
	}
	cur := withOps(p, append([]ir.Op(nil), p.Ops...))
	var steps []Step
	for _, name := range PassNames() {
		var notes []string
		cur, _ = record(&steps, cur, name, target, "", func(p *ir.Program) *ir.Program {
			next, n := ApplyPass(p, name)
			notes = n
			return next
		})
		if len(notes) == 0 {
			last := &steps[len(steps)-1]
			if !last.changedCounts() {
				notes = []string{"no change"}
			} else {
				notes = []string{"rewrote gates"}
			}
		}
		steps[len(steps)-1].Notes = notes
	}
	return steps, cur
}

// ExplainDevice runs the target-aware passes for one device profile.
// target is the device id, not a compile language.
func ExplainDevice(p *ir.Program, tp TargetProfile, device string) []Step {
	steps, _ := explainDevice(p, tp, device)
	return steps
}

// DeviceFinal is the program after the device explain passes.
func DeviceFinal(p *ir.Program, tp TargetProfile, device string) *ir.Program {
	_, out := explainDevice(p, tp, device)
	return out
}

func explainDevice(p *ir.Program, tp TargetProfile, device string) ([]Step, *ir.Program) {
	if p == nil {
		p = &ir.Program{}
	}
	if device == "" {
		device = "none"
	}
	cur := withOps(p, append([]ir.Op(nil), p.Ops...))
	var steps []Step
	run := func(name string, fn func(*ir.Program) *ir.Program) {
		cur, _ = record(&steps, cur, name, device, "", fn)
		last := &steps[len(steps)-1]
		if last.changedCounts() {
			last.Notes = []string{"rewrote the circuit for this device profile"}
		} else {
			last.Notes = []string{"no change"}
		}
	}
	native := nativeSet(tp.Native)
	run("basis_decomposition", func(p *ir.Program) *ir.Program { return basisDecompose(p, native) })
	run("native_gate_lowering", func(p *ir.Program) *ir.Program { return basisDecompose(p, native) })
	run("commutation_simplification", commuteZControl)
	run("two_qubit_reduction", cancelTwoQubit)
	run("swap_minimization", cancelAdjacentSwap)
	run("depth_reduction", scheduleDepth)
	if tp.Coupling != nil {
		run("routing", func(p *ir.Program) *ir.Program {
			out, _ := routeToCoupling(p, tp.Coupling)
			return out
		})
	} else {
		steps = append(steps, Step{
			Name: "routing", Target: device, Skipped: "no coupling map",
			Notes: []string{"skipped: device profile has no coupling map"},
		})
	}
	return steps, cur
}

func record(steps *[]Step, cur *ir.Program, name, target, skipped string, fn func(*ir.Program) *ir.Program) (*ir.Program, Step) {
	g0, d0, t0, s0 := circuitStats(cur)
	start := time.Now()
	next := fn(cur)
	elapsed := time.Since(start)
	if next == nil {
		next = cur
	}
	g1, d1, t1, s1 := circuitStats(next)
	step := Step{
		Name: name, Target: target, Skipped: skipped,
		GatesBefore: g0, GatesAfter: g1,
		DepthBefore: d0, DepthAfter: d1,
		TwoQubitBefore: t0, TwoQubitAfter: t1,
		SwapBefore: s0, SwapAfter: s1,
		Elapsed: elapsed,
	}
	*steps = append(*steps, step)
	return next, step
}

func (s Step) changedCounts() bool {
	return s.GatesBefore != s.GatesAfter || s.DepthBefore != s.DepthAfter || s.TwoQubitBefore != s.TwoQubitAfter || s.SwapBefore != s.SwapAfter
}

func circuitStats(p *ir.Program) (gates, depth, twoQ, swaps int) {
	if p == nil {
		return 0, 0, 0, 0
	}
	gates = len(p.Ops)
	depth = DepthLayers(p)
	for _, op := range p.Ops {
		if op.Kind == ir.OpSWAP {
			swaps++
		}
		if len(op.Qubits) >= 2 && !barrierKind(op.Kind) {
			twoQ++
		}
	}
	return gates, depth, twoQ, swaps
}

// FormatExplain renders steps for a terminal. It does not print IR text.
func FormatExplain(steps []Step) string {
	var b strings.Builder
	fmt.Fprintf(&b, "explain: optimizer passes\n")
	if len(steps) == 0 {
		fmt.Fprintf(&b, "no passes\n")
		return b.String()
	}
	fmt.Fprintf(&b, "target dependency: %s\n", steps[0].Target)
	for _, s := range steps {
		fmt.Fprintf(&b, "\n%s\n", s.Name)
		fmt.Fprintf(&b, "  gates %d → %d\n", s.GatesBefore, s.GatesAfter)
		fmt.Fprintf(&b, "  depth %d → %d\n", s.DepthBefore, s.DepthAfter)
		fmt.Fprintf(&b, "  two-qubit %d → %d\n", s.TwoQubitBefore, s.TwoQubitAfter)
		fmt.Fprintf(&b, "  swap %d → %d\n", s.SwapBefore, s.SwapAfter)
		if s.Skipped != "" {
			fmt.Fprintf(&b, "  skipped: %s\n", s.Skipped)
		}
		fmt.Fprintf(&b, "  transformations: %s\n", strings.Join(s.Notes, "; "))
		fmt.Fprintf(&b, "  target dependency: %s\n", s.Target)
	}
	return b.String()
}
