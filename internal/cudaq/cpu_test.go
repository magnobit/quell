package cudaq

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/ir"
)

func TestCPUProgramContract(t *testing.T) {
	p := &ir.Program{NumQubits: 1, Params: []string{"theta"}, Ops: []ir.Op{{Kind: ir.OpRY, Qubits: []int{0}, Args: []float64{0}, ArgNames: []string{"theta"}}}}
	if _, err := Emit(p); err == nil {
		t.Fatal("unbound source accepted")
	}
	bound, err := ir.Bind(p, map[string]float64{"theta": .4})
	if err != nil {
		t.Fatal(err)
	}
	code, err := Emit(bound)
	if err != nil || !strings.Contains(code, "0.4") {
		t.Fatalf("bound kernel: %s %v", code, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := RunCPUProgram(ctx, bound, 16, 42); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	if _, err := RunCPUProgram(context.Background(), bound, 100001, 42); err == nil {
		t.Fatal("unbounded shots accepted")
	}
}
