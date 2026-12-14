// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser_test

import (
	"math"
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/simulate"
)

func ops(t *testing.T, src string) []string {
	t.Helper()
	c, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("%q: %v", src, err)
	}
	var out []string
	var walk func([]parser.Instruction, string)
	walk = func(insts []parser.Instruction, pad string) {
		for _, in := range insts {
			s := pad + in.Gate
			for _, q := range in.Qubits {
				s += " " + itoa(q)
			}
			out = append(out, s)
			if in.Body != nil {
				walk([]parser.Instruction{*in.Body}, pad+"  ")
			}
			walk(in.ThenBody, pad+"  ")
		}
	}
	walk(c.Instructions, "")
	return out
}

func itoa(i int) string {
	if i < 0 {
		return "-" + itoa(-i)
	}
	if i < 10 {
		return string(rune('0' + i))
	}
	return itoa(i/10) + string(rune('0'+i%10))
}

func TestAllRegistersAndSlices(t *testing.T) {
	cases := []struct {
		src  string
		want string
	}{
		{"H 0\nX 2\nMEASURE ALL\n", "H 0|X 2|MEASURE"},
		{"X 2\nH ALL\n", "X 2|H 0|H 1|H 2"},
		{"X 1\nRESET ALL\nBARRIER ALL\n", "X 1|RESET 0|RESET 1|BARRIER"},
		{"qubit q[3]\nH q\nMEASURE q\n", "H 0|H 1|H 2|MEASURE 0 1 2"},
		{"qubit q[5]\nX q[1..3]\n", "X 1|X 2|X 3"},
		{"qubit a[2]\nqubit b[2]\nCNOT a b\n", "CNOT 0 2|CNOT 1 3"},
		{"qubit q[3]\nCNOT q[0] q[1..2]\n", "CNOT 0 1|CNOT 0 2"},
		{"qubit q[2]\nRY 0.5 q\n", "RY 0|RY 1"},
		{"H 0\nX 3\nMEASURE 0 -> c[0]\nIF c[0]==1 X ALL\n", "H 0|X 3|MEASURE 0|IF|  X 0|  X 1|  X 2|  X 3"},
	}
	for _, tc := range cases {
		if got := strings.Join(ops(t, tc.src), "|"); got != tc.want {
			t.Errorf("%q:\n got %s\nwant %s", tc.src, got, tc.want)
		}
	}
	for _, bad := range []string{
		"CNOT ALL 1\n",
		"qubit a[2]\nqubit b[3]\nCNOT a b\n",
		"qubit q[3]\nX q[2..5]\n",
		"X r[0..1]\n",
		"qubit q[2]\nCNOT q q\n",
	} {
		if _, err := parser.Parse(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestAngleExpressions(t *testing.T) {
	cases := []struct {
		tok          string
		name         string
		scale, shift float64
	}{
		{"theta/2", "theta", 0.5, 0},
		{"-theta", "theta", -1, 0},
		{"2*theta", "theta", 2, 0},
		{"PI/4*theta", "theta", math.Pi / 4, 0},
		{"theta+0.5", "theta", 1, 0.5},
		{"0.5*(theta-PI)", "theta", 0.5, -math.Pi / 2},
		{"-theta/2+PI", "theta", -0.5, math.Pi},
		{"1e-1*theta", "theta", 0.1, 0},
	}
	for _, tc := range cases {
		c, err := parser.Parse("PARAM theta\nRZ " + tc.tok + " 0\n")
		if err != nil {
			t.Fatalf("%s: %v", tc.tok, err)
		}
		in := c.Instructions[0]
		sc, sh := 1.0, 0.0
		if len(in.ArgScale) > 0 {
			sc, sh = in.ArgScale[0], in.ArgShift[0]
		}
		if in.ArgNames[0] != tc.name || math.Abs(sc-tc.scale) > 1e-15 || math.Abs(sh-tc.shift) > 1e-15 {
			t.Errorf("%s: got %s*%g+%g", tc.tok, in.ArgNames[0], sc, sh)
		}
	}
	// Constant expressions fold to numbers.
	c, err := parser.Parse("RZ PI/2*3 0\nRX (1+1)/4 0\n")
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(c.Instructions[0].Args[0]-1.5*math.Pi) > 1e-15 || c.Instructions[1].Args[0] != 0.5 {
		t.Fatalf("constants %v %v", c.Instructions[0].Args, c.Instructions[1].Args)
	}
	for _, bad := range []string{"RZ theta/0 0\n", "RZ (theta 0\n"} {
		if _, err := parser.Parse(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	// Non-affine expressions are kept whole and evaluated at bind time.
	for _, tc := range []struct {
		tok  string
		vals map[string]float64
		want float64
	}{
		{"a*b", map[string]float64{"a": 0.5, "b": 3}, 1.5},
		{"1/theta", map[string]float64{"theta": 4}, 0.25},
		{"a+b", map[string]float64{"a": 0.25, "b": 1}, 1.25},
		{"-(a+b)/2+0.5", map[string]float64{"a": 0.25, "b": 1}, -0.125},
	} {
		c, err := parser.Parse("RZ " + tc.tok + " 0\n")
		if err != nil {
			t.Fatalf("%s: %v", tc.tok, err)
		}
		p, err := ir.Bind(ir.Lower(c), tc.vals)
		if err != nil {
			t.Fatalf("%s: %v", tc.tok, err)
		}
		if got := p.Ops[0].Args[0]; math.Abs(got-tc.want) > 1e-12 {
			t.Errorf("%s bound to %g, want %g", tc.tok, got, tc.want)
		}
	}
}

// Binding an expression gives the same state as writing the number.
func TestExpressionsBindExactly(t *testing.T) {
	sym, err := parser.Parse("PARAM g\ngate zz(theta) a b {\nCNOT a b\nRZ theta b\nCNOT a b\n}\nH 0\nH 1\nzz(g/2+0.1) 0 1\nRX -g+PI/8 1\nCP 2*g 0 1\n")
	if err != nil {
		t.Fatal(err)
	}
	g := 0.6
	num, err := parser.Parse("H 0\nH 1\nCNOT 0 1\nRZ 0.4 1\nCNOT 0 1\nRX -0.20730091830127586 1\nCP 1.2 0 1\n")
	if err != nil {
		t.Fatal(err)
	}
	bound, err := ir.Bind(ir.Lower(sym), map[string]float64{"g": g})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := simulate.EvolveUnitary(bound)
	b, _ := simulate.EvolveUnitary(ir.Lower(num))
	for i, x := range a.Amplitudes() {
		if d := x - b.Amplitudes()[i]; math.Hypot(real(d), imag(d)) > 1e-12 {
			t.Fatalf("amp %d: %v vs %v", i, x, b.Amplitudes()[i])
		}
	}
	if got := ir.UnboundParams(ir.Lower(sym)); len(got) != 1 || got[0] != "g" {
		t.Fatalf("params %v", got)
	}
	// Macro angle arity and name checks.
	for _, bad := range []string{
		"gate zz(theta) a b { RZ theta b }\nzz 0 1\n",
		"gate zz(theta) a b { RZ theta b }\nzz(1, 2) 0 1\n",
		"gate zz(a) a b { RZ a b }\n",
		"gate zz(t) a b { RZ t b }\n",
	} {
		if _, err := parser.Parse(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
