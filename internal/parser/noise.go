// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// NoiseRule is a scoped local-simulation noise channel:
//
//	NOISE <channel> <p> [ON <GATE> ...] [AT <qubit> ...]
//
// It applies after every gate whose name is in Gates (all gates when
// empty), on each touched qubit in Qubits (all when empty). The two-qubit
// channel depolarizing2 acts on the first two qubits of multi-qubit gates
// (both must be in Qubits when it is set). Rules run after the unscoped
// NOISE channels, in source order.
type NoiseRule struct {
	Channel string
	P       float64
	Gates   []string
	Qubits  []int
	// Name and Kraus are set for a user channel (Channel "kraus"): the
	// KRAUS declaration's name and its operators, each d*d row-major with
	// d = 2 (one qubit) or 4 (two qubits; basis index bit0 + 2*bit1 for the
	// gate's first and second qubit). P is 1.
	Name  string         `json:",omitempty"`
	Kraus [][]complex128 `json:"-"` // complex values have no JSON form; see KrausDecl
}

// KrausChannel is the Channel of a user-declared Kraus rule.
const KrausChannel = "kraus"

// MeasureFlipChannel flips the classical result of every MEASURE on the
// rule's qubits with probability P; the qubit still collapses to the true
// outcome. It never acts after gates.
const MeasureFlipChannel = "measure_flip"

// NoiseChannels lists the channels a NoiseRule may use.
var NoiseChannels = []string{"depolarizing", "amplitude_damping", "phase_damping", "bit_flip", "phase_flip", "depolarizing2"}

// MatchesGate reports whether the rule applies after gate.
func (r NoiseRule) MatchesGate(gate string) bool {
	if len(r.Gates) == 0 {
		return true
	}
	for _, g := range r.Gates {
		if g == gate {
			return true
		}
	}
	return false
}

// OnQubit reports whether the rule applies to qubit q.
func (r NoiseRule) OnQubit(q int) bool {
	if len(r.Qubits) == 0 {
		return true
	}
	for _, x := range r.Qubits {
		if x == q {
			return true
		}
	}
	return false
}

// TwoQubit reports whether the channel acts on qubit pairs.
func (r NoiseRule) TwoQubit() bool {
	return r.Channel == "depolarizing2" || r.Channel == KrausChannel && len(r.Kraus) > 0 && len(r.Kraus[0]) == 16
}

// String renders the rule as a NOISE directive.
func (r NoiseRule) String() string {
	var b strings.Builder
	if r.Channel == KrausChannel {
		fmt.Fprintf(&b, "NOISE %s", r.Name)
	} else {
		fmt.Fprintf(&b, "NOISE %s %s", r.Channel, strconv.FormatFloat(r.P, 'g', -1, 64))
	}
	if len(r.Gates) > 0 {
		b.WriteString(" ON " + strings.Join(r.Gates, " "))
	}
	if len(r.Qubits) > 0 {
		b.WriteString(" AT")
		for _, q := range r.Qubits {
			b.WriteString(" " + strconv.Itoa(q))
		}
	}
	return b.String()
}

// noiseCoreGates are the gate names a rule may target (after the standard
// library has expanded into them).
var noiseCoreGates = map[string]bool{
	"H": true, "X": true, "Y": true, "Z": true, "S": true, "T": true, "SDG": true, "TDG": true, "SX": true,
	"RX": true, "RY": true, "RZ": true, "P": true, "U": true, "CNOT": true, "CZ": true, "SWAP": true,
	"ISWAP": true, "CRX": true, "CRY": true, "CRZ": true, "CCX": true, "CSWAP": true,
}

func canonicalNoiseChannel(model string) string {
	switch model {
	case "depolarizing", "depolarising", "dep":
		return "depolarizing"
	case "amplitude_damping", "amp", "t1":
		return "amplitude_damping"
	case "phase_damping", "dephasing", "t2":
		return "phase_damping"
	case "bit_flip", "bitflip":
		return "bit_flip"
	case "phase_flip", "phaseflip":
		return "phase_flip"
	case "depolarizing2", "depolarising2", "two_qubit_depolarizing", "dep2":
		return "depolarizing2"
	case "measure_flip", "measurement_flip", "meas_flip":
		return MeasureFlipChannel
	}
	return ""
}

