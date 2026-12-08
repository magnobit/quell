// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Circuit builds a Quell program in code. Methods chain:
//
//	c := sdk.NewCircuit(2).H(0).CNOT(0, 1).MeasureAll()
//	p, err := c.Program()
//
// Angles are a number (radians) or a parameter name (string), which is
// declared automatically and bound at run time.
type Circuit struct {
	n           int
	params      []string
	seen        map[string]bool
	observables []string
	noise       []string
	defs        []string // UNITARY declarations
	channels    []string // KRAUS declarations
	body        []string
	maxUsed     int
	err         error
}

// NewCircuit starts a circuit on n qubits (0 .. n-1).
func NewCircuit(n int) *Circuit {
	c := &Circuit{n: n, seen: map[string]bool{}, maxUsed: -1}
	if n < 1 {
		c.err = fmt.Errorf("sdk: a circuit needs at least one qubit")
	}
	return c
}

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (c *Circuit) fail(format string, args ...any) *Circuit {
	if c.err == nil {
		c.err = fmt.Errorf("sdk: "+format, args...)
	}
	return c
}

func (c *Circuit) qubit(q int) string {
	if q < 0 || q >= c.n {
		c.fail("qubit %d is outside 0..%d", q, c.n-1)
	}
	if q > c.maxUsed {
		c.maxUsed = q
	}
	return strconv.Itoa(q)
}

func (c *Circuit) angle(a any) string {
	switch v := a.(type) {
	case float64:
		return strconv.FormatFloat(v, 'g', 17, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'g', 9, 32)
	case int:
		return strconv.Itoa(v)
	case string:
		if !identRe.MatchString(v) {
			c.fail("parameter name %q is not an identifier", v)
			return "0"
		}
		if !c.seen[v] {
			c.seen[v] = true
			c.params = append(c.params, v)
		}
		return v
	default:
		c.fail("angle %v must be a number or a parameter name", a)
		return "0"
	}
}

func (c *Circuit) add(gate string, angles []any, qubits ...int) *Circuit {
	parts := []string{gate}
	for _, a := range angles {
		parts = append(parts, c.angle(a))
	}
	seen := map[int]bool{}
	for _, q := range qubits {
		if seen[q] {
			return c.fail("%s uses qubit %d twice", gate, q)
		}
		seen[q] = true
		parts = append(parts, c.qubit(q))
	}
	c.body = append(c.body, strings.Join(parts, " "))
	return c
}

func (c *Circuit) each(gate string, qs []int) *Circuit {
	if len(qs) == 0 {
		return c.fail("%s needs at least one qubit", gate)
	}
	for _, q := range qs {
		c.add(gate, nil, q)
	}
	return c
}

// Single-qubit gates; each applies to every qubit listed.
func (c *Circuit) H(qs ...int) *Circuit    { return c.each("H", qs) }
func (c *Circuit) X(qs ...int) *Circuit    { return c.each("X", qs) }
func (c *Circuit) Y(qs ...int) *Circuit    { return c.each("Y", qs) }
func (c *Circuit) Z(qs ...int) *Circuit    { return c.each("Z", qs) }
func (c *Circuit) S(qs ...int) *Circuit    { return c.each("S", qs) }
func (c *Circuit) Sdg(qs ...int) *Circuit  { return c.each("SDG", qs) }
func (c *Circuit) T(qs ...int) *Circuit    { return c.each("T", qs) }
func (c *Circuit) Tdg(qs ...int) *Circuit  { return c.each("TDG", qs) }
func (c *Circuit) SX(qs ...int) *Circuit   { return c.each("SX", qs) }
func (c *Circuit) SXdg(qs ...int) *Circuit { return c.each("SXDG", qs) }

// Rotations: angle is radians or a parameter name.
func (c *Circuit) RX(theta any, q int) *Circuit { return c.add("RX", []any{theta}, q) }
func (c *Circuit) RY(theta any, q int) *Circuit { return c.add("RY", []any{theta}, q) }
func (c *Circuit) RZ(theta any, q int) *Circuit { return c.add("RZ", []any{theta}, q) }
func (c *Circuit) P(theta any, q int) *Circuit  { return c.add("P", []any{theta}, q) }

// U is the general single-qubit gate U(theta, phi, lambda).
func (c *Circuit) U(theta, phi, lambda any, q int) *Circuit {
	return c.add("U", []any{theta, phi, lambda}, q)
}

