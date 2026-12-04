package assurance

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/portable"
)

func verifyPlanTransformation(ctx context.Context, source string, v portable.Variant) (Verification, error) {
	p, e := bound(ctx, source, v.Target.Parameters)
	if e != nil {
		return Verification{}, e
	}
	target := v.Target
	level := target.OptimizationLevel
	if level == "" {
		level = "O0"
	}
	strategy := Strategy{Level: level, Engine: target.Engine, Router: target.Router}
	if len(v.LogicalToPhysical) == 0 {
		target.Device = ""
		strategy.Router = ""
	}
	q, _, route, e := compileStrategy(ctx, p, target, strategy)
	if e != nil {
		return Verification{}, e
	}
	if ir.Hash(q) != v.IRHash {
		return Verification{}, fmt.Errorf("plan transformation differs from verified compiler output")
	}
	if route != nil {
		return verifyRouted(ctx, p, q, route.FinalLayout)
	}
	return verifyPrograms(ctx, p, q, 1e-10)
}
