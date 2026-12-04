// Copyright 2026 Magnobit, Inc. All rights reserved.

package engine

import "testing"

func TestLocalCeilingRejectsTwentyFiveQubits(t *testing.T) {
	if _, err := DecideFor("local-statevector", true, 25); err == nil {
		t.Fatal("25 qubits must not fall through as an unlimited statevector")
	}
	d, err := DecideFor("auto", false, 4)
	if err != nil || d.Actual != LocalStatevector || d.Fallback {
		t.Fatalf("%+v %v", d, err)
	}
}
