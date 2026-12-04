package portable

import (
	"context"
	"maps"
	"testing"
)

func TestClassicalViewsSurviveResetAndRouting(t *testing.T) {
	source := "H 0\nCNOT 0 2\nMEASURE 0 -> c[1]\nMEASURE 2 -> c[0]\nRESET 0\nRESET 2\n"
	target := Target{Shots: 1024, Seed: 42, ClassicalRegisters: map[string][]int{"first": {0}, "second": {1}, "pair": {0, 1}}}
	original, err := Run(context.Background(), source, target)
	if err != nil {
		t.Fatal(err)
	}
	if original.Counts["000"] != 1024 || !maps.Equal(original.ClassicalReadouts["first"], original.ClassicalReadouts["second"]) || len(original.ClassicalReadouts["pair"]) != 2 || original.ClassicalReadouts["pair"]["00"]+original.ClassicalReadouts["pair"]["11"] != 1024 {
		t.Fatalf("classical records lost: %+v", original)
	}
	if original.JointReadoutCounts["000/000"]+original.JointReadoutCounts["000/011"] != 1024 {
		t.Fatalf("joint correlation lost: %v", original.JointReadoutCounts)
	}
	for _, router := range []string{"shortest", "lookahead", "sabre"} {
		target.Device = "dynamic-linear-5"
		target.Router = router
		plan, err := Build(context.Background(), source, []Target{target})
		if err != nil {
			t.Fatal(err)
		}
		result, err := RunPlan(context.Background(), source, *plan, 0)
		if err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(result.JointReadoutCounts, original.JointReadoutCounts) {
			t.Fatalf("%s changed quantum/classical correlation: %v %v", router, result.JointReadoutCounts, original.JointReadoutCounts)
		}
	}
	t.Logf("classical pair %v, quantum %v", original.ClassicalReadouts["pair"], original.Counts)
}

func TestFinalPartialClassicalReadoutAndLimits(t *testing.T) {
	source := "X 0\nCNOT 0 1\nMEASURE 0 -> c[1]\n"
	target := Target{Shots: 16, Seed: 42, ClassicalRegisters: map[string][]int{"flag": {1}, "other": {0}}}
	result, err := Run(context.Background(), source, target)
	if err != nil || result.ClassicalReadouts["flag"]["1"] != 16 || result.ClassicalReadouts["other"]["0"] != 16 || result.Counts["11"] != 16 {
		t.Fatalf("partial readout: %v %v", result, err)
	}
	routedTarget := target
	routedTarget.Device = "linear-5"
	routed, err := Run(context.Background(), "X 0\nCNOT 0 3\nMEASURE 0 -> c[1]\n", routedTarget)
	if err != nil || routed.Counts["1001"] != 16 || routed.JointReadoutCounts["1001/0010"] != 16 {
		t.Fatalf("final routed classical mapping: %v %v", routed, err)
	}
	target.MemoryBytes = 1000
	if result, err := Run(context.Background(), source, target); err == nil || result != nil {
		t.Fatal("classical output memory limit ignored")
	}
	target.MemoryBytes = 0
	target.Engine = "density-matrix"
	v, err := Check(context.Background(), source, target)
	if err != nil || v.Compatibility.Status != Unsupported {
		t.Fatalf("unsupported external classical readout accepted: %+v %v", v, err)
	}
}
