package bench

import "testing"

func TestExplicitEngineTransitionAndProtocolGate(t *testing.T) {
	b, c := sentinelFixture(), sentinelFixture()
	c.Python = "3.12.10"
	for i := range b.Rows {
		b.Rows[i].Engine = "local-statevector"
		b.Rows[i].SourceHash = b.Rows[i].Workload
		b.Rows[i].SemanticHash = b.Rows[i].Workload
		c.Rows[i].SourceHash = b.Rows[i].SourceHash
		c.Rows[i].SemanticHash = b.Rows[i].SemanticHash
		c.Rows[i].Engine = "density-matrix"
		c.Rows[i].Framework = "qiskit"
		c.Rows[i].Device = "qiskit.quantum_info.DensityMatrix"
	}
	out, e := CompareTransition(b, c, .2, Transition{BaselineEngine: "local-statevector", CandidateEngine: "density-matrix"})
	if e != nil || out.Compared != 2 || out.Incomplete {
		t.Fatal(out, e)
	}
	c.Protocol = "different"
	if _, e = CompareTransition(b, c, .2, Transition{BaselineEngine: "local-statevector", CandidateEngine: "density-matrix"}); e == nil {
		t.Fatal("transition bypassed timing comparability")
	}
	c.Protocol = b.Protocol
	c.Rows[0].SemanticHash = "different-binding"
	out, e = CompareTransition(b, c, .2, Transition{BaselineEngine: "local-statevector", CandidateEngine: "density-matrix"})
	if e != nil || !out.Incomplete || out.Compared != 1 {
		t.Fatal(out, e)
	}
}
func TestSentinelIndependentPhaseRegression(t *testing.T) {
	b, c := sentinelFixture(), sentinelFixture()
	b.Rows[0].Phases = map[string]timing{"compile": {Median: 1, Std: .01, Iterations: 100}}
	c.Rows[0].Phases = map[string]timing{"compile": {Median: 1.5, Std: .4, Iterations: 75}}
	out, e := CompareSentinel(b, c, .2)
	if e != nil || len(out.Findings) != 1 || out.Findings[0].Kind != "phase-unstable" {
		t.Fatal(out, e)
	}
}
