// Package qec implements bounded CSS code structures and phenomenological
// syndrome experiments, bounded decoders, assurance and analytical FT resources.
// It does not certify physical fault tolerance.
package qec

import (
	"context"
	"fmt"
	"math/bits"
	"strings"
)

type Qubit struct {
	ID       string `json:"id"`
	Physical int    `json:"physical"`
	X        int    `json:"x"`
	Y        int    `json:"y"`
	Role     string `json:"role"`
}
type Check struct {
	ID    string `json:"id"`
	Pauli string `json:"pauli"`
}
type Code struct {
	Schema     string   `json:"schema"`
	Family     string   `json:"family"`
	Parameter  int      `json:"parameter"`
	N          int      `json:"n"`
	K          int      `json:"k"`
	Distance   int      `json:"quantum_distance"`
	DX         int      `json:"x_distance"`
	DZ         int      `json:"z_distance"`
	Data       []Qubit  `json:"data"`
	Checks     []Check  `json:"checks"`
	LogicalX   string   `json:"logical_x"`
	LogicalZ   string   `json:"logical_z"`
	References []string `json:"references"`
}
type Structure struct {
	Status           string `json:"status"`
	Rank             int    `json:"rank"`
	DistanceSearches uint64 `json:"distance_searches"`
	Method           string `json:"method"`
}

func word(n int, axis byte, positions ...int) string {
	b := []byte(strings.Repeat("I", n))
	for _, q := range positions {
		b[q] = axis
	}
	return string(b)
}
func NewCode(ctx context.Context, family string, parameter int) (Code, error) {
	c := Code{Schema: "quell-qec-code-v1", Family: family, Parameter: parameter, K: 1}
	switch family {
	case "repetition":
		if parameter != 3 && parameter != 5 {
			return c, fmt.Errorf("repetition supports n=3 or n=5 only")
		}
		c.N = parameter
		c.Distance = 1
		c.DX = parameter
		c.DZ = 1
		for i := 0; i < c.N-1; i++ {
			c.Checks = append(c.Checks, Check{fmt.Sprintf("s%d", i), word(c.N, 'Z', i, i+1)})
		}
		c.LogicalX = strings.Repeat("X", c.N)
		c.LogicalZ = word(c.N, 'Z', 0)
		c.References = []string{"https://quantum.cloud.ibm.com/learning/en/courses/foundations-of-quantum-error-correction/stabilizer-formalism/repetition-code-revisited"}
	case "rotated-surface":
		d := parameter
		if d != 3 && d != 5 {
			return c, fmt.Errorf("rotated surface supports odd distance 3 or 5 only")
		}
		c.N = d * d
		c.Distance = d
		c.DX = d
		c.DZ = d
		add := func(axis byte, qs ...int) {
			c.Checks = append(c.Checks, Check{fmt.Sprintf("s%d", len(c.Checks)), word(c.N, axis, qs...)})
		}
		for y := 0; y < d-1; y++ {
			for x := 0; x < d-1; x++ {
				axis := byte('X')
				if (x+y)%2 == 1 {
					axis = 'Z'
				}
				add(axis, y*d+x, y*d+x+1, (y+1)*d+x, (y+1)*d+x+1)
			}
		}
		for x := 0; x < d-1; x++ {
			if x%2 == 1 {
				add('X', x, x+1)
			} else {
				add('X', (d-1)*d+x, (d-1)*d+x+1)
			}
		}
		for y := 0; y < d-1; y++ {
			if y%2 == 0 {
				add('Z', y*d, (y+1)*d)
			} else {
				add('Z', y*d+d-1, (y+1)*d+d-1)
			}
		}
		var col, row []int
		for i := 0; i < d; i++ {
			col = append(col, i*d)
			row = append(row, i)
		}
		c.LogicalX = word(c.N, 'X', col...)
		c.LogicalZ = word(c.N, 'Z', row...)
		c.References = []string{"https://arxiv.org/abs/1404.3747", "https://errorcorrectionzoo.org/c/rotated_surface"}
	default:
		return c, fmt.Errorf("unsupported code family %q; no qLDPC implementation", family)
	}
	for q := 0; q < c.N; q++ {
		x, y := q, 0
		if family == "rotated-surface" {
			x = q % parameter
			y = q / parameter
		}
		c.Data = append(c.Data, Qubit{fmt.Sprintf("d%d", q), q, x, y, "data"})
	}
	_, e := ValidateCode(ctx, c)
	return c, e
}
func pauli(s string, n int) (x, z uint32, e error) {
	if len(s) != n {
		return 0, 0, fmt.Errorf("Pauli width must be %d", n)
	}
	for q, a := range []byte(s) {
		switch a {
		case 'I':
		case 'X':
			x |= 1 << q
		case 'Z':
			z |= 1 << q
		case 'Y':
			x |= 1 << q
			z |= 1 << q
		default:
			return 0, 0, fmt.Errorf("invalid Pauli axis")
		}
	}
	return
}
func parity(x uint32) int                     { return bits.OnesCount32(x) & 1 }
func anticommutes(ax, az, bx, bz uint32) bool { return parity(ax&bz^az&bx) == 1 }
func reduce(rows []uint32, n int) []uint32 {
	a := append([]uint32(nil), rows...)
	r := 0
	for q := 0; q < n; q++ {
		p := r
		for p < len(a) && a[p]&(1<<q) == 0 {
			p++
		}
		if p == len(a) {
			continue
		}
		a[r], a[p] = a[p], a[r]
		for i := range a {
			if i != r && a[i]&(1<<q) != 0 {
				a[i] ^= a[r]
			}
		}
		r++
	}
	return a[:r]
}

