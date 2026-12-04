package simulate

import "github.com/magnobit/quell/internal/ir"

const (
	MethodStaticStatevector   = "statevector-static"
	MethodTrajectory          = "statevector-trajectory"
	MethodTerminalPrefixReuse = "statevector-terminal-prefix-reuse"
)

// canReuseTerminalPrefix admits only the flat deterministic subset. Keeping
// small runs on the normal path avoids copying a state to save trivial work.
func canReuseTerminalPrefix(p *ir.Program, shots, width int, noise NoiseModel, capture bool) bool {
	if !capture || noise.Active() || shots < 4 || width < 8 || width > 16 ||
		len(p.Ops) < 3 || p.Ops[len(p.Ops)-1].Kind != ir.OpMEASURE {
		return false
	}
	gates := 0
	for _, op := range p.Ops[:len(p.Ops)-1] {
		switch op.Kind {
		case ir.OpH, ir.OpX, ir.OpY, ir.OpZ, ir.OpS, ir.OpSDG, ir.OpT, ir.OpTDG, ir.OpSX,
			ir.OpRX, ir.OpRY, ir.OpRZ, ir.OpP, ir.OpU, ir.OpCNOT, ir.OpCZ, ir.OpSWAP,
			ir.OpISWAP, ir.OpCRX, ir.OpCRY, ir.OpCRZ, ir.OpCCX, ir.OpCSWAP:
			gates++
		case ir.OpBARRIER:
		default:
			return false
		}
	}
	return gates >= 2
}
