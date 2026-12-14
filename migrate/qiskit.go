// Copyright 2026 Magnobit, Inc. All rights reserved.

package migrate

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/magnobit/quell/decompose"
	"github.com/magnobit/quell/internal/angleexpr"
)

type gateRule struct {
	pat   *regexp.Regexp
	quell string
}

var qiskitRules = []gateRule{
	// Legacy c_if must precede plain gate rules (same line starts with qc.x(...).c_if)
	{regexp.MustCompile(`qc\.h\((\d+)\)\.c_if\(\s*(?:\w+\[)?(\d+)\]?\s*,\s*(\d+)\s*\)`), "IF c[$2]==$3 H $1"},
	{regexp.MustCompile(`qc\.x\((\d+)\)\.c_if\(\s*(?:\w+\[)?(\d+)\]?\s*,\s*(\d+)\s*\)`), "IF c[$2]==$3 X $1"},
	{regexp.MustCompile(`qc\.y\((\d+)\)\.c_if\(\s*(?:\w+\[)?(\d+)\]?\s*,\s*(\d+)\s*\)`), "IF c[$2]==$3 Y $1"},
	{regexp.MustCompile(`qc\.z\((\d+)\)\.c_if\(\s*(?:\w+\[)?(\d+)\]?\s*,\s*(\d+)\s*\)`), "IF c[$2]==$3 Z $1"},
	{regexp.MustCompile(`qc\.s\((\d+)\)\.c_if\(\s*(?:\w+\[)?(\d+)\]?\s*,\s*(\d+)\s*\)`), "IF c[$2]==$3 S $1"},
	{regexp.MustCompile(`qc\.t\((\d+)\)\.c_if\(\s*(?:\w+\[)?(\d+)\]?\s*,\s*(\d+)\s*\)`), "IF c[$2]==$3 T $1"},
	{regexp.MustCompile(`qc\.cx\((\d+),\s*(\d+)\)\.c_if\(\s*(?:\w+\[)?(\d+)\]?\s*,\s*(\d+)\s*\)`), "IF c[$3]==$4 CNOT $1 $2"},
	{regexp.MustCompile(`qc\.cnot\((\d+),\s*(\d+)\)\.c_if\(\s*(?:\w+\[)?(\d+)\]?\s*,\s*(\d+)\s*\)`), "IF c[$3]==$4 CNOT $1 $2"},
	{regexp.MustCompile(`qc\.cz\((\d+),\s*(\d+)\)\.c_if\(\s*(?:\w+\[)?(\d+)\]?\s*,\s*(\d+)\s*\)`), "IF c[$3]==$4 CZ $1 $2"},
	// Single-qubit gates
	{regexp.MustCompile(`qc\.h\((\d+)\)`), "H $1"},
	{regexp.MustCompile(`qc\.x\((\d+)\)`), "X $1"},
	{regexp.MustCompile(`qc\.y\((\d+)\)`), "Y $1"},
	{regexp.MustCompile(`qc\.z\((\d+)\)`), "Z $1"},
	{regexp.MustCompile(`qc\.s\((\d+)\)`), "S $1"},
	{regexp.MustCompile(`qc\.t\((\d+)\)`), "T $1"},
	{regexp.MustCompile(`qc\.sdg\((\d+)\)`), "SDG $1"},
	{regexp.MustCompile(`qc\.tdg\((\d+)\)`), "TDG $1"},
	{regexp.MustCompile(`qc\.sx\((\d+)\)`), "SX $1"},
	{regexp.MustCompile(`qc\.rx\(([^,)]+),\s*(\d+)\)`), "RX $1 $2"},
	{regexp.MustCompile(`qc\.ry\(([^,)]+),\s*(\d+)\)`), "RY $1 $2"},
	{regexp.MustCompile(`qc\.rz\(([^,)]+),\s*(\d+)\)`), "RZ $1 $2"},
	{regexp.MustCompile(`qc\.p\(([^,)]+),\s*(\d+)\)`), "P $1 $2"},
	{regexp.MustCompile(`qc\.cx\((\d+),\s*(\d+)\)`), "CNOT $1 $2"},
	{regexp.MustCompile(`qc\.cnot\((\d+),\s*(\d+)\)`), "CNOT $1 $2"},
	{regexp.MustCompile(`qc\.cz\((\d+),\s*(\d+)\)`), "CZ $1 $2"},
	{regexp.MustCompile(`qc\.swap\((\d+),\s*(\d+)\)`), "SWAP $1 $2"},
	{regexp.MustCompile(`qc\.iswap\((\d+),\s*(\d+)\)`), "ISWAP $1 $2"},
	{regexp.MustCompile(`qc\.ccx\((\d+),\s*(\d+),\s*(\d+)\)`), "CCX $1 $2 $3"},
	{regexp.MustCompile(`qc\.cswap\((\d+),\s*(\d+),\s*(\d+)\)`), "CSWAP $1 $2 $3"},
	{regexp.MustCompile(`qc\.crz\(([^,)]+),\s*(\d+),\s*(\d+)\)`), "CRZ $1 $2 $3"},
	// qc.cp is handled in tryQiskitDecompose: CP(λ) is not CRZ(λ).
	{regexp.MustCompile(`qc\.barrier\((.*)\)`), "BARRIER"},
	{regexp.MustCompile(`qc\.barrier\(\)`), "BARRIER"},
	{regexp.MustCompile(`qc\.reset\((\d+)\)`), "RESET $1"},
	{regexp.MustCompile(`qc\.id\((\d+)\)`), "BARRIER $1"},
	{regexp.MustCompile(`qc\.measure_all\(\)`), "MEASURE"},
	// qc.measure(q, c) and list/range forms are handled pairwise in
	// tryQiskitDecompose; anything else is reported, not guessed.
	// Amazon Braket Circuit() style (also used when language=braket)
	{regexp.MustCompile(`(?i)circuit\.h\((\d+)\)`), "H $1"},
	{regexp.MustCompile(`(?i)circuit\.x\((\d+)\)`), "X $1"},
	{regexp.MustCompile(`(?i)circuit\.y\((\d+)\)`), "Y $1"},
	{regexp.MustCompile(`(?i)circuit\.z\((\d+)\)`), "Z $1"},
	{regexp.MustCompile(`(?i)circuit\.s\((\d+)\)`), "S $1"},
	{regexp.MustCompile(`(?i)circuit\.t\((\d+)\)`), "T $1"},
	{regexp.MustCompile(`(?i)circuit\.rx\((\d+),\s*([^)]+)\)`), "RX $2 $1"},
	{regexp.MustCompile(`(?i)circuit\.ry\((\d+),\s*([^)]+)\)`), "RY $2 $1"},
	{regexp.MustCompile(`(?i)circuit\.rz\((\d+),\s*([^)]+)\)`), "RZ $2 $1"},
	{regexp.MustCompile(`(?i)circuit\.cnot\((\d+),\s*(\d+)\)`), "CNOT $1 $2"},
	{regexp.MustCompile(`(?i)circuit\.cz\((\d+),\s*(\d+)\)`), "CZ $1 $2"},
	{regexp.MustCompile(`(?i)circuit\.swap\((\d+),\s*(\d+)\)`), "SWAP $1 $2"},
	{regexp.MustCompile(`(?i)circuit\.ccnot\((\d+),\s*(\d+),\s*(\d+)\)`), "CCX $1 $2 $3"},
	{regexp.MustCompile(`(?i)circuit\.measure\((\d+)\)`), "MEASURE $1"},
}

