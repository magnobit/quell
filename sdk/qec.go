// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strconv"
)

// BitMatrix is a dense binary matrix (rows of 0/1 bytes).
type BitMatrix [][]byte

// MarshalJSON writes rows of 0/1 numbers (not base64).
func (m BitMatrix) MarshalJSON() ([]byte, error) {
	b := []byte{'['}
	for i, r := range m {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, '[')
		for j, x := range r {
			if j > 0 {
				b = append(b, ',')
			}
			b = append(b, '0'+x)
		}
		b = append(b, ']')
	}
	return append(b, ']'), nil
}

func (m BitMatrix) cols() int {
	if len(m) == 0 {
		return 0
	}
	return len(m[0])
}

func (m BitMatrix) clone() BitMatrix {
	out := make(BitMatrix, len(m))
	for i, r := range m {
		out[i] = append([]byte(nil), r...)
	}
	return out
}

// MulVec returns m*v over GF(2).
func (m BitMatrix) MulVec(v []byte) []byte {
	out := make([]byte, len(m))
	for i, r := range m {
		var s byte
		for j, b := range r {
			s ^= b & v[j]
		}
		out[i] = s
	}
	return out
}

// Rank is the GF(2) rank.
func (m BitMatrix) Rank() int {
	a := m.clone()
	rank := 0
	for col := 0; col < a.cols() && rank < len(a); col++ {
		p := -1
		for r := rank; r < len(a); r++ {
			if a[r][col] == 1 {
				p = r
				break
			}
		}
		if p < 0 {
			continue
		}
		a[rank], a[p] = a[p], a[rank]
		for r := range a {
			if r != rank && a[r][col] == 1 {
				for j := range a[r] {
					a[r][j] ^= a[rank][j]
				}
			}
		}
		rank++
	}
	return rank
}

// Kernel returns a basis of {v : m v = 0} for vectors of length n (n is
// needed when m has no rows).
func (m BitMatrix) Kernel(n int) BitMatrix {
	a := m.clone()
	var pivots []int
	rank := 0
	for col := 0; col < n && rank < len(a); col++ {
		p := -1
		for r := rank; r < len(a); r++ {
			if a[r][col] == 1 {
				p = r
				break
			}
		}
		if p < 0 {
			continue
		}
		a[rank], a[p] = a[p], a[rank]
		for r := range a {
			if r != rank && a[r][col] == 1 {
				for j := range a[r] {
					a[r][j] ^= a[rank][j]
				}
			}
		}
		pivots = append(pivots, col)
		rank++
	}
	isPivot := map[int]int{}
	for i, c := range pivots {
		isPivot[c] = i
	}
	var out BitMatrix
	for free := 0; free < n; free++ {
		if _, ok := isPivot[free]; ok {
			continue
		}
		v := make([]byte, n)
		v[free] = 1
		for i, c := range pivots {
			v[c] = a[i][free]
		}
		out = append(out, v)
	}
	return out
}

// CSSCode is a CSS stabilizer code: HX rows are X-type checks (they detect
// Z errors), HZ rows are Z-type checks (they detect X errors). LX and LZ
// are logical operators, computed from the checks.
type CSSCode struct {
	Name   string
	N, K   int
	HX, HZ BitMatrix
	LX, LZ BitMatrix
}

// NewCSSCode validates the checks (HX HZ^T = 0) and derives the logicals.
func NewCSSCode(name string, hx, hz BitMatrix) (*CSSCode, error) {
	n := max(hx.cols(), hz.cols())
	for _, m := range []BitMatrix{hx, hz} {
		for _, r := range m {
			if len(r) != n {
				return nil, fmt.Errorf("sdk: check rows must all have %d columns", n)
			}
			for _, b := range r {
				if b > 1 {
					return nil, fmt.Errorf("sdk: checks must be 0/1")
				}
			}
		}
	}
	for _, x := range hx {
		for _, z := range hz {
			var s byte
			for j := range x {
				s ^= x[j] & z[j]
			}
			if s != 0 {
				return nil, fmt.Errorf("sdk: an X check and a Z check anticommute; not a valid CSS code")
			}
		}
	}
	c := &CSSCode{Name: name, N: n, HX: hx, HZ: hz}
	c.K = n - hx.Rank() - hz.Rank()
	c.LX = quotient(hz.Kernel(n), hx) // commute with Z checks, not X stabilizers
	c.LZ = quotient(hx.Kernel(n), hz)
	if len(c.LX) != c.K || len(c.LZ) != c.K {
		return nil, fmt.Errorf("sdk: internal error deriving logicals (%d, %d, k=%d)", len(c.LX), len(c.LZ), c.K)
	}
	return c, nil
}

