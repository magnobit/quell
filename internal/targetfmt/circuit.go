// Copyright 2026 Magnobit, Inc. All rights reserved.

// Package targetfmt turns one OpenQASM circuit into the text or JSON each
// provider accepts. Azure Quantum calls it today. A direct Quantinuum,
// Rigetti, or Pasqal connection uses the same functions.
package targetfmt

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Gate is one operation in a provider-neutral circuit. Angles are radians.
type Gate struct {
	Name   string
	Qubits []int
	Angle  float64
	// Cbit is the classical bit a "measure" entry writes. "measure" and
	// "reset" appear in Gates only for a Dynamic circuit.
	Cbit int
}

// Circuit is the gate list shared by every provider emitter.
type Circuit struct {
	Qubits int
	Gates  []Gate
	// Measures says which classical bit each measured qubit lands in, in
	// source order. Every measurement is terminal (ParseOpenQASM rejects a
	// gate on a measured qubit). Empty means the source measured nothing:
	// emitters then measure every qubit into the bit of the same index.
	Measures []Measure
	// Clbits is the classical register width the result is keyed by.
	Clbits int
	// Dynamic is set when the source measures mid-circuit (a gate or reset
	// on a measured qubit, a qubit measured twice, a classical bit written
	// twice) or resets a qubit. Gates then holds every operation in source
	// order, measure and reset included, and Measures is empty; only
	// emitters for hardware with mid-circuit measurement accept it.
	Dynamic bool
}

// RequireStatic refuses a Dynamic circuit for a provider that measures
// once, at the end.
func (c *Circuit) RequireStatic(provider string) error {
	if c.Dynamic {
		return fmt.Errorf("%s measures every qubit once, at the end: mid-circuit measurement and reset cannot be translated", provider)
	}
	return nil
}

// Measure is one terminal measurement: qubit Qubit into classical bit Cbit.
type Measure struct{ Qubit, Cbit int }

// Measurements returns c.Measures, or c[i] = q[i] for every qubit when the
// source had no measure statement.
func (c *Circuit) Measurements() []Measure {
	if len(c.Measures) > 0 {
		return c.Measures
	}
	out := make([]Measure, c.Qubits)
	for q := range out {
		out[q] = Measure{Qubit: q, Cbit: q}
	}
	return out
}

// Width is the number of classical bits to declare: at least one per qubit,
// and enough for every measurement destination.
func (c *Circuit) Width() int {
	return max(c.Qubits, c.Clbits, 1)
}

var (
	declRe = regexp.MustCompile(`^(qubit|bit)\s*(\[\s*(\d+)\s*\])?\s+([A-Za-z_]\w*)\s*;$`)
	regRe  = regexp.MustCompile(`^(qreg|creg)\s+([A-Za-z_]\w*)\s*\[\s*(\d+)\s*\]\s*;$`)
	opRe   = regexp.MustCompile(`^([A-Za-z_]\w*)\s*(\((.*)\))?\s+(.+);$`)
	argRe  = regexp.MustCompile(`^([A-Za-z_]\w*)\s*\[\s*(\d+)\s*\]$`)

	measBit3Re = regexp.MustCompile(`^([A-Za-z_]\w*)\s*\[\s*(\d+)\s*\]\s*=\s*measure\s+([A-Za-z_]\w*)\s*\[\s*(\d+)\s*\]\s*;$`)
	measAll3Re = regexp.MustCompile(`^([A-Za-z_]\w*)\s*=\s*measure\s+([A-Za-z_]\w*)\s*;$`)
	measBit2Re = regexp.MustCompile(`^measure\s+([A-Za-z_]\w*)\s*\[\s*(\d+)\s*\]\s*->\s*([A-Za-z_]\w*)\s*\[\s*(\d+)\s*\]\s*;$`)
	resetRe    = regexp.MustCompile(`^reset\s+([A-Za-z_]\w*)\s*(?:\[\s*(\d+)\s*\])?\s*;$`)
	measAll2Re = regexp.MustCompile(`^measure\s+([A-Za-z_]\w*)\s*->\s*([A-Za-z_]\w*)\s*;$`)
)

