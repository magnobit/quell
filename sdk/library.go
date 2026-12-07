// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Library circuits. Each returns a *Circuit you can extend before calling
// Program(); none of them adds a final measurement unless noted.

// GHZ prepares (|0...0> + |1...1>)/sqrt(2) and measures every qubit.
func GHZ(n int) *Circuit {
	c := NewCircuit(n).H(0)
	for q := 0; q+1 < n; q++ {
		c.CNOT(q, q+1)
	}
	return c.MeasureAll()
}

// QFT appends the quantum Fourier transform (or its inverse) on qubits
// 0..n-1 of c, including the final qubit reversal, with qubit 0 as the least
// significant bit.
func QFT(c *Circuit, n int, inverse bool) *Circuit {
	type step struct {
		kind  string
		a, b  int
		angle float64
	}
	var steps []step
	for j := n - 1; j >= 0; j-- {
		steps = append(steps, step{kind: "H", a: j})
		for k := j - 1; k >= 0; k-- {
			steps = append(steps, step{kind: "CP", a: k, b: j, angle: math.Pi / math.Pow(2, float64(j-k))})
		}
	}
	for q := 0; q < n/2; q++ {
		steps = append(steps, step{kind: "SWAP", a: q, b: n - 1 - q})
	}
	if inverse {
		for i, j := 0, len(steps)-1; i < j; i, j = i+1, j-1 {
			steps[i], steps[j] = steps[j], steps[i]
		}
	}
	for _, s := range steps {
		switch s.kind {
		case "H":
			c.H(s.a)
		case "CP":
			a := s.angle
			if inverse {
				a = -a
			}
			c.CP(a, s.a, s.b)
		case "SWAP":
			c.SWAP(s.a, s.b)
		}
	}
	return c
}

// QFTCircuit is QFT on n fresh qubits followed by measurement.
func QFTCircuit(n int, inverse bool) *Circuit {
	return QFT(NewCircuit(n), n, inverse).MeasureAll()
}

// mcz applies a Z phase to |1...1> on qubits using the ancillas (V-chain of
// Toffolis, uncomputed afterwards); len(ancillas) must be >= len(qubits)-2.
func mcz(c *Circuit, qubits, ancillas []int) {
	switch len(qubits) {
	case 1:
		c.Z(qubits[0])
		return
	case 2:
		c.CZ(qubits[0], qubits[1])
		return
	}
	target := qubits[len(qubits)-1]
	controls := qubits[:len(qubits)-1]
	// AND the controls into a chain of ancillas, then a controlled Z
	// (H CNOT H) from the last ancilla onto the target.
	var chain []int
	last := controls[0]
	for i := 1; i < len(controls); i++ {
		a := ancillas[i-1]
		c.CCX(last, controls[i], a)
		chain = append(chain, a)
		last = a
	}
	c.CZ(last, target)
	for i := len(controls) - 1; i >= 1; i-- {
		prev := controls[0]
		if i >= 2 {
			prev = chain[i-2]
		}
		c.CCX(prev, controls[i], chain[i-1])
	}
}

// Grover searches n qubits for the marked basis states (bit q of each value
// is qubit q). iterations <= 0 picks the optimal floor(pi/4 sqrt(N/M)).
// Qubits n..2n-3 are ancillas for the multi-controlled phase (n >= 3) and
// always read 0; the answer is in the rightmost n bits.
func Grover(n int, marked []int, iterations int) (*Circuit, error) {
	if n < 2 || n > 12 {
		return nil, fmt.Errorf("sdk: Grover supports 2..12 search qubits")
	}
	if len(marked) == 0 {
		return nil, fmt.Errorf("sdk: Grover needs at least one marked state")
	}
	seen := map[int]bool{}
	for _, m := range marked {
		if m < 0 || m >= 1<<n || seen[m] {
			return nil, fmt.Errorf("sdk: marked state %d is invalid or repeated", m)
		}
		seen[m] = true
	}
	if iterations <= 0 {
		iterations = int(math.Floor(math.Pi / 4 * math.Sqrt(float64(int(1)<<n)/float64(len(marked)))))
		if iterations < 1 {
			iterations = 1
		}
	}
	anc := max(0, n-2)
	c := NewCircuit(n + anc)
	data := make([]int, n)
	ancillas := make([]int, anc)
	for i := range data {
		data[i] = i
	}
	for i := range ancillas {
		ancillas[i] = n + i
	}
	c.H(data...)
	flip := func(m int) {
		for q := 0; q < n; q++ {
			if m>>q&1 == 0 {
				c.X(q)
			}
		}
	}
	for it := 0; it < iterations; it++ {
		for _, m := range marked { // oracle: phase -1 on each marked state
			flip(m)
			mcz(c, data, ancillas)
			flip(m)
		}
		c.H(data...).X(data...) // diffusion: reflect about the uniform state
		mcz(c, data, ancillas)
		c.X(data...).H(data...)
	}
	return c.MeasureAll(), nil // ancillas read 0
}

