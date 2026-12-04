// Copyright 2026 Magnobit, Inc. All rights reserved.

package optimizer

import (
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/ir"
)

func TestExplainRecordsPasses(t *testing.T) {
	p := &ir.Program{NumQubits: 1, Ops: []ir.Op{
		{Kind: ir.OpRZ, Qubits: []int{0}, Args: []float64{0}},
		{Kind: ir.OpH, Qubits: []int{0}},
		{Kind: ir.OpH, Qubits: []int{0}},
	}}
	steps := Explain(p)
	if len(steps) != len(PassNames()) {
		t.Fatalf("steps %d", len(steps))
	}
	text := FormatExplain(steps)
	if !strings.Contains(text, "target dependency: none") || !strings.Contains(text, "gates ") {
		t.Fatalf("%s", text)
	}
	for _, s := range steps {
		if s.Target != "none" {
			t.Fatalf("language pass tagged %s", s.Target)
		}
	}
}

func TestExplainJSONUsesMeasuredCounts(t *testing.T) {
	p := &ir.Program{NumQubits: 1, Ops: []ir.Op{
		{Kind: ir.OpH, Qubits: []int{0}},
		{Kind: ir.OpH, Qubits: []int{0}},
	}}
	steps := Explain(p)
	rep := Report("none", p, steps)
	if rep.SchemaVersion != ExplainSchema || rep.Original.GateCount != 2 {
		t.Fatalf("%+v", rep)
	}
	var saw bool
	for _, pass := range rep.Passes {
		if pass.Name == "self_inverse_cancellation" && pass.Changed && pass.GatesAfter == 0 {
			saw = true
		}
		if pass.Skipped != "" {
			t.Fatalf("language pass skipped: %+v", pass)
		}
	}
	if !saw {
		t.Fatalf("cancellation was not measured: %+v", rep.Passes)
	}
	if rep.Final.GateCount != 0 {
		t.Fatalf("final %+v", rep.Final)
	}
}

func TestExplainDeviceNamesProfile(t *testing.T) {
	p := &ir.Program{NumQubits: 2, Ops: []ir.Op{
		{Kind: ir.OpH, Qubits: []int{0}},
		{Kind: ir.OpCNOT, Qubits: []int{0, 1}},
	}}
	steps := ExplainDevice(p, TargetProfile{Native: []string{"rz", "sx", "x", "cz"}}, "heavyhex-toy")
	if len(steps) == 0 || steps[0].Target != "heavyhex-toy" {
		t.Fatalf("%+v", steps)
	}
	if strings.Contains(FormatExplain(steps), "--target") {
		t.Fatal("explain must not describe a compile language flag")
	}
}