// ParseOpenQASM reads an OpenQASM 2 or 3 circuit. Measurements are recorded
// as qubit -> classical bit pairs (classical registers laid out in
// declaration order). A circuit whose measurements are all terminal keeps
// them in Measures; one that measures mid-circuit or resets is marked
// Dynamic and keeps every operation in order (see Circuit.Dynamic).
// Control flow and unknown gates are rejected.
func ParseOpenQASM(src string) (*Circuit, error) {
	src = strings.ReplaceAll(src, ";", ";\n")
	base := map[string]int{}
	size := map[string]int{}
	cbase := map[string]int{}
	csize := map[string]int{}
	total, ctotal := 0, 0
	c := &Circuit{}
	measured := map[int]bool{}
	written := map[int]bool{}
	var ops []Gate // every operation in order, measure and reset included
	addMeasure := func(qreg string, qi int, creg string, ci int) error {
		qb, ok := base[qreg]
		if !ok || qi >= size[qreg] {
			return fmt.Errorf("measure: qubit %s[%d] is not declared", qreg, qi)
		}
		cb, ok := cbase[creg]
		if !ok || ci >= csize[creg] {
			return fmt.Errorf("measure: classical bit %s[%d] is not declared", creg, ci)
		}
		q := qb + qi
		if measured[q] || written[cb+ci] {
			c.Dynamic = true
		}
		measured[q], written[cb+ci] = true, true
		if q+1 > c.Qubits {
			c.Qubits = q + 1
		}
		c.Measures = append(c.Measures, Measure{Qubit: q, Cbit: cb + ci})
		ops = append(ops, Gate{Name: "measure", Qubits: []int{q}, Cbit: cb + ci})
		c.Clbits = max(c.Clbits, cb+ci+1)
		return nil
	}
	measureWhole := func(qreg, creg string) error {
		if size[qreg] != csize[creg] {
			return fmt.Errorf("measure %s -> %s: register sizes differ", qreg, creg)
		}
		for i := 0; i < size[qreg]; i++ {
			if err := addMeasure(qreg, i, creg, i); err != nil {
				return err
			}
		}
		return nil
	}
	use := func(q int) {
		if q+1 > c.Qubits {
			c.Qubits = q + 1
		}
	}
	resolve := func(token string) (int, error) {
		m := argRe.FindStringSubmatch(strings.TrimSpace(token))
		if m == nil {
			return 0, fmt.Errorf("qubit %q is not a register index", token)
		}
		idx, _ := strconv.Atoi(m[2])
		origin := base[m[1]]
		if n, known := size[m[1]]; known && idx >= n {
			return 0, fmt.Errorf("qubit %s is outside register %s[%d]", token, m[1], n)
		}
		return origin + idx, nil
	}

	for n, raw := range strings.Split(src, "\n") {
		line := strings.TrimSpace(raw)
		if i := strings.Index(line, "//"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		if line == "" || strings.HasPrefix(line, "OPENQASM") || strings.HasPrefix(line, "include") {
			continue
		}
		if m := declRe.FindStringSubmatch(line); m != nil {
			nSize := 1
			if m[3] != "" {
				nSize, _ = strconv.Atoi(m[3])
			}
			if m[1] == "qubit" {
				base[m[4]], size[m[4]] = total, nSize
				total += nSize
				if total > c.Qubits {
					c.Qubits = total
				}
			} else {
				cbase[m[4]], csize[m[4]] = ctotal, nSize
				ctotal += nSize
			}
			continue
		}
		if m := regRe.FindStringSubmatch(line); m != nil {
			nSize, _ := strconv.Atoi(m[3])
			if m[1] == "qreg" {
				base[m[2]], size[m[2]] = total, nSize
				total += nSize
				if total > c.Qubits {
					c.Qubits = total
				}
			} else {
				cbase[m[2]], csize[m[2]] = ctotal, nSize
				ctotal += nSize
			}
			continue
		}
		if strings.HasPrefix(line, "barrier") {
			continue
		}
		if strings.Contains(line, "measure") {
			var err error
			if m := measBit3Re.FindStringSubmatch(line); m != nil {
				ci, _ := strconv.Atoi(m[2])
				qi, _ := strconv.Atoi(m[4])
				err = addMeasure(m[3], qi, m[1], ci)
			} else if m := measAll3Re.FindStringSubmatch(line); m != nil {
				err = measureWhole(m[2], m[1])
			} else if m := measBit2Re.FindStringSubmatch(line); m != nil {
				qi, _ := strconv.Atoi(m[2])
				ci, _ := strconv.Atoi(m[4])
				err = addMeasure(m[1], qi, m[3], ci)
			} else if m := measAll2Re.FindStringSubmatch(line); m != nil {
				err = measureWhole(m[1], m[2])
			} else {
				err = fmt.Errorf("measure statement %q is not supported", line)
			}
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", n+1, err)
			}
			continue
		}
		if m := resetRe.FindStringSubmatch(line); m != nil {
			var qs []int
			if m[2] != "" {
				q, err := resolve(m[1] + "[" + m[2] + "]")
				if err != nil {
					return nil, fmt.Errorf("line %d: %w", n+1, err)
				}
				qs = []int{q}
			} else if sz, ok := size[m[1]]; ok {
				for i := 0; i < sz; i++ {
					qs = append(qs, base[m[1]]+i)
				}
			} else {
				return nil, fmt.Errorf("line %d: unknown qubit register %s", n+1, m[1])
			}
			for _, q := range qs {
				use(q)
				ops = append(ops, Gate{Name: "reset", Qubits: []int{q}})
			}
			c.Dynamic = true
			continue
		}
		if strings.HasPrefix(line, "reset") || strings.HasPrefix(line, "if") || strings.HasPrefix(line, "for") {
			return nil, fmt.Errorf("line %d: %q cannot be translated", n+1, line)
		}
		m := opRe.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("line %d: %q is not supported", n+1, line)
		}
		name := strings.ToLower(m[1])
		var angle float64
		hasAngle := false
		if m[2] != "" {
			parts := splitComma(m[3])
			if len(parts) != 1 {
				return nil, fmt.Errorf("line %d: gate %s has %d angles; only one is translated", n+1, name, len(parts))
			}
			v, err := evalAngle(parts[0])
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", n+1, err)
			}
			angle, hasAngle = v, true
		}
		var qs []int
		for _, tok := range splitComma(m[4]) {
			q, err := resolve(tok)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", n+1, err)
			}
			if measured[q] {
				c.Dynamic = true
			}
			use(q)
			qs = append(qs, q)
		}
		g, err := normalize(name, hasAngle, angle, qs)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n+1, err)
		}
		if g.Name != "" {
			c.Gates = append(c.Gates, g)
			ops = append(ops, g)
		}
	}
	if c.Dynamic {
		c.Gates, c.Measures = ops, nil
	}
	if c.Qubits < 1 {
		c.Qubits = 1
	}
	return c, nil
}

