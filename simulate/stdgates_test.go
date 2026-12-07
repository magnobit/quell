// Copyright 2026 Magnobit, Inc. All rights reserved.

package simulate

import (
	"fmt"
	"math"
	"math/cmplx"
	"math/rand"
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
)

// unitaryOf extracts the exact 2^n x 2^n unitary of a gate line by evolving
// every basis state (qubit 0 is the least significant bit).
func unitaryOf(t *testing.T, n int, line string) [][]complex128 {
	t.Helper()
	d := 1 << uint(n)
	u := make([][]complex128, d)
	for i := range u {
		u[i] = make([]complex128, d)
	}
	for col := 0; col < d; col++ {
		var b strings.Builder
		fmt.Fprintf(&b, "BARRIER %d\n", n-1) // fix the register width
		for q := 0; q < n; q++ {
			if col>>uint(q)&1 == 1 {
				fmt.Fprintf(&b, "X %d\n", q)
			}
		}
		b.WriteString(line + "\n")
		c, err := parser.Parse(b.String())
		if err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		sv, err := EvolveUnitary(ir.Lower(c))
		if err != nil {
			t.Fatal(err)
		}
		for row := 0; row < d; row++ {
			u[row][col] = sv.amp[row]
		}
	}
	return u
}

func TestStandardGatesExact(t *testing.T) {
	th := 0.731
	c, s := complex(math.Cos(th/2), 0), complex(math.Sin(th/2), 0)
	mi := complex(0, -1)
	e := func(x float64) complex128 { return cmplx.Exp(complex(0, x)) }
	r2 := complex(1/math.Sqrt2, 0)
	// Local index = bit(first operand) + 2*bit(second operand).
	cases := []struct {
		line string
		want [][]complex128
	}{
		{"SXDG 0", [][]complex128{{(1 - 1i) / 2, (1 + 1i) / 2}, {(1 + 1i) / 2, (1 - 1i) / 2}}},
		// controlled-Y, control = qubit 0 (bit 0)
		{"CY 0 1", [][]complex128{{1, 0, 0, 0}, {0, 0, 0, -1i}, {0, 0, 1, 0}, {0, 1i, 0, 0}}},
		{"CH 0 1", [][]complex128{{1, 0, 0, 0}, {0, r2, 0, r2}, {0, 0, 1, 0}, {0, r2, 0, -r2}}},
		{fmt.Sprintf("CP %g 0 1", th), [][]complex128{{1, 0, 0, 0}, {0, 1, 0, 0}, {0, 0, 1, 0}, {0, 0, 0, e(th)}}},
		{fmt.Sprintf("RZZ %g 0 1", th), [][]complex128{{e(-th / 2), 0, 0, 0}, {0, e(th / 2), 0, 0}, {0, 0, e(th / 2), 0}, {0, 0, 0, e(-th / 2)}}},
		{fmt.Sprintf("RXX %g 0 1", th), [][]complex128{{c, 0, 0, mi * s}, {0, c, mi * s, 0}, {0, mi * s, c, 0}, {mi * s, 0, 0, c}}},
		{fmt.Sprintf("RYY %g 0 1", th), [][]complex128{{c, 0, 0, -mi * s}, {0, c, mi * s, 0}, {0, mi * s, c, 0}, {-mi * s, 0, 0, c}}},
	}
	for _, tc := range cases {
		n := 2
		if strings.HasPrefix(tc.line, "SXDG") {
			n = 1
		}
		got := unitaryOf(t, n, tc.line)
		for i := range got {
			for j := range got[i] {
				if cmplx.Abs(got[i][j]-tc.want[i][j]) > 1e-12 {
					t.Fatalf("%s: U[%d][%d] = %v, want %v", tc.line, i, j, got[i][j], tc.want[i][j])
				}
			}
		}
	}
	// Reversed operands act on the other qubit: CY 1 0 has control qubit 1.
	got := unitaryOf(t, 2, "CY 1 0")
	if cmplx.Abs(got[3][2]-1i) > 1e-12 || cmplx.Abs(got[2][3]-(-1i)) > 1e-12 || got[1][1] != 1 {
		t.Fatalf("CY 1 0 wrong: %v", got)
	}
}

