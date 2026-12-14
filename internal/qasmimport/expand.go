// Copyright 2026 Magnobit, Inc. All rights reserved.

package qasmimport

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/magnobit/quell/internal/angleexpr"
)

// matchGateCall parses "name(args) targets;" with nested parentheses in args,
// e.g. "rx((pi/2)/2) q[0];". It returns the same shape the old regexp did:
// [full, name, args, targets], or nil when the line is not a gate call.
func matchGateCall(line string) []string {
	s := strings.TrimSpace(line)
	s = strings.TrimSpace(strings.TrimSuffix(s, ";"))
	i := 0
	for i < len(s) && (isIdentByte(s[i], i == 0)) {
		i++
	}
	if i == 0 {
		return nil
	}
	name := s[:i]
	rest := s[i:]
	args := ""
	if trimmed := strings.TrimLeft(rest, " \t"); strings.HasPrefix(trimmed, "(") {
		rest = trimmed
		depth := 0
		end := -1
		for j := 0; j < len(rest); j++ {
			switch rest[j] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					end = j
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			return nil
		}
		args = strings.TrimSpace(rest[1:end])
		rest = rest[end+1:]
	}
	// gphase(θ) is the one standard gate with no qubit operands.
	if strings.EqualFold(name, "gphase") && strings.TrimSpace(rest) == "" {
		return []string{line, name, args, ""}
	}
	if rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
		return nil
	}
	targets := strings.TrimSpace(rest)
	if targets == "" {
		return nil
	}
	return []string{line, name, args, targets}
}

func isIdentByte(c byte, first bool) bool {
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' {
		return true
	}
	return !first && c >= '0' && c <= '9'
}

var bareIdentRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// angleText normalizes an OpenQASM angle expression to a single Quell token
// and reports whether Quell can represent it: any arithmetic (+ - * /,
// parentheses) over numbers, pi, tau and input parameter names.
func angleText(a string) (string, bool) {
	a = strings.Join(strings.Fields(a), "")
	a = strings.ReplaceAll(a, "π", "PI")
	a = strings.ReplaceAll(a, "τ", "TAU")
	a = piWordRe.ReplaceAllStringFunc(a, strings.ToUpper)
	if a == "" {
		return "", false
	}
	if _, ok := angleexpr.Eval(a); ok {
		return a, true
	}
	for strings.HasPrefix(a, "(") && strings.HasSuffix(a, ")") && balancedOuter(a) {
		a = a[1 : len(a)-1]
	}
	if bareIdentRe.MatchString(a) {
		return a, true
	}
	// Expression over input parameters, e.g. theta/2 — Quell binds it later.
	if names, ok := angleexpr.Idents(a); ok && len(names) > 0 {
		return a, true
	}
	return a, false
}

var piWordRe = regexp.MustCompile(`(?i)\b(pi|tau)\b`)

func balancedOuter(s string) bool {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i != len(s)-1 {
				return false
			}
		}
	}
	return depth == 0
}

// customGate is an OpenQASM `gate name(params) qubits { body }` definition.
type customGate struct {
	params []string
	qubits []string
	body   []string // statements without trailing ';'
}

var gateHeaderRe = regexp.MustCompile(`(?is)^gate\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:\(([^)]*)\))?\s*([^{]*)$`)

