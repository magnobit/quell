package assurance

import (
	"encoding/json"
	"github.com/magnobit/quell/portable"
	"testing"
)

func TestOutputChecksumSurvivesOptionalEmptyJSONFields(t *testing.T) {
	out := portable.Execution{ActualEngine: "density-matrix", BackendVersion: "test", Seed: 42, Counts: map[string]int{"0": 8}, Probabilities: []float64{}, Expectations: map[string]float64{}, ClassicalReadouts: map[string]map[string]int{}, JointReadoutCounts: map[string]int{}}
	want, e := outputHash(out)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(out)
	if e != nil {
		t.Fatal(e)
	}
	var decoded portable.Execution
	if e = json.Unmarshal(raw, &decoded); e != nil {
		t.Fatal(e)
	}
	got, e := outputHash(decoded)
	if e != nil || want != got {
		t.Fatal("optional outputs changed checksum after JSON round trip", want, got, e)
	}
	decoded.Expectations = map[string]float64{"z": 1}
	changed, e := outputHash(decoded)
	if e != nil || changed == want {
		t.Fatal("nonempty output modification escaped checksum", changed, e)
	}
}
