package compiler

import (
	"github.com/magnobit/quell/internal/ir"
	"strings"
	"testing"
)

func TestRH1ResetEmission(t *testing.T) {
	op := ir.Op{Kind: ir.OpRESET, Qubits: []int{0}}
	for name, emit := range map[string]func(ir.Op) (string, error){"qiskit": opToQiskit, "cirq": opToCirq} {
		out, err := emit(op)
		if err != nil || !strings.Contains(strings.ToLower(out), "reset") {
			t.Fatalf("%s: %q %v", name, out, err)
		}
	}
	for _, v := range []ir.Op{op, {Kind: ir.OpPAR, Then: []ir.Op{op}}} {
		if out, err := opToBraket(v); err == nil || out != "" {
			t.Fatalf("reset silently omitted: %q %v", out, err)
		}
	}
}
