// Copyright 2026 Magnobit, Inc. All rights reserved.

package qasmimport

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Exact lowering of OpenQASM 3 gate modifiers (inv, pow, ctrl, negctrl) on
// standard gates. Every rewrite here is equal as a matrix, global phase
// included, because a rewrite may itself end up under a control.
//
// Semantics:
//   - pow(r) on a fixed gate (x, h, s, sx, cx, ...) is the principal power,
//     the same as Qiskit's Gate.power on the gate's matrix.
//   - pow(r) on a rotation or phase gate scales its angle, the same as
//     Qiskit's RXGate(θ).power(r) == RXGate(r·θ).
//   - ctrl with two or more controls uses Barenco et al. (1995) lemma 7.1:
//     C^n(U) = C_b(V) · C^{n-1}X(b) · C_b(V†) · C^{n-1}X(b) · C^{n-1}(V), V = √U.

// stmt is one standard gate call without modifiers.
type stmt struct {
	name   string
	args   []string
	qubits []string
}

func (s stmt) String() string {
	var b strings.Builder
	b.WriteString(s.name)
	if len(s.args) > 0 {
		b.WriteString("(" + strings.Join(s.args, ", ") + ")")
	}
	if len(s.qubits) > 0 {
		b.WriteString(" " + strings.Join(s.qubits, ", "))
	}
	return b.String()
}

func fnum(f float64) string { return strconv.FormatFloat(f, 'g', -1, 64) }

func scaleAngle(r float64, a string) string {
	return "(" + fnum(r) + ")*(" + strings.TrimSpace(a) + ")"
}

// controlledForm describes the standard gates that are themselves a
// controlled gate: name -> (base gate, number of leading control qubits).
var controlledForm = map[string]struct {
	base string
	n    int
}{
	"cx": {"x", 1}, "cnot": {"x", 1}, "ccx": {"x", 2}, "toffoli": {"x", 2},
	"cy": {"y", 1}, "cz": {"z", 1}, "ch": {"h", 1},
	"crx": {"rx", 1}, "cry": {"ry", 1}, "crz": {"rz", 1},
	"cp": {"p", 1}, "cu1": {"p", 1}, "cphase": {"p", 1},
	"cswap": {"swap", 1}, "fredkin": {"swap", 1},
	"cu3": {"u", 1},
}

// exactBody rewrites a gate that has no direct controlled form into gates
// that do, with the same matrix (global phase included).
func exactBody(s stmt) ([]stmt, bool) {
	q := s.qubits
	switch s.name {
	case "u", "u3", "U":
		if len(s.args) != 3 || len(q) != 1 {
			return nil, false
		}
		th, ph, la := s.args[0], s.args[1], s.args[2]
		// U(θ,φ,λ) = e^{i(φ+λ)/2} · RZ(φ) · RY(θ) · RZ(λ)
		return []stmt{
			{"rz", []string{la}, q},
			{"ry", []string{th}, q},
			{"rz", []string{ph}, q},
			{"gphase", []string{"((" + ph + ")+(" + la + "))/2"}, nil},
		}, true
	case "u2":
		if len(s.args) != 2 || len(q) != 1 {
			return nil, false
		}
		return exactBody(stmt{"u", []string{"pi/2", s.args[0], s.args[1]}, q})
	case "sx":
		return []stmt{{"h", nil, q}, {"s", nil, q}, {"h", nil, q}}, true // SX = H·S·H
	case "sxdg":
		return []stmt{{"h", nil, q}, {"sdg", nil, q}, {"h", nil, q}}, true
	case "id", "i":
		return nil, true
	}
	return nil, false
}