// QAOAMaxCut is a depth-p QAOA ansatz for MaxCut on an n-node graph, with
// parameters gamma0..gamma{p-1} and beta0..beta{p-1} and the observable
// "cost" = sum over edges of 0.5*Z_i*Z_j (minimising it maximises the cut).
func QAOAMaxCut(n int, edges [][2]int, p int) (*Circuit, error) {
	if p < 1 || len(edges) == 0 {
		return nil, fmt.Errorf("sdk: QAOA needs depth >= 1 and at least one edge")
	}
	terms := make([]string, len(edges))
	seen := map[[2]int]bool{}
	for i, e := range edges {
		if e[0] < 0 || e[1] < 0 || e[0] >= n || e[1] >= n || e[0] == e[1] {
			return nil, fmt.Errorf("sdk: edge %v is outside 0..%d", e, n-1)
		}
		key := [2]int{min(e[0], e[1]), max(e[0], e[1])}
		if seen[key] {
			return nil, fmt.Errorf("sdk: duplicate edge %v", e)
		}
		seen[key] = true
		terms[i] = fmt.Sprintf("0.5 * Z(%d) * Z(%d)", e[0], e[1])
	}
	c := NewCircuit(n).Observable("cost", strings.Join(terms, " + "))
	all := make([]int, n)
	for i := range all {
		all[i] = i
	}
	c.H(all...)
	for layer := 0; layer < p; layer++ {
		g, b := fmt.Sprintf("gamma%d", layer), fmt.Sprintf("beta%d", layer)
		for _, e := range edges {
			c.RZZ(g, e[0], e[1])
		}
		for q := 0; q < n; q++ {
			c.RX(b, q)
		}
	}
	return c.MeasureAll(), nil
}

// HardwareEfficient is a layered RY-RZ ansatz with a CNOT ladder,
// parameters t0, t1, ... (2*n per layer).
func HardwareEfficient(n, layers int) *Circuit {
	c := NewCircuit(n)
	k := 0
	for l := 0; l < layers; l++ {
		for q := 0; q < n; q++ {
			c.RY(fmt.Sprintf("t%d", k), q).RZ(fmt.Sprintf("t%d", k+1), q)
			k += 2
		}
		for q := 0; q+1 < n; q++ {
			c.CNOT(q, q+1)
		}
	}
	return c
}

// PhaseEstimation estimates phi for U = P(2*pi*phi) acting on its
// eigenstate |1> (qubit `bits`), with `bits` counting qubits measured as a
// binary fraction: the most likely outcome k gives phi ~ k / 2^bits.
func PhaseEstimation(bits int, phi float64) (*Circuit, error) {
	if bits < 1 || bits > 16 {
		return nil, fmt.Errorf("sdk: phase estimation supports 1..16 counting qubits")
	}
	c := NewCircuit(bits + 1)
	target := bits
	c.X(target)
	for k := 0; k < bits; k++ {
		c.H(k)
	}
	for k := 0; k < bits; k++ {
		c.CP(2*math.Pi*phi*math.Pow(2, float64(k)), k, target)
	}
	QFT(c, bits, true)
	return c.MeasureAll(), nil // the target qubit always reads 1
}

// TrotterIsing evolves |0...0> under H = -J sum Z_i Z_{i+1} - h sum X_i for
// time t with `steps` first-order Trotter steps, and declares observables
// "mz" (average Z) and "energy" (H itself).
func TrotterIsing(n int, j, h, t float64, steps int) (*Circuit, error) {
	if n < 2 || steps < 1 {
		return nil, fmt.Errorf("sdk: Trotter evolution needs n >= 2 and steps >= 1")
	}
	dt := t / float64(steps)
	var mzC, enC []float64
	var mzP, enP []string
	for q := 0; q < n; q++ {
		mzC, mzP = append(mzC, 1/float64(n)), append(mzP, fmt.Sprintf("Z(%d)", q))
		enC, enP = append(enC, -h), append(enP, fmt.Sprintf("X(%d)", q))
	}
	for q := 0; q+1 < n; q++ {
		enC, enP = append(enC, -j), append(enP, fmt.Sprintf("Z(%d) * Z(%d)", q, q+1))
	}
	c := NewCircuit(n).Observable("mz", pauliExpr(mzC, mzP)).Observable("energy", pauliExpr(enC, enP))
	for s := 0; s < steps; s++ {
		// exp(+i J dt ZZ) = RZZ(-2 J dt); exp(+i h dt X) = RX(-2 h dt)
		for q := 0; q+1 < n; q++ {
			c.RZZ(-2*j*dt, q, q+1)
		}
		for q := 0; q < n; q++ {
			c.RX(-2*h*dt, q)
		}
	}
	return c.MeasureAll(), nil
}