var (
	qcRXX  = regexp.MustCompile(`(?i)qc\.rxx\(\s*([^,]+)\s*,\s*(\d+)\s*,\s*(\d+)\s*\)`)
	qcRYY  = regexp.MustCompile(`(?i)qc\.ryy\(\s*([^,]+)\s*,\s*(\d+)\s*,\s*(\d+)\s*\)`)
	qcRZZ  = regexp.MustCompile(`(?i)qc\.rzz\(\s*([^,]+)\s*,\s*(\d+)\s*,\s*(\d+)\s*\)`)
	qcRZX  = regexp.MustCompile(`(?i)qc\.rzx\(\s*([^,]+)\s*,\s*(\d+)\s*,\s*(\d+)\s*\)`)
	qcECR  = regexp.MustCompile(`(?i)qc\.ecr\(\s*(\d+)\s*,\s*(\d+)\s*\)`)
	qcCY   = regexp.MustCompile(`(?i)qc\.cy\(\s*(\d+)\s*,\s*(\d+)\s*\)`)
	qcCH   = regexp.MustCompile(`(?i)qc\.ch\(\s*(\d+)\s*,\s*(\d+)\s*\)`)
	qcSXDG = regexp.MustCompile(`(?i)qc\.sxdg\(\s*(\d+)\s*\)`)
	qcU3   = regexp.MustCompile(`(?i)qc\.u(?:3)?\(\s*([^,]+)\s*,\s*([^,]+)\s*,\s*([^,]+)\s*,\s*(\d+)\s*\)`)
	qcU2   = regexp.MustCompile(`(?i)qc\.u2\(\s*([^,]+)\s*,\s*([^,]+)\s*,\s*(\d+)\s*\)`)
	qcCP   = regexp.MustCompile(`(?i)qc\.(?:cp|cu1)\(\s*([^,]+?)\s*,\s*(\d+)\s*,\s*(\d+)\s*\)`)
	// qc.measure(qubits, clbits) where each side is an int, a [list] or a
	// range(...): mapped pairwise so results land in the named clbits.
	qcMeasurePair = regexp.MustCompile(`(?i)^qc\.measure\(\s*(\d+|\[[\d\s,]*\]|range\(\s*\d+\s*(?:,\s*\d+\s*)?\))\s*,\s*(\d+|\[[\d\s,]*\]|range\(\s*\d+\s*(?:,\s*\d+\s*)?\))\s*\)\s*$`)
	// Every qubit into the clbit of the same index.
	qcMeasureAll  = regexp.MustCompile(`(?i)^qc\.measure\(\s*(?:range\(\s*qc\.num_qubits\s*\)\s*,\s*range\(\s*qc\.num_(?:qubits|clbits)\s*\)|qc\.qubits\s*,\s*qc\.clbits)\s*\)\s*$`)
	sameMeasureRe = regexp.MustCompile(`^MEASURE (\d+) -> c\[(\d+)\]$`)
	pyRangeRe     = regexp.MustCompile(`^range\(\s*(\d+)\s*(?:,\s*(\d+)\s*)?\)$`)
)