// expandCustomGates removes `gate` definitions from the source and inlines
// every call to them, recursively, so the rest of the importer only sees
// standard gates. It returns the new lines plus, for each line, the 1-based
// source line it came from (for warnings).
func expandCustomGates(src string) ([]string, []int, []string) {
	var warnings []string
	rawLines := strings.Split(src, "\n")
	defs := map[string]customGate{}

	// Pass 1: lift definitions out, keeping line numbers stable.
	type srcLine struct {
		text string
		num  int
	}
	var kept []srcLine
	for i := 0; i < len(rawLines); i++ {
		t := strings.TrimSpace(rawLines[i])
		if !gateDefRe.MatchString(t) {
			kept = append(kept, srcLine{rawLines[i], i + 1})
			continue
		}
		// Gather text until the matching closing brace.
		var buf strings.Builder
		depth, opened, j := 0, false, i
		for ; j < len(rawLines); j++ {
			l := rawLines[j]
			buf.WriteString(l)
			buf.WriteByte('\n')
			for _, r := range l {
				if r == '{' {
					depth++
					opened = true
				} else if r == '}' {
					depth--
				}
			}
			if opened && depth <= 0 {
				break
			}
		}
		text := buf.String()
		open := strings.Index(text, "{")
		closeIdx := strings.LastIndex(text, "}")
		if open < 0 || closeIdx < open {
			warnings = append(warnings, fmt.Sprintf("line %d: unclosed gate definition", i+1))
			kept = append(kept, srcLine{"// unclosed gate", i + 1})
			i = j
			continue
		}
		hm := gateHeaderRe.FindStringSubmatch(strings.TrimSpace(text[:open]))
		if hm == nil {
			warnings = append(warnings, fmt.Sprintf("line %d: cannot parse gate definition header", i+1))
			i = j
			continue
		}
		g := customGate{}
		for _, p := range strings.Split(hm[2], ",") {
			if p = strings.TrimSpace(p); p != "" {
				g.params = append(g.params, p)
			}
		}
		for _, q := range strings.Split(hm[3], ",") {
			if q = strings.TrimSpace(q); q != "" {
				g.qubits = append(g.qubits, q)
			}
		}
		for _, st := range strings.Split(text[open+1:closeIdx], ";") {
			if st = strings.TrimSpace(st); st != "" {
				g.body = append(g.body, st)
			}
		}
		defs[strings.ToLower(hm[1])] = g
		i = j
	}

	// Pass 2: inline custom-gate calls and lower gate modifiers.
	var lines []string
	var origin []int
	emit := func(s string, num int) {
		lines = append(lines, s)
		origin = append(origin, num)
	}
	fail := func(stmt string, num int, msg string) {
		warnings = append(warnings, fmt.Sprintf("line %d: %s", num, msg))
		emit("// unsupported: "+stmt, num)
	}
	var expand func(stmt string, num, depth int)
	expand = func(stmt string, num, depth int) {
		if depth > 32 {
			fail(stmt, num, "gate expansion nests deeper than 32 levels")
			return
		}
		mods, base, hasMods := splitModifiers(stmt)
		m := matchGateCall(base)
		if m == nil {
			if hasMods {
				fail(stmt, num, "cannot parse modified gate call")
				return
			}
			emit(stmt, num)
			return
		}
		name := strings.ToLower(m[1])
		var args []string
		if strings.TrimSpace(m[2]) != "" {
			args = splitArgs(m[2])
		}
		var targets []string
		if strings.TrimSpace(m[3]) != "" {
			targets = splitArgs(m[3])
		}

		if !hasMods {
			if name == "gphase" {
				return // global phase of an uncontrolled operation is unobservable
			}
			g, ok := defs[name]
			if !ok {
				emit(stmt, num)
				return
			}
			body, err := instantiate(g, m[1], args, targets)
			if err != nil {
				fail(stmt, num, err.Error())
				return
			}
			for _, st := range body {
				expand(st, num, depth+1)
			}
			return
		}

		// Modified call: split off the control qubits first.
		nc := 0
		for _, c := range mods.controls {
			nc += c.n
		}
		if len(targets) <= nc && name != "gphase" {
			fail(stmt, num, "modified gate has no target qubits after its controls")
			return
		}
		if len(targets) < nc {
			fail(stmt, num, "fewer qubits than controls")
			return
		}
		ctrlQubits, gateQubits := targets[:nc], targets[nc:]

		// Custom gate under modifiers: push the modifiers onto every body
		// statement (reversed and inverted for inv, repeated for pow).
		if g, ok := defs[name]; ok {
			body, err := instantiate(g, m[1], args, gateQubits)
			if err != nil {
				fail(stmt, num, err.Error())
				return
			}
			if mods.pow != math.Trunc(mods.pow) {
				fail(stmt, num, "fractional pow on a custom gate has no exact lowering")
				return
			}
			inv := mods.inverse != (mods.pow < 0)
			reps := int(mods.pow)
			if reps < 0 {
				reps = -reps
			}
			if inv {
				for i, j := 0, len(body)-1; i < j; i, j = i+1, j-1 {
					body[i], body[j] = body[j], body[i]
				}
			}
			for r := 0; r < reps; r++ {
				for _, st := range body {
					expand(withModifiers(st, mods.controls, inv, ctrlQubits), num, depth+1)
				}
			}
			return
		}

		out, err := lowerStandardModified(name, args, gateQubits, mods, ctrlQubits)
		if err != nil {
			fail(stmt, num, err.Error())
			return
		}
		for _, st := range out {
			expand(st, num, depth+1)
		}
	}
	for _, l := range kept {
		t := strings.TrimSpace(l.text)
		if t == "" {
			continue
		}
		expand(t, l.num, 0)
	}
	return lines, origin, warnings
}

