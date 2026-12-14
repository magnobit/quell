package qasmimport_test

import (
	"math/cmplx"
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/internal/qasmimport"
	"github.com/magnobit/quell/simulate"
)

// amps parses Quell, lowers it, and returns the exact statevector.
func amps(t *testing.T, quell string) []complex128 {
	t.Helper()
	c, err := parser.Parse(quell)
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, quell)
	}
	sv, err := simulate.EvolveUnitary(ir.Lower(c))
	if err != nil {
		t.Fatalf("evolve: %v\n%s", err, quell)
	}
	return sv.Amplitudes()
}

func sameState(t *testing.T, got, want []complex128, ctx string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: dim %d vs %d", ctx, len(got), len(want))
	}
	for i := range got {
		if cmplx.Abs(got[i]-want[i]) > 1e-9 {
			t.Fatalf("%s: amplitude %d = %v, want %v\n got=%v\nwant=%v", ctx, i, got[i], want[i], got, want)
		}
	}
}

// stripMeasure removes MEASURE lines so EvolveUnitary sees the whole circuit.
func stripMeasure(q string) string {
	var b strings.Builder
	for _, l := range strings.Split(q, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "MEASURE") {
			continue
		}
		b.WriteString(l + "\n")
	}
	return b.String()
}

func convertOK(t *testing.T, src string) string {
	t.Helper()
	r, err := qasmimport.Convert(src)
	if err != nil {
		t.Fatalf("convert: %v\n%s", err, r.Quell)
	}
	if len(r.Warnings) > 0 {
		t.Fatalf("unexpected warnings: %v\n%s", r.Warnings, r.Quell)
	}
	return r.Quell
}

// CP(λ) must be diag(1,1,1,e^{iλ}). It used to be lowered to CRZ(λ), which
// differs by a relative phase on the control and changes measured results.
func TestCPMatchesControlledPhase(t *testing.T) {
	prep := "RY 0.7 0\nRY 1.9 1\nRZ 0.3 0\n"
	for _, lam := range []string{"pi/2", "pi/4", "1.234", "-pi/3", "(pi/2)/2"} {
		for _, wires := range [][2]string{{"0", "1"}, {"1", "0"}} {
			src := "OPENQASM 3;\ninclude \"stdgates.inc\";\nqubit[2] q;\n" +
				"ry(0.7) q[0];\nry(1.9) q[1];\nrz(0.3) q[0];\n" +
				"cp(" + lam + ") q[" + wires[0] + "], q[" + wires[1] + "];\n"
			got := amps(t, stripMeasure(convertOK(t, src)))
			// Independent construction: CP = P(λ/2)c · P(λ/2)t · CX · P(-λ/2)t · CX
			l := strings.ReplaceAll(strings.ReplaceAll(lam, "pi", "PI"), " ", "")
			c, tg := wires[0], wires[1]
			want := amps(t, prep+
				"P ("+l+")/2 "+c+"\nP ("+l+")/2 "+tg+"\nCNOT "+c+" "+tg+"\nP -("+l+")/2 "+tg+"\nCNOT "+c+" "+tg+"\n")
			sameState(t, got, want, "cp("+lam+") "+c+","+tg)
		}
	}
}

func TestCustomGateInlined(t *testing.T) {
	src := `OPENQASM 3;
include "stdgates.inc";
gate mybell a, b { h a; cx a, b; }
gate twist(t) a, b {
  rz(t/2) a;
  cp(t) b, a;
  mybell b, a;
}
qubit[3] q;
bit[3] c;
mybell q[0], q[1];
ry(0.8) q[2];
twist(pi/3) q[1], q[2];
c = measure q;
`
	got := amps(t, stripMeasure(convertOK(t, src)))
	want := amps(t, "H 0\nCNOT 0 1\nRY 0.8 2\n"+
		"RZ (PI/3)/2 1\n"+
		"P (PI/3)/2 2\nP (PI/3)/2 1\nCNOT 2 1\nP -(PI/3)/2 1\nCNOT 2 1\n"+
		"H 2\nCNOT 2 1\n")
	sameState(t, got, want, "custom gates")
}

func TestCustomGateWrongArityFails(t *testing.T) {
	src := "OPENQASM 3;\ngate g a, b { cx a, b; }\nqubit[3] q;\ng q[0];\n"
	r, err := qasmimport.Convert(src)
	if err == nil && len(r.Warnings) == 0 {
		t.Fatalf("wrong-arity call must be reported:\n%s", r.Quell)
	}
}

// OpenQASM 3 ranges include both ends: [0:3] is four iterations.
func TestForRangeInclusive(t *testing.T) {
	src := "OPENQASM 3;\nqubit[4] q;\nbit[4] c;\nfor int i in [0:3] {\n  h q[i];\n}\nc = measure q;\n"
	out := convertOK(t, src)
	for _, want := range []string{"H 0", "H 1", "H 2", "H 3"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
}

func TestInputFloatBecomesParam(t *testing.T) {
	src := "OPENQASM 3;\ninput float theta;\ninput angle[32] phi;\nqubit[1] q;\nrx(theta) q[0];\nrz(phi) q[0];\n"
	out := convertOK(t, src)
	if !strings.Contains(out, "PARAM theta") || !strings.Contains(out, "PARAM phi") {
		t.Fatalf("inputs not declared as PARAM:\n%s", out)
	}
}

func TestNestedParenAngles(t *testing.T) {
	src := "OPENQASM 3;\nqubit[1] q;\nrx((pi/2)/2) q[0];\nu(pi/2, -(pi/4), pi / 8) q[0];\n"
	got := amps(t, stripMeasure(convertOK(t, src)))
	want := amps(t, "RX PI/4 0\nU PI/2 -PI/4 PI/8 0\n")
	sameState(t, got, want, "nested parens")
}

// Parameterized OpenQASM (what SDK exporters emit) keeps its parameters
// symbolic, including expressions such as theta/2, and binds at run time.
func TestSymbolicParametersBindCorrectly(t *testing.T) {
	src := "OPENQASM 3;\ninclude \"stdgates.inc\";\ninput float theta;\ninput float gamma;\n" +
		"qubit[2] q;\nry(0.4) q[0];\nh q[1];\nrx(theta/2) q[0];\ncp(theta) q[0], q[1];\nrz(-(gamma*0.5)+pi/8) q[1];\n"
	out := convertOK(t, src)
	c, err := parser.Parse(stripMeasure(out))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	bound, err := ir.Bind(ir.Lower(c), map[string]float64{"theta": 1.3, "gamma": 0.9})
	if err != nil {
		t.Fatal(err)
	}
	sv, err := simulate.EvolveUnitary(bound)
	if err != nil {
		t.Fatal(err)
	}
	want := amps(t, "RY 0.4 0\nH 1\nRX 0.65 0\n"+
		"P 0.65 0\nP 0.65 1\nCNOT 0 1\nP -0.65 1\nCNOT 0 1\n"+
		"RZ -0.45+PI/8 1\n")
	sameState(t, sv.Amplitudes(), want, "symbolic bind")
}

func TestSymbolicParameterUnboundIsReported(t *testing.T) {
	src := "OPENQASM 3;\ninput float theta;\nqubit[1] q;\nrx(theta/2) q[0];\n"
	c, err := parser.Parse(convertOK(t, src))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ir.Bind(ir.Lower(c), nil); err == nil || !strings.Contains(err.Error(), "theta") {
		t.Fatalf("want an unbound theta error, got %v", err)
	}
}
