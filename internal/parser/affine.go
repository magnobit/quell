// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// affine is scale*name + shift (name empty means a constant).
type affine struct {
	name         string
	scale, shift float64
}

// parseAffine reads an angle expression written without spaces, linear in
// at most one parameter: theta, -theta, theta/2, 2*theta, PI/4*theta,
// theta+0.5, 0.5*(theta-PI). Products or quotients of two parameters, and
// division by a parameter, are rejected.
func parseAffine(tok string) (affine, error) {
	p := &affineParser{s: tok}
	v, err := p.sum()
	if err != nil {
		return affine{}, err
	}
	if p.i != len(p.s) {
		return affine{}, fmt.Errorf("unexpected %q in angle %q", p.s[p.i:], tok)
	}
	if math.IsNaN(v.scale) || math.IsInf(v.scale, 0) || math.IsNaN(v.shift) || math.IsInf(v.shift, 0) {
		return affine{}, fmt.Errorf("angle %q is not finite", tok)
	}
	return v, nil
}

type affineParser struct {
	s string
	i int
}

func (p *affineParser) peek() byte {
	if p.i < len(p.s) {
		return p.s[p.i]
	}
	return 0
}

func combine(a, b affine, sign float64) (affine, error) {
	if a.name != "" && b.name != "" && a.name != b.name {
		return affine{}, fmt.Errorf("an angle may use one parameter, got %s and %s", a.name, b.name)
	}
	name := a.name
	if name == "" {
		name = b.name
	}
	return affine{name, a.scale + sign*b.scale, a.shift + sign*b.shift}, nil
}

func (p *affineParser) sum() (affine, error) {
	v, err := p.product()
	if err != nil {
		return v, err
	}
	for p.peek() == '+' || p.peek() == '-' {
		sign := 1.0
		if p.peek() == '-' {
			sign = -1
		}
		p.i++
		w, err := p.product()
		if err != nil {
			return v, err
		}
		if v, err = combine(v, w, sign); err != nil {
			return v, err
		}
	}
	return v, nil
}

func (p *affineParser) product() (affine, error) {
	v, err := p.unary()
	if err != nil {
		return v, err
	}
	for p.peek() == '*' || p.peek() == '/' {
		op := p.peek()
		p.i++
		w, err := p.unary()
		if err != nil {
			return v, err
		}
		switch {
		case op == '/' && w.name != "":
			return v, fmt.Errorf("cannot divide by parameter %s", w.name)
		case op == '/':
			if w.shift == 0 {
				return v, fmt.Errorf("division by zero in angle")
			}
			v = affine{v.name, v.scale / w.shift, v.shift / w.shift}
		case v.name != "" && w.name != "":
			return v, fmt.Errorf("an angle cannot multiply parameters %s and %s", v.name, w.name)
		case w.name != "":
			v = affine{w.name, w.scale * v.shift, w.shift * v.shift}
		default:
			v = affine{v.name, v.scale * w.shift, v.shift * w.shift}
		}
	}
	return v, nil
}

func (p *affineParser) unary() (affine, error) {
	switch p.peek() {
	case '-':
		p.i++
		v, err := p.unary()
		return affine{v.name, -v.scale, -v.shift}, err
	case '+':
		p.i++
		return p.unary()
	case '(':
		p.i++
		v, err := p.sum()
		if err != nil {
			return v, err
		}
		if p.peek() != ')' {
			return v, fmt.Errorf("missing ) in angle")
		}
		p.i++
		return v, nil
	}
	start := p.i
	if c := p.peek(); c == '_' || isLetter(c) {
		for p.i < len(p.s) && (p.s[p.i] == '_' || isLetter(p.s[p.i]) || isDigit(p.s[p.i])) {
			p.i++
		}
		word := p.s[start:p.i]
		switch strings.ToUpper(word) {
		case "PI":
			return affine{shift: math.Pi}, nil
		case "TAU":
			return affine{shift: 2 * math.Pi}, nil
		}
		return affine{name: word, scale: 1}, nil
	}
	for p.i < len(p.s) && (isDigit(p.s[p.i]) || p.s[p.i] == '.' || ((p.s[p.i] == 'e' || p.s[p.i] == 'E') && p.i > start) ||
		((p.s[p.i] == '-' || p.s[p.i] == '+') && p.i > start && (p.s[p.i-1] == 'e' || p.s[p.i-1] == 'E'))) {
		p.i++
	}
	if start == p.i {
		return affine{}, fmt.Errorf("expected a number, PI or a parameter")
	}
	f, err := strconv.ParseFloat(p.s[start:p.i], 64)
	if err != nil {
		return affine{}, fmt.Errorf("bad number %q", p.s[start:p.i])
	}
	return affine{shift: f}, nil
}

func isLetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
func isDigit(c byte) bool  { return c >= '0' && c <= '9' }

// plainArgs reports whether every angle is a bare parameter or constant.
func plainArgs(scale, shift []float64) bool {
	for i := range scale {
		if scale[i] != 1 || shift[i] != 0 {
			return false
		}
	}
	return true
}

var gateAngleHeadRe = regexp.MustCompile(`(?i)^\s*gate\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(([^)]*)\)\s*(.*)$`)

var wordRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// substituteAngles replaces whole-word uses of each angle parameter in a
// gate body with its call argument in parentheses, so theta/2 with
// theta := -0.8 becomes (-0.8)/2 and parses as an angle expression.
func substituteAngles(body, names, args []string) []string {
	repl := map[string]string{}
	for i, n := range names {
		repl[n] = "(" + args[i] + ")"
	}
	out := make([]string, len(body))
	for i, line := range body {
		toks := strings.Fields(line)
		for j := 1; j < len(toks); j++ { // never rewrite the gate keyword itself
			toks[j] = wordRe.ReplaceAllStringFunc(toks[j], func(w string) string {
				if r, ok := repl[w]; ok {
					return r
				}
				return w
			})
		}
		out[i] = strings.Join(toks, " ")
	}
	return out
}