// quotient picks vectors of span not in the row space of stab.
func quotient(span, stab BitMatrix) BitMatrix {
	base := stab.clone()
	r := base.Rank()
	var out BitMatrix
	for _, v := range span {
		trial := append(base.clone(), v)
		if tr := trial.Rank(); tr > r {
			base, r = trial, tr
			out = append(out, v)
		}
	}
	return out
}

func identityBits(n int) BitMatrix {
	m := make(BitMatrix, n)
	for i := range m {
		m[i] = make([]byte, n)
		m[i][i] = 1
	}
	return m
}

// RepetitionChecks is the (n-1) x n parity-check matrix of the classical
// repetition code.
func RepetitionChecks(n int) BitMatrix {
	m := make(BitMatrix, n-1)
	for i := range m {
		m[i] = make([]byte, n)
		m[i][i], m[i][i+1] = 1, 1
	}
	return m
}

// RepetitionCode is the n-qubit bit-flip code (Z checks only).
func RepetitionCode(n int) (*CSSCode, error) {
	if n < 3 {
		return nil, fmt.Errorf("sdk: repetition code needs n >= 3")
	}
	return NewCSSCode(fmt.Sprintf("repetition-%d", n), nil, RepetitionChecks(n))
}

// SteaneCode is the [[7,1,3]] code.
func SteaneCode() (*CSSCode, error) {
	h := BitMatrix{{0, 0, 0, 1, 1, 1, 1}, {0, 1, 1, 0, 0, 1, 1}, {1, 0, 1, 0, 1, 0, 1}}
	return NewCSSCode("steane", h, h.clone())
}

// SurfaceCode is the rotated surface code of odd distance d (d*d qubits,
// qubit (row, col) = row*d + col).
func SurfaceCode(d int) (*CSSCode, error) {
	if d < 3 || d%2 == 0 {
		return nil, fmt.Errorf("sdk: surface code distance must be odd and >= 3")
	}
	q := func(r, c int) int { return r*d + c }
	var hx, hz BitMatrix
	add := func(m *BitMatrix, qs []int) {
		row := make([]byte, d*d)
		for _, x := range qs {
			row[x] = 1
		}
		*m = append(*m, row)
	}
	// Faces between rows r, r+1 and columns c, c+1, r, c in -1..d-1.
	for r := -1; r < d; r++ {
		for c := -1; c < d; c++ {
			var qs []int
			for _, rc := range [][2]int{{r, c}, {r, c + 1}, {r + 1, c}, {r + 1, c + 1}} {
				if rc[0] >= 0 && rc[0] < d && rc[1] >= 0 && rc[1] < d {
					qs = append(qs, q(rc[0], rc[1]))
				}
			}
			xType := (r+c)%2 != 0
			switch {
			case len(qs) == 4:
				if xType {
					add(&hx, qs)
				} else {
					add(&hz, qs)
				}
			case len(qs) == 2 && (r == -1 || r == d-1) && xType && c >= 0 && c < d-1:
				add(&hx, qs) // X boundary checks on top and bottom
			case len(qs) == 2 && (c == -1 || c == d-1) && !xType && r >= 0 && r < d-1:
				add(&hz, qs) // Z boundary checks on left and right
			}
		}
	}
	return NewCSSCode(fmt.Sprintf("rotated-surface-%d", d), hx, hz)
}

