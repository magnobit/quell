// Copyright 2026 Magnobit, Inc. All rights reserved.

package qasmimport

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// maxCondBits bounds the decision tree a condition expands into.
const maxCondBits = 8

// condExpr is an OpenQASM classical condition over classical bits, such as
// c[0], !c[1], c[0] && !c[1], c2 == 2 or c != 1. Quell's IF tests one bit,
// so emitTree lowers any condition exactly into nested single-bit IFs.
type condExpr struct {
	root condNode
	vars []int // global classical bits the condition reads, ascending
}

type condNode interface {
	eval(bits map[int]int) int
}

type condBit struct{ idx int }
type condReg struct{ bits []int } // bit i of the value is bits[i]
type condNum struct{ v int }
type condUnary struct {
	op string
	x  condNode
}
type condBinary struct {
	op   string
	l, r condNode
}

func (n condBit) eval(b map[int]int) int { return b[n.idx] }
func (n condReg) eval(b map[int]int) int {
	v := 0
	for i, g := range n.bits {
		v |= b[g] << i
	}
	return v
}
func (n condNum) eval(map[int]int) int { return n.v }
func (n condUnary) eval(b map[int]int) int {
	x := n.x.eval(b)
	if n.op == "!" {
		return boolInt(x == 0)
	}
	return ^x
}
func (n condBinary) eval(b map[int]int) int {
	l, r := n.l.eval(b), n.r.eval(b)
	switch n.op {
	case "&&":
		return boolInt(l != 0 && r != 0)
	case "||":
		return boolInt(l != 0 || r != 0)
	case "==":
		return boolInt(l == r)
	case "!=":
		return boolInt(l != r)
	case "<":
		return boolInt(l < r)
	case "<=":
		return boolInt(l <= r)
	case ">":
		return boolInt(l > r)
	case ">=":
		return boolInt(l >= r)
	case "&":
		return l & r
	case "|":
		return l | r
	case "^":
		return l ^ r
	}
	return 0
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

type condParser struct {
	toks            []string
	pos             int
	cregs, cregBase map[string]int
	seen            map[int]bool
}

// parseCondition parses an OpenQASM 2/3 if-condition. cregs and cregBase give
// each classical register's size and first global bit.
func parseCondition(src string, cregs, cregBase map[string]int) (*condExpr, error) {
	toks, err := condTokens(src)
	if err != nil {
		return nil, err
	}
	p := &condParser{toks: toks, cregs: cregs, cregBase: cregBase, seen: map[int]bool{}}
	root, err := p.or()
	if err != nil {
		return nil, err
	}
	if p.pos != len(p.toks) {
		return nil, fmt.Errorf("unexpected %q in condition", p.toks[p.pos])
	}
	c := &condExpr{root: root}
	for g := range p.seen {
		c.vars = append(c.vars, g)
	}
	sort.Ints(c.vars)
	if len(c.vars) == 0 {
		return nil, fmt.Errorf("condition reads no classical bit")
	}
	if len(c.vars) > maxCondBits {
		return nil, fmt.Errorf("condition reads %d classical bits; at most %d are supported", len(c.vars), maxCondBits)
	}
	return c, nil
}

func condTokens(s string) ([]string, error) {
	var out []string
	for i := 0; i < len(s); {
		ch := rune(s[i])
		switch {
		case unicode.IsSpace(ch):
			i++
		case unicode.IsLetter(ch) || ch == '_':
			j := i
			for j < len(s) && (unicode.IsLetter(rune(s[j])) || unicode.IsDigit(rune(s[j])) || s[j] == '_') {
				j++
			}
			out = append(out, s[i:j])
			i = j
		case unicode.IsDigit(ch):
			j := i
			for j < len(s) && (unicode.IsDigit(rune(s[j])) || s[j] == 'x' || s[j] == 'b' || s[j] == '_' ||
				(s[j] >= 'a' && s[j] <= 'f') || (s[j] >= 'A' && s[j] <= 'F')) {
				j++
			}
			out = append(out, s[i:j])
			i = j
		default:
			two := ""
			if i+1 < len(s) {
				two = s[i : i+2]
			}
			switch two {
			case "&&", "||", "==", "!=", "<=", ">=":
				out = append(out, two)
				i += 2
				continue
			}
			if strings.ContainsRune("()[]!~<>&|^", ch) {
				out = append(out, string(ch))
				i++
				continue
			}
			return nil, fmt.Errorf("unsupported character %q in condition", ch)
		}
	}
	return out, nil
}

func (p *condParser) peek() string {
	if p.pos < len(p.toks) {
		return p.toks[p.pos]
	}
	return ""
}

func (p *condParser) binary(next func() (condNode, error), ops ...string) (condNode, error) {
	l, err := next()
	if err != nil {
		return nil, err
	}
	for {
		op := p.peek()
		match := false
		for _, o := range ops {
			match = match || op == o
		}
		if !match {
			return l, nil
		}
		p.pos++
		r, err := next()
		if err != nil {
			return nil, err
		}
		l = condBinary{op, l, r}
	}
}

func (p *condParser) or() (condNode, error)  { return p.binary(p.and, "||") }
func (p *condParser) and() (condNode, error) { return p.binary(p.bitOr, "&&") }
func (p *condParser) bitOr() (condNode, error) {
	return p.binary(p.bitXor, "|")
}
func (p *condParser) bitXor() (condNode, error) { return p.binary(p.bitAnd, "^") }
func (p *condParser) bitAnd() (condNode, error) { return p.binary(p.equality, "&") }
func (p *condParser) equality() (condNode, error) {
	return p.binary(p.relation, "==", "!=")
}
func (p *condParser) relation() (condNode, error) {
	return p.binary(p.unary, "<", "<=", ">", ">=")
}

func (p *condParser) unary() (condNode, error) {
	switch p.peek() {
	case "!", "~":
		op := p.peek()
		p.pos++
		x, err := p.unary()
		if err != nil {
			return nil, err
		}
		return condUnary{op, x}, nil
	}
	return p.atom()
}

func (p *condParser) atom() (condNode, error) {
	t := p.peek()
	if t == "" {
		return nil, fmt.Errorf("condition ends early")
	}
	p.pos++
	switch {
	case t == "(":
		n, err := p.or()
		if err != nil {
			return nil, err
		}
		if p.peek() != ")" {
			return nil, fmt.Errorf("missing ) in condition")
		}
		p.pos++
		return n, nil
	case t == "true":
		return condNum{1}, nil
	case t == "false":
		return condNum{0}, nil
	case unicode.IsDigit(rune(t[0])):
		v, err := strconv.ParseInt(strings.ReplaceAll(t, "_", ""), 0, 64)
		if err != nil || v < 0 || v > 1<<30 {
			return nil, fmt.Errorf("unsupported number %q in condition", t)
		}
		return condNum{int(v)}, nil
	}
	size, ok := p.cregs[t]
	if !ok {
		return nil, fmt.Errorf("unknown classical register %q in condition", t)
	}
	base := p.cregBase[t]
	if p.peek() == "[" {
		if p.pos+2 >= len(p.toks) || p.toks[p.pos+2] != "]" {
			return nil, fmt.Errorf("unsupported index on %s in condition", t)
		}
		k, err := strconv.Atoi(p.toks[p.pos+1])
		if err != nil || k < 0 || k >= size {
			return nil, fmt.Errorf("bad index %s[%s] in condition", t, p.toks[p.pos+1])
		}
		p.pos += 3
		p.seen[base+k] = true
		return condBit{base + k}, nil
	}
	bits := make([]int, size)
	for k := range bits {
		bits[k] = base + k
		p.seen[base+k] = true
	}
	if size == 1 {
		return condBit{base}, nil
	}
	return condReg{bits}, nil
}

// negate returns the condition that holds exactly when c does not.
func (c *condExpr) negate() *condExpr {
	return &condExpr{root: condUnary{"!", c.root}, vars: c.vars}
}

// singleBit reports whether c is exactly one bit test c[k]==v.
func (c *condExpr) singleBit() (bit, eq int, ok bool) {
	if len(c.vars) != 1 {
		return 0, 0, false
	}
	k := c.vars[0]
	t0, t1 := c.root.eval(map[int]int{k: 0}) != 0, c.root.eval(map[int]int{k: 1}) != 0
	switch {
	case t1 && !t0:
		return k, 1, true
	case t0 && !t1:
		return k, 0, true
	}
	return 0, 0, false
}

// constant reports whether c has the same value for every assignment of the
// unassigned variables.
func (c *condExpr) constant(assign map[int]int, free []int) (value, ok bool) {
	first := true
	for m := 0; m < 1<<len(free); m++ {
		for i, g := range free {
			assign[g] = (m >> i) & 1
		}
		v := c.root.eval(assign) != 0
		if first {
			value, first = v, false
		} else if v != value {
			for _, g := range free {
				delete(assign, g)
			}
			return false, false
		}
	}
	for _, g := range free {
		delete(assign, g)
	}
	return value, true
}

// emitTree writes body under nested single-bit IFs so it runs exactly when c
// holds. Branches where c is false emit nothing.
func (c *condExpr) emitTree(b *strings.Builder, body []string) {
	c.emit(b, body, map[int]int{}, 0, "")
}

func (c *condExpr) emit(b *strings.Builder, body []string, assign map[int]int, next int, indent string) {
	if v, ok := c.constant(assign, c.vars[next:]); ok {
		if v {
			for _, line := range body {
				b.WriteString(indent + line + "\n")
			}
		}
		return
	}
	g := c.vars[next]
	for _, v := range []int{1, 0} {
		assign[g] = v
		var inner strings.Builder
		c.emit(&inner, body, assign, next+1, indent+"  ")
		delete(assign, g)
		if inner.Len() == 0 {
			continue
		}
		fmt.Fprintf(b, "%sIF c[%d]==%d {\n%s%s}\n", indent, g, v, inner.String(), indent)
	}
}

// matchCondHead splits "if (cond) rest" or "while (cond) rest" with balanced
// parentheses, so a condition such as (a || b) && c is kept whole. It returns
// nil when line does not start with keyword followed by "(", and otherwise
// the same shape as a regexp submatch: [line, cond, rest].
func matchCondHead(keyword, line string) []string {
	if len(line) < len(keyword) || !strings.EqualFold(line[:len(keyword)], keyword) {
		return nil
	}
	rest := strings.TrimLeft(line[len(keyword):], " \t")
	if !strings.HasPrefix(rest, "(") {
		return nil
	}
	depth := 0
	for i, r := range rest {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return []string{line, strings.TrimSpace(rest[1:i]), strings.TrimSpace(rest[i+1:])}
			}
		}
	}
	return nil
}

