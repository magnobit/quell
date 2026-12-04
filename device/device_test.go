// Copyright 2026 Magnobit, Inc. All rights reserved.

package device

import (
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optimizer"
)

func TestDeviceIsNotCompileTarget(t *testing.T) {
	if _, err := Get("qiskit"); err == nil {
		t.Fatal("qiskit is a compile language, not a device profile")
	}
	p, err := Get("heavyhex-toy")
	if err != nil {
		t.Fatal(err)
	}
	if p.QubitState != "known" || p.Qubits != 12 || p.Kind != "hardware" {
		t.Fatalf("%+v", p)
	}
	view, err := OptimizerView(p)
	if err != nil || view.Coupling == nil || view.MaxQubits != 12 {
		t.Fatalf("view %+v err %v", view, err)
	}
	local, err := Get("local-statevector")
	if err != nil {
		t.Fatal(err)
	}
	lv, err := OptimizerView(local)
	if err != nil || lv.Coupling != nil || lv.MaxQubits != 24 || !lv.Dynamic {
		t.Fatalf("%+v", lv)
	}
	if local.Schema != SchemaV1 || local.ReadoutError != nil || local.Calibration != "not loaded" {
		t.Fatalf("unknown calibration was filled in: %+v", local)
	}
}

func TestDeviceRejectsOversizedAndDynamic(t *testing.T) {
	toy, err := Get("heavyhex-toy")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckProgram(toy, &ir.Program{NumQubits: 13, Ops: []ir.Op{{Kind: ir.OpH, Qubits: []int{0}}}}); err == nil {
		t.Fatal("13 qubits must not fit a 12-qubit profile")
	}
	if err := CheckProgram(toy, &ir.Program{NumQubits: 2, Ops: []ir.Op{{Kind: ir.OpIF}}}); err == nil {
		t.Fatal("feed-forward must fail closed")
	}
}

func TestLinearRouteDiffersFromComplete(t *testing.T) {
	prog := &ir.Program{NumQubits: 3, Ops: []ir.Op{{Kind: ir.OpCNOT, Qubits: []int{0, 2}}}}
	line, err := Get("linear-5")
	if err != nil {
		t.Fatal(err)
	}
	full, err := Get("fully-connected-5")
	if err != nil {
		t.Fatal(err)
	}
	lv, err := OptimizerView(line)
	if err != nil {
		t.Fatal(err)
	}
	fv, err := OptimizerView(full)
	if err != nil {
		t.Fatal(err)
	}
	if swaps(optimizer.ExplainDevice(prog, lv, line.ID)) == 0 {
		t.Fatal("a line must insert a SWAP for CNOT 0 2")
	}
	if swaps(optimizer.ExplainDevice(prog, fv, full.ID)) != 0 {
		t.Fatal("a complete graph must not insert a SWAP for CNOT 0 2")
	}
}

func swaps(steps []optimizer.Step) int {
	n := 0
	for _, s := range steps {
		if s.Name == "routing" {
			n = s.SwapAfter
		}
	}
	return n
}