// HypergraphProduct builds the CSS code HGP(H1, H2) (Tillich-Zemor), the
// standard qLDPC construction: HX = [H1 (x) I | I (x) H2^T],
// HZ = [I (x) H2 | H1^T (x) I].
func HypergraphProduct(h1, h2 BitMatrix) (*CSSCode, error) {
	m1, n1, m2, n2 := len(h1), h1.cols(), len(h2), h2.cols()
	kron := func(a, b BitMatrix) BitMatrix {
		out := make(BitMatrix, len(a)*len(b))
		for i := range a {
			for k := range b {
				row := make([]byte, a.cols()*b.cols())
				for j, x := range a[i] {
					if x == 0 {
						continue
					}
					for l, y := range b[k] {
						row[j*b.cols()+l] = y
					}
				}
				out[i*len(b)+k] = row
			}
		}
		return out
	}
	transpose := func(a BitMatrix) BitMatrix {
		out := make(BitMatrix, a.cols())
		for j := range out {
			out[j] = make([]byte, len(a))
			for i := range a {
				out[j][i] = a[i][j]
			}
		}
		return out
	}
	hstack := func(a, b BitMatrix) BitMatrix {
		out := make(BitMatrix, len(a))
		for i := range a {
			out[i] = append(append([]byte(nil), a[i]...), b[i]...)
		}
		return out
	}
	hx := hstack(kron(h1, identityBits(n2)), kron(identityBits(m1), transpose(h2)))
	hz := hstack(kron(identityBits(n1), h2), kron(transpose(h1), identityBits(m2)))
	return NewCSSCode(fmt.Sprintf("hgp-%d", n1*n2+m1*m2), hx, hz)
}

// QECCode builds a named code: repetition (n), steane, surface (distance),
// hgp-repetition (n: HGP of two repetition codes).
func QECCode(family string, size int) (*CSSCode, error) {
	switch family {
	case "repetition":
		return RepetitionCode(size)
	case "steane":
		return SteaneCode()
	case "surface", "rotated-surface":
		return SurfaceCode(size)
	case "hgp-repetition":
		if size < 2 {
			return nil, fmt.Errorf("sdk: hgp-repetition needs n >= 2")
		}
		return HypergraphProduct(RepetitionChecks(size), RepetitionChecks(size))
	}
	return nil, fmt.Errorf("sdk: unknown code family %q (repetition, steane, surface, hgp-repetition)", family)
}

// BPDecoder decodes syndromes of a binary check matrix H (H e = s) by
// sum-product belief propagation, optionally followed by ordered-statistics
// decoding with a combination sweep (OSD-CS), which always returns a
// correction matching the syndrome when one exists.
type BPDecoder struct {
	H        BitMatrix
	Priors   []float64 // per-bit error probability
	MaxIters int       // default 50
	OSD      bool
	OSDOrder int     // combination-sweep depth (default 7)
	rows     [][]int // bits in each check
	cols     [][]int // checks on each bit
}

// NewBPDecoder prepares a decoder; prior is used for every bit when priors is nil.
func NewBPDecoder(h BitMatrix, prior float64, osd bool) (*BPDecoder, error) {
	if len(h) == 0 || h.cols() == 0 {
		return nil, fmt.Errorf("sdk: empty check matrix")
	}
	if prior <= 0 || prior >= 0.5 {
		return nil, fmt.Errorf("sdk: prior must be in (0, 0.5)")
	}
	d := &BPDecoder{H: h, MaxIters: 50, OSD: osd, OSDOrder: 7, rows: make([][]int, len(h)), cols: make([][]int, h.cols())}
	d.Priors = make([]float64, h.cols())
	for j := range d.Priors {
		d.Priors[j] = prior
	}
	for i, r := range h {
		if len(r) != h.cols() {
			return nil, fmt.Errorf("sdk: ragged check matrix")
		}
		for j, b := range r {
			if b == 1 {
				d.rows[i] = append(d.rows[i], j)
				d.cols[j] = append(d.cols[j], i)
			}
		}
	}
	return d, nil
}

// DecodeResult is one decoded syndrome.
type DecodeResult struct {
	Correction []byte
	Converged  bool // BP matched the syndrome
	UsedOSD    bool // the returned correction came from OSD
	Iterations int
}

