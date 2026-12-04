package bench

import "testing"

func sentinelFixture() Report {
	return Report{Schema: SchemaV2, Protocol: "assurance-test-v1", Timing: "same", Hardware: "same", OS: "windows", Arch: "amd64", Go: "test", CPUs: 4, Rows: []Row{
		{Workload: "bell", Framework: "quell", Status: "measured", Correctness: "pass", MeasuredRuns: 5, ExecuteMedianMS: 1, ExecuteStdMS: .02},
		{Workload: "qft", Framework: "quell", Status: "measured", Correctness: "pass", MeasuredRuns: 5, ExecuteMedianMS: 1, ExecuteStdMS: .02},
	}}
}

func TestSentinelAssuranceMetricsAndSource(t *testing.T) {
	b := sentinelFixture()
	c := sentinelFixture()
	b.Rows[0].SourceHash = "source"
	c.Rows[0].SourceHash = "source"
	b.Rows[0].PeakRSSBytes = 100
	c.Rows[0].PeakRSSBytes = 200
	b.Rows[0].ResourceEstimateBytes = 100
	c.Rows[0].ResourceEstimateBytes = 150
	x, y := -1., -.5
	b.Rows[0].Objective = &x
	c.Rows[0].Objective = &y
	out, e := CompareSentinel(b, c, .2)
	if e != nil || len(out.Findings) < 3 || out.Compared != 2 {
		t.Fatal(out, e)
	}
	c.Rows[0].SourceHash = "different"
	if _, e = CompareSentinel(b, c, .2); e == nil {
		t.Fatal("source mismatch accepted")
	}
	c = sentinelFixture()
	c.Rows[0].Status = "skipped"
	out, e = CompareSentinel(sentinelFixture(), c, .2)
	if e != nil || !out.Incomplete || out.Compared != 1 {
		t.Fatal(out, e)
	}
}