// ValidateCode exactly validates positive independent CSS generators, one
// logical pair, and the declared X/Z distances by bounded weight enumeration.
func ValidateCode(ctx context.Context, c Code) (Structure, error) {
	out := Structure{Method: "exact binary symplectic commutation/rank and exhaustive CSS distance lower bound; not a physical fault-tolerance proof"}
	if e := ctx.Err(); e != nil {
		return out, e
	}
	if c.Schema != "quell-qec-code-v1" || c.N < 1 || c.N > 25 || c.K != 1 || len(c.Checks) != c.N-1 || len(c.Data) != c.N || c.DX < 1 || c.DX > 5 || c.DZ < 1 || c.DZ > 5 || c.Distance != min(c.DX, c.DZ) {
		return out, fmt.Errorf("invalid or unbounded CSS code parameters")
	}
	switch c.Family {
	case "repetition":
		if (c.Parameter != 3 && c.Parameter != 5) || c.N != c.Parameter || c.DX != c.N || c.DZ != 1 {
			return out, fmt.Errorf("repetition family/parameter/distance mismatch")
		}
	case "rotated-surface":
		if (c.Parameter != 3 && c.Parameter != 5) || c.N != c.Parameter*c.Parameter || c.DX != c.Parameter || c.DZ != c.Parameter {
			return out, fmt.Errorf("rotated family/parameter/distance mismatch")
		}
	default:
		return out, fmt.Errorf("unsupported declared code family")
	}
	ids := map[string]bool{}
	positions := map[[2]int]bool{}
	for i, q := range c.Data {
		position := [2]int{q.X, q.Y}
		if q.ID != fmt.Sprintf("d%d", i) || q.Physical != i || q.Role != "data" || q.X < 0 || q.Y < 0 || q.X >= 25 || q.Y >= 25 || positions[position] {
			return out, fmt.Errorf("data identity/mapping is not canonical")
		}
		positions[position] = true
		if c.Family == "repetition" && (q.X != i || q.Y != 0) || c.Family == "rotated-surface" && (q.X != i%c.Parameter || q.Y != i/c.Parameter) {
			return out, fmt.Errorf("layout coordinates differ from declared code parameters")
		}
	}
	var xs, zs []uint32
	for _, s := range c.Checks {
		if len(s.ID) == 0 || len(s.ID) > 32 || ids[s.ID] {
			return out, fmt.Errorf("invalid/duplicate stabilizer identity")
		}
		ids[s.ID] = true
		x, z, e := pauli(s.Pauli, c.N)
		if e != nil {
			return out, e
		}
		if x == 0 && z == 0 || x != 0 && z != 0 {
			return out, fmt.Errorf("positive pure-X or pure-Z nonidentity CSS generator required")
		}
		if x != 0 {
			xs = append(xs, x)
		} else {
			zs = append(zs, z)
		}
	}
	for _, x := range xs {
		for _, z := range zs {
			if parity(x&z) != 0 {
				return out, fmt.Errorf("anticommuting stabilizers")
			}
		}
	}
	out.Rank = len(reduce(xs, c.N)) + len(reduce(zs, c.N))
	if out.Rank != c.N-1 {
		return out, fmt.Errorf("dependent stabilizers or wrong encoded dimension")
	}
	lx, lxz, e := pauli(c.LogicalX, c.N)
	if e != nil {
		return out, e
	}
	lzx, lz, e := pauli(c.LogicalZ, c.N)
	if e != nil {
		return out, e
	}
	if lx == 0 || lz == 0 || lxz != 0 || lzx != 0 || parity(lx&lz) != 1 {
		return out, fmt.Errorf("invalid logical Pauli pair")
	}
	for _, z := range zs {
		if parity(lx&z) != 0 {
			return out, fmt.Errorf("logical X anticommutes with stabilizer")
		}
	}
	for _, x := range xs {
		if parity(lz&x) != 0 {
			return out, fmt.Errorf("logical Z anticommutes with stabilizer")
		}
	}
	if bits.OnesCount32(lx) != c.DX || bits.OnesCount32(lz) != c.DZ {
		return out, fmt.Errorf("logical representative does not establish declared distance upper bound")
	}
	for _, item := range []struct {
		checks   []uint32
		op       uint32
		distance int
	}{{zs, lz, c.DX}, {xs, lx, c.DZ}} {
		for w := 1; w < item.distance; w++ {
			var enumerate func(int, int, uint32) error
			enumerate = func(start, left int, mask uint32) error {
				out.DistanceSearches++
				if out.DistanceSearches%256 == 0 {
					if e := ctx.Err(); e != nil {
						return e
					}
				}
				if left == 0 {
					if parity(mask&item.op) == 0 {
						return nil
					}
					for _, check := range item.checks {
						if parity(mask&check) != 0 {
							return nil
						}
					}
					return fmt.Errorf("distance claim falsified by weight-%d logical operator", w)
				}
				for q := start; q <= c.N-left; q++ {
					if e := enumerate(q+1, left-1, mask|1<<q); e != nil {
						return e
					}
				}
				return nil
			}
			if e := enumerate(0, w, 0); e != nil {
				return out, e
			}
		}
	}
	out.Status = "PROVEN"
	return out, ctx.Err()
}
