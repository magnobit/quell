package device

import (
	"github.com/magnobit/quell/internal/ir"
	"testing"
)

func TestResetCapabilityFailsClosed(t *testing.T) {
	p := &ir.Program{NumQubits: 1, Ops: []ir.Op{{Kind: ir.OpRESET, Qubits: []int{0}}}}
	linear, _ := Get("linear-5")
	if err := CheckProgram(linear, p); err == nil {
		t.Fatal("unknown reset capability accepted")
	}
	local, _ := Get("local-statevector")
	if err := CheckProgram(local, p); err != nil {
		t.Fatal(err)
	}
	yes := true
	linear.Reset = &yes
	if err := CheckProgram(linear, p); err != nil {
		t.Fatal("explicit reset support rejected", err)
	}
	no := false
	local.Reset = &no
	if err := CheckProgram(local, p); err == nil {
		t.Fatal("explicit reset rejection ignored")
	}
}
