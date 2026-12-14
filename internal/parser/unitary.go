// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser

import (
	"fmt"
	"math"
	"math/cmplx"
	"strconv"
	"strings"
	"unicode"
)

// MaxUnitaryQubits bounds UNITARY declarations; the exact decomposition
// grows as 4^n two-level rotations.
const MaxUnitaryQubits = 3

// unitaryTol is how far from unitary (or trace preserving) a declared
// matrix may be, so typed decimals such as 0.7071 are accepted; it is
// then made exact (Gram-Schmidt, or K S^(-1/2) for Kraus operators).
const unitaryTol = 1e-4

// parseUnitaryDecl parses `UNITARY name q0 [q1 [q2]] = [[...], ...]`, where
// the matrix may continue over following lines until its brackets close.
// Entries are complex expressions (numbers, i, PI, sqrt, exp, sin, cos,
// + - * / and parentheses). The matrix acts on basis index
// sum(bit_k << k), bit k being parameter k (the engine's convention).
// It returns a gate definition whose body is an exact decomposition into
// U, P, X and CNOT.
func parseUnitaryDecl(line string, lines []string, idx *int) (string, gateDef, error) {
	eq := strings.Index(line, "=")
	if eq < 0 {
		return "", gateDef{}, fmt.Errorf("UNITARY needs `= [[...]]` (UNITARY name q0 [q1 [q2]] = [[a, b], [c, d]])")
	}
	head := strings.Fields(line[:eq])
	if len(head) < 3 {
		return "", gateDef{}, fmt.Errorf("UNITARY needs a name and 1-%d qubit parameters", MaxUnitaryQubits)
	}
	name := strings.ToUpper(head[1])
	if !isIdent(name) {
		return "", gateDef{}, fmt.Errorf("invalid gate name %q", head[1])
	}
	params := head[2:]
	if len(params) > MaxUnitaryQubits {
		return "", gateDef{}, fmt.Errorf("UNITARY %s: at most %d qubits", name, MaxUnitaryQubits)
	}
	for i, p := range params {
		if !isIdent(p) || isGateName(p) {
			return "", gateDef{}, fmt.Errorf("UNITARY %s: invalid qubit parameter %q", name, p)
		}
		for _, q := range params[:i] {
			if q == p {
				return "", gateDef{}, fmt.Errorf("UNITARY %s: qubit parameter %q repeated", name, p)
			}
		}
	}
	text := line[eq+1:]
	for bracketDepth(text) > 0 && *idx < len(lines) { // *idx is the next line
		text += " " + stripComment(lines[*idx])
		*idx++
	}
	u, err := parseMatrix(text)
	if err != nil {
		return "", gateDef{}, fmt.Errorf("UNITARY %s: %w", name, err)
	}
	d := 1 << len(params)
	if len(u) != d {
		return "", gateDef{}, fmt.Errorf("UNITARY %s: %d qubits need a %dx%d matrix, got %d rows", name, len(params), d, d, len(u))
	}
	for _, r := range u {
		if len(r) != d {
			return "", gateDef{}, fmt.Errorf("UNITARY %s: every row needs %d entries", name, d)
		}
	}
	if dev := unitaryDeviation(u); dev > unitaryTol {
		return "", gateDef{}, fmt.Errorf("UNITARY %s: matrix is not unitary (max |U†U - I| = %.2g; write exact entries such as 1/sqrt(2))", name, dev)
	}
	gramSchmidt(u)
	body := decomposeUnitary(u, params)
	if len(body) == 0 {
		body = []string{"BARRIER " + strings.Join(params, " ")} // identity: keep the operands
	}
	return name, gateDef{params: params, body: body}, nil
}

func stripComment(s string) string {
	if i := strings.Index(s, "//"); i >= 0 {
		s = s[:i]
	}
	return s
}

func bracketDepth(s string) int {
	d := 0
	for _, r := range s {
		switch r {
		case '[':
			d++
		case ']':
			d--
		}
	}
	return d
}

// parseMatrix reads [[e, e], [e, e]].
func parseMatrix(s string) ([][]complex128, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") || bracketDepth(s) != 0 {
		return nil, fmt.Errorf("matrix must be written [[a, b], [c, d]]")
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	var rows [][]complex128
	for len(inner) > 0 {
		if inner[0] != '[' {
			return nil, fmt.Errorf("matrix must be written [[a, b], [c, d]]")
		}
		end := strings.Index(inner, "]")
		var row []complex128
		for _, e := range splitTopLevel(inner[1:end]) {
			v, err := evalComplex(e)
			if err != nil {
				return nil, err
			}
			row = append(row, v)
		}
		rows = append(rows, row)
		inner = strings.TrimSpace(inner[end+1:])
		inner = strings.TrimSpace(strings.TrimPrefix(inner, ","))
	}
	return rows, nil
}