// Decode returns an estimated error e with H e = s (when BP converges or
// OSD is enabled and a solution exists).
func (d *BPDecoder) Decode(s []byte) (DecodeResult, error) {
	if len(s) != len(d.H) {
		return DecodeResult{}, fmt.Errorf("sdk: syndrome has %d bits, want %d", len(s), len(d.H))
	}
	n := len(d.cols)
	prior := make([]float64, n)
	for j, p := range d.Priors {
		prior[j] = math.Log((1 - p) / p)
	}
	// msg[i][k]: check i -> bit rows[i][k]; q[i][k]: bit -> check.
	msg := make([][]float64, len(d.H))
	q := make([][]float64, len(d.H))
	for i, r := range d.rows {
		msg[i] = make([]float64, len(r))
		q[i] = make([]float64, len(r))
		for k, j := range r {
			q[i][k] = prior[j]
		}
	}
	pos := make([]map[int]int, n) // bit j: check i -> index k in rows[i]
	for i, r := range d.rows {
		for k, j := range r {
			if pos[j] == nil {
				pos[j] = map[int]int{}
			}
			pos[j][i] = k
		}
	}
	post := make([]float64, n)
	e := make([]byte, n)
	res := DecodeResult{}
	for it := 1; it <= d.MaxIters; it++ {
		res.Iterations = it
		for i, r := range d.rows { // check update (tanh rule)
			for k := range r {
				prod := 1.0
				for k2 := range r {
					if k2 != k {
						prod *= math.Tanh(q[i][k2] / 2)
					}
				}
				prod = math.Max(-0.999999999999, math.Min(0.999999999999, prod))
				v := 2 * math.Atanh(prod)
				if s[i] == 1 {
					v = -v
				}
				msg[i][k] = v
			}
		}
		for j := 0; j < n; j++ { // bit update and hard decision
			post[j] = prior[j]
			for _, i := range d.cols[j] {
				post[j] += msg[i][pos[j][i]]
			}
			if post[j] < 0 {
				e[j] = 1
			} else {
				e[j] = 0
			}
			for _, i := range d.cols[j] {
				k := pos[j][i]
				q[i][k] = post[j] - msg[i][k]
			}
		}
		if equalBits(d.H.MulVec(e), s) {
			res.Converged = true
			break
		}
	}
	res.Correction = append([]byte(nil), e...)
	if !d.OSD {
		return res, nil
	}
	// BP can converge to a valid but heavy correction (flooding on short
	// cycles), so with OSD enabled the cheaper of the two solutions wins.
	weight := make([]float64, n)
	for j, p := range d.Priors {
		weight[j] = math.Log((1 - p) / p)
	}
	sol, ok := osdCS(d.H, s, post, weight, d.OSDOrder)
	if !ok {
		if res.Converged {
			return res, nil
		}
		return res, fmt.Errorf("sdk: syndrome is not in the column space of H")
	}
	if !res.Converged || bitCost(sol, weight) < bitCost(e, weight)-1e-12 {
		res.Correction, res.UsedOSD = sol, true
	}
	return res, nil
}

func bitCost(e []byte, w []float64) float64 {
	c := 0.0
	for j, b := range e {
		if b == 1 {
			c += w[j]
		}
	}
	return c
}

