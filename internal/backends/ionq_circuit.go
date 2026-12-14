// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ionqGate is one entry in an IonQ ionq.circuit.v1 QIS circuit.
// Rotation is in radians for the QIS gateset (rx, ry, rz), as IonQ's API
// documents and as qiskit-ionq and cirq-ionq send it. Only native gates
// (gpi, gpi2, ms) use turns, and this translation does not emit them.
type ionqGate struct {
	Gate     string   `json:"gate"`
	Target   *int     `json:"target,omitempty"`
	Targets  []int    `json:"targets,omitempty"`
	Control  *int     `json:"control,omitempty"`
	Rotation *float64 `json:"rotation,omitempty"`
	// Cbit is the classical bit a "measure" entry writes. "measure" and
	// "reset" entries come only from flatDynamic and are never sent to IonQ.
	Cbit *int `json:"-"`
}

// ionqMeasure records that classical bit Cbit receives qubit Qubit.
type ionqMeasure struct{ Qubit, Cbit int }

// toIonQQIS turns an OpenQASM 2 or 3 circuit into the JSON gate list IonQ
// accepts. OpenQASM text is not an allowed input type. IonQ measures every
// qubit once, when the job finishes, so measure statements are not sent;
// they are returned as a qubit -> classical bit map that ionqCounts uses to
// report the circuit's own classical register. A gate on a qubit after it
// was measured (mid-circuit measurement) and measuring a qubit twice are
// rejected, since IonQ cannot run them. Gates that cannot be represented in
// the QIS gateset are rejected.
func toIonQQIS(src string, numQubits int) (int, []ionqGate, []ionqMeasure, error) {
	return flatCircuit(src, numQubits, "IonQ")
}

// flatCircuit is toIonQQIS for any provider that, like IonQ, runs a flat
// gate list with every measurement at the end (Google's translation starts
// from it too); provider names it in the errors.
func flatCircuit(src string, numQubits int, provider string) (int, []ionqGate, []ionqMeasure, error) {
	return flatOps(src, numQubits, provider, false)
}

// flatDynamic is flatCircuit for hardware that measures and resets
// mid-circuit (IBM, Google): every measure statement becomes a "measure"
// entry (Target, Cbit) and every reset a "reset" entry, in source order,
// and gates may follow a measurement. The measurement map it returns is
// not needed: the entries carry it.
func flatDynamic(src string, provider string) (int, []ionqGate, error) {
	n, gates, _, err := flatOps(src, 0, provider, true)
	return n, gates, err
}