// pyIndexList expands 3, [0, 2] or range(a, b) into index strings.
func pyIndexList(s string) ([]string, bool) {
	s = strings.TrimSpace(s)
	if m := pyRangeRe.FindStringSubmatch(s); m != nil {
		lo, hi := 0, atoiOr(m[1], 0)
		if m[2] != "" {
			lo, hi = atoiOr(m[1], 0), atoiOr(m[2], 0)
		}
		if hi <= lo || hi-lo > 4096 {
			return nil, false
		}
		out := make([]string, 0, hi-lo)
		for i := lo; i < hi; i++ {
			out = append(out, strconv.Itoa(i))
		}
		return out, true
	}
	s = strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			if _, err := strconv.Atoi(f); err != nil {
				return nil, false
			}
			out = append(out, f)
		}
	}
	return out, len(out) > 0
}

// tidyMeasure writes MEASURE q -> c[q] as plain MEASURE q.
func tidyMeasure(s string) string {
	if m := sameMeasureRe.FindStringSubmatch(s); m != nil && m[1] == m[2] {
		return "MEASURE " + m[1]
	}
	return s
}

// pyAngle turns a Python angle expression (np.pi/2, math.pi, pi/4, 0.3,
// theta/2) into one Quell angle token. Names other than pi become PARAMs:
// they come from Parameter(...) declarations or are bound at submit time.
func pyAngle(a string) (string, bool) {
	a = pyPiRe.ReplaceAllString(strings.TrimSpace(a), "PI")
	a = strings.Join(strings.Fields(a), "")
	if _, ok := angleexpr.Idents(a); !ok {
		return "", false
	}
	return a, true
}

var (
	pyPiRe     = regexp.MustCompile(`\b(?:(?:numpy|np|math)\.)?pi\b`)
	pyOpSpace  = regexp.MustCompile(`\s*([*/+])\s*`)
	pyMinusSp  = regexp.MustCompile(`([\w)])\s+-\s+`)
	pyParamDef = regexp.MustCompile(`^(\w+)\s*=\s*(?:qiskit\.circuit\.)?Parameter\(\s*['"][^'"]*['"]\s*\)\s*$`)
)

// normalizePyGateLine rewrites np.pi / math.pi / pi to PI and removes spaces
// around arithmetic so an angle argument stays one Quell token:
// qc.rx(np.pi / 2, 0) → qc.rx(PI/2, 0).
func normalizePyGateLine(line string) string {
	line = pyPiRe.ReplaceAllString(line, "PI")
	line = pyOpSpace.ReplaceAllString(line, "$1")
	return pyMinusSp.ReplaceAllString(line, "$1-")
}

func atoiOr(s string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	return n
}