// instantiate substitutes a custom gate's formal parameters and qubits in
// its body. Only arguments, qubit operands and modifier arguments are
// rewritten, never gate names.
func instantiate(g customGate, name string, args, targets []string) ([]string, error) {
	if len(args) != len(g.params) || len(targets) != len(g.qubits) {
		return nil, fmt.Errorf("gate %s called with %d params / %d qubits, defined with %d / %d",
			name, len(args), len(targets), len(g.params), len(g.qubits))
	}
	sub := map[string]string{}
	for k, p := range g.params {
		sub[p] = "(" + strings.TrimSpace(args[k]) + ")"
	}
	for k, q := range g.qubits {
		sub[q] = strings.TrimSpace(targets[k])
	}
	out := make([]string, 0, len(g.body))
	for _, st := range g.body {
		prefix, base, _ := splitModifierText(st)
		bm := matchGateCall(base)
		if bm == nil {
			return nil, fmt.Errorf("gate %s: cannot parse body statement %q", name, st)
		}
		call := bm[1]
		if bm[2] != "" {
			call += "(" + substIdents(bm[2], sub) + ")"
		}
		call += " " + substIdents(bm[3], sub)
		out = append(out, substIdents(prefix, sub)+call)
	}
	return out, nil
}

type control struct {
	neg bool
	n   int
}

type modifiers struct {
	controls []control // outermost first; consumes the leading qubits in order
	inverse  bool      // odd number of inv @
	pow      float64   // product of pow(k); 1 when absent
}

var modRe = regexp.MustCompile(`^\s*(inv|ctrl|negctrl|pow)\s*(?:\(\s*([^)]*)\s*\))?\s*@\s*`)

// splitModifierText separates "ctrl @ inv @ " from the gate call.
func splitModifierText(stmt string) (prefix, base string, has bool) {
	s := strings.TrimSpace(stmt)
	i := 0
	for {
		loc := modRe.FindStringIndex(s[i:])
		if loc == nil {
			break
		}
		i += loc[1]
		has = true
	}
	return s[:i], s[i:], has
}

// splitModifiers parses the modifier chain of an OpenQASM 3 gate call.
// A malformed chain (non-integer pow, bad ctrl count) reports has=true with
// a base that matchGateCall rejects, so the caller fails closed.
func splitModifiers(stmt string) (modifiers, string, bool) {
	mods := modifiers{pow: 1}
	prefix, base, has := splitModifierText(stmt)
	if !has {
		return mods, base, false
	}
	for rest := prefix; ; {
		m := modRe.FindStringSubmatch(rest)
		if m == nil {
			break
		}
		rest = rest[len(m[0]):]
		arg := strings.TrimSpace(m[2])
		switch strings.ToLower(m[1]) {
		case "inv":
			mods.inverse = !mods.inverse
		case "ctrl", "negctrl":
			n := 1
			if arg != "" {
				v, err := strconv.Atoi(arg)
				if err != nil || v < 1 {
					return mods, "", true
				}
				n = v
			}
			mods.controls = append(mods.controls, control{neg: strings.EqualFold(m[1], "negctrl"), n: n})
		case "pow":
			f, ok := angleexpr.Eval(strings.Join(strings.Fields(arg), ""))
			if !ok || f > 64 || f < -64 {
				return mods, "", true
			}
			mods.pow *= f
		}
	}
	return mods, base, true
}

// withModifiers re-attaches control and inverse modifiers to one body
// statement of a custom gate, prepending the control qubits.
func withModifiers(st string, controls []control, inv bool, ctrlQubits []string) string {
	var b strings.Builder
	for _, c := range controls {
		if c.neg {
			b.WriteString("negctrl")
		} else {
			b.WriteString("ctrl")
		}
		if c.n != 1 {
			fmt.Fprintf(&b, "(%d)", c.n)
		}
		b.WriteString(" @ ")
	}
	if inv {
		b.WriteString("inv @ ")
	}
	if len(ctrlQubits) == 0 {
		return b.String() + st
	}
	// Prepend control qubits to the statement's operands.
	prefix, base, _ := splitModifierText(st)
	bm := matchGateCall(base)
	if bm == nil {
		return b.String() + st
	}
	call := bm[1]
	if bm[2] != "" {
		call += "(" + bm[2] + ")"
	}
	call += " " + strings.Join(ctrlQubits, ", ")
	if strings.TrimSpace(bm[3]) != "" {
		call += ", " + bm[3]
	}
	return b.String() + prefix + call
}