func flatOps(src string, numQubits int, provider string, dynamic bool) (int, []ionqGate, []ionqMeasure, error) {
	src, err := lowerForHardware(src)
	if err != nil {
		return 0, nil, nil, err
	}
	qubits := numQubits
	if qubits < 1 {
		qubits = 1
	}
	base := map[string]int{}
	size := map[string]int{}
	cbase := map[string]int{}
	csize := map[string]int{}
	total, ctotal := 0, 0
	var gates []ionqGate
	var meas []ionqMeasure
	measured := map[int]bool{}
	addMeasure := func(qreg string, qi int, creg string, ci int) error {
		q, ok := base[qreg]
		if !ok {
			return fmt.Errorf("unknown qubit register %s", qreg)
		}
		c, ok := cbase[creg]
		if !ok {
			return fmt.Errorf("unknown classical register %s", creg)
		}
		if qi >= size[qreg] || ci >= csize[creg] {
			return fmt.Errorf("measure %s[%d] -> %s[%d] is out of range", qreg, qi, creg, ci)
		}
		q += qi
		if dynamic {
			if q >= qubits {
				qubits = q + 1
			}
			qq, cc := q, c+ci
			gates = append(gates, ionqGate{Gate: "measure", Target: &qq, Cbit: &cc})
			meas = append(meas, ionqMeasure{Qubit: q, Cbit: c + ci})
			return nil
		}
		if measured[q] {
			return fmt.Errorf("qubit %d is measured twice; %s measures each qubit once, at the end", q, provider)
		}
		measured[q] = true
		meas = append(meas, ionqMeasure{Qubit: q, Cbit: c + ci})
		return nil
	}

	use := func(q int) error {
		if q < 0 {
			return fmt.Errorf("qubit index %d is negative", q)
		}
		if q >= qubits {
			qubits = q + 1
		}
		return nil
	}
	resolve := func(token string) (int, error) {
		token = strings.TrimSpace(token)
		m := qasmArgRe.FindStringSubmatch(token)
		if m == nil {
			return 0, fmt.Errorf("qubit %q is not a register index", token)
		}
		idx := 0
		fmt.Sscanf(m[2], "%d", &idx)
		origin, ok := base[m[1]]
		if !ok {
			origin = 0
		}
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
		if m := qasmDeclRe.FindStringSubmatch(line); m != nil {
			nSize := 1
			if m[3] != "" {
				fmt.Sscanf(m[3], "%d", &nSize)
			}
			if m[1] == "qubit" {
				base[m[4]], size[m[4]] = total, nSize
				total += nSize
				if total > qubits {
					qubits = total
				}
			} else {
				cbase[m[4]], csize[m[4]] = ctotal, nSize
				ctotal += nSize
			}
			continue
		}
		if m := qasmRegRe.FindStringSubmatch(line); m != nil {
			nSize := 0
			fmt.Sscanf(m[3], "%d", &nSize)
			if m[1] == "qreg" {
				base[m[2]], size[m[2]] = total, nSize
				total += nSize
				if total > qubits {
					qubits = total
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
			if err := ionqMeasureLine(line, base, size, csize, addMeasure); err != nil {
				return 0, nil, nil, fmt.Errorf("line %d: %w", n+1, err)
			}
			continue
		}
		if f := strings.Fields(strings.ReplaceAll(line, "(", " ")); len(f) > 0 && (f[0] == "if" || f[0] == "for" || f[0] == "while") {
			return 0, nil, nil, fmt.Errorf("line %d: classical control flow (%s) is not supported for %s", n+1, f[0], provider)
		}
		if strings.HasPrefix(line, "reset") {
			if !dynamic {
				return 0, nil, nil, fmt.Errorf("line %d: reset is not supported for %s", n+1, provider)
			}
			arg := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "reset"), ";"))
			var targets []int
			if sz, whole := size[arg]; whole {
				for i := 0; i < sz; i++ {
					targets = append(targets, base[arg]+i)
				}
			} else {
				q, err := resolve(arg)
				if err != nil {
					return 0, nil, nil, fmt.Errorf("line %d: reset: %w", n+1, err)
				}
				targets = []int{q}
			}
			for _, q := range targets {
				if err := use(q); err != nil {
					return 0, nil, nil, fmt.Errorf("line %d: %w", n+1, err)
				}
				qq := q
				gates = append(gates, ionqGate{Gate: "reset", Target: &qq})
			}
			continue
		}
		m := qasmOpRe.FindStringSubmatch(line)
		if m == nil {
			return 0, nil, nil, fmt.Errorf("line %d: %q is not supported for %s", n+1, line, provider)
		}
		name := strings.ToLower(m[1])
		var params []float64
		if m[2] != "" {
			for _, p := range splitTopLevel(m[3]) {
				v, err := evalAngle(p)
				if err != nil {
					return 0, nil, nil, fmt.Errorf("line %d: angle %q: %w", n+1, p, err)
				}
				params = append(params, v)
			}
		}
		var qs []int
		for _, tok := range splitTopLevel(m[4]) {
			q, err := resolve(tok)
			if err != nil {
				return 0, nil, nil, fmt.Errorf("line %d: %w", n+1, err)
			}
			if err := use(q); err != nil {
				return 0, nil, nil, fmt.Errorf("line %d: %w", n+1, err)
			}
			if measured[q] && !dynamic {
				return 0, nil, nil, fmt.Errorf("line %d: qubit %d is used after it was measured; %s does not run mid-circuit measurement", n+1, q, provider)
			}
			qs = append(qs, q)
		}
		translated, err := ionqTranslate(name, params, qs)
		if err != nil && provider != "IonQ" {
			err = fmt.Errorf("gate %q has no %s translation", name, provider)
		}
		if err != nil {
			return 0, nil, nil, fmt.Errorf("line %d: %w", n+1, err)
		}
		gates = append(gates, translated...)
	}
	if gates == nil {
		gates = []ionqGate{}
	}
	if len(meas) == 0 {
		// No measure statement: report every qubit, c[i] = q[i].
		for q := 0; q < qubits; q++ {
			meas = append(meas, ionqMeasure{Qubit: q, Cbit: q})
			if dynamic {
				qq, cc := q, q
				gates = append(gates, ionqGate{Gate: "measure", Target: &qq, Cbit: &cc})
			}
		}
	}
	return qubits, gates, meas, nil
}