func normalize(name string, hasAngle bool, angle float64, qs []int) (Gate, error) {
	one := func(n string) (Gate, error) {
		if len(qs) != 1 || hasAngle {
			return Gate{}, fmt.Errorf("%s needs one qubit", n)
		}
		return Gate{Name: n, Qubits: qs}, nil
	}
	rot := func(n string) (Gate, error) {
		if len(qs) != 1 || !hasAngle {
			return Gate{}, fmt.Errorf("%s needs one qubit and one angle", n)
		}
		return Gate{Name: n, Qubits: qs, Angle: angle}, nil
	}
	switch name {
	case "id", "i":
		return Gate{}, nil
	case "h", "x", "y", "z", "s", "t", "sdg", "tdg", "sx", "sxdg":
		return one(name)
	case "rx", "ry", "rz":
		return rot(name)
	case "p", "phase", "u1":
		return rot("rz")
	case "cx", "cnot":
		if len(qs) != 2 || hasAngle {
			return Gate{}, fmt.Errorf("cx needs a control and a target")
		}
		return Gate{Name: "cx", Qubits: qs}, nil
	case "cz":
		if len(qs) != 2 || hasAngle {
			return Gate{}, fmt.Errorf("cz needs two qubits")
		}
		return Gate{Name: "cz", Qubits: qs}, nil
	case "swap":
		if len(qs) != 2 || hasAngle {
			return Gate{}, fmt.Errorf("swap needs two qubits")
		}
		return Gate{Name: "swap", Qubits: qs}, nil
	default:
		return Gate{}, fmt.Errorf("gate %q is not translated", name)
	}
}

func splitComma(s string) []string {
	var parts []string
	depth, start := 0, 0
	for i, r := range s {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	return append(parts, strings.TrimSpace(s[start:]))
}

func evalAngle(s string) (float64, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), " ", "")
	s = strings.ReplaceAll(s, "π", "pi")
	s = strings.ReplaceAll(s, "pi", fmt.Sprintf("(%g)", math.Pi))
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		return v, nil
	}
	// number(op)number after pi substitution, one operator.
	for _, op := range []string{"*", "/"} {
		if i := strings.Index(s, op); i > 0 {
			left, right := s[:i], s[i+1:]
			a, err1 := parseParen(left)
			b, err2 := parseParen(right)
			if err1 != nil || err2 != nil {
				return 0, fmt.Errorf("angle %q is not a number or a pi expression", s)
			}
			if op == "*" {
				return a * b, nil
			}
			if b == 0 {
				return 0, fmt.Errorf("division by zero in angle")
			}
			return a / b, nil
		}
	}
	if strings.HasPrefix(s, "-") {
		v, err := parseParen(s[1:])
		if err != nil {
			return 0, err
		}
		return -v, nil
	}
	return parseParen(s)
}

func parseParen(s string) (float64, error) {
	s = strings.Trim(s, "()")
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("angle %q is not a number or a pi expression", s)
	}
	return v, nil
}