// parseNoiseRule reads the ON/AT scope of a NOISE line (tokens after the rate).
func parseNoiseRule(model string, rate float64, scope []string, named map[string]int, line int) (NoiseRule, error) {
	channel := canonicalNoiseChannel(model)
	if channel == "" {
		return NoiseRule{}, fmt.Errorf("line %d: noise channel %q cannot be scoped (use one of %s)", line, model, strings.Join(NoiseChannels, ", "))
	}
	if math.IsNaN(rate) || rate < 0 || rate > 1 {
		return NoiseRule{}, fmt.Errorf("line %d: NOISE rate must be in [0,1]", line)
	}
	r := NoiseRule{Channel: channel, P: rate}
	mode := ""
	for _, tok := range scope {
		tok = strings.TrimRight(tok, ",")
		switch strings.ToUpper(tok) {
		case "ON", "AT":
			mode = strings.ToUpper(tok)
			continue
		}
		switch mode {
		case "ON":
			g := strings.ToUpper(tok)
			if !noiseCoreGates[g] {
				return NoiseRule{}, fmt.Errorf("line %d: NOISE ON %s: target a core gate (H, X, RZ, CNOT, CZ, ...); standard-library gates expand into those", line, tok)
			}
			r.Gates = append(r.Gates, g)
		case "AT":
			q, ok := named[tok]
			if !ok {
				n, err := strconv.Atoi(tok)
				if err != nil || n < 0 {
					return NoiseRule{}, fmt.Errorf("line %d: NOISE AT %q is not a qubit", line, tok)
				}
				q = n
			}
			r.Qubits = append(r.Qubits, q)
		default:
			return NoiseRule{}, fmt.Errorf("line %d: unexpected %q in NOISE (use NOISE <channel> <p> [ON <gate> ...] [AT <qubit> ...])", line, tok)
		}
	}
	if mode != "" && len(r.Gates) == 0 && len(r.Qubits) == 0 {
		return NoiseRule{}, fmt.Errorf("line %d: NOISE ON/AT needs at least one gate or qubit", line)
	}
	return r, nil
}

// KrausDecl renders a user channel's KRAUS declaration ("" for built-ins).
func (r NoiseRule) KrausDecl() string {
	if r.Channel != KrausChannel {
		return ""
	}
	d := 2
	if r.TwoQubit() {
		d = 4
	}
	mats := make([]string, len(r.Kraus))
	for k, op := range r.Kraus {
		rows := make([]string, d)
		for i := 0; i < d; i++ {
			es := make([]string, d)
			for j := 0; j < d; j++ {
				v := op[i*d+j]
				es[j] = fmt.Sprintf("(%s + %si)", strconv.FormatFloat(real(v), 'g', 17, 64), strconv.FormatFloat(imag(v), 'g', 17, 64))
			}
			rows[i] = "[" + strings.Join(es, ", ") + "]"
		}
		mats[k] = "[" + strings.Join(rows, ", ") + "]"
	}
	return fmt.Sprintf("KRAUS %s = [%s]", r.Name, strings.Join(mats, ", "))
}

// TraceDistanceBound is an upper bound on max_rho ||E(rho) - rho||_tr / 2
// for one application of the rule's channel (exact for the built-in
// Pauli channels' p; 1 is always a valid bound). For a Kraus channel it
// uses, for the best choice of K0 and c = tr(K0)/d,
// ||E - id|| <= ||K0 - cI||(1 + |c|) + ||c|^2 - 1| + ||I - K0^dagger K0||,
// with Frobenius norms bounding operator norms.
func (r NoiseRule) TraceDistanceBound() float64 {
	switch r.Channel {
	case "amplitude_damping":
		return math.Min(1, r.P/(1+math.Sqrt(1-r.P))+r.P/2)
	case KrausChannel:
	default:
		return math.Min(1, r.P)
	}
	d := 2
	if r.TwoQubit() {
		d = 4
	}
	best := 2.0
	for _, k0 := range r.Kraus {
		var tr complex128
		for i := 0; i < d; i++ {
			tr += k0[i*d+i]
		}
		c := tr / complex(float64(d), 0)
		diff, gram := 0.0, 0.0
		for i := 0; i < d; i++ {
			for j := 0; j < d; j++ {
				v := k0[i*d+j]
				if i == j {
					v -= c
				}
				diff += real(v)*real(v) + imag(v)*imag(v)
				var g complex128
				for m := 0; m < d; m++ {
					g += complex(real(k0[m*d+i]), -imag(k0[m*d+i])) * k0[m*d+j]
				}
				if i == j {
					g--
				}
				gram += real(g)*real(g) + imag(g)*imag(g)
			}
		}
		ac := math.Hypot(real(c), imag(c))
		bound := math.Sqrt(diff)*(1+ac) + math.Abs(ac*ac-1) + math.Sqrt(gram)
		best = math.Min(best, bound)
	}
	return math.Min(1, best/2)
}

