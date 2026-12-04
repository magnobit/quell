package bench

import "testing"

func TestSentinelDetectsCorrectnessAndTimingRegressions(t *testing.T) {
	base := Report{Schema: SchemaV2, Protocol: "test-v1", Timing: "same", Hardware: "same", OS: "windows", Arch: "amd64", Go: "test", CPUs: 4, Rows: []Row{
		{Workload: "bell", Framework: "quell", Status: "measured", Correctness: "pass", MeasuredRuns: 5, ExecuteMedianMS: 1, ExecuteStdMS: .02},
		{Workload: "qft", Framework: "quell", Status: "measured", Correctness: "pass", MeasuredRuns: 5, ExecuteMedianMS: 1, ExecuteStdMS: .02},
	}}
	candidate := base
	candidate.Rows = append([]Row(nil), base.Rows...)
	candidate.Rows[0].Correctness = "fail"
	candidate.Rows[1].ExecuteMedianMS = 1.5
	out, err := CompareSentinel(base, candidate, .20)
	if err != nil || !out.Failed || len(out.Findings) != 2 || out.Findings[0].Kind != "correctness" || out.Findings[1].Kind != "performance" {
		t.Fatalf("%+v %v", out, err)
	}
	candidate.Rows[1].ExecuteStdMS = .5
	out, err = CompareSentinel(base, candidate, .20)
	if err != nil || out.Findings[1].Kind != "unstable" {
		t.Fatalf("%+v %v", out, err)
	}
	candidate.OS = "linux"
	if _, err := CompareSentinel(base, candidate, .20); err == nil {
		t.Fatal("accepted different OS")
	}
}
