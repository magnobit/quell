// Copyright 2026 Magnobit, Inc. All rights reserved.

package simulate

import (
	"math/rand"
	"reflect"
	"testing"
)

func TestSampleKeepsQubitZeroOnTheRight(t *testing.T) {
	res, err := Run("X 1\nMEASURE\n", 8)
	if err != nil {
		t.Fatal(err)
	}
	if res.Counts["10"] != 8 || res.Counts["01"] != 0 {
		t.Fatalf("qubit 1 must be the left bit, got %v", res.Counts)
	}
	if bitString(2, 1) != "01" || bitString(2, 2) != "10" {
		t.Fatalf("bitString order changed")
	}
	bell, err := Run("H 0\nCNOT 0 1\nMEASURE\n", 40)
	if err != nil {
		t.Fatal(err)
	}
	if bell.Counts["00"]+bell.Counts["11"] != 40 {
		t.Fatalf("%v", bell.Counts)
	}
}

func TestCDFPreservesSeededLinearCounts(t *testing.T) {
	sv := New(8)
	sv.H(0)
	sv.RY(2, 0.7)
	sv.CNOT(0, 7)
	const shots = 4096
	rng := rand.New(rand.NewSource(19))
	want := map[string]int{}
	probs := sv.Probs()
	for range shots {
		r, acc := rng.Float64(), 0.0
		chosen := len(probs) - 1
		for i, p := range probs {
			acc += p
			if r < acc {
				chosen = i
				break
			}
		}
		want[bitString(sv.N, chosen)]++
	}
	got := sv.Sample(shots, rand.New(rand.NewSource(19)))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CDF counts %v, linear counts %v", got, want)
	}
}