// qasm3Arm is one arm of an OpenQASM 3 switch: case v1, v2 { ... } or
// default { ... }.
type qasm3Arm struct {
	values []int
	def    bool
	body   []string
}

// collectBlock returns the text between the "{" that starts rest and its
// matching "}", reading following lines as needed, and the index of the
// line holding the closing brace.
func collectBlock(rest string, lines []string, start int) (string, int, bool) {
	var b strings.Builder
	depth, opened := 0, false
	text, idx := rest, start
	for {
		for k, r := range text {
			switch r {
			case '{':
				depth++
				if !opened {
					opened = true
					continue
				}
			case '}':
				depth--
				if opened && depth == 0 {
					if tail := strings.TrimSpace(text[k+1:]); tail != "" {
						return "", idx, false // trailing text after the block
					}
					return b.String(), idx, true
				}
			}
			if opened {
				b.WriteRune(r)
			}
		}
		if !opened && strings.TrimSpace(text) != "" {
			return "", idx, false
		}
		b.WriteByte('\n')
		idx++
		if idx >= len(lines) {
			return "", idx, false
		}
		text = lines[idx]
		if ci := strings.Index(text, "//"); ci >= 0 {
			text = text[:ci]
		}
	}
}

// parseQASM3SwitchArms parses the inside of an OpenQASM 3 switch block. It
// returns ok=false when the block is not in brace-arm form, so the caller
// can try the older "0: ..." form.
func parseQASM3SwitchArms(inner string) ([]qasm3Arm, bool, error) {
	s := strings.TrimSpace(inner)
	if !strings.HasPrefix(strings.ToLower(s), "case") && !strings.HasPrefix(strings.ToLower(s), "default") {
		return nil, false, nil
	}
	var arms []qasm3Arm
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimSpace(s) {
		open := strings.Index(s, "{")
		if open < 0 {
			return nil, true, fmt.Errorf("switch arm without a body: %q", s)
		}
		head := strings.TrimSpace(s[:open])
		depth, end := 0, -1
		for k := open; k < len(s) && end < 0; k++ {
			switch s[k] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					end = k
				}
			}
		}
		if end < 0 {
			return nil, true, fmt.Errorf("unclosed switch arm")
		}
		body := strings.TrimSpace(s[open+1 : end])
		s = s[end+1:]
		arm := qasm3Arm{}
		lower := strings.ToLower(head)
		switch {
		case lower == "default":
			arm.def = true
		case strings.HasPrefix(lower, "case"):
			for _, f := range strings.Split(strings.TrimSpace(head[4:]), ",") {
				v, err := strconv.ParseInt(strings.ReplaceAll(strings.TrimSpace(f), "_", ""), 0, 64)
				if err != nil || v < 0 {
					return nil, true, fmt.Errorf("unsupported case value %q", strings.TrimSpace(f))
				}
				arm.values = append(arm.values, int(v))
			}
		default:
			return nil, true, fmt.Errorf("unsupported switch arm %q", head)
		}
		if strings.Contains(body, "{") {
			return nil, true, fmt.Errorf("nested blocks inside a switch arm are not supported")
		}
		for _, st := range strings.Split(body, ";") {
			if st = strings.TrimSpace(st); st != "" {
				arm.body = append(arm.body, st)
			}
		}
		arms = append(arms, arm)
	}
	return arms, true, nil
}

// switchConditions turns switch arms into one if-condition per arm over the
// discriminant expression; the default arm holds when no case matches.
func switchConditions(disc string, arms []qasm3Arm) []string {
	var cases []string
	for _, a := range arms {
		for _, v := range a.values {
			cases = append(cases, fmt.Sprintf("(%s) == %d", disc, v))
		}
	}
	out := make([]string, len(arms))
	for i, a := range arms {
		if a.def {
			if len(cases) == 0 {
				out[i] = ""
			} else {
				out[i] = "!(" + strings.Join(cases, " || ") + ")"
			}
			continue
		}
		var mine []string
		for _, v := range a.values {
			mine = append(mine, fmt.Sprintf("(%s) == %d", disc, v))
		}
		out[i] = strings.Join(mine, " || ")
	}
	return out
}
