package engine

import (
	"context"
	"github.com/magnobit/quell/internal/ir"
	"testing"
)

func TestPortableStabilizerUsesCompiledIR(t *testing.T) {
	contract, _ := Describe(Stabilizer)
	p := &ir.Program{NumQubits: 2, Ops: []ir.Op{{Kind: ir.OpMEASURE}}}
	result, e := RunAdapter(context.Background(), contract, "X 0\nCNOT 0 1\nMEASURE\n", p, 128, 42)
	if e != nil || result.Counts["00"] != 128 || result.Counts["11"] != 0 {
		t.Fatal("adapter reparsed stale unoptimized source", result, e)
	}
	p.NoiseBitFlip = .1
	if _, e = RunStabilizerProgramContext(context.Background(), p, 128, 42); e == nil {
		t.Fatal("unsupported noise silently ignored")
	}
}