// Two-qubit gates (first argument is the control where that applies).
func (c *Circuit) CNOT(control, target int) *Circuit { return c.add("CNOT", nil, control, target) }
func (c *Circuit) CX(control, target int) *Circuit   { return c.CNOT(control, target) }
func (c *Circuit) CY(control, target int) *Circuit   { return c.add("CY", nil, control, target) }
func (c *Circuit) CZ(a, b int) *Circuit              { return c.add("CZ", nil, a, b) }
func (c *Circuit) CH(control, target int) *Circuit   { return c.add("CH", nil, control, target) }
func (c *Circuit) SWAP(a, b int) *Circuit            { return c.add("SWAP", nil, a, b) }
func (c *Circuit) ISWAP(a, b int) *Circuit           { return c.add("ISWAP", nil, a, b) }
func (c *Circuit) CRX(theta any, control, target int) *Circuit {
	return c.add("CRX", []any{theta}, control, target)
}
func (c *Circuit) CRY(theta any, control, target int) *Circuit {
	return c.add("CRY", []any{theta}, control, target)
}
func (c *Circuit) CRZ(theta any, control, target int) *Circuit {
	return c.add("CRZ", []any{theta}, control, target)
}

// CP is the controlled phase e^{i theta} on |11>.
func (c *Circuit) CP(theta any, control, target int) *Circuit {
	return c.add("CP", []any{theta}, control, target)
}
func (c *Circuit) RXX(theta any, a, b int) *Circuit { return c.add("RXX", []any{theta}, a, b) }
func (c *Circuit) RYY(theta any, a, b int) *Circuit { return c.add("RYY", []any{theta}, a, b) }
func (c *Circuit) RZZ(theta any, a, b int) *Circuit { return c.add("RZZ", []any{theta}, a, b) }

// Three-qubit gates.
func (c *Circuit) CCX(c0, c1, target int) *Circuit { return c.add("CCX", nil, c0, c1, target) }
func (c *Circuit) CSWAP(control, a, b int) *Circuit {
	return c.add("CSWAP", nil, control, a, b)
}

// MCX flips target when every control is 1 (1..8 controls, no ancillas).
func (c *Circuit) MCX(controls []int, target int) *Circuit {
	return c.add("MCX", nil, append(append([]int(nil), controls...), target)...)
}

// MCZ applies Z to target when every control is 1.
func (c *Circuit) MCZ(controls []int, target int) *Circuit {
	return c.add("MCZ", nil, append(append([]int(nil), controls...), target)...)
}

// ExpPauli applies exp(-i theta/2 P) for the Pauli word (letters I, X, Y,
// Z, one per qubit), e.g. ExpPauli("theta", "XZY", 0, 1, 2).
func (c *Circuit) ExpPauli(theta any, word string, qubits ...int) *Circuit {
	if len(word) != len(qubits) {
		return c.fail("EXP_PAULI word %q needs %d qubits, got %d", word, len(word), len(qubits))
	}
	for _, ch := range strings.ToUpper(word) {
		if !strings.ContainsRune("IXYZ", ch) {
			return c.fail("EXP_PAULI letter %q must be I, X, Y or Z", ch)
		}
	}
	parts := []string{"EXP_PAULI", c.angle(theta), strings.ToUpper(word)}
	for _, q := range qubits {
		parts = append(parts, c.qubit(q))
	}
	c.body = append(c.body, strings.Join(parts, " "))
	return c
}

// Inverse appends the adjoint of the gates added by body (unitary gates only).
func (c *Circuit) Inverse(body func(*Circuit)) *Circuit {
	inner := &Circuit{n: c.n, seen: c.seen, maxUsed: -1}
	body(inner)
	if inner.err != nil {
		return c.fail("%v", inner.err)
	}
	for _, p := range inner.params {
		if !contains(c.params, p) {
			c.params = append(c.params, p)
		}
	}
	if inner.maxUsed > c.maxUsed {
		c.maxUsed = inner.maxUsed
	}
	for _, d := range inner.defs {
		if !contains(c.defs, d) {
			c.defs = append(c.defs, d)
		}
	}
	c.body = append(c.body, "INV {")
	c.body = append(c.body, inner.body...)
	c.body = append(c.body, "}")
	return c
}