// osdCS solves H e = s by ordered-statistics decoding with a combination
// sweep (OSD-CS): columns are ordered most-likely-error first (lowest
// posterior LLR), an information set is found by Gaussian elimination, and
// besides the order-0 solution every single non-pivot bit and every pair
// among the first `order` non-pivot bits is tried; the solution with the
// smallest prior-weighted cost wins.
func osdCS(h BitMatrix, s []byte, post, weight []float64, order int) ([]byte, bool) {
	n := h.cols()
	cols := make([]int, n)
	for j := range cols {
		cols[j] = j
	}
	sort.SliceStable(cols, func(a, b int) bool { return post[cols[a]] < post[cols[b]] })
	m := len(h)
	a := make(BitMatrix, m) // columns permuted, augmented with s
	for i := range a {
		a[i] = make([]byte, n+1)
		for c, j := range cols {
			a[i][c] = h[i][j]
		}
		a[i][n] = s[i]
	}
	var pivots []int
	isPivot := make([]bool, n)
	rank := 0
	for col := 0; col < n && rank < m; col++ {
		p := -1
		for r := rank; r < m; r++ {
			if a[r][col] == 1 {
				p = r
				break
			}
		}
		if p < 0 {
			continue
		}
		a[rank], a[p] = a[p], a[rank]
		for r := range a {
			if r != rank && a[r][col] == 1 {
				for j := range a[r] {
					a[r][j] ^= a[rank][j]
				}
			}
		}
		pivots = append(pivots, col)
		isPivot[col] = true
		rank++
	}
	for r := rank; r < m; r++ {
		if a[r][n] == 1 {
			return nil, false
		}
	}
	var free []int
	for c := 0; c < n; c++ {
		if !isPivot[c] {
			free = append(free, c)
		}
	}
	// solve returns the error (in original column order) and its cost when
	// the listed free columns are set to 1.
	solve := func(set []int) ([]byte, float64) {
		e := make([]byte, n)
		cost := 0.0
		for _, c := range set {
			e[cols[c]] = 1
			cost += weight[cols[c]]
		}
		for i, pc := range pivots {
			b := a[i][n]
			for _, c := range set {
				b ^= a[i][c]
			}
			if b == 1 {
				e[cols[pc]] = 1
				cost += weight[cols[pc]]
			}
		}
		return e, cost
	}
	best, bestCost := solve(nil)
	try := func(set []int) {
		if e, c := solve(set); c < bestCost-1e-12 {
			best, bestCost = e, c
		}
	}
	for _, c := range free {
		try([]int{c})
	}
	lim := min(order, len(free))
	for x := 0; x < lim; x++ {
		for y := x + 1; y < lim; y++ {
			try([]int{free[x], free[y]})
		}
	}
	return best, true
}

func equalBits(a, b []byte) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// CodeCapacityResult is a Monte Carlo logical error estimate.
type CodeCapacityResult struct {
	Code          string
	Noise         string
	P             float64
	Shots         int
	Failures      int
	LogicalRate   float64
	Low, High     float64 // 95% Wilson interval
	BPConvergence float64 // fraction of decodes BP solved alone
}

// CodeCapacity samples independent errors on every qubit (noise
// "bit_flip": X with probability p; "depolarizing": X, Y or Z each p/3),
// decodes X and Z parts separately with BP(+OSD) and counts logical
// failures (a residual that commutes with the checks but flips a logical).
func CodeCapacity(ctx context.Context, code *CSSCode, noise string, p float64, shots int, osd bool, seed int64) (*CodeCapacityResult, error) {
	if p <= 0 || p >= 0.5 || shots < 1 {
		return nil, fmt.Errorf("sdk: need 0 < p < 0.5 and shots >= 1")
	}
	if noise != "bit_flip" && noise != "depolarizing" {
		return nil, fmt.Errorf("sdk: noise must be bit_flip or depolarizing")
	}
	px := p
	if noise == "depolarizing" {
		px = 2 * p / 3 // marginal X (or Z) component
	}
	var decX, decZ *BPDecoder
	var err error
	if len(code.HZ) > 0 {
		if decX, err = NewBPDecoder(code.HZ, px, osd); err != nil { // X errors seen by Z checks
			return nil, err
		}
	}
	if noise == "depolarizing" && len(code.HX) > 0 {
		if decZ, err = NewBPDecoder(code.HX, px, osd); err != nil {
			return nil, err
		}
	}
	rng := rand.New(rand.NewSource(seed))
	res := &CodeCapacityResult{Code: code.Name, Noise: noise, P: p, Shots: shots}
	decodes, converged := 0, 0
	for s := 0; s < shots; s++ {
		if s&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		ex := make([]byte, code.N)
		ez := make([]byte, code.N)
		for j := 0; j < code.N; j++ {
			if rng.Float64() < p {
				switch {
				case noise == "bit_flip":
					ex[j] = 1
				default:
					switch rng.Intn(3) {
					case 0:
						ex[j] = 1
					case 1:
						ex[j], ez[j] = 1, 1
					default:
						ez[j] = 1
					}
				}
			}
		}
		fail := false
		check := func(dec *BPDecoder, e []byte, logical BitMatrix) error {
			if dec == nil {
				if len(logical) > 0 && anyBit(logical.MulVec(e)) {
					fail = true
				}
				return nil
			}
			r, err := dec.Decode(dec.H.MulVec(e))
			if err != nil {
				return err
			}
			decodes++
			if r.Converged {
				converged++
			}
			resid := make([]byte, code.N)
			for j := range resid {
				resid[j] = e[j] ^ r.Correction[j]
			}
			if anyBit(dec.H.MulVec(resid)) || anyBit(logical.MulVec(resid)) {
				fail = true
			}
			return nil
		}
		if err := check(decX, ex, code.LZ); err != nil { // X residual flips a logical if it anticommutes with LZ
			return nil, err
		}
		if noise == "depolarizing" {
			if err := check(decZ, ez, code.LX); err != nil {
				return nil, err
			}
		}
		if fail {
			res.Failures++
		}
	}
	res.LogicalRate = float64(res.Failures) / float64(shots)
	res.Low, res.High = wilson(res.Failures, shots)
	if decodes > 0 {
		res.BPConvergence = float64(converged) / float64(decodes)
	}
	return res, nil
}