// tryQiskitDecompose maps one source line to Quell decomposition lines.
func tryQiskitDecompose(line string) (lines []string, ok bool) {
	line = normalizePyGateLine(line)
	appendR := func(r decompose.Result) ([]string, bool) {
		return decompose.FormatAnnotate(r), true
	}
	if m := qcRXX.FindStringSubmatch(line); m != nil {
		return appendR(decompose.RXX(m[1], atoiOr(m[2], 0), atoiOr(m[3], 1)))
	}
	if m := qcRYY.FindStringSubmatch(line); m != nil {
		return appendR(decompose.RYY(m[1], atoiOr(m[2], 0), atoiOr(m[3], 1)))
	}
	if m := qcRZZ.FindStringSubmatch(line); m != nil {
		return appendR(decompose.RZZ(m[1], atoiOr(m[2], 0), atoiOr(m[3], 1)))
	}
	if m := qcRZX.FindStringSubmatch(line); m != nil {
		return appendR(decompose.RZX(m[1], atoiOr(m[2], 0), atoiOr(m[3], 1)))
	}
	if m := qcECR.FindStringSubmatch(line); m != nil {
		return appendR(decompose.ECR(atoiOr(m[1], 0), atoiOr(m[2], 1)))
	}
	if m := qcCY.FindStringSubmatch(line); m != nil {
		return appendR(decompose.CY(atoiOr(m[1], 0), atoiOr(m[2], 1)))
	}
	if m := qcCH.FindStringSubmatch(line); m != nil {
		return appendR(decompose.CH(atoiOr(m[1], 0), atoiOr(m[2], 1)))
	}
	if m := qcSXDG.FindStringSubmatch(line); m != nil {
		return appendR(decompose.SXDG(atoiOr(m[1], 0)))
	}
	if m := qcCP.FindStringSubmatch(line); m != nil {
		// CP(λ) = diag(1,1,1,e^{iλ}) = CRZ(λ) · P(λ/2) on the control.
		lam, ok := pyAngle(m[1])
		if !ok {
			return nil, false // symbolic λ/2 is not expressible: leave unsupported
		}
		return []string{
			"// from qc.cp: CRZ plus P(λ/2) on the control",
			fmt.Sprintf("CRZ %s %s %s", lam, m[2], m[3]),
			fmt.Sprintf("P (%s)/2 %s", lam, m[2]),
		}, true
	}
	if qcMeasureAll.MatchString(line) {
		return []string{"MEASURE"}, true
	}
	if m := qcMeasurePair.FindStringSubmatch(line); m != nil {
		qs, ok1 := pyIndexList(m[1])
		cs, ok2 := pyIndexList(m[2])
		if !ok1 || !ok2 || len(qs) == 0 || len(qs) != len(cs) {
			return nil, false
		}
		out := make([]string, len(qs))
		for i := range qs {
			out[i] = tidyMeasure("MEASURE " + qs[i] + " -> c[" + cs[i] + "]")
		}
		return out, true
	}
	if m := qcU3.FindStringSubmatch(line); m != nil {
		return []string{
			"// from qc.u/u3",
			fmt.Sprintf("U %s %s %s %s", decompose.NormAngle(m[1]), decompose.NormAngle(m[2]), decompose.NormAngle(m[3]), m[4]),
		}, true
	}
	if m := qcU2.FindStringSubmatch(line); m != nil {
		return []string{
			"// from qc.u2",
			fmt.Sprintf("U PI/2 %s %s %s", decompose.NormAngle(m[1]), decompose.NormAngle(m[2]), m[3]),
		}, true
	}
	return nil, false
}

// convertPythonToQuell handles Qiskit (and falls back to Cirq scan). Prefer
// convertCirqToQuell when language is known Cirq.
func convertPythonToQuell(code string) (string, []string, error) {
	if strings.Contains(code, "cirq.") || strings.Contains(code, "import cirq") {
		return convertCirqToQuell(code)
	}
	out, warnings := convertToQuell(code)
	if !quellHasGates(out) {
		return "", warnings, fmt.Errorf("no supported Qiskit/Cirq gates found — try OpenQASM or a simpler circuit snippet")
	}
	return out, warnings, nil
}

func quellHasGates(src string) bool {
	for _, raw := range strings.Split(src, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		return true
	}
	return false
}

