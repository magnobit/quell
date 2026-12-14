package qasmimport_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/qasmimport"
)

// Registers: c = bits 0..2, c2 = bits 3..4. Qubits 0..4 prepare those bits,
// qubit 5 is the target, measured into o (bit 5).
func condProgram(assign int, cond string, withElse bool) string {
	var b strings.Builder
	b.WriteString("OPENQASM 3.0;\ninclude \"stdgates.inc\";\nbit[3] c;\nbit[2] c2;\nbit[1] o;\nqubit[7] q;\n")
	for k := 0; k < 5; k++ {
		if assign>>k&1 == 1 {
			fmt.Fprintf(&b, "x q[%d];\n", k)
		}
	}
	for k := 0; k < 3; k++ {
		fmt.Fprintf(&b, "c[%d] = measure q[%d];\n", k, k)
	}
	for k := 0; k < 2; k++ {
		fmt.Fprintf(&b, "c2[%d] = measure q[%d];\n", k, 3+k)
	}
	fmt.Fprintf(&b, "if (%s) {\n  x q[5];\n}", cond)
	if withElse {
		b.WriteString(" else {\n  x q[6];\n}")
	}
	b.WriteString("\no[0] = measure q[5];\n")
	return b.String()
}

func TestMultiBitConditionsAreExact(t *testing.T) {
	cases := map[string]func(c, c2 int) bool{
		"c[0]":                     func(c, c2 int) bool { return c&1 == 1 },
		"!c[1]":                    func(c, c2 int) bool { return c>>1&1 == 0 },
		"c[0] && !c[1]":            func(c, c2 int) bool { return c&1 == 1 && c>>1&1 == 0 },
		"c2 == 2":                  func(c, c2 int) bool { return c2 == 2 },
		"c2 != 1":                  func(c, c2 int) bool { return c2 != 1 },
		"c == 5":                   func(c, c2 int) bool { return c == 5 },
		"(c[0] || c2[1]) && !c[2]": func(c, c2 int) bool { return (c&1 == 1 || c2>>1&1 == 1) && c>>2&1 == 0 },
		"c2 >= 2":                  func(c, c2 int) bool { return c2 >= 2 },
		"c == true":                func(c, c2 int) bool { return c == 1 },
		"c2[0] == c[1]":            func(c, c2 int) bool { return c2&1 == c>>1&1 },
		"(c & 3) == 2 || c2 == 0":  func(c, c2 int) bool { return c&3 == 2 || c2 == 0 },
	}
	for cond, want := range cases {
		for _, withElse := range []bool{false, true} {
			for assign := 0; assign < 32; assign++ {
				c, c2 := assign&7, assign>>3
				got := classicalCounts(t, condProgram(assign, cond, withElse))
				if len(got) != 1 {
					t.Fatalf("%q assign=%05b: nondeterministic %v", cond, assign, got)
				}
				var key string
				for k := range got {
					key = k
				}
				// Key is 7 bits wide (one per qubit); bit 5 is o.
				fired := key[len(key)-1-5] == '1'
				if fired != want(c, c2) {
					t.Fatalf("%q else=%v c=%03b c2=%02b: fired=%v want %v (key %s)", cond, withElse, c, c2, fired, want(c, c2), key)
				}
			}
		}
	}
}

// The else branch runs exactly when the condition does not hold.
func TestMultiBitElseBranch(t *testing.T) {
	src := condProgram(0b10101, "c2 == 2", true) // c=101, c2=10 → condition true
	src = strings.Replace(src, "o[0] = measure q[5];", "o[0] = measure q[6];", 1)
	if got := classicalCounts(t, src); got["0010101"] != 16 {
		t.Fatalf("else must not run when the condition holds: %v", got)
	}
	src = condProgram(0b01101, "c2 == 2", true) // c2=01 → false
	src = strings.Replace(src, "o[0] = measure q[5];", "o[0] = measure q[6];", 1)
	if got := classicalCounts(t, src); got["0101101"] != 16 {
		t.Fatalf("else must run when the condition fails: %v", got)
	}
}

// Qiskit's switch export: an int temporary, case lists and a default arm.
func TestQASM3SwitchIsExact(t *testing.T) {
	for assign := 0; assign < 4; assign++ {
		var b strings.Builder
		b.WriteString("OPENQASM 3.0;\ninclude \"stdgates.inc\";\nbit[2] c;\nbit[2] o;\nint switch_dummy;\nqubit[4] q;\n")
		for k := 0; k < 2; k++ {
			if assign>>k&1 == 1 {
				fmt.Fprintf(&b, "x q[%d];\n", k)
			}
		}
		b.WriteString("c[0] = measure q[0];\nc[1] = measure q[1];\nswitch_dummy = c;\n")
		b.WriteString("switch (switch_dummy) {\n  case 0, 3 {\n    x q[2];\n  }\n  case 1 {\n    x q[3];\n  }\n  default {\n    x q[2];\n    x q[3];\n  }\n}\n")
		b.WriteString("o[0] = measure q[2];\no[1] = measure q[3];\n")
		got := classicalCounts(t, b.String())
		want := map[int]string{0: "01", 3: "01", 1: "10", 2: "11"}[assign] // o[1] o[0]
		var key string
		for k := range got {
			key = k
		}
		if len(got) != 1 || key[len(key)-4:len(key)-2] != want {
			t.Fatalf("c=%02b: got %v, want o=%s", assign, got, want)
		}
	}
}

// A measurement between "x = c;" and the switch changes c, so the old value
// cannot be substituted: the import must refuse, not use the new c.
func TestStaleIntVariableIsRefused(t *testing.T) {
	src := "OPENQASM 3.0;\ninclude \"stdgates.inc\";\nbit[1] c;\nint v;\nqubit[2] q;\nc[0] = measure q[0];\nv = c;\nx q[0];\nc[0] = measure q[0];\nswitch (v) {\n  case 1 {\n    x q[1];\n  }\n}\n"
	r, err := qasmimport.Convert(src)
	if err == nil && len(r.Warnings) == 0 {
		t.Fatalf("stale int was substituted:\n%s", r.Quell)
	}
}
