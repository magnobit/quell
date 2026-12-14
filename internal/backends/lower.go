// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"fmt"
	"regexp"
	"strings"
)

// hardwareBasis is the gate set every provider translation accepts: IBM's
// ISA rewrite, IonQ QIS, Braket, Quil and Quantinuum OpenQASM 2.
var hardwareBasis = map[string]bool{
	"h": true, "x": true, "y": true, "z": true, "s": true, "sdg": true, "t": true, "tdg": true,
	"sx": true, "sxdg": true, "rx": true, "ry": true, "rz": true, "cx": true, "cz": true, "swap": true, "id": true,
}

// lowerForHardware rewrites the gates Quell's OpenQASM emitter writes (p, U,
// iswap, crx, cry, crz, ccx, cswap and their aliases) into hardwareBasis,
// line by line, leaving declarations, measurements and anything it does not
// recognise for the provider translation to accept or refuse. Every rewrite
// is exact up to a global phase, which no measurement can see because these
// are top-level gates (an IF body is never rewritten: control flow stays
// for the translator to refuse). payload_crosscheck.py checks the result
// against Qiskit.
func lowerForHardware(src string) (string, error) {
	var out []string
	for n, raw := range strings.Split(src, "\n") {
		line := strings.TrimSpace(raw)
		if i := strings.Index(line, "//"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		m := qasmOpRe.FindStringSubmatch(line)
		if m == nil || strings.Contains(line, "measure") || strings.Contains(line, "{") {
			out = append(out, raw)
			continue
		}
		name := strings.ToLower(m[1])
		if hardwareBasis[name] || !lowerable[name] {
			out = append(out, raw)
			continue
		}
		var p []float64
		if m[2] != "" {
			for _, a := range splitTopLevel(m[3]) {
				v, err := evalAngle(a)
				if err != nil {
					return "", fmt.Errorf("line %d: angle %q: %w", n+1, a, err)
				}
				p = append(p, v)
			}
		}
		qs := splitTopLevel(m[4])
		seen := map[string]bool{}
		for _, q := range qs {
			q = strings.Join(strings.Fields(q), "")
			if seen[q] {
				return "", fmt.Errorf("line %d: %s uses qubit %s twice", n+1, name, q)
			}
			seen[q] = true
		}
		lines, err := lowerGate(name, p, qs)
		if err != nil {
			return "", fmt.Errorf("line %d: %w", n+1, err)
		}
		out = append(out, lines...)
	}
	return strings.Join(out, "\n"), nil
}

var lowerable = map[string]bool{
	"p": true, "phase": true, "u1": true, "u": true, "u3": true, "u2": true, "iswap": true,
	"crx": true, "cry": true, "crz": true, "cp": true, "cphase": true, "cu1": true,
	"ccx": true, "toffoli": true, "cswap": true, "fredkin": true, "cy": true, "ch": true,
}

func lowerGate(name string, p []float64, qs []string) ([]string, error) {
	need := func(np, nq int) error {
		if len(p) != np || len(qs) != nq {
			return fmt.Errorf("%s takes %d angle(s) and %d qubit(s)", name, np, nq)
		}
		return nil
	}
	g1 := func(gate string, q string) string { return fmt.Sprintf("%s %s;", gate, q) }
	r := func(gate string, a float64, q string) string {
		return fmt.Sprintf("%s(%s) %s;", gate, formatAngle(a), q)
	}
	cx := func(c, t string) string { return fmt.Sprintf("cx %s, %s;", c, t) }
	switch name {
	case "p", "phase", "u1": // diag(1, e^{iλ}) = e^{iλ/2} RZ(λ)
		if err := need(1, 1); err != nil {
			return nil, err
		}
		return []string{r("rz", p[0], qs[0])}, nil
	case "u", "u3", "u2": // U(θ,φ,λ) = e^{i(φ+λ)/2} RZ(φ) RY(θ) RZ(λ)
		if name == "u2" {
			if err := need(2, 1); err != nil {
				return nil, err
			}
			p = []float64{piOver2, p[0], p[1]}
		} else if err := need(3, 1); err != nil {
			return nil, err
		}
		return []string{r("rz", p[2], qs[0]), r("ry", p[0], qs[0]), r("rz", p[1], qs[0])}, nil
	case "iswap":
		if err := need(0, 2); err != nil {
			return nil, err
		}
		a, b := qs[0], qs[1]
		return []string{g1("s", a), g1("s", b), g1("h", a), cx(a, b), cx(b, a), g1("h", b)}, nil
	case "crz":
		if err := need(1, 2); err != nil {
			return nil, err
		}
		c, t := qs[0], qs[1]
		return []string{r("rz", p[0]/2, t), cx(c, t), r("rz", -p[0]/2, t), cx(c, t)}, nil
	case "cry":
		if err := need(1, 2); err != nil {
			return nil, err
		}
		c, t := qs[0], qs[1]
		return []string{r("ry", p[0]/2, t), cx(c, t), r("ry", -p[0]/2, t), cx(c, t)}, nil
	case "crx": // S†·RY(θ)·S = RX(θ), so apply S, a CRY, then S† on the target
		if err := need(1, 2); err != nil {
			return nil, err
		}
		c, t := qs[0], qs[1]
		return []string{g1("s", t), r("ry", p[0]/2, t), cx(c, t), r("ry", -p[0]/2, t), cx(c, t), g1("sdg", t)}, nil
	case "cp", "cphase", "cu1": // controlled phase: exact, including the relative phase
		if err := need(1, 2); err != nil {
			return nil, err
		}
		c, t := qs[0], qs[1]
		return []string{r("rz", p[0]/2, c), r("rz", p[0]/2, t), cx(c, t), r("rz", -p[0]/2, t), cx(c, t)}, nil
	case "cy":
		if err := need(0, 2); err != nil {
			return nil, err
		}
		return []string{g1("sdg", qs[1]), cx(qs[0], qs[1]), g1("s", qs[1])}, nil
	case "ch":
		if err := need(0, 2); err != nil {
			return nil, err
		}
		t := qs[1]
		return []string{r("ry", piOver4, t), cx(qs[0], t), r("ry", -piOver4, t)}, nil
	case "ccx", "toffoli":
		if err := need(0, 3); err != nil {
			return nil, err
		}
		return toffoli(qs[0], qs[1], qs[2]), nil
	case "cswap", "fredkin":
		if err := need(0, 3); err != nil {
			return nil, err
		}
		c, a, b := qs[0], qs[1], qs[2]
		out := []string{cx(b, a)}
		out = append(out, toffoli(c, a, b)...)
		return append(out, cx(b, a)), nil
	}
	return nil, fmt.Errorf("gate %q has no hardware lowering", name)
}

const (
	piOver2 = 1.5707963267948966
	piOver4 = 0.7853981633974483
)

// toffoli is the standard 6-CNOT, 7-T decomposition (exact, no phase).
func toffoli(a, b, c string) []string {
	cx := func(x, y string) string { return fmt.Sprintf("cx %s, %s;", x, y) }
	g := func(gate, q string) string { return fmt.Sprintf("%s %s;", gate, q) }
	return []string{
		g("h", c), cx(b, c), g("tdg", c), cx(a, c), g("t", c), cx(b, c), g("tdg", c), cx(a, c),
		g("t", b), g("t", c), g("h", c), cx(a, b), g("t", a), g("tdg", b), cx(a, b),
	}
}

// braketNames maps OpenQASM standard gate names to Braket's.
var braketNames = map[string]string{"cx": "cnot", "sdg": "si", "tdg": "ti", "sx": "v", "sxdg": "vi", "id": "i"}

var braketGateRe = regexp.MustCompile(`^(\s*)([A-Za-z_]\w*)\b`)

// toBraketQASM is the OpenQASM 3 Braket receives: the circuit lowered to
// hardwareBasis, with gate names Braket understands (cnot, si, ti, v, vi)
// and no stdgates include, which Braket does not provide.
func toBraketQASM(src string) (string, error) {
	low, err := lowerForHardware(src)
	if err != nil {
		return "", err
	}
	if dyn, err := measuresMidCircuit(low); err != nil {
		return "", err
	} else if dyn {
		return "", fmt.Errorf("Braket reports each qubit's final measurement, so mid-circuit measurement and reset cannot be run with correct results")
	}
	var out []string
	for _, line := range strings.Split(low, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "include") {
			continue
		}
		if m := braketGateRe.FindStringSubmatch(line); m != nil && qasmOpRe.MatchString(t) {
			if b, ok := braketNames[strings.ToLower(m[2])]; ok {
				line = m[1] + b + line[len(m[0]):]
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n"), nil
}
