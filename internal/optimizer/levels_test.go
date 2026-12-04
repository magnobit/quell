package optimizer_test

import (
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optequiv"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/internal/parser"
	"testing"
)

func TestOptimizationPoliciesEquivalent(t *testing.T) {
	c, err := parser.Parse("H 0\nH 0\nRX 0.2 0\nRX -0.2 0\nCNOT 0 1\n")
	if err != nil {
		t.Fatal(err)
	}
	p := ir.Lower(c)
	for _, level := range []string{"O0", "O1", "O2", "O3"} {
		opt, steps, err := optimizer.OptimizeLevel(p, level)
		if err != nil {
			t.Fatal(err)
		}
		if level == "O0" && len(steps) != 0 || level != "O0" && len(steps) == 0 {
			t.Fatalf("%s steps=%d", level, len(steps))
		}
		if evidence := optequiv.Compare(p, opt, optequiv.Options{}); evidence.Status != optequiv.StatusEquivalent {
			t.Fatalf("%s %+v", level, evidence)
		}
	}
}
