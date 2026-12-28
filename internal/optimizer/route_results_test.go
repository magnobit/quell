// Copyright 2026 Magnobit, Inc. All rights reserved.

package optimizer_test

import (
	"context"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optequiv"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/internal/topology"
	"github.com/magnobit/quell/simulate"
)

func lowerSource(t *testing.T, src string) *ir.Program {
	t.Helper()
	c, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("%v\n%s", err, src)
	}
	return ir.Lower(c)
}

func classicalResult(t *testing.T, p *ir.Program, src string) map[string]int {
	t.Helper()
	r, err := simulate.RunProgramContext(context.Background(), p, simulate.Options{Shots: 3, Seed: 1, CaptureClassical: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, src)
	}
	return r.MeasuredCounts()
}

func requireAdjacent(t *testing.T, ops []ir.Op, m *topology.CouplingMap, src string) {
	t.Helper()
	for _, op := range ops {
		switch op.Kind {
		case ir.OpMEASURE, ir.OpBARRIER:
			continue
		}
		for i := range op.Qubits {
			for j := i + 1; j < len(op.Qubits); j++ {
				if !m.Connected(op.Qubits[i], op.Qubits[j]) {
					t.Fatalf("nonlocal %s %v\n%s", op.Kind, op.Qubits, src)
				}
			}
		}
		if op.Body != nil {
			requireAdjacent(t, []ir.Op{*op.Body}, m, src)
		}
		requireAdjacent(t, op.Then, m, src)
		requireAdjacent(t, op.Else, m, src)
		for _, arm := range op.Cases {
			requireAdjacent(t, arm.Body, m, src)
		}
	}
}

// A routed circuit must report the same classical bits as its source. Every
// circuit here has exactly one possible outcome, so one shot decides.
func TestRoutingKeepsClassicalResults(t *testing.T) {
	line := topology.Linear(9) // larger than every circuit, like a real device
	check := func(src string) {
		t.Helper()
		p := lowerSource(t, src)
		routed, _ := optimizer.OptimizeWithOptions(p, optimizer.Options{Coupling: line})
		requireAdjacent(t, routed.Ops, line, src)
		if want, got := classicalResult(t, p, src), classicalResult(t, routed, src); !reflect.DeepEqual(want, got) {
			t.Fatalf("source gives %v, routed gives %v\n%s\nrouted: %+v", want, got, src, routed.Ops)
		}
	}
	for _, src := range []string{
		"X 0\nCNOT 0 2\nMEASURE\n",
		"X 0\nCNOT 0 2\nMEASURE 0\nMEASURE 2\n",
		"X 0\nCNOT 0 2\nMEASURE 2 -> c[4]\n",
		"X 0\nMEASURE 0\nIF c[0]==1 CNOT 0 3\nMEASURE\n",
		"X 0\nMEASURE 1\nIF c[1]==1 { CNOT 0 3 }\nELSE { X 1 }\nMEASURE\n",
		"X 0\nX 1\nCCX 0 1 4\nMEASURE\n",
		"X 0\nX 2\nCSWAP 0 2 4\nMEASURE\n",
		"X 0\nMEASURE 0\nWHILE c[0]==1 MAX 5 {\n CNOT 0 3\n CNOT 3 0\n MEASURE 0\n}\nMEASURE\n",
	} {
		check(src)
	}

	r := rand.New(rand.NewSource(11))
	gate := func() string {
		q := r.Perm(5)
		switch r.Intn(6) {
		case 0:
			return fmt.Sprintf("X %d", q[0])
		case 1:
			return fmt.Sprintf("SWAP %d %d", q[0], q[1])
		case 2:
			return fmt.Sprintf("CCX %d %d %d", q[0], q[1], q[2])
		case 3:
			return fmt.Sprintf("CSWAP %d %d %d", q[0], q[1], q[2])
		case 4:
			return fmt.Sprintf("ISWAP %d %d", q[0], q[1])
		}
		return fmt.Sprintf("CNOT %d %d", q[0], q[1])
	}
	for i := 0; i < 600; i++ {
		var b strings.Builder
		b.WriteString("qubit q[5]\nX 0\nX 3\n")
		for k := 2 + r.Intn(8); k > 0; k-- {
			switch r.Intn(8) {
			case 0:
				fmt.Fprintf(&b, "MEASURE %d -> c[%d]\n", r.Intn(5), r.Intn(7))
			case 1:
				fmt.Fprintf(&b, "IF c[%d]==%d {\n%s\n%s\n}\nELSE {\n%s\n}\n", r.Intn(5), r.Intn(2), gate(), gate(), gate())
			case 2:
				fmt.Fprintf(&b, "WHILE c[%d]==1 MAX 3 {\n%s\nMEASURE %d -> c[%d]\n}\n", r.Intn(5), gate(), r.Intn(5), r.Intn(5))
			case 3:
				fmt.Fprintf(&b, "SWITCH c[%d] {\nCASE 0: %s\nDEFAULT: %s\n}\n", r.Intn(5), gate(), gate())
			case 4:
				fmt.Fprintf(&b, "RESET %d\n", r.Intn(5))
			default:
				b.WriteString(gate() + "\n")
			}
		}
		b.WriteString("MEASURE\n")
		check(b.String())
	}
}

// RX/RY/RZ(2π) is a global phase, but under a control it is a Z on the
// control and must stay.
func TestControlledRotationPeriodIs4Pi(t *testing.T) {
	for _, gate := range []string{"CRX", "CRY", "CRZ"} {
		for angle, kept := range map[string]int{"0": 0, "2*PI": 1, "-2*PI": 1, "4*PI": 0, "6*PI": 1, "-8*PI": 0} {
			p := lowerSource(t, fmt.Sprintf("H 0\n%s %s 0 1\nH 0\n", gate, angle))
			out, _ := optimizer.Optimize(p)
			n := 0
			for _, op := range out.Ops {
				if string(op.Kind) == gate {
					n++
				}
			}
			if n != kept {
				t.Errorf("%s(%s): %d left, want %d", gate, angle, n, kept)
			}
			if e := optequiv.Compare(p, out, optequiv.Options{}); e.Status != optequiv.StatusEquivalent {
				t.Errorf("%s(%s): %+v", gate, angle, e)
			}
		}
	}
	for _, gate := range []string{"RX", "RY", "RZ", "P"} {
		out, _ := optimizer.Optimize(lowerSource(t, gate+" 2*PI 0\nX 0\n"))
		if len(out.Ops) != 1 {
			t.Errorf("%s(2*PI) should still be removed: %+v", gate, out.Ops)
		}
	}
}

// An unbound angle has a placeholder value that must not be read as zero.
func TestOptimizerKeepsUnboundRotations(t *testing.T) {
	out, _ := optimizer.Optimize(lowerSource(t, "PARAM a\nPARAM b\nRX a 0\nRX b 0\nCRZ a 0 1\n"))
	if len(out.Ops) != 3 {
		t.Fatalf("unbound rotations changed: %+v", out.Ops)
	}
}
