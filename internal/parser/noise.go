// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// NoiseRule is a scoped local-simulation noise channel:
//
//	NOISE <channel> <p> [ON <GATE> ...] [AT <qubit> ...]
//
// It applies after every gate whose name is in Gates (all gates when
// empty), on each touched qubit in Qubits (all when empty). The two-qubit
// channel depolarizing2 acts on the first two qubits of multi-qubit gates
// (both must be in Qubits when it is set). Rules run after the unscoped
// NOISE channels, in source order.
type NoiseRule struct {
	Channel string
	P       float64
	Gates   []string
	Qubits  []int
}

// NoiseChannels lists the channels a NoiseRule may use.
var NoiseChannels = []string{"depolarizing", "amplitude_damping", "phase_damping", "bit_flip", "phase_flip", "depolarizing2"}

// MatchesGate reports whether the rule applies after gate.
func (r NoiseRule) MatchesGate(gate string) bool {
	if len(r.Gates) == 0 {
		return true
	}
	for _, g := range r.Gates {
		if g == gate {
			return true
		}
	}
	return false
}

// OnQubit reports whether the rule applies to qubit q.
func (r NoiseRule) OnQubit(q int) bool {
	if len(r.Qubits) == 0 {
		return true
	}
	for _, x := range r.Qubits {
		if x == q {
			return true
		}
	}
	return false
}

// TwoQubit reports whether the channel acts on qubit pairs.
func (r NoiseRule) TwoQubit() bool { return r.Channel == "depolarizing2" }

// String renders the rule as a NOISE directive.
func (r NoiseRule) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "NOISE %s %s", r.Channel, strconv.FormatFloat(r.P, 'g', -1, 64))
	if len(r.Gates) > 0 {
		b.WriteString(" ON " + strings.Join(r.Gates, " "))
	}
	if len(r.Qubits) > 0 {
		b.WriteString(" AT")
		for _, q := range r.Qubits {
			b.WriteString(" " + strconv.Itoa(q))
		}
	}
	return b.String()
}

// noiseCoreGates are the gate names a rule may target (after the standard
// library has expanded into them).
var noiseCoreGates = map[string]bool{
	"H": true, "X": true, "Y": true, "Z": true, "S": true, "T": true, "SDG": true, "TDG": true, "SX": true,
	"RX": true, "RY": true, "RZ": true, "P": true, "U": true, "CNOT": true, "CZ": true, "SWAP": true,
	"ISWAP": true, "CRX": true, "CRY": true, "CRZ": true, "CCX": true, "CSWAP": true,
}

func canonicalNoiseChannel(model string) string {
	switch model {
	case "depolarizing", "depolarising", "dep":
		return "depolarizing"
	case "amplitude_damping", "amp", "t1":
		return "amplitude_damping"
	case "phase_damping", "dephasing", "t2":
		return "phase_damping"
	case "bit_flip", "bitflip":
		return "bit_flip"
	case "phase_flip", "phaseflip":
		return "phase_flip"
	case "depolarizing2", "depolarising2", "two_qubit_depolarizing", "dep2":
		return "depolarizing2"
	}
	return ""
}

// parseNoiseRule reads the ON/AT scope of a NOISE line (tokens after the rate).
func parseNoiseRule(model string, rate float64, scope []string, named map[string]int, line int) (NoiseRule, error) {
	channel := canonicalNoiseChannel(model)
	if channel == "" {
		return NoiseRule{}, fmt.Errorf("line %d: noise channel %q cannot be scoped (use one of %s)", line, model, strings.Join(NoiseChannels, ", "))
	}
	if math.IsNaN(rate) || rate < 0 || rate > 1 {
		return NoiseRule{}, fmt.Errorf("line %d: NOISE rate must be in [0,1]", line)
	}
	r := NoiseRule{Channel: channel, P: rate}
	mode := ""
	for _, tok := range scope {
		tok = strings.TrimRight(tok, ",")
		switch strings.ToUpper(tok) {
		case "ON", "AT":
			mode = strings.ToUpper(tok)
			continue
		}
		switch mode {
		case "ON":
			g := strings.ToUpper(tok)
			if !noiseCoreGates[g] {
				return NoiseRule{}, fmt.Errorf("line %d: NOISE ON %s: target a core gate (H, X, RZ, CNOT, CZ, ...); standard-library gates expand into those", line, tok)
			}
			r.Gates = append(r.Gates, g)
		case "AT":
			q, ok := named[tok]
			if !ok {
				n, err := strconv.Atoi(tok)
				if err != nil || n < 0 {
					return NoiseRule{}, fmt.Errorf("line %d: NOISE AT %q is not a qubit", line, tok)
				}
				q = n
			}
			r.Qubits = append(r.Qubits, q)
		default:
			return NoiseRule{}, fmt.Errorf("line %d: unexpected %q in NOISE (use NOISE <channel> <p> [ON <gate> ...] [AT <qubit> ...])", line, tok)
		}
	}
	if mode != "" && len(r.Gates) == 0 && len(r.Qubits) == 0 {
		return NoiseRule{}, fmt.Errorf("line %d: NOISE ON/AT needs at least one gate or qubit", line)
	}
	return r, nil
}
