// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"math"
	"math/cmplx"
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

// A tiny state-vector simulator, independent of Quell's, for checking the
// hardware lowerings: qubit i is bit i of the basis index.
type sv []complex128

func (s sv) apply1(q int, m [2][2]complex128) {
	for i := range s {
		if i>>q&1 == 0 {
			j := i | 1<<q
			a, b := s[i], s[j]
			s[i], s[j] = m[0][0]*a+m[0][1]*b, m[1][0]*a+m[1][1]*b
		}
	}
}

func (s sv) cx(c, t int) {
	for i := range s {
		if i>>c&1 == 1 && i>>t&1 == 0 {
			j := i | 1<<t
			s[i], s[j] = s[j], s[i]
		}
	}
}

func (s sv) cz(a, b int) {
	for i := range s {
		if i>>a&1 == 1 && i>>b&1 == 1 {
			s[i] = -s[i]
		}
	}
}

func (s sv) swap(a, b int) {
	for i := range s {
		if i>>a&1 == 1 && i>>b&1 == 0 {
			j := i ^ (1 << a) ^ (1 << b)
			s[i], s[j] = s[j], s[i]
		}
	}
}

func rot(axis byte, th float64) [2][2]complex128 {
	c, sn := complex(math.Cos(th/2), 0), complex(math.Sin(th/2), 0)
	switch axis {
	case 'x':
		return [2][2]complex128{{c, -1i * sn}, {-1i * sn, c}}
	case 'y':
		return [2][2]complex128{{c, -sn}, {sn, c}}
	}
	return [2][2]complex128{{cmplx.Exp(complex(0, -th/2)), 0}, {0, cmplx.Exp(complex(0, th/2))}}
}

func phase(l float64) [2][2]complex128 {
	return [2][2]complex128{{1, 0}, {0, cmplx.Exp(complex(0, l))}}
}

var fixed = map[string][2][2]complex128{
	"h":    {{complex(1/math.Sqrt2, 0), complex(1/math.Sqrt2, 0)}, {complex(1/math.Sqrt2, 0), complex(-1/math.Sqrt2, 0)}},
	"x":    {{0, 1}, {1, 0}},
	"y":    {{0, -1i}, {1i, 0}},
	"z":    {{1, 0}, {0, -1}},
	"s":    phase(math.Pi / 2),
	"sdg":  phase(-math.Pi / 2),
	"t":    phase(math.Pi / 4),
	"tdg":  phase(-math.Pi / 4),
	"sx":   {{0.5 + 0.5i, 0.5 - 0.5i}, {0.5 - 0.5i, 0.5 + 0.5i}},
	"sxdg": {{0.5 - 0.5i, 0.5 + 0.5i}, {0.5 + 0.5i, 0.5 - 0.5i}},
}

// runBasis executes hardwareBasis lines on s.
func runBasis(t *testing.T, s sv, lines []string) {
	t.Helper()
	for _, l := range lines {
		m := qasmOpRe.FindStringSubmatch(strings.TrimSpace(l))
		if m == nil {
			t.Fatalf("unparsed %q", l)
		}
		var qs []int
		for _, tok := range splitTopLevel(m[4]) {
			a := qasmArgRe.FindStringSubmatch(strings.TrimSpace(tok))
			q, _ := strconv.Atoi(a[2])
			qs = append(qs, q)
		}
		name := m[1]
		if !hardwareBasis[name] {
			t.Fatalf("%q is not in the hardware basis", l)
		}
		var ang float64
		if m[2] != "" {
			ang, _ = evalAngle(m[3])
		}
		switch name {
		case "rx", "ry", "rz":
			s.apply1(qs[0], rot(name[1], ang))
		case "cx":
			s.cx(qs[0], qs[1])
		case "cz":
			s.cz(qs[0], qs[1])
		case "swap":
			s.swap(qs[0], qs[1])
		default:
			s.apply1(qs[0], fixed[name])
		}
	}
}

// controlled applies m to target t on the amplitudes where every control is 1.
func (s sv) controlled(ctrls []int, t int, m [2][2]complex128) {
	for i := range s {
		on := i>>t&1 == 0
		for _, c := range ctrls {
			on = on && i>>c&1 == 1
		}
		if on {
			j := i | 1<<t
			a, b := s[i], s[j]
			s[i], s[j] = m[0][0]*a+m[0][1]*b, m[1][0]*a+m[1][1]*b
		}
	}
}

func svEqualUpToPhase(a, b sv) bool {
	var ph complex128
	for i := range a {
		if cmplx.Abs(b[i]) > 1e-9 {
			ph = a[i] / b[i]
			break
		}
	}
	for i := range a {
		if cmplx.Abs(a[i]-ph*b[i]) > 1e-9 {
			return false
		}
	}
	return math.Abs(cmplx.Abs(ph)-1) < 1e-9
}

