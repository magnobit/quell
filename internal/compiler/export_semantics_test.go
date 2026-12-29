// Copyright 2026 Magnobit, Inc. All rights reserved.

package compiler_test

import (
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/compiler"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optequiv"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/internal/qasmimport"
)

func export(t *testing.T, src string, target compiler.Target) string {
	t.Helper()
	c, err := parser.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := compiler.Compile(c, target, false)
	if err != nil {
		t.Fatalf("%s: %v", target, err)
	}
	return out
}

func mustContain(t *testing.T, code string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(code, want) {
			t.Errorf("missing %q in:\n%s", want, code)
		}
	}
}

func mustNotContain(t *testing.T, code string, bads ...string) {
	t.Helper()
	for _, bad := range bads {
		if strings.Contains(code, bad) {
			t.Errorf("unexpected %q in:\n%s", bad, code)
		}
	}
}

// A final MEASURE on a register narrower than c must leave c[3] alone.
func TestWideRegisterMeasureAllIsPerBit(t *testing.T) {
	src := "X 0\nMEASURE 0 -> c[3]\nMEASURE\n"
	q3 := export(t, src, compiler.TargetOpenQASM)
	mustContain(t, q3, `include "stdgates.inc";`, "bit[4] c;", "c[3] = measure q[0];\nc[0] = measure q[0];")
	mustNotContain(t, q3, "c = measure q;")
	q2 := export(t, src, compiler.TargetOpenQASM2)
	mustContain(t, q2, "creg c[4];", "measure q[0] -> c[3];\nmeasure q[0] -> c[0];")
	mustNotContain(t, q2, "measure q -> c;")
}

func TestOpenQASM3ControlFlowIsWellFormed(t *testing.T) {
	code := export(t, "MEASURE 0\nIF c[0]==1 {\n ASSERT c[0]==1\n X 1\n}\nWHILE c[0]==0 MAX 8 {\n X 0\n MEASURE 0\n}\nSWITCH c[0] {\n DEFAULT: Z 1\n CASE 1: X 1\n}\n", compiler.TargetOpenQASM)
	mustContain(t, code,
		"if (c[0] == 1) { x q[1]; }",
		"for int quell_while in [0:7] { if (c[0] == 0) { x q[0]; c[0] = measure q[0]; } }",
		"switch (c[0]) { case 1 { x q[1]; } default { z q[1]; } }")
	back, err := qasmimport.Convert(code)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Warnings) > 0 {
		t.Errorf("import warnings: %v", back.Warnings)
	}
	mustContain(t, back.Quell, "WHILE c[0]==0 MAX 8 {\n  X 0\n  MEASURE 0\n}")
}

func TestOpenQASM2RefusesNestedIF(t *testing.T) {
	c, err := parser.Parse("MEASURE 0\nIF c[0]==1 {\n IF c[1]==1 X 1\n}\n")
	if err != nil {
		t.Fatal(err)
	}
	if code, _, err := compiler.Compile(c, compiler.TargetOpenQASM2, false); err == nil {
		t.Errorf("expected an error, got:\n%s", code)
	}
}

// The inlined iSWAP and the Braket controlled rotations are exact.
func TestExportedGateExpansions(t *testing.T) {
	same := func(a, b string) {
		t.Helper()
		pa, err := parser.Parse(a)
		if err != nil {
			t.Fatal(err)
		}
		pb, err := parser.Parse(b)
		if err != nil {
			t.Fatal(err)
		}
		if e := optequiv.Compare(ir.Lower(pa), ir.Lower(pb), optequiv.Options{}); e.Status != optequiv.StatusEquivalent {
			t.Errorf("%q vs %q: %+v", a, b, e)
		}
	}
	prep := "H 0\nRY 0.7 1\nT 0\n"
	back, err := qasmimport.ConvertPreservingReadout(export(t, prep+"ISWAP 0 1\nH 0\nH 1\n", compiler.TargetOpenQASM))
	if err != nil {
		t.Fatal(err)
	}
	same(prep+"ISWAP 0 1\nH 0\nH 1\n", back.Quell)
	same(prep+"CRX 1.4 0 1\nH 0\nH 1\n", prep+"S 1\nRY 0.7 1\nCNOT 0 1\nRY -0.7 1\nCNOT 0 1\nSDG 1\nH 0\nH 1\n")
	code := export(t, "CRX 1.4 0 1\nCRZ 2*PI 0 1\n", compiler.TargetBraket)
	mustContain(t, code, "circuit.s(1); circuit.ry(1, 0.7); circuit.cnot(0, 1); circuit.ry(1, -0.7); circuit.cnot(0, 1); circuit.si(1)", "circuit.rz(1, 3.14159")
	mustNotContain(t, code, "circuit.crx", "circuit.crz")
}

