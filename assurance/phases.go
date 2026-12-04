package assurance

import (
	"context"
	"github.com/magnobit/quell/internal/bench"
	"github.com/magnobit/quell/simulate"
	"math/rand"
)

func measurePreparedPhases(ctx context.Context, source string, targetParameters map[string]float64, shots int, seed int64, sampling string) (map[string]bench.PhaseTiming, error) {
	phases := map[string]bench.PhaseTiming{}
	preparation, e := bench.MeasureContext(ctx, func() error {
		p, e := simulate.Prepare(source)
		if e != nil {
			return e
		}
		_, e = p.Bind(targetParameters)
		return e
	})
	if e != nil {
		return nil, e
	}
	phases["compile_prepare_bind"] = bench.PhaseFromMeasurement(preparation)
	p, e := bound(ctx, source, targetParameters)
	if e != nil {
		return phases, nil
	}
	eligible, e := verifyPrograms(ctx, p, p, 1e-10)
	if e != nil {
		return nil, e
	}
	if eligible.Status != Proven && eligible.Status != Tested {
		return phases, nil
	}
	evolution, e := bench.MeasureContext(ctx, func() error { _, e := simulate.EvolveUnitaryContext(ctx, p); return e })
	if e != nil {
		return nil, e
	}
	phases["evolution_with_allocation"] = bench.PhaseFromMeasurement(evolution)
	state, e := simulate.EvolveUnitaryContext(ctx, p)
	if e != nil {
		return nil, e
	}
	sampled, e := bench.MeasureContext(ctx, func() error {
		_, e := state.SampleContextStrategy(ctx, shots, rand.New(rand.NewSource(seed)), sampling)
		return e
	})
	if e != nil {
		return nil, e
	}
	phases["sampling_from_prepared_state"] = bench.PhaseFromMeasurement(sampled)
	return phases, ctx.Err()
}