// Unitary applies a custom unitary on 1-3 qubits. matrix is 2^k x 2^k in
// the engine's basis order: index sum(bit_j << j), bit j being qubits[j].
// It is compiled exactly into native gates (a UNITARY declaration).
func (c *Circuit) Unitary(matrix [][]complex128, qubits ...int) *Circuit {
	k := len(qubits)
	if k < 1 || k > 3 {
		return c.fail("Unitary acts on 1 to 3 qubits, got %d", k)
	}
	if len(matrix) != 1<<k {
		return c.fail("Unitary on %d qubits needs a %dx%d matrix", k, 1<<k, 1<<k)
	}
	rows := make([]string, len(matrix))
	for i, r := range matrix {
		if len(r) != 1<<k {
			return c.fail("Unitary on %d qubits needs a %dx%d matrix", k, 1<<k, 1<<k)
		}
		es := make([]string, len(r))
		for j, e := range r {
			es[j] = fmt.Sprintf("(%.17g + %.17gi)", real(e), imag(e))
		}
		rows[i] = "[" + strings.Join(es, ", ") + "]"
	}
	lit := "[" + strings.Join(rows, ", ") + "]"
	sum := sha256.Sum256([]byte(lit))
	name := "UNITARY_" + hex.EncodeToString(sum[:5])
	params := []string{"a", "b", "c"}[:k]
	decl := fmt.Sprintf("UNITARY %s %s = %s", name, strings.Join(params, " "), lit)
	if !contains(c.defs, decl) {
		c.defs = append(c.defs, decl)
	}
	parts := []string{name}
	for _, q := range qubits {
		parts = append(parts, c.qubit(q))
	}
	c.body = append(c.body, strings.Join(parts, " "))
	return c
}

// Barrier blocks reordering (all qubits when none are listed).
func (c *Circuit) Barrier(qs ...int) *Circuit {
	parts := []string{"BARRIER"}
	for _, q := range qs {
		parts = append(parts, c.qubit(q))
	}
	c.body = append(c.body, strings.Join(parts, " "))
	return c
}

// Reset returns qubits to |0> mid-circuit.
func (c *Circuit) Reset(qs ...int) *Circuit { return c.each("RESET", qs) }

// Measure measures the listed qubits into the matching classical bits.
func (c *Circuit) Measure(qs ...int) *Circuit {
	if len(qs) == 0 {
		return c.MeasureAll()
	}
	parts := []string{"MEASURE"}
	for _, q := range qs {
		parts = append(parts, c.qubit(q))
	}
	c.body = append(c.body, strings.Join(parts, " "))
	return c
}

// MeasureInto measures qubit q into classical bit cbit (for IF / SWITCH).
func (c *Circuit) MeasureInto(q, cbit int) *Circuit {
	if cbit < 0 || cbit >= c.n {
		return c.fail("classical bit %d is outside 0..%d", cbit, c.n-1)
	}
	c.body = append(c.body, fmt.Sprintf("MEASURE %s -> c[%d]", c.qubit(q), cbit))
	return c
}

// MeasureAll measures every qubit (the usual final step).
func (c *Circuit) MeasureAll() *Circuit {
	c.body = append(c.body, "MEASURE")
	return c
}

