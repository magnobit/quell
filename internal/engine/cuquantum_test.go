package engine

import (
	"context"
	"errors"
	"maps"
	"os"
	"testing"
	"time"

	"github.com/magnobit/quell/internal/ir"
)

func TestCuQuantumPayloadFailClosed(t *testing.T) {
	valid := &ir.Program{NumQubits: 2, Ops: []ir.Op{{Kind: ir.OpH, Qubits: []int{0}}, {Kind: ir.OpCNOT, Qubits: []int{0, 1}}, {Kind: ir.OpMEASURE}}}
	if _, err := cuQuantumPayload(valid, 17, 42); err != nil {
		t.Fatal(err)
	}
	for _, ops := range [][]ir.Op{
		{{Kind: ir.OpCNOT, Qubits: []int{0, 0}}},
		{{Kind: ir.OpX, Qubits: []int{2}}},
		{{Kind: ir.OpRY, Qubits: []int{0}}},
		{{Kind: ir.OpMEASURE}, {Kind: ir.OpX, Qubits: []int{0}}},
		{{Kind: ir.OpRESET, Qubits: []int{0}}},
	} {
		p := *valid
		p.Ops = ops
		if _, err := cuQuantumPayload(&p, 17, 42); err == nil {
			t.Fatalf("accepted invalid ops %v", ops)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	contract, _ := Describe(CuQuantum)
	if _, err := RunAdapter(ctx, contract, "", valid, 17, 42); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}

func TestCuQuantumLive(t *testing.T) {
	// Explicit opt-in ensures ordinary CI never certifies GPU availability.
	if testing.Short() {
		t.Skip("live NVIDIA execution requires explicit opt-in")
	}
	if os.Getenv("QUELL_TEST_CUQUANTUM") != "1" {
		t.Skip("BLOCKED_EXTERNAL: set QUELL_TEST_CUQUANTUM=1 on an NVIDIA host with CuPy and cuQuantum")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	p := &ir.Program{NumQubits: 2, Ops: []ir.Op{{Kind: ir.OpH, Qubits: []int{0}}, {Kind: ir.OpCNOT, Qubits: []int{0, 1}}}}
	contract, _ := Describe(CuQuantum)
	got, err := RunAdapter(ctx, contract, "", p, 1024, 42)
	if err != nil {
		t.Fatal(err)
	}
	if got.Counts["00"]+got.Counts["11"] != 1024 || got.Counts["00"] == 0 || got.Counts["11"] == 0 || got.Version == "" || got.Device == "" {
		t.Fatalf("invalid GPU Bell result: %+v", got)
	}
	replay, err := RunAdapter(ctx, contract, "", p, 1024, 42)
	if err != nil || !maps.Equal(got.Counts, replay.Counts) {
		t.Fatalf("GPU seeded replay mismatch: %+v %v", replay, err)
	}
}