// ionqMeasureLine reads one OpenQASM 2 or 3 measure statement.
func ionqMeasureLine(line string, base, size, csize map[string]int, add func(string, int, string, int) error) error {
	if m := qasmMeasureBitRe.FindStringSubmatch(line); m != nil { // c[k] = measure q[j];
		ci, _ := strconv.Atoi(m[2])
		qi, _ := strconv.Atoi(m[4])
		return add(m[3], qi, m[1], ci)
	}
	if m := qasmMeasureAllRe.FindStringSubmatch(line); m != nil { // c = measure q;
		return measureWhole(m[2], m[1], size, csize, add)
	}
	if m := qasm2MeasureBitRe.FindStringSubmatch(line); m != nil { // measure q[j] -> c[k];
		qi, _ := strconv.Atoi(m[2])
		ci, _ := strconv.Atoi(m[4])
		return add(m[1], qi, m[3], ci)
	}
	if m := qasm2MeasureAllRe.FindStringSubmatch(line); m != nil { // measure q -> c;
		return measureWhole(m[1], m[2], size, csize, add)
	}
	return fmt.Errorf("measure statement %q is not supported for IonQ", line)
}

func measureWhole(qreg, creg string, size, csize map[string]int, add func(string, int, string, int) error) error {
	n, ok := size[qreg]
	if !ok {
		return fmt.Errorf("unknown qubit register %s", qreg)
	}
	if csize[creg] != n {
		return fmt.Errorf("measure %s -> %s: register sizes differ", qreg, creg)
	}
	for i := 0; i < n; i++ {
		if err := add(qreg, i, creg, i); err != nil {
			return err
		}
	}
	return nil
}

var (
	qasm2MeasureBitRe = regexp.MustCompile(`^measure\s+([A-Za-z_]\w*)\s*\[\s*(\d+)\s*\]\s*->\s*([A-Za-z_]\w*)\s*\[\s*(\d+)\s*\]\s*;$`)
	qasm2MeasureAllRe = regexp.MustCompile(`^measure\s+([A-Za-z_]\w*)\s*->\s*([A-Za-z_]\w*)\s*;$`)
)

func ionqTranslate(name string, params []float64, qs []int) ([]ionqGate, error) {
	one := func(gate string) ([]ionqGate, error) {
		if len(qs) != 1 || len(params) != 0 {
			return nil, fmt.Errorf("%s needs one qubit", gate)
		}
		t := qs[0]
		return []ionqGate{{Gate: gate, Target: &t}}, nil
	}
	rot := func(gate string) ([]ionqGate, error) {
		if len(qs) != 1 || len(params) != 1 {
			return nil, fmt.Errorf("%s needs one qubit and one angle", gate)
		}
		t := qs[0]
		radians := params[0]
		return []ionqGate{{Gate: gate, Target: &t, Rotation: &radians}}, nil
	}
	switch name {
	case "id", "i":
		return nil, nil
	case "h", "x", "y", "z", "s", "t":
		return one(name)
	case "sdg":
		return one("si")
	case "tdg":
		return one("ti")
	case "sx":
		return one("v")
	case "sxdg":
		return one("vi")
	case "rx", "ry", "rz":
		return rot(name)
	case "p", "phase", "u1":
		return rot("rz")
	case "cx", "cnot":
		if len(qs) != 2 || len(params) != 0 {
			return nil, fmt.Errorf("cnot needs a control and a target")
		}
		c, t := qs[0], qs[1]
		return []ionqGate{{Gate: "cnot", Control: &c, Target: &t}}, nil
	case "swap":
		if len(qs) != 2 || len(params) != 0 {
			return nil, fmt.Errorf("swap needs two qubits")
		}
		return []ionqGate{{Gate: "swap", Targets: []int{qs[0], qs[1]}}}, nil
	case "cz":
		if len(qs) != 2 || len(params) != 0 {
			return nil, fmt.Errorf("cz needs a control and a target")
		}
		c, t := qs[0], qs[1]
		return []ionqGate{
			{Gate: "h", Target: &t},
			{Gate: "cnot", Control: &c, Target: &t},
			{Gate: "h", Target: &t},
		}, nil
	default:
		return nil, fmt.Errorf("gate %q is not in the IonQ QIS gateset", name)
	}
}
