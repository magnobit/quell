// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"fmt"
	"strconv"
	"strings"
)

// measureMap reads an OpenQASM 2/3 program's measurements as qubit ->
// classical bit pairs (registers laid out in declaration order) and the
// classical width results are keyed by: max(qubits, highest bit + 1). With
// no measure statement every qubit is reported into the bit of its index,
// which is what a provider that measures everything returns.
func measureMap(src string) ([]ionqMeasure, int, error) {
	base, size, csize := map[string]int{}, map[string]int{}, map[string]int{}
	cbase := map[string]int{}
	total, ctotal := 0, 0
	var meas []ionqMeasure
	add := func(qreg string, qi int, creg string, ci int) error {
		q, ok := base[qreg]
		c, ok2 := cbase[creg]
		if !ok || !ok2 || qi >= size[qreg] || ci >= csize[creg] {
			return fmt.Errorf("measure %s[%d] -> %s[%d] is not declared", qreg, qi, creg, ci)
		}
		meas = append(meas, ionqMeasure{Qubit: q + qi, Cbit: c + ci})
		return nil
	}
	for n, raw := range strings.Split(src, "\n") {
		line := strings.TrimSpace(raw)
		if i := strings.Index(line, "//"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		if m := qasmDeclRe.FindStringSubmatch(line); m != nil {
			k := 1
			if m[3] != "" {
				k, _ = strconv.Atoi(m[3])
			}
			if m[1] == "qubit" {
				base[m[4]], size[m[4]] = total, k
				total += k
			} else {
				cbase[m[4]], csize[m[4]] = ctotal, k
				ctotal += k
			}
			continue
		}
		if m := qasmRegRe.FindStringSubmatch(line); m != nil {
			k, _ := strconv.Atoi(m[3])
			if m[1] == "qreg" {
				base[m[2]], size[m[2]] = total, k
				total += k
			} else {
				cbase[m[2]], csize[m[2]] = ctotal, k
				ctotal += k
			}
			continue
		}
		if strings.Contains(line, "measure") {
			if err := ionqMeasureLine(line, base, size, csize, add); err != nil {
				return nil, 0, fmt.Errorf("line %d: %w", n+1, err)
			}
		}
	}
	if len(meas) == 0 {
		for q := 0; q < total; q++ {
			meas = append(meas, ionqMeasure{Qubit: q, Cbit: q})
		}
	}
	width := max(total, 1)
	for _, m := range meas {
		width = max(width, m.Cbit+1)
	}
	return meas, width, nil
}

// classicalKey turns one shot, given as the value of each measured qubit,
// into the result key: classical bit 0 rightmost, unmeasured bits 0.
func classicalKey(value func(qubit int) (bool, bool), meas []ionqMeasure, width int) (string, error) {
	bits := []byte(strings.Repeat("0", width))
	for _, m := range meas {
		v, ok := value(m.Qubit)
		if !ok {
			return "", fmt.Errorf("qubit %d was not measured by the provider", m.Qubit)
		}
		if v {
			bits[width-1-m.Cbit] = '1'
		}
	}
	return string(bits), nil
}

// measuresMidCircuit reports whether an OpenQASM program measures
// mid-circuit: a gate or reset on a qubit after it was measured, a qubit
// measured twice, a classical bit written twice, or any reset. Providers
// that report each qubit's final measurement (Braket, IonQ) cannot key such
// a circuit's results correctly, so they refuse it instead of returning
// counts that do not match the circuit.
func measuresMidCircuit(src string) (bool, error) {
	base, size, cbase, csize := map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}
	total, ctotal := 0, 0
	measured, written := map[int]bool{}, map[int]bool{}
	dynamic := false
	add := func(qreg string, qi int, creg string, ci int) error {
		q, ok := base[qreg]
		c, ok2 := cbase[creg]
		if !ok || !ok2 || qi >= size[qreg] || ci >= csize[creg] {
			return fmt.Errorf("measure %s[%d] -> %s[%d] is not declared", qreg, qi, creg, ci)
		}
		if measured[q+qi] || written[c+ci] {
			dynamic = true
		}
		measured[q+qi], written[c+ci] = true, true
		return nil
	}
	touch := func(arg string) {
		arg = strings.TrimSpace(arg)
		if m := qasmArgRe.FindStringSubmatch(arg); m != nil {
			i, _ := strconv.Atoi(m[2])
			if b, ok := base[m[1]]; ok && measured[b+i] {
				dynamic = true
			}
			return
		}
		if b, ok := base[arg]; ok { // whole register
			for i := 0; i < size[arg]; i++ {
				if measured[b+i] {
					dynamic = true
				}
			}
		}
	}
	for n, raw := range strings.Split(src, "\n") {
		line := strings.TrimSpace(raw)
		if i := strings.Index(line, "//"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		if m := qasmDeclRe.FindStringSubmatch(line); m != nil {
			k := 1
			if m[3] != "" {
				k, _ = strconv.Atoi(m[3])
			}
			if m[1] == "qubit" {
				base[m[4]], size[m[4]] = total, k
				total += k
			} else {
				cbase[m[4]], csize[m[4]] = ctotal, k
				ctotal += k
			}
			continue
		}
		if m := qasmRegRe.FindStringSubmatch(line); m != nil {
			k, _ := strconv.Atoi(m[3])
			if m[1] == "qreg" {
				base[m[2]], size[m[2]] = total, k
				total += k
			} else {
				cbase[m[2]], csize[m[2]] = ctotal, k
				ctotal += k
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "reset"):
			dynamic = true
		case strings.Contains(line, "measure"):
			if err := ionqMeasureLine(line, base, size, csize, add); err != nil {
				return false, fmt.Errorf("line %d: %w", n+1, err)
			}
		case strings.HasPrefix(line, "barrier"):
		default:
			if m := qasmOpRe.FindStringSubmatch(line); m != nil && m[1] != "gate" {
				for _, a := range splitTopLevel(m[4]) {
					touch(a)
				}
			}
		}
	}
	return dynamic, nil
}