func splitTopLevel(s string) []string {
	var out []string
	depth, start := 0, 0
	for i, r := range s {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

// evalComplex evaluates a complex expression.
func evalComplex(src string) (complex128, error) {
	p := &cexpr{s: strings.TrimSpace(src)}
	if p.s == "" {
		return 0, fmt.Errorf("empty matrix entry")
	}
	v, err := p.sum()
	if err != nil {
		return 0, fmt.Errorf("matrix entry %q: %w", src, err)
	}
	p.skip()
	if p.pos != len(p.s) {
		return 0, fmt.Errorf("matrix entry %q: unexpected %q", src, p.s[p.pos:])
	}
	if cmplx.IsNaN(v) || cmplx.IsInf(v) {
		return 0, fmt.Errorf("matrix entry %q is not finite", src)
	}
	return v, nil
}

type cexpr struct {
	s   string
	pos int
}

func (p *cexpr) skip() {
	for p.pos < len(p.s) && p.s[p.pos] == ' ' {
		p.pos++
	}
}

func (p *cexpr) peek() byte {
	p.skip()
	if p.pos < len(p.s) {
		return p.s[p.pos]
	}
	return 0
}

func (p *cexpr) sum() (complex128, error) {
	v, err := p.product()
	for err == nil {
		switch p.peek() {
		case '+':
			p.pos++
			var r complex128
			r, err = p.product()
			v += r
		case '-':
			p.pos++
			var r complex128
			r, err = p.product()
			v -= r
		default:
			return v, nil
		}
	}
	return 0, err
}

func (p *cexpr) product() (complex128, error) {
	v, err := p.unary()
	for err == nil {
		switch p.peek() {
		case '*':
			p.pos++
			var r complex128
			r, err = p.unary()
			v *= r
		case '/':
			p.pos++
			var r complex128
			if r, err = p.unary(); err == nil && r == 0 {
				err = fmt.Errorf("division by zero")
			}
			v /= r
		default:
			return v, nil
		}
	}
	return 0, err
}

func (p *cexpr) unary() (complex128, error) {
	switch p.peek() {
	case '-':
		p.pos++
		v, err := p.unary()
		return -v, err
	case '+':
		p.pos++
		return p.unary()
	}
	return p.atom()
}

func (p *cexpr) atom() (complex128, error) {
	c := p.peek()
	switch {
	case c == '(':
		p.pos++
		v, err := p.sum()
		if err != nil {
			return 0, err
		}
		if p.peek() != ')' {
			return 0, fmt.Errorf("missing )")
		}
		p.pos++
		return v, nil
	case c >= '0' && c <= '9' || c == '.':
		start := p.pos
		for p.pos < len(p.s) {
			ch := p.s[p.pos]
			if ch >= '0' && ch <= '9' || ch == '.' {
				p.pos++
			} else if (ch == 'e' || ch == 'E') && p.pos+1 < len(p.s) && (unicode.IsDigit(rune(p.s[p.pos+1])) || p.s[p.pos+1] == '-' || p.s[p.pos+1] == '+') {
				p.pos += 2
			} else {
				break
			}
		}
		f, err := strconv.ParseFloat(p.s[start:p.pos], 64)
		if err != nil {
			return 0, fmt.Errorf("bad number %q", p.s[start:p.pos])
		}
		if p.pos < len(p.s) && (p.s[p.pos] == 'i' || p.s[p.pos] == 'j') && (p.pos+1 == len(p.s) || !isIdentByte(p.s[p.pos+1])) {
			p.pos++
			return complex(0, f), nil
		}
		return complex(f, 0), nil
	case isIdentByte(c):
		start := p.pos
		for p.pos < len(p.s) && isIdentByte(p.s[p.pos]) {
			p.pos++
		}
		id := strings.ToLower(p.s[start:p.pos])
		switch id {
		case "i", "j":
			return 1i, nil
		case "pi":
			return complex(math.Pi, 0), nil
		case "sqrt", "exp", "sin", "cos":
			if p.peek() != '(' {
				return 0, fmt.Errorf("%s needs (", id)
			}
			arg, err := p.atom()
			if err != nil {
				return 0, err
			}
			switch id {
			case "sqrt":
				return cmplx.Sqrt(arg), nil
			case "exp":
				return cmplx.Exp(arg), nil
			case "sin":
				return cmplx.Sin(arg), nil
			default:
				return cmplx.Cos(arg), nil
			}
		}
		return 0, fmt.Errorf("unknown name %q (use i, PI, sqrt, exp, sin, cos)", p.s[start:p.pos])
	}
	return 0, fmt.Errorf("unexpected %q", string(c))
}

func isIdentByte(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

func unitaryDeviation(u [][]complex128) float64 {
	worst := 0.0
	for i := range u {
		for j := range u {
			var s complex128
			for k := range u {
				s += cmplx.Conj(u[k][i]) * u[k][j]
			}
			if i == j {
				s--
			}
			worst = math.Max(worst, cmplx.Abs(s))
		}
	}
	return worst
}

// gramSchmidt orthonormalises the columns in place.
func gramSchmidt(u [][]complex128) {
	d := len(u)
	for j := 0; j < d; j++ {
		for k := 0; k < j; k++ {
			var dot complex128
			for i := 0; i < d; i++ {
				dot += cmplx.Conj(u[i][k]) * u[i][j]
			}
			for i := 0; i < d; i++ {
				u[i][j] -= dot * u[i][k]
			}
		}
		n := 0.0
		for i := 0; i < d; i++ {
			n += real(u[i][j])*real(u[i][j]) + imag(u[i][j])*imag(u[i][j])
		}
		n = math.Sqrt(n)
		for i := 0; i < d; i++ {
			u[i][j] /= complex(n, 0)
		}
	}
}

// mat2 is a 2x2 complex matrix [[a, b], [c, d]].
type mat2 [4]complex128

func (m mat2) dagger() mat2 {
	return mat2{cmplx.Conj(m[0]), cmplx.Conj(m[2]), cmplx.Conj(m[1]), cmplx.Conj(m[3])}
}

func (m mat2) isIdentity() bool {
	return cmplx.Abs(m[0]-1) < 1e-12 && cmplx.Abs(m[1]) < 1e-12 && cmplx.Abs(m[2]) < 1e-12 && cmplx.Abs(m[3]-1) < 1e-12
}

// sqrtm is the principal square root of a 2x2 unitary.
func (m mat2) sqrtm() mat2 {
	tr, det := m[0]+m[3], m[0]*m[3]-m[1]*m[2]
	disc := cmplx.Sqrt(tr*tr/4 - det)
	l1, l2 := tr/2+disc, tr/2-disc
	s1, s2 := cmplx.Sqrt(l1), cmplx.Sqrt(l2)
	if cmplx.Abs(l1-l2) < 1e-12 { // normal with a repeated eigenvalue: a multiple of I
		return mat2{s1, 0, 0, s1}
	}
	// Sylvester: sqrt(M) = s1 (M - l2 I)/(l1 - l2) + s2 (M - l1 I)/(l2 - l1)
	var out mat2
	id := mat2{1, 0, 0, 1}
	for k := range out {
		out[k] = (s1*(m[k]-l2*id[k]) - s2*(m[k]-l1*id[k])) / (l1 - l2)
	}
	return out
}

// zyz writes m = exp(i*alpha) * U(theta, phi, lambda).
func (m mat2) zyz() (alpha, theta, phi, lambda float64) {
	c, s := cmplx.Abs(m[0]), cmplx.Abs(m[2])
	theta = 2 * math.Atan2(s, c)
	switch {
	case s < 1e-12:
		alpha = cmplx.Phase(m[0])
		lambda = cmplx.Phase(m[3]) - alpha
	case c < 1e-12:
		alpha = cmplx.Phase(-m[1]) // lambda = 0
		phi = cmplx.Phase(m[2]) - alpha
	default:
		alpha = cmplx.Phase(m[0])
		phi = cmplx.Phase(m[2]) - alpha
		lambda = cmplx.Phase(-m[1]) - alpha
	}
	return
}

func fmtAngle(x float64) string {
	x = math.Remainder(x, 2*math.Pi)
	if math.Abs(x) < 1e-15 {
		x = 0
	}
	return strconv.FormatFloat(x, 'g', 17, 64)
}

// ctrlGate emits a multi-controlled m on target (controls all active-high).
func ctrlGate(m mat2, controls []string, target string) []string {
	if m.isIdentity() {
		return nil
	}
	alpha, theta, phi, lambda := m.zyz()
	switch len(controls) {
	case 0:
		return []string{fmt.Sprintf("U %s %s %s %s", fmtAngle(theta), fmtAngle(phi), fmtAngle(lambda), target)}
	case 1:
		c := controls[0]
		// qelib1 cu3, plus P(alpha) on the control for the global phase of m.
		var out []string
		if a := alpha + (lambda+phi)/2; math.Abs(math.Remainder(a, 2*math.Pi)) > 1e-15 {
			out = append(out, fmt.Sprintf("P %s %s", fmtAngle(a), c))
		}
		if a := (lambda - phi) / 2; math.Abs(math.Remainder(a, 2*math.Pi)) > 1e-15 {
			out = append(out, fmt.Sprintf("P %s %s", fmtAngle(a), target))
		}
		out = append(out,
			fmt.Sprintf("CNOT %s %s", c, target),
			fmt.Sprintf("U %s 0 %s %s", fmtAngle(-theta/2), fmtAngle(-(phi+lambda)/2), target),
			fmt.Sprintf("CNOT %s %s", c, target),
			fmt.Sprintf("U %s %s 0 %s", fmtAngle(theta/2), fmtAngle(phi), target))
		return out
	default:
		// Barenco et al. Lemma 7.1 with V^2 = m, recursively.
		v := m.sqrtm()
		last, rest := controls[len(controls)-1], controls[:len(controls)-1]
		var out []string
		out = append(out, ctrlGate(v, []string{last}, target)...)
		out = append(out, mcxLines(rest, last)...)
		out = append(out, ctrlGate(v.dagger(), []string{last}, target)...)
		out = append(out, mcxLines(rest, last)...)
		out = append(out, ctrlGate(v, rest, target)...)
		return out
	}
}

func mcxLines(controls []string, target string) []string {
	switch len(controls) {
	case 1:
		return []string{fmt.Sprintf("CNOT %s %s", controls[0], target)}
	case 2:
		return []string{fmt.Sprintf("CCX %s %s %s", controls[0], controls[1], target)}
	}
	return []string{fmt.Sprintf("MCX %s %s", strings.Join(controls, " "), target)}
}

// decomposeUnitary writes u (exactly unitary) as two-level rotations on
// Gray-code neighbours, each a multi-controlled single-qubit gate.
func decomposeUnitary(u [][]complex128, params []string) []string {
	n := len(params)
	d := 1 << n
	if n == 1 {
		return ctrlGate(mat2{u[0][0], u[0][1], u[1][0], u[1][1]}, nil, params[0])
	}
	if n == 2 {
		if out, err := decomposeTwoQubit(u, params[0], params[1]); err == nil {
			return out
		}
		// Fall back to Givens rotations (exact, more CNOTs).
	}
	if n == 3 {
		if out, err := decomposeThreeQubit(u, params[0], params[1], params[2]); err == nil {
			return out
		}
		// Fall back to Givens rotations (exact, more CNOTs).
	}
	gray := make([]int, d)
	for k := range gray {
		gray[k] = k ^ (k >> 1)
	}
	v := make([][]complex128, d)
	for i := range u {
		v[i] = append([]complex128(nil), u[i]...)
	}
	type step struct {
		lo, hi int  // basis states (lo has the target bit clear)
		w      mat2 // acts on (lo, hi)
	}
	var steps []step
	apply := func(i, j int, w mat2) { // rows i, j of v <- w * (row i; row j)
		for c := 0; c < d; c++ {
			a, b := v[i][c], v[j][c]
			v[i][c], v[j][c] = w[0]*a+w[1]*b, w[2]*a+w[3]*b
		}
	}
	record := func(i, j int, w mat2) {
		if i > j { // order the pair so lo has the differing bit clear
			i, j = j, i
			w = mat2{w[3], w[2], w[1], w[0]}
		}
		steps = append(steps, step{i, j, w})
	}
	for col := 0; col < d-1; col++ {
		for m := d - 1; m > col; m-- {
			p, r := gray[m-1], gray[m]
			a, b := v[p][gray[col]], v[r][gray[col]]
			if cmplx.Abs(b) < 1e-14 {
				continue
			}
			nrm := complex(math.Hypot(cmplx.Abs(a), cmplx.Abs(b)), 0)
			w := mat2{cmplx.Conj(a) / nrm, cmplx.Conj(b) / nrm, -b / nrm, a / nrm}
			apply(p, r, w)
			record(p, r, w)
		}
	}
	// v is now diagonal; clear its phases relative to gray[0].
	for m := 1; m < d; m++ { // gray[m-1] already carries gray[0]'s phase
		p, r := gray[m-1], gray[m]
		ph := v[r][r] / v[p][p]
		w := mat2{1, 0, 0, cmplx.Conj(ph) / complex(cmplx.Abs(ph), 0)}
		if w.isIdentity() {
			continue
		}
		apply(p, r, w)
		record(p, r, w)
	}
	// u = steps[0]^† ... steps[k]^† (up to global phase): apply the last
	// step's inverse first.
	var out []string
	for s := len(steps) - 1; s >= 0; s-- {
		st := steps[s]
		bit := 0
		for (st.lo^st.hi)>>bit != 1 {
			bit++
		}
		var controls, flips []string
		for q := 0; q < n; q++ {
			if q == bit {
				continue
			}
			controls = append(controls, params[q])
			if st.lo>>q&1 == 0 {
				flips = append(flips, params[q])
			}
		}
		body := ctrlGate(st.w.dagger(), controls, params[bit])
		if len(body) == 0 {
			continue
		}
		for _, f := range flips {
			out = append(out, "X "+f)
		}
		out = append(out, body...)
		for _, f := range flips {
			out = append(out, "X "+f)
		}
	}
	return out
}