// convertToQuell is the line-oriented Qiskit/Cirq regex converter.
func convertToQuell(code string) (string, []string) {
	skipPatterns := []*regexp.Regexp{
		regexp.MustCompile(`^from\s+`),
		regexp.MustCompile(`^import\s+`),
		regexp.MustCompile(`QuantumCircuit\(`),
		regexp.MustCompile(`^\s*#`),
		regexp.MustCompile(`circuit\s*=\s*Circuit\(\)`),
		regexp.MustCompile(`q\s*=\s*cirq\.`),
		regexp.MustCompile(`=\s*cirq\.LineQubit`),
		// Only the constructor line; `qc = qc.compose(...)` must not vanish.
		regexp.MustCompile(`^\s*(qc|circuit)\s*=\s*(QuantumCircuit|Circuit)\s*\(`),
		regexp.MustCompile(`\.draw\(`),
		regexp.MustCompile(`print\(`),
		regexp.MustCompile(`Aer\.|execute\(|transpile\(|assemble\(`),
		regexp.MustCompile(`Backend|Job|Result|Sampler|Estimator`),
	}
	qcCall := regexp.MustCompile(`(?i)\bqc\.([a-z_][a-z0-9_]*)\s*\(`)
	ifTestRe := regexp.MustCompile(`(?i)^with\s+qc\.if_test\(\s*\(\s*(?:qc\.clbits\[(\d+)\]|(\w+)\[(\d+)\]|(\d+))\s*,\s*(\d+)\s*\)\s*\)(?:\s+as\s+(\w+))?\s*:?\s*$`)
	elseWithRe := regexp.MustCompile(`(?i)^with\s+(\w+)\s*:?\s*$`)
	indentOf := func(s string) int {
		n := 0
		for _, r := range s {
			if r == ' ' {
				n++
			} else if r == '\t' {
				n += 4
			} else {
				break
			}
		}
		return n
	}
	mapGateLine := func(line string) string {
		line = normalizePyGateLine(line)
		for _, rule := range qiskitRules {
			if rule.pat.MatchString(line) {
				return tidyMeasure(strings.TrimSpace(rule.pat.ReplaceAllString(line, rule.quell)))
			}
		}
		return ""
	}

	lines := strings.Split(code, "\n")
	var out []string
	var warnings []string
	out = append(out, "// Converted to Quell")
	seenWarn := map[string]bool{}

	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}

		// for i in range(n): / for i in range(a, b): — unroll like Quell FOR
		if m := regexp.MustCompile(`(?i)^for\s+(\w+)\s+in\s+range\s*\(\s*(\d+)\s*(?:,\s*(\d+)\s*)?\)\s*:?\s*$`).FindStringSubmatch(line); m != nil {
			varName := m[1]
			lo, hi := 0, 0
			if m[3] != "" {
				lo, _ = strconv.Atoi(m[2])
				hi, _ = strconv.Atoi(m[3])
				hi-- // Python range end exclusive
			} else {
				hi, _ = strconv.Atoi(m[2])
				hi--
			}
			baseIndent := indentOf(raw)
			var body []string
			j := i + 1
			for ; j < len(lines); j++ {
				if strings.TrimSpace(lines[j]) == "" {
					continue
				}
				if indentOf(lines[j]) <= baseIndent {
					break
				}
				body = append(body, lines[j])
			}
			if hi >= lo && hi-lo <= 64 {
				re := regexp.MustCompile(`\b` + regexp.QuoteMeta(varName) + `\b`)
				for v := lo; v <= hi; v++ {
					vs := strconv.Itoa(v)
					for _, bl := range body {
						exp := re.ReplaceAllString(strings.TrimSpace(bl), vs)
						if decomp, ok := tryQiskitDecompose(exp); ok {
							out = append(out, decomp...)
							continue
						}
						if g := mapGateLine(exp); g != "" {
							out = append(out, g)
						} else {
							out = append(out, "// "+exp)
						}
					}
				}
			} else {
				warnings = append(warnings, fmt.Sprintf("line %d: for-range skipped (empty or too large)", i+1))
			}
			i = j - 1
			continue
		}

		// Modern Qiskit: with qc.if_test((c[0], 1)): ... / as else_:
		if m := ifTestRe.FindStringSubmatch(line); m != nil {
			cbit := m[1]
			if cbit == "" {
				cbit = m[3]
			}
			if cbit == "" {
				cbit = m[4]
			}
			eq := m[5]
			elseName := m[6]
			baseIndent := indentOf(raw)
			var bodies []string
			j := i + 1
			for ; j < len(lines); j++ {
				if strings.TrimSpace(lines[j]) == "" {
					continue
				}
				if indentOf(lines[j]) <= baseIndent {
					break
				}
				bodies = append(bodies, strings.TrimSpace(lines[j]))
			}
			for _, b := range bodies {
				g := mapGateLine(b)
				if g == "" || strings.HasPrefix(g, "IF ") {
					warnings = append(warnings, fmt.Sprintf("line %d: unsupported gate inside if_test: %s", i+1, b))
					out = append(out, "// "+b)
					continue
				}
				out = append(out, fmt.Sprintf("IF c[%s]==%s %s", cbit, eq, g))
			}
			i = j - 1
			// Optional else block: with else_:
			if elseName != "" && i+1 < len(lines) {
				next := strings.TrimSpace(lines[i+1])
				if em := elseWithRe.FindStringSubmatch(next); em != nil && em[1] == elseName {
					elseIndent := indentOf(lines[i+1])
					elseEq := "0"
					if eq == "0" {
						elseEq = "1"
					}
					k := i + 2
					for ; k < len(lines); k++ {
						if strings.TrimSpace(lines[k]) == "" {
							continue
						}
						if indentOf(lines[k]) <= elseIndent {
							break
						}
						b := strings.TrimSpace(lines[k])
						g := mapGateLine(b)
						if g == "" || strings.HasPrefix(g, "IF ") {
							warnings = append(warnings, fmt.Sprintf("line %d: unsupported gate inside else: %s", k+1, b))
							out = append(out, "// "+b)
							continue
						}
						if eq != "0" && eq != "1" {
							warnings = append(warnings, "else after non-binary if_test skipped")
							continue
						}
						out = append(out, fmt.Sprintf("IF c[%s]==%s %s", cbit, elseEq, g))
					}
					i = k - 1
				}
			}
			continue
		}

		// theta = Parameter("θ") → PARAM theta (the Python name is what the
		// gate calls use). Values are bound at submit time.
		if m := pyParamDef.FindStringSubmatch(line); m != nil {
			out = append(out, "PARAM "+m[1])
			continue
		}

		skip := false
		for _, p := range skipPatterns {
			if p.MatchString(line) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}

		if strings.HasPrefix(line, "#") {
			out = append(out, "//"+strings.TrimPrefix(line, "#"))
			continue
		}

		if decomp, ok := tryQiskitDecompose(line); ok {
			out = append(out, decomp...)
			continue
		}

		if ms, ok := qiskitMeasureLists(line); ok {
			out = append(out, ms...)
			continue
		}

		converted := mapGateLine(line)
		if converted == "" {
			for _, rule := range cirqRules {
				if rule.pat.MatchString(line) {
					converted = strings.TrimSpace(rule.pat.ReplaceAllString(line, rule.quell))
					break
				}
			}
		}

		if converted != "" {
			out = append(out, converted)
			continue
		}

		out = append(out, "// "+line)
		if m := qcCall.FindStringSubmatch(line); m != nil {
			op := m[1]
			if !seenWarn[op] {
				seenWarn[op] = true
				warnings = append(warnings, fmt.Sprintf("line %d: unsupported Qiskit call qc.%s — not in Quell subset yet", i+1, op))
			}
		} else {
			// Any other dropped line (variables, helper calls, library
			// circuits) may change the circuit, so it must be reported.
			warnings = append(warnings, fmt.Sprintf("line %d: not converted: %s", i+1, line))
		}
	}

	return strings.Join(out, "\n"), warnings
}

var (
	qiskitMeasureListRe = regexp.MustCompile(`^qc\.measure\(\s*\[([\d,\s]*)\]\s*,\s*\[([\d,\s]*)\]\s*\)$`)
)

// qiskitMeasureLists maps qc.measure([q...], [c...]) pairwise, so a partial
// measurement does not become a measurement of every qubit.
func qiskitMeasureLists(line string) ([]string, bool) {
	m := qiskitMeasureListRe.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return nil, false
	}
	split := func(s string) []string {
		var out []string
		for _, f := range strings.Split(s, ",") {
			if f = strings.TrimSpace(f); f != "" {
				out = append(out, f)
			}
		}
		return out
	}
	qs, cs := split(m[1]), split(m[2])
	if len(qs) == 0 || len(qs) != len(cs) {
		return nil, false
	}
	out := make([]string, len(qs))
	for i := range qs {
		out[i] = tidyMeasure("MEASURE " + qs[i] + " -> c[" + cs[i] + "]")
	}
	return out, true
}