// pauliExpr renders sum_i coeffs[i]*paulis[i] in observable syntax.
func pauliExpr(coeffs []float64, paulis []string) string {
	var b strings.Builder
	for i, k := range coeffs {
		switch {
		case i == 0 && k < 0:
			b.WriteString("-")
		case i > 0 && k < 0:
			b.WriteString(" - ")
		case i > 0:
			b.WriteString(" + ")
		}
		fmt.Fprintf(&b, "%s * %s", strconv.FormatFloat(math.Abs(k), 'g', 17, 64), paulis[i])
	}
	return b.String()
}

// LibraryNames lists the circuits Library can build.
func LibraryNames() []string {
	return []string{"ghz", "qft", "grover", "qaoa-maxcut", "hardware-efficient", "phase-estimation", "trotter-ising"}
}

// Library builds a named library circuit from JSON-style arguments (used by
// the Python and JavaScript SDKs).
func Library(name string, args map[string]any) (*Circuit, error) {
	num := func(key string, def float64) (float64, error) {
		v, ok := args[key]
		if !ok {
			return def, nil
		}
		f, ok := v.(float64)
		if !ok {
			if i, isInt := v.(int); isInt {
				return float64(i), nil
			}
			return 0, fmt.Errorf("sdk: %s argument %q must be a number", name, key)
		}
		return f, nil
	}
	integer := func(key string, def int) (int, error) {
		f, err := num(key, float64(def))
		if err != nil || f != math.Trunc(f) {
			return 0, fmt.Errorf("sdk: %s argument %q must be an integer", name, key)
		}
		return int(f), nil
	}
	n, err := integer("n", 0)
	if err != nil {
		return nil, err
	}
	switch name {
	case "ghz":
		if n < 1 {
			return nil, fmt.Errorf("sdk: ghz needs n >= 1")
		}
		return GHZ(n), nil
	case "qft":
		if n < 1 {
			return nil, fmt.Errorf("sdk: qft needs n >= 1")
		}
		inv, _ := args["inverse"].(bool)
		return QFTCircuit(n, inv), nil
	case "grover":
		marked, err := intList(args["marked"])
		if err != nil {
			return nil, err
		}
		it, err := integer("iterations", 0)
		if err != nil {
			return nil, err
		}
		return Grover(n, marked, it)
	case "qaoa-maxcut":
		raw, ok := args["edges"].([]any)
		if !ok {
			return nil, fmt.Errorf("sdk: qaoa-maxcut needs edges [[i, j], ...]")
		}
		var edges [][2]int
		for _, e := range raw {
			pair, err := intList(e)
			if err != nil || len(pair) != 2 {
				return nil, fmt.Errorf("sdk: each edge must be [i, j]")
			}
			edges = append(edges, [2]int{pair[0], pair[1]})
		}
		p, err := integer("p", 1)
		if err != nil {
			return nil, err
		}
		return QAOAMaxCut(n, edges, p)
	case "hardware-efficient":
		layers, err := integer("layers", 1)
		if err != nil || n < 1 || layers < 1 {
			return nil, fmt.Errorf("sdk: hardware-efficient needs n >= 1 and layers >= 1")
		}
		return HardwareEfficient(n, layers), nil
	case "phase-estimation":
		bits, err := integer("bits", 4)
		if err != nil {
			return nil, err
		}
		phi, err := num("phi", 0.25)
		if err != nil {
			return nil, err
		}
		return PhaseEstimation(bits, phi)
	case "trotter-ising":
		j, err1 := num("J", 1)
		h, err2 := num("h", 1)
		t, err3 := num("t", 1)
		steps, err4 := integer("steps", 10)
		for _, e := range []error{err1, err2, err3, err4} {
			if e != nil {
				return nil, e
			}
		}
		return TrotterIsing(n, j, h, t, steps)
	}
	return nil, fmt.Errorf("sdk: unknown library circuit %q (use one of %v)", name, LibraryNames())
}

func intList(v any) ([]int, error) {
	raw, ok := v.([]any)
	if !ok {
		if ints, isInts := v.([]int); isInts {
			return ints, nil
		}
		return nil, fmt.Errorf("sdk: expected a list of integers")
	}
	out := make([]int, len(raw))
	for i, x := range raw {
		f, ok := x.(float64)
		if !ok || f != math.Trunc(f) {
			return nil, fmt.Errorf("sdk: expected a list of integers")
		}
		out[i] = int(f)
	}
	return out, nil
}
