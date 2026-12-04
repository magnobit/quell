package simulate

import (
	"context"
	"fmt"
	"sync"
)

type SweepItem struct {
	Index  int            `json:"index"`
	Seed   int64          `json:"seed"`
	Counts map[string]int `json:"counts,omitempty"`
	Error  string         `json:"error,omitempty"`
}

// Sweep executes ordered, counts-only results. Seed is a batch base; each
// item uses SplitMix64 of the base and its 1-based position.
func (p *PreparedProgram) Sweep(ctx context.Context, sets []map[string]float64, opt PreparedRunOptions, workers int) ([]SweepItem, error) {
	if p == nil || p.prog == nil {
		return nil, fmt.Errorf("sweep: nil prepared program")
	}
	if len(sets) < 1 || len(sets) > 1000 || workers < 1 || workers > 4 || opt.Shots < 0 || opt.Shots > 4096 {
		return nil, fmt.Errorf("sweep: requires 1..1000 sets, 1..4 workers and 0..4096 shots")
	}
	shots := opt.Shots
	if shots == 0 {
		shots = 1000
	}
	if shots*len(sets) > 100000 {
		return nil, fmt.Errorf("sweep: total shots exceed 100000")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	base, _ := resolveSeed(opt.Seed)
	results := make([]SweepItem, len(sets))
	workers = min(workers, len(sets))
	memory := opt.MaxMemoryBytes
	if memory == 0 {
		memory = 256 << 20
	}
	opt.MaxMemoryBytes = memory / uint64(workers)
	if opt.MaxMemoryBytes < estimatedBytes(p.prog.NumQubits, shots) {
		return nil, fmt.Errorf("sweep: insufficient workspace for %d workers", workers)
	}
	var wg sync.WaitGroup
	for worker := range workers {
		wg.Go(func() {
			local := opt
			for i := worker; i < len(sets); i += workers {
				if ctx.Err() != nil {
					return
				}
				z := uint64(base) + uint64(i+1)*0x9e3779b97f4a7c15
				z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
				z = (z ^ (z >> 27)) * 0x94d049bb133111eb
				local.Seed = int64(z ^ (z >> 31))
				if local.Seed == 0 {
					local.Seed = 1
				}
				item := SweepItem{Index: i, Seed: local.Seed}
				bound, err := p.Bind(sets[i])
				if err == nil {
					var result *Result
					result, err = bound.Execute(ctx, local)
					if err == nil {
						item.Counts = result.Counts
					}
				}
				if err != nil {
					item.Error = err.Error()
				}
				results[i] = item
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, nil
}
