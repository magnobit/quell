package optimizer

import (
	"bytes"
	"context"
	"fmt"

	"github.com/magnobit/quell/internal/ir"
)

// OptimizeLevel applies a deterministic policy and records each executed pass.
func OptimizeLevel(p *ir.Program, level string) (*ir.Program, []Step, error) {
	return OptimizeLevelContext(context.Background(), p, level)
}

func OptimizeLevelContext(ctx context.Context, p *ir.Program, level string) (*ir.Program, []Step, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	passes := PassNames()
	rounds := 1
	switch level {
	case "O0":
		return p, nil, nil
	case "O1":
		passes = passes[:2]
	case "O2":
	case "O3":
		rounds = 4
	default:
		return nil, nil, fmt.Errorf("unknown optimization level %q (use O0, O1, O2 or O3)", level)
	}
	var steps []Step
	for range rounds {
		before := ir.CanonicalBytes(p)
		for _, name := range passes {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			var notes []string
			p, _ = record(&steps, p, name, "none", "", func(in *ir.Program) *ir.Program {
				var out *ir.Program
				out, notes = ApplyPass(in, name)
				return out
			})
			steps[len(steps)-1].Notes = notes
		}
		if rounds == 1 || bytes.Equal(before, ir.CanonicalBytes(p)) {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	return p, steps, nil
}