func anyBit(v []byte) bool {
	for _, b := range v {
		if b != 0 {
			return true
		}
	}
	return false
}

func wilson(k, n int) (float64, float64) {
	z := 1.959963984540054
	p := float64(k) / float64(n)
	den := 1 + z*z/float64(n)
	mid := (p + z*z/(2*float64(n))) / den
	half := z * math.Sqrt(p*(1-p)/float64(n)+z*z/(4*float64(n)*float64(n))) / den
	return math.Max(0, mid-half), math.Min(1, mid+half)
}

// QECSpec is the transport form of a QEC request: the code, and optionally
// a code-capacity estimate (when P > 0).
type QECSpec struct {
	Family string  `json:"family"`
	Size   int     `json:"size,omitempty"`
	Noise  string  `json:"noise,omitempty"` // bit_flip (default) or depolarizing
	P      float64 `json:"p,omitempty"`
	Shots  int     `json:"shots,omitempty"` // default 10000, at most 1000000
	NoOSD  bool    `json:"no_osd,omitempty"`
	Seed   string  `json:"seed,omitempty"` // decimal int64, as a string
}

// QECFromSpec builds the code and, when P > 0, estimates its logical error rate.
func QECFromSpec(ctx context.Context, spec QECSpec) (map[string]any, error) {
	code, err := QECCode(spec.Family, spec.Size)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"name": code.Name, "n": code.N, "k": code.K, "hx": code.HX, "hz": code.HZ, "lx": code.LX, "lz": code.LZ}
	if spec.P == 0 {
		return out, nil
	}
	noise := spec.Noise
	if noise == "" {
		noise = "bit_flip"
	}
	shots := spec.Shots
	if shots == 0 {
		shots = 10000
	}
	if shots > 1000000 {
		return nil, fmt.Errorf("sdk: at most 1000000 shots")
	}
	var seed int64 = 1
	if spec.Seed != "" {
		if seed, err = strconv.ParseInt(spec.Seed, 10, 64); err != nil {
			return nil, fmt.Errorf("sdk: seed must be a decimal integer")
		}
	}
	r, err := CodeCapacity(ctx, code, noise, spec.P, shots, !spec.NoOSD, seed)
	if err != nil {
		return nil, err
	}
	out["code_capacity"] = map[string]any{"noise": r.Noise, "p": r.P, "shots": r.Shots, "failures": r.Failures, "logical_error_rate": r.LogicalRate, "ci95": []float64{r.Low, r.High}, "bp_convergence": r.BPConvergence, "decoder": map[bool]string{true: "bp", false: "bp+osd-cs"}[spec.NoOSD]}
	return out, nil
}
