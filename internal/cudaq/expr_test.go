// Copyright 2026 Magnobit, Inc. All rights reserved.

package cudaq

import (
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
)

// A non-affine angle has no ArgScale derivative: observe refuses it instead
// of producing a slot that binds the wrong thing.
func TestObserveRefusesNonAffineExpression(t *testing.T) {
	c, err := parser.Parse("PARAM a\nPARAM b\nH 0\nRZ a*b 0\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EmitObserve(ir.Lower(c)); err == nil || !strings.Contains(err.Error(), "not affine") {
		t.Fatalf("err = %v", err)
	}
	c, _ = parser.Parse("PARAM a\nH 0\nRZ a/2+0.1 0\n")
	if _, err := EmitObserve(ir.Lower(c)); err != nil {
		t.Fatalf("affine angle refused: %v", err)
	}
}