func neg(a string) string { return "-(" + strings.TrimSpace(a) + ")" }

// inverseOf returns the inverse of one standard gate as a gate call.
func inverseOf(name string, args []string) (string, []string, bool) {
	switch name {
	case "h", "x", "y", "z", "cx", "cnot", "cy", "cz", "ch", "swap", "ccx", "toffoli", "cswap", "fredkin", "ecr", "id", "i":
		return name, args, true
	case "s":
		return "sdg", nil, true
	case "sdg":
		return "s", nil, true
	case "t":
		return "tdg", nil, true
	case "tdg":
		return "t", nil, true
	case "sx":
		return "sxdg", nil, true
	case "sxdg":
		return "sx", nil, true
	case "rx", "ry", "rz", "p", "u1", "phase", "crx", "cry", "crz", "cp", "cu1", "cphase", "rxx", "ryy", "rzz", "rzx", "gphase":
		if len(args) != 1 {
			return "", nil, false
		}
		return name, []string{neg(args[0])}, true
	case "u", "u3", "U":
		if len(args) != 3 {
			return "", nil, false
		}
		return name, []string{neg(args[0]), neg(args[2]), neg(args[1])}, true
	case "u2":
		if len(args) != 2 {
			return "", nil, false
		}
		return "u", []string{"-pi/2", neg(args[1]), neg(args[0])}, true
	}
	return "", nil, false
}

// controlledName maps a gate with nc extra positive controls to a standard
// gate. Phase-type gates are rewritten to cp / p.
func controlledName(name string, args []string, nc int) (string, []string, bool) {
	if nc == 0 {
		return name, args, true
	}
	switch name {
	case "gphase":
		// Controlled global phase is a phase on the control(s).
		if nc == 1 {
			return "p", args, true
		}
		if nc == 2 {
			return "cp", args, true
		}
	case "x":
		switch nc {
		case 1:
			return "cx", nil, true
		case 2:
			return "ccx", nil, true
		}
	case "cx", "cnot":
		if nc == 1 {
			return "ccx", nil, true
		}
	case "y":
		if nc == 1 {
			return "cy", nil, true
		}
	case "z":
		if nc == 1 {
			return "cz", nil, true
		}
	case "h":
		if nc == 1 {
			return "ch", nil, true
		}
	case "swap":
		if nc == 1 {
			return "cswap", nil, true
		}
	case "rx", "ry", "rz":
		if nc == 1 {
			return "c" + name, args, true
		}
	case "p", "u1", "phase":
		if nc == 1 {
			return "cp", args, true
		}
	case "s":
		if nc == 1 {
			return "cp", []string{"pi/2"}, true
		}
	case "sdg":
		if nc == 1 {
			return "cp", []string{"-pi/2"}, true
		}
	case "t":
		if nc == 1 {
			return "cp", []string{"pi/4"}, true
		}
	case "tdg":
		if nc == 1 {
			return "cp", []string{"-pi/4"}, true
		}
	}
	return "", nil, false
}

var identTokRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

func substIdents(s string, sub map[string]string) string {
	return identTokRe.ReplaceAllStringFunc(s, func(tok string) string {
		if v, ok := sub[tok]; ok {
			return v
		}
		return tok
	})
}

// braketAliases maps the gate names Amazon Braket uses in its OpenQASM 3
// export onto the OpenQASM standard-library names the importer lowers.
// Each pair is the same matrix (Braket's xx/yy/zz are exp(-i*theta/2*PP),
// the same as rxx/ryy/rzz).
var braketAliases = map[string]string{
	"si":          "sdg",
	"ti":          "tdg",
	"v":           "sx",
	"vi":          "sxdg",
	"phaseshift":  "p",
	"cphaseshift": "cp",
	"ccnot":       "ccx",
	"xx":          "rxx",
	"yy":          "ryy",
	"zz":          "rzz",
}

// canonicalGate is applied only after custom gates are resolved, so a
// user-defined gate named "v" still wins over the alias.
func canonicalGate(g string) string {
	if c, ok := braketAliases[g]; ok {
		return c
	}
	return g
}