// If applies the gates added by body only when classical bit cbit equals value.
func (c *Circuit) If(cbit, value int, body func(*Circuit)) *Circuit {
	inner := &Circuit{n: c.n, seen: c.seen, maxUsed: -1}
	body(inner)
	if inner.maxUsed > c.maxUsed {
		c.maxUsed = inner.maxUsed
	}
	if inner.err != nil {
		return c.fail("%v", inner.err)
	}
	for _, p := range inner.params {
		if !contains(c.params, p) {
			c.params = append(c.params, p)
		}
	}
	c.body = append(c.body, fmt.Sprintf("IF c[%d]==%d {", cbit, value))
	c.body = append(c.body, inner.body...)
	c.body = append(c.body, "}")
	return c
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// Observable declares a named observable as a weighted sum of Pauli
// strings in Quell syntax, for example "-1.05 * Z(0) + 0.18 * X(0) * X(1)".
func (c *Circuit) Observable(name, expr string) *Circuit {
	if !identRe.MatchString(name) {
		return c.fail("observable name %q is not an identifier", name)
	}
	c.observables = append(c.observables, fmt.Sprintf("observable %s = %s", name, expr))
	return c
}

// Noise adds a local-simulation noise channel after every gate:
// depolarizing, amplitude_damping, phase_damping, bit_flip, phase_flip,
// depolarizing2 (two-qubit gates) or readout.
func (c *Circuit) Noise(channel string, p float64) *Circuit { return c.NoiseOn(channel, p, nil, nil) }

// NoiseOn adds a channel only after the listed core gates (all when empty)
// and only on the listed qubits (all when empty).
func (c *Circuit) NoiseOn(channel string, p float64, gates []string, qubits []int) *Circuit {
	switch channel {
	case "depolarizing", "amplitude_damping", "phase_damping", "bit_flip", "phase_flip", "depolarizing2", "readout", "measure_flip":
	default:
		return c.fail("unknown noise channel %q", channel)
	}
	if channel == "measure_flip" && len(gates) > 0 {
		return c.fail("measure_flip applies to MEASURE results; scope it with qubits, not gates")
	}
	if channel == "readout" && (len(gates) > 0 || len(qubits) > 0) {
		return c.fail("readout noise cannot be scoped")
	}
	if p < 0 || p > 1 {
		return c.fail("noise probability %g must be in [0,1]", p)
	}
	line := fmt.Sprintf("NOISE %s %s", channel, strconv.FormatFloat(p, 'g', 17, 64))
	if len(gates) > 0 {
		for _, g := range gates {
			if !identRe.MatchString(g) {
				return c.fail("gate name %q is not an identifier", g)
			}
		}
		line += " ON " + strings.ToUpper(strings.Join(gates, " "))
	}
	if len(qubits) > 0 {
		line += " AT"
		for _, q := range qubits {
			line += " " + c.qubit(q)
		}
	}
	c.noise = append(c.noise, line)
	return c
}

// KrausNoise adds a custom channel from its Kraus operators (each 2x2 for
// one qubit or 4x4 for two, basis index sum(bit_j << j)), applied like
// NoiseOn after the listed gates and on the listed qubits. Two-qubit
// channels act on the first two qubits of multi-qubit gates. sum K^dagger K
// must be the identity. Density-matrix and trajectory engines support it.
func (c *Circuit) KrausNoise(ops [][][]complex128, gates []string, qubits []int) *Circuit {
	if len(ops) == 0 {
		return c.fail("KrausNoise needs at least one operator")
	}
	d := len(ops[0])
	if d != 2 && d != 4 {
		return c.fail("Kraus operators must be 2x2 or 4x4")
	}
	mats := make([]string, len(ops))
	for k, m := range ops {
		if len(m) != d {
			return c.fail("Kraus operators must all be %dx%d", d, d)
		}
		rows := make([]string, d)
		for i, r := range m {
			if len(r) != d {
				return c.fail("Kraus operators must all be %dx%d", d, d)
			}
			es := make([]string, d)
			for j, e := range r {
				es[j] = fmt.Sprintf("(%.17g + %.17gi)", real(e), imag(e))
			}
			rows[i] = "[" + strings.Join(es, ", ") + "]"
		}
		mats[k] = "[" + strings.Join(rows, ", ") + "]"
	}
	lit := "[" + strings.Join(mats, ", ") + "]"
	sum := sha256.Sum256([]byte(lit))
	name := "KRAUS_" + hex.EncodeToString(sum[:5])
	if decl := "KRAUS " + name + " = " + lit; !contains(c.channels, decl) {
		c.channels = append(c.channels, decl)
	}
	line := "NOISE " + name
	if len(gates) > 0 {
		for _, g := range gates {
			if !identRe.MatchString(g) {
				return c.fail("gate name %q is not an identifier", g)
			}
		}
		line += " ON " + strings.ToUpper(strings.Join(gates, " "))
	}
	if len(qubits) > 0 {
		line += " AT"
		for _, q := range qubits {
			line += " " + c.qubit(q)
		}
	}
	c.noise = append(c.noise, line)
	return c
}

// Append adds raw Quell lines (for features without a builder method).
func (c *Circuit) Append(quell string) *Circuit {
	for _, line := range strings.Split(strings.TrimSpace(quell), "\n") {
		c.body = append(c.body, strings.TrimSpace(line))
	}
	return c
}

// Source renders the circuit as Quell text.
func (c *Circuit) Source() (string, error) {
	if c.err != nil {
		return "", c.err
	}
	var b strings.Builder
	if len(c.params) > 0 {
		ps := append([]string(nil), c.params...)
		sort.Strings(ps)
		b.WriteString("PARAM " + strings.Join(ps, ", ") + "\n")
	}
	for _, o := range c.observables {
		b.WriteString(o + "\n")
	}
	for _, k := range c.channels {
		b.WriteString(k + "\n")
	}
	for _, nz := range c.noise {
		b.WriteString(nz + "\n")
	}
	for _, d := range c.defs {
		b.WriteString(d + "\n")
	}
	// Keep unused high qubits in the register.
	if c.maxUsed < c.n-1 {
		fmt.Fprintf(&b, "BARRIER %d\n", c.n-1)
	}
	for _, line := range c.body {
		b.WriteString(line + "\n")
	}
	return b.String(), nil
}

// Program parses the built circuit.
func (c *Circuit) Program() (*Program, error) {
	src, err := c.Source()
	if err != nil {
		return nil, err
	}
	return Parse(src)
}