func TestQiskitControlFlow(t *testing.T) {
	code := export(t, "MEASURE 0\nIF c[0]==1 {\n IF c[1]==1 {\n  X 1\n }\n ELSE {\n  Y 1\n }\n}\nELSE {\n Z 1\n}\nWHILE c[0]==0 MAX 8 {\n X 0\n MEASURE 0\n}\n", compiler.TargetQiskit)
	mustContain(t, code,
		"with qc.if_test((qc.clbits[0], 1)) as else_:\n    with qc.if_test((qc.clbits[1], 1)) as else_1:\n        qc.x(1)\n    with else_1:\n        qc.y(1)\nwith else_:\n    qc.z(1)\n",
		"with qc.for_loop(range(8)):\n    with qc.if_test((qc.clbits[0], 0)):\n        qc.x(0)\n        qc.measure(0, 0)\n")
	mustNotContain(t, code, "while ")
	mustContain(t, export(t, "MEASURE 0\nIF c[0]==1 ISWAP 0 1\n", compiler.TargetQiskit), "import iSwapGate")
}

func TestCirqKeysFollowClassicalBits(t *testing.T) {
	code := export(t, "H 0\nMEASURE 0 -> c[1]\nIF c[1]==1 {\n X 1\n U 1 2 3 2\n}\nELSE {\n H 1\n}\nMEASURE\n", compiler.TargetCirq)
	mustContain(t, code, "import sympy",
		"ops.append(cirq.measure(q[0], key='c1'))",
		"ops.append((cirq.X(q[1])).with_classical_controls('c1'))",
		"ops.append((cirq.ry(rads=1)(q[2])).with_classical_controls('c1'))",
		"ops.append((cirq.H(q[1])).with_classical_controls(sympy.Eq(sympy.Symbol('c1'), 0)))",
		"ops.append(cirq.measure(q[1], key='c1_1'))",
		"# c[1] is measured more than once: its final value has key 'c1_1'")
	mustNotContain(t, code, "'result'")
	mustContain(t, export(t, "H 0\nCNOT 0 1\nMEASURE\n", compiler.TargetCirq), "ops.append(cirq.measure(*q, key='result'))")
}

func TestBraketKeepsMeasurementDestinations(t *testing.T) {
	code := export(t, "X 0\nMEASURE 0 -> c[1]\n", compiler.TargetBraket)
	mustContain(t, code, "circuit.measure(0)", "writes = [(0, 1)]", "print(counts)")
	mustContain(t, export(t, "H 0\nH 2\nMEASURE\n", compiler.TargetBraket), "circuit.i(1)", "print(result.measurement_counts)")
	c, _ := parser.Parse("H 0\nMEASURE\nX 0\n")
	if out, _, err := compiler.Compile(c, compiler.TargetBraket, false); err == nil {
		t.Errorf("a gate after MEASURE must be refused, got:\n%s", out)
	}
}

func TestQSharpUsesRecordedBits(t *testing.T) {
	code := export(t, "RX 1 0\nSX 1\nISWAP 0 1\nMEASURE 0 -> c[1]\nX 0\nIF c[1]==1 X 2\nSWITCH c {\n CASE 2: Z 2\n DEFAULT: H 2\n}\nWHILE c[0]==0 MAX 4 {\n X 0\n MEASURE 0\n}\n", compiler.TargetQSharp)
	mustContain(t, code, "open Microsoft.Quantum.Math;", "mutable c = [Zero, size = 3];", "Rx(1.0, qs[0]);", "CNOT(qs[1], qs[0]);",
		"set c w/= 1 <- M(qs[0]);", "if (c[1] == One) {",
		"if (c[0] == Zero and c[1] == One and c[2] == Zero) {", "for _ in 1..4 {", "return c;")
	mustNotContain(t, code, "SWAP(", "let r = M", "let _sw", "M(qs[2])")
	if n := strings.Count(code, "M(qs["); n != 2 {
		t.Errorf("%d measurements, want the 2 in the source:\n%s", n, code)
	}
	mustContain(t, export(t, "H 0\n", compiler.TargetQSharp), "set c w/= 0 <- M(qs[0]);")
}