func TestHardwareLoweringsAreExact(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	u3 := func(th, ph, la float64) [2][2]complex128 {
		c, s := math.Cos(th/2), math.Sin(th/2)
		return [2][2]complex128{
			{complex(c, 0), -cmplx.Exp(complex(0, la)) * complex(s, 0)},
			{cmplx.Exp(complex(0, ph)) * complex(s, 0), cmplx.Exp(complex(0, ph+la)) * complex(c, 0)},
		}
	}
	hm := fixed["h"]
	cases := []struct {
		name   string
		p      []float64
		qs     []int
		direct func(s sv)
	}{
		{"p", []float64{0.7}, []int{1}, func(s sv) { s.apply1(1, phase(0.7)) }},
		{"u", []float64{0.4, 1.1, -0.6}, []int{0}, func(s sv) { s.apply1(0, u3(0.4, 1.1, -0.6)) }},
		{"u2", []float64{0.3, -1.2}, []int{2}, func(s sv) { s.apply1(2, u3(math.Pi/2, 0.3, -1.2)) }},
		{"iswap", nil, []int{0, 2}, func(s sv) {
			for i := range s {
				a, b := i&1, i>>2&1
				if a != b && a == 1 {
					j := i ^ 1 ^ 4
					s[i], s[j] = 1i*s[j], 1i*s[i]
				}
			}
		}},
		{"crx", []float64{0.9}, []int{2, 0}, func(s sv) { s.controlled([]int{2}, 0, rot('x', 0.9)) }},
		{"cry", []float64{-1.3}, []int{0, 1}, func(s sv) { s.controlled([]int{0}, 1, rot('y', -1.3)) }},
		{"crz", []float64{2.1}, []int{1, 2}, func(s sv) { s.controlled([]int{1}, 2, rot('z', 2.1)) }},
		{"cp", []float64{0.8}, []int{0, 2}, func(s sv) { s.controlled([]int{0}, 2, phase(0.8)) }},
		{"cy", nil, []int{2, 1}, func(s sv) { s.controlled([]int{2}, 1, fixed["y"]) }},
		{"ch", nil, []int{1, 0}, func(s sv) { s.controlled([]int{1}, 0, hm) }},
		{"ccx", nil, []int{0, 2, 1}, func(s sv) { s.controlled([]int{0, 2}, 1, fixed["x"]) }},
		{"cswap", nil, []int{1, 0, 2}, func(s sv) {
			for i := range s {
				if i>>1&1 == 1 && i&1 == 1 && i>>2&1 == 0 {
					j := i ^ 1 ^ 4
					s[i], s[j] = s[j], s[i]
				}
			}
		}},
	}
	for _, tc := range cases {
		var qs []string
		for _, q := range tc.qs {
			qs = append(qs, "q["+strconv.Itoa(q)+"]")
		}
		lines, err := lowerGate(tc.name, tc.p, qs)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		for trial := 0; trial < 4; trial++ {
			in := make(sv, 8)
			for i := range in {
				in[i] = complex(rng.NormFloat64(), rng.NormFloat64())
			}
			want, got := append(sv(nil), in...), append(sv(nil), in...)
			tc.direct(want)
			runBasis(t, got, lines)
			if !svEqualUpToPhase(got, want) {
				t.Errorf("%s lowering is not the gate:\n%s", tc.name, strings.Join(lines, "\n"))
				break
			}
		}
	}
}

func TestBraketQASMUsesBraketNames(t *testing.T) {
	src := "OPENQASM 3.0;\ninclude \"stdgates.inc\";\nqubit[3] q;\nbit[3] c;\ncx q[0], q[1];\nsdg q[2];\nccx q[0], q[1], q[2];\nc[0] = measure q[0];\n"
	got, err := toBraketQASM(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"include", "cx ", "sdg ", "ccx", "tdg "} {
		if strings.Contains(got, bad) {
			t.Errorf("%q left in:\n%s", bad, got)
		}
	}
	if !strings.Contains(got, "cnot q[0], q[1];") || !strings.Contains(got, "si q[2];") || !strings.Contains(got, "c[0] = measure q[0];") {
		t.Errorf("got:\n%s", got)
	}
}

func TestLoweringRefusesRepeatedQubit(t *testing.T) {
	if _, err := lowerForHardware("OPENQASM 2.0;\nqreg q[2];\nccx q[0], q[1], q[0];\n"); err == nil {
		t.Fatal("ccx with a repeated qubit was lowered")
	}
}
