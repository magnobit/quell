package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/spf13/cobra"
	"net/http"
	"time"

	"github.com/magnobit/quell/analysis"
	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/bench"
	"github.com/magnobit/quell/simulate"
)

type stage2Request struct {
	Action    string               `json:"action"`
	Code      string               `json:"code"`
	Level     string               `json:"level"`
	Device    string               `json:"device"`
	Routing   string               `json:"routing"`
	Seed      int64                `json:"seed"`
	Sets      []map[string]float64 `json:"parameter_sets"`
	Names     []string             `json:"observables"`
	Method    string               `json:"method"`
	Shots     int                  `json:"shots"`
	Baseline  json.RawMessage      `json:"baseline"`
	Candidate json.RawMessage      `json:"candidate"`
}

func runStage2(ctx context.Context, req stage2Request, cache *compile.ArtifactCache) (any, error) {
	switch req.Action {
	case "compile":
		level := req.Level
		if level == "" {
			level = "O2"
		}
		result, hit, stats, err := cache.Compile(ctx, req.Code, compile.OpenQASM, compile.CompileOptions{OptimizationLevel: level, Device: req.Device, Routing: req.Routing, RoutingSeed: req.Seed}, false)
		return map[string]any{"result": result, "cache_hit": hit, "cache": stats}, err
	case "regression":
		return compareStage2(req.Baseline, req.Candidate)
	}
	if len(req.Code) == 0 || len(req.Code) > simulate.MaxPreparedSource {
		return nil, errors.New("source must be 1..65536 bytes")
	}
	switch req.Action {
	case "plan", "sweep":
		prepared, err := simulate.Prepare(req.Code)
		if err != nil {
			return nil, err
		}
		if req.Action == "plan" {
			return simulate.PlanCPU(prepared.Metadata().Qubits, req.Shots, req.Method != "", 0)
		}
		return prepared.Sweep(ctx, req.Sets, simulate.PreparedRunOptions{Options: simulate.Options{Shots: req.Shots, Seed: req.Seed}}, 1)
	case "evaluate", "groups", "minimize":
		model, err := analysis.Load(req.Code)
		if err != nil {
			return nil, err
		}
		if req.Action == "minimize" {
			if len(req.Names) != 1 || len(req.Sets) != 1 {
				return nil, errors.New("minimize requires one observable and one initial point")
			}
			return model.MinimizeContext(ctx, req.Names[0], req.Sets[0], analysis.MinOptions{MaxEvaluations: 100, MaxIter: 100})
		}
		if req.Action == "groups" {
			if len(req.Names) != 1 {
				return nil, errors.New("groups requires one observable name")
			}
			return model.MeasurementGroups(req.Names[0])
		}
		return model.EvaluateBatch(ctx, req.Sets, req.Names, req.Method)
	}
	return nil, errUnknownStage2Action
}

func stage2Handler(cache *compile.ArtifactCache) http.HandlerFunc {
	// Limit aggregate expensive work on the local server.
	slots := make(chan struct{}, 2)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
		var req stage2Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid Stage 2 request"})
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "local Stage 2 worker is busy"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		result, err := runStage2(ctx, req, cache)
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": "quell-stage2-v1", "data": result})
	}
}

var errUnknownStage2Action = errors.New("unknown Stage 2 action")

func compareStage2(a, b []byte) (bench.Sentinel, error) {
	base, err := bench.ReadReport(bytes.NewReader(a))
	if err != nil {
		return bench.Sentinel{}, err
	}
	candidate, err := bench.ReadReport(bytes.NewReader(b))
	if err != nil {
		return bench.Sentinel{}, err
	}
	return bench.CompareSentinel(base, candidate, .2)
}

func newStage2Cmd() *cobra.Command {
	return &cobra.Command{Use: "stage2 <request.json>", Short: "Compile, plan, sweep, evaluate or compare a Stage 2 request", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		raw, err := readLimitedFile(args[0], 8<<20)
		if err != nil {
			return err
		}
		var req stage2Request
		if err = json.Unmarshal(raw, &req); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 20*time.Second)
		defer cancel()
		result, err := runStage2(ctx, req, compile.NewArtifactCache(0))
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"schema_version": "quell-stage2-v1", "data": result})
	}}
}
