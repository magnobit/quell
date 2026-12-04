package assurance

import (
	"context"
	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/portable"
)

func compileStrategy(ctx context.Context, p *ir.Program, target portable.Target, s Strategy) (*ir.Program, []optimizer.Step, *compile.RoutingReport, error) {
	q, steps, e := optimizer.OptimizeLevelContext(ctx, p, s.Level)
	if e != nil {
		return nil, nil, nil, e
	}
	var route *compile.RoutingReport
	if target.Device != "" {
		q, route, e = compile.RouteDeviceContext(ctx, q, target.Device, s.Router, nonzeroSeed(target.Seed), false)
	}
	return q, steps, route, e
}