func TestStandardGatesInControlFlowAndParams(t *testing.T) {
	// IF line form, PAR, symbolic parameter, and the CP symbolic error.
	for _, src := range []string{
		"X 0\nMEASURE 0 -> c[0]\nIF c[0]==1 CY 0 1\nMEASURE\n",
		"PAR {\nRZZ 0.5 0 1\nCH 2 3\n}\nMEASURE\n",
		"PARAM theta\nRXX theta 0 1\nMEASURE\n",
	} {
		if _, err := parser.Parse(src); err != nil {
			t.Fatalf("%q: %v", src, err)
		}
	}
	c, _ := parser.Parse("PARAM theta\nRYY theta 0 1\nMEASURE\n")
	p, err := ir.Bind(ir.Lower(c), map[string]float64{"theta": 0.731})
	if err != nil {
		t.Fatal(err)
	}
	sv, err := EvolveUnitary(p)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(real(sv.amp[0])-math.Cos(0.731/2)) > 1e-12 {
		t.Fatalf("bound RYY amplitude %v", sv.amp[0])
	}
	// A symbolic CP binds to the same unitary as the numeric gate.
	cs, err := parser.Parse("PARAM theta\nCP theta/2 0 1\n")
	if err != nil {
		t.Fatal(err)
	}
	bp, err := ir.Bind(ir.Lower(cs), map[string]float64{"theta": 1.4})
	if err != nil {
		t.Fatal(err)
	}
	svb, _ := EvolveUnitary(bp)
	cn, _ := parser.Parse("H 0\nH 1\nCP 0.7 0 1\n")
	cs2, _ := parser.Parse("PARAM theta\nH 0\nH 1\nCP theta/2 0 1\n")
	bp2, _ := ir.Bind(ir.Lower(cs2), map[string]float64{"theta": 1.4})
	sa, _ := EvolveUnitary(ir.Lower(cn))
	sb, _ := EvolveUnitary(bp2)
	for i := range sa.amp {
		if cmplx.Abs(sa.amp[i]-sb.amp[i]) > 1e-12 {
			t.Fatalf("symbolic CP differs at %d", i)
		}
	}
	_ = svb
	// Overlap across different gates in PAR is still rejected.
	if _, err := parser.Parse("PAR {\nRZZ 0.5 0 1\nH 1\n}\n"); err == nil {
		t.Fatal("overlapping PAR accepted")
	}
	// IF on a standard gate executes only when the condition holds.
	c2, _ := parser.Parse("MEASURE 0 -> c[0]\nIF c[0]==1 CY 0 1\nMEASURE\n")
	res, err := RunProgramOpts(ir.Lower(c2), Options{Shots: 50, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.Counts["00"] != 50 {
		t.Fatalf("counts %v", res.Counts)
	}
}

func TestMultiControlledExact(t *testing.T) {
	for k := 1; k <= 4; k++ {
		n := k + 1
		qs := make([]string, n)
		for i := range qs {
			qs[i] = fmt.Sprint(n - 1 - i) // reversed operand order: target is qubit 0
		}
		for _, gate := range []string{"MCX", "MCZ"} {
			u := unitaryOf(t, n, gate+" "+strings.Join(qs, " "))
			d := 1 << uint(n)
			ctrl := (d - 1) &^ 1 // controls are qubits 1..k
			for col := 0; col < d; col++ {
				for row := 0; row < d; row++ {
					want := complex(0, 0)
					active := col&ctrl == ctrl
					switch {
					case !active && row == col:
						want = 1
					case active && gate == "MCX" && row == col^1:
						want = 1
					case active && gate == "MCZ" && row == col:
						want = 1
						if col&1 == 1 {
							want = -1
						}
					}
					if cmplx.Abs(u[row][col]-want) > 1e-10 {
						t.Fatalf("%s with %d controls: U[%d][%d]=%v want %v", gate, k, row, col, u[row][col], want)
					}
				}
			}
		}
	}
	if _, err := parser.Parse("MCX 0\n"); err == nil {
		t.Fatal("MCX without controls accepted")
	}
	if _, err := parser.Parse("MCX 0 1 0\n"); err == nil {
		t.Fatal("MCX with a repeated qubit accepted")
	}
}

// A circuit followed by INV { the same circuit } is the identity exactly.
func TestInverseBlocks(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	gates := []string{"H %d", "X %d", "Y %d", "Z %d", "S %d", "SDG %d", "T %d", "TDG %d", "SX %d", "SXDG %d",
		"RX 0.37 %d", "RY -1.2 %d", "RZ 2.1 %d", "P 0.8 %d", "U 0.3 1.1 -0.7 %d", "RX theta/2+0.1 %d", "RY -2*phi %d", "U theta phi 0.4 %d"}
	two := []string{"CNOT %d %d", "CZ %d %d", "CY %d %d", "CH %d %d", "SWAP %d %d", "ISWAP %d %d", "CRX 0.9 %d %d", "CRY theta %d %d",
		"CRZ -0.4 %d %d", "CP phi/3 %d %d", "RXX 0.6 %d %d", "RYY theta %d %d", "RZZ 1.7 %d %d"}
	for trial := 0; trial < 20; trial++ {
		var body strings.Builder
		for k := 0; k < 25; k++ {
			p := rng.Perm(4)
			switch rng.Intn(4) {
			case 0, 1:
				fmt.Fprintf(&body, gates[rng.Intn(len(gates))]+"\n", p[0])
			case 2:
				fmt.Fprintf(&body, two[rng.Intn(len(two))]+"\n", p[0], p[1])
			default:
				fmt.Fprintf(&body, "CCX %d %d %d\nMCX %d %d %d %d\nEXP_PAULI 0.7 XYZ %d %d %d\n", p[0], p[1], p[2], p[0], p[1], p[2], p[3], p[1], p[2], p[3])
			}
		}
		src := "PARAM theta, phi\n" + body.String() + "INV {\n" + body.String() + "}\n"
		c, err := parser.Parse(src)
		if err != nil {
			t.Fatalf("trial %d: %v", trial, err)
		}
		bound, err := ir.Bind(ir.Lower(c), map[string]float64{"theta": 0.83, "phi": -1.31})
		if err != nil {
			t.Fatal(err)
		}
		sv, err := EvolveUnitary(bound)
		if err != nil {
			t.Fatal(err)
		}
		amp := sv.Amplitudes()
		if cmplx.Abs(amp[0]-1) > 1e-10 {
			t.Fatalf("trial %d: circuit then INV gives amp[0]=%v, want 1\n%s", trial, amp[0], body.String())
		}
	}
	if _, err := parser.Parse("INV {\nH 0\nMEASURE 0\n}\n"); err == nil {
		t.Fatal("INV with MEASURE accepted")
	}
}

func TestExpPauliExact(t *testing.T) {
	th := 0.913
	pauli := map[byte][][]complex128{
		'I': {{1, 0}, {0, 1}}, 'X': {{0, 1}, {1, 0}}, 'Y': {{0, -1i}, {1i, 0}}, 'Z': {{1, 0}, {0, -1}},
	}
	for _, word := range []string{"Z", "X", "Y", "XY", "ZIX", "YYZ", "XZYX"} {
		n := len(word)
		qs := make([]string, n)
		for i := range qs {
			qs[i] = fmt.Sprint(i)
		}
		u := unitaryOf(t, n, fmt.Sprintf("EXP_PAULI %g %s %s", th, word, strings.Join(qs, " ")))
		d := 1 << uint(n)
		for r := 0; r < d; r++ {
			for c := 0; c < d; c++ {
				p := complex(1, 0)
				for i := 0; i < n; i++ { // letter i acts on qubit i (bit i)
					p *= pauli[word[i]][r>>uint(i)&1][c>>uint(i)&1]
				}
				want := complex(-math.Sin(th/2), 0) * 1i * p
				if r == c {
					want += complex(math.Cos(th/2), 0)
				}
				if cmplx.Abs(u[r][c]-want) > 1e-12 {
					t.Fatalf("%s: U[%d][%d]=%v want %v", word, r, c, u[r][c], want)
				}
			}
		}
	}
	a := unitaryOf(t, 2, "EXP_PAULI 0.5 ZZ 0 1")
	b := unitaryOf(t, 2, "RZZ 0.5 0 1")
	for r := range a {
		for c := range a[r] {
			if cmplx.Abs(a[r][c]-b[r][c]) > 1e-12 {
				t.Fatal("EXP_PAULI ZZ differs from RZZ")
			}
		}
	}
}
