package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/magnobit/quell/internal/bench"
	"github.com/magnobit/quell/simulate"
	"github.com/spf13/cobra"
)

func readLimitedFile(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("input exceeds %d bytes", limit)
	}
	return data, nil
}

func newSweepCmd() *cobra.Command {
	var params string
	var shots, workers int
	var seed int64
	var timeout time.Duration
	cmd := &cobra.Command{Use: "sweep <source.quell>", Short: "Prepare once and run a bounded local CPU parameter sweep", Args: cobra.ExactArgs(1)}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		src, err := readLimitedFile(args[0], simulate.MaxPreparedSource)
		if err != nil {
			return err
		}
		raw, err := readLimitedFile(params, 1<<20)
		if err != nil {
			return err
		}
		var request struct {
			Schema string               `json:"schema_version"`
			Sets   []map[string]float64 `json:"parameter_sets"`
		}
		if err := json.Unmarshal(raw, &request); err != nil {
			return err
		}
		if request.Schema != "quell-sweep-v1" {
			return fmt.Errorf("expected quell-sweep-v1 request")
		}
		if timeout <= 0 {
			return fmt.Errorf("timeout must be positive")
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
		defer cancel()
		prepared, err := simulate.Prepare(string(src))
		if err != nil {
			return err
		}
		items, err := prepared.Sweep(ctx, request.Sets, simulate.PreparedRunOptions{Options: simulate.Options{Shots: shots, Seed: seed}}, workers)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"schema_version": "quell-sweep-result-v1", "engine": "local-statevector", "program": prepared.Metadata(), "items": items})
	}
	f := cmd.Flags()
	f.StringVar(&params, "params", "", "quell-sweep-v1 JSON request")
	_ = cmd.MarkFlagRequired("params")
	f.IntVar(&shots, "shots", 128, "shots per point")
	f.IntVar(&workers, "workers", 1, "concurrent CPU runs (1..4)")
	f.Int64Var(&seed, "seed", 0, "batch seed; zero generates a base seed")
	f.DurationVar(&timeout, "timeout", 30*time.Second, "time limit")
	return cmd
}

type commandExit struct {
	code int
	err  error
}

func (e commandExit) Error() string { return e.err.Error() }

func newRegressionCmd() *cobra.Command {
	root := &cobra.Command{Use: "regression", Short: "Compare compatible benchmark sessions"}
	var baseline, candidate string
	var threshold float64
	var asJSON bool
	cmd := &cobra.Command{Use: "compare", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		read := func(path string) (bench.Report, error) {
			file, err := os.Open(path)
			if err != nil {
				return bench.Report{}, err
			}
			defer file.Close()
			return bench.ReadReport(file)
		}
		a, err := read(baseline)
		if err != nil {
			return commandExit{2, err}
		}
		b, err := read(candidate)
		if err != nil {
			return commandExit{2, err}
		}
		report, err := bench.CompareSentinel(a, b, threshold)
		if err != nil {
			return commandExit{2, err}
		}
		out := cmd.OutOrStdout()
		if asJSON {
			if err := json.NewEncoder(out).Encode(report); err != nil {
				return err
			}
		} else {
			fmt.Fprintf(out, "%s: %d findings\n", report.Comparability, len(report.Findings))
			for _, f := range report.Findings {
				fmt.Fprintf(out, "%s %s: %s\n", f.Kind, f.Workload, f.Detail)
			}
		}
		if report.Failed {
			return fmt.Errorf("correctness regression")
		}
		return nil
	}}
	f := cmd.Flags()
	f.StringVar(&baseline, "baseline", "", "baseline benchmark JSON")
	f.StringVar(&candidate, "candidate", "", "candidate benchmark JSON")
	f.Float64Var(&threshold, "threshold", 0.20, "relative increase that triggers a timing warning")
	f.BoolVar(&asJSON, "json", false, "print structured findings")
	_ = cmd.MarkFlagRequired("baseline")
	_ = cmd.MarkFlagRequired("candidate")
	root.AddCommand(cmd)
	return root
}