// parseKrausDecl parses `KRAUS name = [[[...]], [[...]], ...]`: one to
// d^2 operators, each 2x2 (one qubit) or 4x4 (two qubits). The operators
// must satisfy sum K^dagger K = I to within 1e-4; they are then rescaled
// to make the channel exactly trace preserving.
func parseKrausDecl(line string, lines []string, idx *int) (NoiseRule, error) {
	eq := strings.Index(line, "=")
	head := strings.Fields(line)
	if eq < 0 || len(head) < 2 {
		return NoiseRule{}, fmt.Errorf("KRAUS needs a name and `= [[[...]], ...]`")
	}
	head = strings.Fields(line[:eq])
	if len(head) != 2 {
		return NoiseRule{}, fmt.Errorf("KRAUS takes a name only (KRAUS name = [[[a, b], [c, d]], ...]); the qubit count follows from the matrix size")
	}
	name := strings.ToUpper(head[1])
	if !isIdent(name) || canonicalNoiseChannel(strings.ToLower(name)) != "" || strings.EqualFold(name, "readout") {
		return NoiseRule{}, fmt.Errorf("invalid or reserved channel name %q", head[1])
	}
	text := line[eq+1:]
	for bracketDepth(text) > 0 && *idx < len(lines) {
		text += " " + stripComment(lines[*idx])
		*idx++
	}
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "[") || !strings.HasSuffix(text, "]") || bracketDepth(text) != 0 {
		return NoiseRule{}, fmt.Errorf("KRAUS %s: write a list of matrices [[[a, b], [c, d]], [[...]]]", name)
	}
	inner := strings.TrimSpace(text[1 : len(text)-1])
	var mats [][][]complex128
	for len(inner) > 0 {
		depth, end := 0, -1
		for i, ch := range inner {
			if ch == '[' {
				depth++
			} else if ch == ']' {
				depth--
				if depth == 0 {
					end = i
					break
				}
			}
		}
		if inner[0] != '[' || end < 0 {
			return NoiseRule{}, fmt.Errorf("KRAUS %s: write a list of matrices [[[a, b], [c, d]], [[...]]]", name)
		}
		m, err := parseMatrix(inner[:end+1])
		if err != nil {
			return NoiseRule{}, fmt.Errorf("KRAUS %s: %w", name, err)
		}
		mats = append(mats, m)
		inner = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(inner[end+1:]), ","))
	}
	if len(mats) == 0 {
		return NoiseRule{}, fmt.Errorf("KRAUS %s: no operators", name)
	}
	d := len(mats[0])
	if d != 2 && d != 4 {
		return NoiseRule{}, fmt.Errorf("KRAUS %s: operators must be 2x2 or 4x4", name)
	}
	if len(mats) > d*d {
		return NoiseRule{}, fmt.Errorf("KRAUS %s: at most %d operators for %d qubit(s)", name, d*d, d/2)
	}
	ops := make([][]complex128, len(mats))
	for k, m := range mats {
		if len(m) != d {
			return NoiseRule{}, fmt.Errorf("KRAUS %s: all operators must be %dx%d", name, d, d)
		}
		ops[k] = make([]complex128, d*d)
		for i, row := range m {
			if len(row) != d {
				return NoiseRule{}, fmt.Errorf("KRAUS %s: all operators must be %dx%d", name, d, d)
			}
			copy(ops[k][i*d:], row)
		}
	}
	s := krausGram(ops, d)
	dev := 0.0
	for i := 0; i < d; i++ {
		for j := 0; j < d; j++ {
			v := s[i*d+j]
			if i == j {
				v--
			}
			dev = math.Max(dev, math.Hypot(real(v), imag(v)))
		}
	}
	if dev > unitaryTol {
		return NoiseRule{}, fmt.Errorf("KRAUS %s: operators are not trace preserving (max |sum K^dagger K - I| = %.2g)", name, dev)
	}
	// K <- K S^(-1/2) (Newton-Schulz), so sum K^dagger K = I exactly.
	y := make([]complex128, d*d)
	for i := 0; i < d; i++ {
		y[i*d+i] = 1
	}
	for it := 0; it < 30 && dev > 1e-13; it++ { // already exact: keep the bits (round trips)
		syy := cmatmul(s, cmatmul(y, y, d), d)
		next := make([]complex128, d*d)
		for i := range next {
			next[i] = -syy[i]
		}
		for i := 0; i < d; i++ {
			next[i*d+i] += 3
		}
		y = cmatmul(y, next, d)
		for i := range y {
			y[i] /= 2
		}
	}
	for k := range ops {
		ops[k] = cmatmul(ops[k], y, d)
	}
	return NoiseRule{Channel: KrausChannel, P: 1, Name: name, Kraus: ops}, nil
}

func krausGram(ops [][]complex128, d int) []complex128 {
	s := make([]complex128, d*d)
	for _, op := range ops {
		for i := 0; i < d; i++ {
			for j := 0; j < d; j++ {
				for m := 0; m < d; m++ {
					s[i*d+j] += complex(real(op[m*d+i]), -imag(op[m*d+i])) * op[m*d+j]
				}
			}
		}
	}
	return s
}

func cmatmul(a, b []complex128, d int) []complex128 {
	out := make([]complex128, d*d)
	for i := 0; i < d; i++ {
		for k := 0; k < d; k++ {
			if a[i*d+k] == 0 {
				continue
			}
			for j := 0; j < d; j++ {
				out[i*d+j] += a[i*d+k] * b[k*d+j]
			}
		}
	}
	return out
}

// scopeKraus applies ON/AT scope tokens to a declared channel.
func scopeKraus(base NoiseRule, scope []string, named map[string]int, line int) (NoiseRule, error) {
	r, err := parseNoiseRule("depolarizing", 0, scope, named, line)
	if err != nil {
		return NoiseRule{}, err
	}
	base.Gates, base.Qubits = r.Gates, r.Qubits
	return base, nil
}