// powerOf returns gate^r as standard calls. ok=false: no exact form here.
func powerOf(s stmt, r float64) ([]stmt, bool) {
	if r == 1 {
		return []stmt{s}, true
	}
	if r == 0 {
		return nil, true
	}
	if r == math.Trunc(r) {
		g := s
		if r < 0 {
			n, a, ok := inverseOf(s.name, s.args)
			if !ok {
				return nil, false
			}
			g = stmt{n, a, s.qubits}
			r = -r
		}
		if r > 64 {
			return nil, false
		}
		out := make([]stmt, 0, int(r))
		for k := 0; k < int(r); k++ {
			out = append(out, g)
		}
		return out, true
	}
	q := s.qubits
	switch s.name {
	case "rx", "ry", "rz", "p", "u1", "phase", "rxx", "ryy", "rzz", "rzx", "gphase":
		if len(s.args) != 1 {
			return nil, false
		}
		return []stmt{{s.name, []string{scaleAngle(r, s.args[0])}, q}}, true
	case "z":
		return []stmt{{"p", []string{scaleAngle(r, "pi")}, q}}, true
	case "s":
		return []stmt{{"p", []string{scaleAngle(r, "pi/2")}, q}}, true
	case "sdg":
		return []stmt{{"p", []string{scaleAngle(r, "-pi/2")}, q}}, true
	case "t":
		return []stmt{{"p", []string{scaleAngle(r, "pi/4")}, q}}, true
	case "tdg":
		return []stmt{{"p", []string{scaleAngle(r, "-pi/4")}, q}}, true
	case "x": // X = H·Z·H
		return []stmt{{"h", nil, q}, {"p", []string{scaleAngle(r, "pi")}, q}, {"h", nil, q}}, true
	case "sx": // SX = H·S·H
		return []stmt{{"h", nil, q}, {"p", []string{scaleAngle(r, "pi/2")}, q}, {"h", nil, q}}, true
	case "sxdg":
		return []stmt{{"h", nil, q}, {"p", []string{scaleAngle(r, "-pi/2")}, q}, {"h", nil, q}}, true
	case "y": // Y = S·X·S†
		return []stmt{{"sdg", nil, q}, {"h", nil, q}, {"p", []string{scaleAngle(r, "pi")}, q}, {"h", nil, q}, {"s", nil, q}}, true
	case "h": // H = RY(π/4)·Z·RY(−π/4)
		return []stmt{{"ry", []string{"-pi/4"}, q}, {"p", []string{scaleAngle(r, "pi")}, q}, {"ry", []string{"pi/4"}, q}}, true
	case "id", "i":
		return nil, true
	}
	// A controlled gate: diag(I, U)^r = diag(I, U^r).
	if cf, ok := controlledForm[s.name]; ok && len(q) > cf.n {
		inner, ok := powerOf(stmt{cf.base, s.args, q[cf.n:]}, r)
		if !ok {
			return nil, false
		}
		return controlAll(inner, q[:cf.n])
	}
	return nil, false
}

// controlAll puts positive controls on every statement of a sequence.
func controlAll(body []stmt, ctrls []string) ([]stmt, bool) {
	var out []stmt
	for _, s := range body {
		c, ok := controlOne(s, ctrls, 0)
		if !ok {
			return nil, false
		}
		out = append(out, c...)
	}
	return out, true
}

// controlOne returns ctrl(len(ctrls)) @ s as standard calls.
func controlOne(s stmt, ctrls []string, depth int) ([]stmt, bool) {
	if depth > 12 {
		return nil, false
	}
	if len(ctrls) == 0 {
		return []stmt{s}, true
	}
	// Absorb a gate that is already controlled: ctrl @ cx == ctrl(2) @ x.
	if cf, ok := controlledForm[s.name]; ok && len(s.qubits) > cf.n {
		merged := append(append([]string(nil), ctrls...), s.qubits[:cf.n]...)
		return controlOne(stmt{cf.base, s.args, s.qubits[cf.n:]}, merged, depth+1)
	}
	nc := len(ctrls)
	if name, args, ok := controlledName(s.name, s.args, nc); ok {
		ops := append(append([]string(nil), ctrls...), s.qubits...)
		if s.name == "gphase" {
			ops = append([]string(nil), ctrls...)
		}
		return []stmt{{name, args, ops}}, true
	}
	if body, ok := exactBody(s); ok {
		var out []stmt
		for _, b := range body {
			c, ok := controlOne(b, ctrls, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, c...)
		}
		return out, true
	}
	if nc < 2 {
		return nil, false
	}
	// Barenco lemma 7.1 with V = √U.
	a, b := ctrls[:nc-1], ctrls[nc-1:]
	v, ok1 := powerOf(s, 0.5)
	vd, ok2 := powerOf(s, -0.5)
	if !ok1 || !ok2 {
		return nil, false
	}
	var out []stmt
	steps := []struct {
		body  []stmt
		ctrls []string
	}{
		{v, b},
		{[]stmt{{"x", nil, b}}, a},
		{vd, b},
		{[]stmt{{"x", nil, b}}, a},
		{v, a},
	}
	for _, st := range steps {
		for _, g := range st.body {
			c, ok := controlOne(g, st.ctrls, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, c...)
		}
	}
	return out, true
}

// lowerStandardModified rewrites inv / pow / ctrl / negctrl on a standard
// gate into plain standard gate calls.
func lowerStandardModified(name string, args, qubits []string, mods modifiers, ctrlQubits []string) ([]string, error) {
	base := stmt{canonicalGate(name), args, qubits}
	r := mods.pow
	if mods.inverse {
		r = -r
	}
	body, ok := powerOf(base, r)
	if !ok {
		if r == math.Trunc(r) {
			return nil, fmt.Errorf("inv @ %s is not supported", name)
		}
		return nil, fmt.Errorf("pow(%s) @ %s has no exact lowering", fnum(mods.pow), name)
	}
	if len(ctrlQubits) > 0 {
		body, ok = controlAll(body, ctrlQubits)
		if !ok {
			return nil, fmt.Errorf("ctrl @ %s with %d control(s) is not supported", name, len(ctrlQubits))
		}
	}

	// negctrl: flip those controls before and after.
	var flips []string
	idx := 0
	for _, c := range mods.controls {
		for k := 0; k < c.n; k++ {
			if c.neg {
				flips = append(flips, "x "+ctrlQubits[idx])
			}
			idx++
		}
	}
	out := append([]string(nil), flips...)
	for _, s := range body {
		out = append(out, s.String())
	}
	return append(out, flips...), nil
}
