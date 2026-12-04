package qec

import (
	"context"
	"fmt"
)

type DecoderComparison struct {
	Status                   string   `json:"status"`
	Schema                   string   `json:"schema"`
	Seed                     int64    `json:"seed"`
	SharedVisibleHistoryHash string   `json:"shared_visible_history_hash"`
	Results                  []Result `json:"results"`
	Meaning                  string   `json:"meaning"`
}

func CompareDecoders(ctx context.Context, config Config, names []string) (*DecoderComparison, error) {
	if len(names) < 2 || len(names) > 3 {
		return nil, fmt.Errorf("compare requires 2..3 explicit compatible decoder identities")
	}
	out := &DecoderComparison{Schema: "quell-qec-decoder-comparison-v1", Meaning: "same seeded physical errors and observable histories; post-run ground truth evaluates each correction; unknown trials retained"}
	out.Status = "TESTED_WITH_TOLERANCE"
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] || name == "none" {
			return nil, fmt.Errorf("duplicate/disabled comparison decoder")
		}
		seen[name] = true
		cfg := config
		cfg.Decoder = name
		plan, e := Build(ctx, cfg)
		if e != nil {
			return nil, e
		}
		result, e := Run(ctx, *plan)
		if e != nil {
			return nil, e
		}
		var histories []string
		for _, shot := range result.Shots {
			histories = append(histories, shot.Decoded.HistoryHash)
		}
		h, e := hash(histories)
		if e != nil {
			return nil, e
		}
		if len(out.Results) == 0 {
			out.Seed = result.Seed
			out.SharedVisibleHistoryHash = h
		} else if h != out.SharedVisibleHistoryHash {
			return nil, fmt.Errorf("decoder comparison physical observable histories differ")
		}
		out.Results = append(out.Results, *result)
		if result.Statistics.Unestablished > 0 {
			out.Status = "NOT_ESTABLISHED"
		}
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return out, nil
}
