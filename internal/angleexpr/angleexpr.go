// Copyright 2026 Magnobit, Inc. All rights reserved.

// Package angleexpr evaluates constant angle expressions shared by the Quell
// parser and the OpenQASM / framework importers.
package angleexpr

import (
	"math"
	"strconv"
	"strings"
)

// Eval evaluates a constant angle expression written as one token
// (no spaces): numbers, PI / TAU (any case), unary + and -, binary + - * /,
// and parentheses. Identifiers other than PI and TAU are rejected, so a
// symbolic PARAM name still falls through to the symbolic path. Examples:
// "PI/2/2", "(PI/2)/2", "0.5*PI/2", "-PI/4+0.1", "1e-3".
func Eval(tok string) (float64, bool) {
	return EvalVars(tok, nil)
}

// EvalVars is Eval with named parameters. lookup resolves an identifier
// other than PI or TAU; a nil lookup, or one that reports false, rejects it.
func EvalVars(tok string, lookup func(name string) (float64, bool)) (float64, bool) {
	p := angleParser{s: tok, lookup: lookup}
	v, ok := p.expr()
	if !ok || p.i != len(p.s) || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

type angleParser struct {
	s      string
	i      int
	depth  int
	lookup func(string) (float64, bool)
}

// Idents reports the parameter names used by a symbolic angle expression
// such as "theta/2" or "-(gamma*0.5)+PI". ok is false when tok is not a
// well-formed expression. A constant expression returns no names and ok.
func Idents(tok string) (names []string, ok bool) {
	seen := map[string]bool{}
	_, ok = EvalVars(tok, func(name string) (float64, bool) {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
		// Any finite non-integer value works: only the syntax matters here.
		return 0.7310585786300049, true
	})
	if !ok {
		return nil, false
	}
	return names, true
}

func (p *angleParser) peek() byte {
	if p.i < len(p.s) {
		return p.s[p.i]
	}
	return 0
}

func (p *angleParser) expr() (float64, bool) {
	v, ok := p.term()
	if !ok {
		return 0, false
	}
	for {
		switch p.peek() {
		case '+':
			p.i++
			r, ok := p.term()
			if !ok {
				return 0, false
			}
			v += r
		case '-':
			p.i++
			r, ok := p.term()
			if !ok {
				return 0, false
			}
			v -= r
		default:
			return v, true
		}
	}
}

func (p *angleParser) term() (float64, bool) {
	v, ok := p.unary()
	if !ok {
		return 0, false
	}
	for {
		switch p.peek() {
		case '*':
			p.i++
			r, ok := p.unary()
			if !ok {
				return 0, false
			}
			v *= r
		case '/':
			p.i++
			r, ok := p.unary()
			if !ok || r == 0 {
				return 0, false
			}
			v /= r
			if math.IsInf(v, 0) || math.IsNaN(v) {
				return 0, false
			}
		default:
			return v, true
		}
	}
}

func (p *angleParser) unary() (float64, bool) {
	switch p.peek() {
	case '-':
		p.i++
		v, ok := p.unary()
		return -v, ok
	case '+':
		p.i++
		return p.unary()
	}
	return p.primary()
}

func (p *angleParser) primary() (float64, bool) {
	c := p.peek()
	if c == '(' {
		if p.depth > 32 {
			return 0, false
		}
		p.depth++
		p.i++
		v, ok := p.expr()
		p.depth--
		if !ok || p.peek() != ')' {
			return 0, false
		}
		p.i++
		return v, true
	}
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' {
		start := p.i
		for p.i < len(p.s) {
			r := p.s[p.i]
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
				p.i++
				continue
			}
			break
		}
		name := p.s[start:p.i]
		switch strings.ToUpper(name) {
		case "PI":
			return math.Pi, true
		case "TAU":
			return 2 * math.Pi, true
		}
		if p.lookup != nil {
			return p.lookup(name)
		}
		return 0, false
	}
	start := p.i
	for p.i < len(p.s) {
		r := p.s[p.i]
		if (r >= '0' && r <= '9') || r == '.' {
			p.i++
			continue
		}
		// exponent: 1e-3, 2.5E+2
		if (r == 'e' || r == 'E') && p.i > start {
			j := p.i + 1
			if j < len(p.s) && (p.s[j] == '+' || p.s[j] == '-') {
				j++
			}
			if j < len(p.s) && p.s[j] >= '0' && p.s[j] <= '9' {
				p.i = j
				continue
			}
		}
		break
	}
	if p.i == start {
		return 0, false
	}
	f, err := strconv.ParseFloat(p.s[start:p.i], 64)
	if err != nil {
		return 0, false
	}
	return f, true
}
