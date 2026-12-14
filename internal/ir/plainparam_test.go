// Copyright 2026 Magnobit, Inc. All rights reserved.

package ir

import "testing"

func TestArgLabelKeepsExpressionPrecedence(t *testing.T) {
	op := Op{Args: []float64{0}, ArgNames: []string{"a+b"}, ArgScale: []float64{-1}, ArgShift: []float64{0}}
	if got := op.ArgLabel(0); got != "-(a+b)" {
		t.Fatalf("got %q", got)
	}
	op = Op{Args: []float64{0}, ArgNames: []string{"theta"}, ArgScale: []float64{0.5}, ArgShift: []float64{0}}
	if got := op.ArgLabel(0); got != "0.5*theta" {
		t.Fatalf("got %q", got)
	}
	for name, want := range map[string]bool{"theta": true, "g_1": true, "a*b": false, "1x": false, "": false} {
		if IsPlainParam(name) != want {
			t.Errorf("IsPlainParam(%q) != %v", name, want)
		}
	}
}
