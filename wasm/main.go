// Copyright 2026 Magnobit, Inc. All rights reserved.

//go:build js && wasm

// Command wasm exposes the Quell SDK to JavaScript as globalThis.quell, so
// Quell runs entirely inside a browser tab or Node.js with nothing to
// install. Every function takes and returns JSON strings; quell.mjs wraps
// them in a friendly async API.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"syscall/js"
	"time"

	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/sdk"
)

type request struct {
	Source       string             `json:"source"`
	Shots        int                `json:"shots"`
	Seed         json.RawMessage    `json:"seed"` // number or decimal string
	Engine       string             `json:"engine"`
	Params       map[string]float64 `json:"params"`
	Observables  []string           `json:"observables"`
	Observable   string             `json:"observable"`
	Method       string             `json:"method"`
	Wrt          []string           `json:"wrt"`
	Optimizer    string             `json:"optimizer"`
	Gradient     string             `json:"gradient"`
	MaxIter      int                `json:"maxIterations"`
	MaxEvals     int                `json:"maxEvaluations"`
	LearningRate float64            `json:"learningRate"`
	Target       string             `json:"target"`
	Sampling     string             `json:"strategy"`
	Evolve       *sdk.EvolveSpec    `json:"evolve"`
	QEC          *sdk.QECSpec       `json:"qec"`
	Name         string             `json:"name"`
	Args         map[string]any     `json:"args"`
	TimeoutMS    int                `json:"timeoutMs"`
}

type response struct {
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

func reply(data any, err error) string {
	var r response
	if err != nil {
		r.Error = err.Error()
	} else {
		r.OK, r.Data = true, data
	}
	out, mErr := json.Marshal(r)
	if mErr != nil {
		out, _ = json.Marshal(response{Error: mErr.Error()})
	}
	return string(out)
}

func handle(op string, fn func(context.Context, request, *sdk.Program) (any, error)) js.Func {
	return js.FuncOf(func(_ js.Value, args []js.Value) (result any) {
		defer func() {
			if r := recover(); r != nil {
				result = reply(nil, fmt.Errorf("quell %s: internal error: %v", op, r))
			}
		}()
		if len(args) != 1 || args[0].Type() != js.TypeString {
			return reply(nil, fmt.Errorf("quell %s expects one JSON string argument", op))
		}
		var req request
		if err := json.Unmarshal([]byte(args[0].String()), &req); err != nil {
			return reply(nil, fmt.Errorf("quell %s: %w", op, err))
		}
		timeout := 60 * time.Second
		if req.TimeoutMS > 0 {
			timeout = time.Duration(req.TimeoutMS) * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var p *sdk.Program
		if op != "info" && op != "library" && op != "evolve" && op != "qec" {
			var err error
			if p, err = sdk.Parse(req.Source); err != nil {
				return reply(nil, err)
			}
		}
		return reply(fn(ctx, req, p))
	})
}

func main() {
	api := map[string]any{
		"info": handle("info", func(context.Context, request, *sdk.Program) (any, error) {
			engines := []string{}
			for _, e := range sdk.Engines() {
				engines = append(engines, string(e))
			}
			return map[string]any{"language": compile.LanguageVersion, "engines": engines, "targets": sdk.Targets(), "library": sdk.LibraryNames(), "runtime": "wasm"}, nil
		}),
		"validate": handle("validate", func(_ context.Context, _ request, p *sdk.Program) (any, error) {
			return map[string]any{"qubits": p.NumQubits(), "params": p.Params(), "observables": p.Observables(), "warnings": p.Warnings()}, nil
		}),
		"sample": handle("sample", func(ctx context.Context, r request, p *sdk.Program) (any, error) {
			seed, err := parseSeed(r.Seed)
			if err != nil {
				return nil, err
			}
			res, err := p.Sample(ctx, sdk.RunOptions{Shots: r.Shots, Seed: seed, Engine: sdk.Engine(r.Engine), Params: r.Params, Observables: r.Observables, Sampling: r.Sampling})
			if err != nil {
				return nil, err
			}
			out := map[string]any{"counts": res.Counts, "expectations": res.Expectations, "engine": res.Engine, "method": res.Method, "seed": strconv.FormatInt(res.Seed, 10), "qubits": p.NumQubits()}
			if len(res.Probabilities) > 0 && len(res.Probabilities) <= 1<<16 {
				out["probabilities"] = res.Probabilities
			}
			return out, nil
		}),
		"observe": handle("observe", func(ctx context.Context, r request, p *sdk.Program) (any, error) {
			v, err := p.Observe(ctx, r.Observable, r.Params, sdk.Engine(r.Engine))
			return map[string]any{"value": v}, err
		}),
		"gradient": handle("gradient", func(ctx context.Context, r request, p *sdk.Program) (any, error) {
			g, err := p.Gradient(ctx, r.Observable, r.Params, r.Method, r.Wrt...)
			return map[string]any{"gradient": g}, err
		}),
		"minimize": handle("minimize", func(ctx context.Context, r request, p *sdk.Program) (any, error) {
			return p.Minimize(ctx, r.Observable, r.Params, sdk.MinimizeOptions{Optimizer: r.Optimizer, Gradient: r.Gradient, MaxIterations: r.MaxIter, MaxEvaluations: r.MaxEvals, LearningRate: r.LearningRate})
		}),
		"state": handle("state", func(ctx context.Context, r request, p *sdk.Program) (any, error) {
			if p.NumQubits() > 16 {
				return nil, fmt.Errorf("state returns at most 16 qubits")
			}
			amp, err := p.State(ctx, r.Params)
			if err != nil {
				return nil, err
			}
			pairs := make([][2]float64, len(amp))
			for i, a := range amp {
				pairs[i] = [2]float64{real(a), imag(a)}
			}
			return map[string]any{"amplitudes": pairs}, nil
		}),
		"evolve": handle("evolve", func(ctx context.Context, r request, _ *sdk.Program) (any, error) {
			if r.Evolve == nil {
				return nil, fmt.Errorf("evolve needs an evolve object")
			}
			return sdk.EvolveFromSpec(ctx, *r.Evolve)
		}),
		"qec": handle("qec", func(ctx context.Context, r request, _ *sdk.Program) (any, error) {
			if r.QEC == nil {
				return nil, fmt.Errorf("qec needs a qec object")
			}
			return sdk.QECFromSpec(ctx, *r.QEC)
		}),
		"library": handle("library", func(_ context.Context, r request, _ *sdk.Program) (any, error) {
			c, err := sdk.Library(r.Name, r.Args)
			if err != nil {
				return nil, err
			}
			p, err := c.Program()
			if err != nil {
				return nil, err
			}
			return map[string]any{"source": p.Source(), "qubits": p.NumQubits(), "parameters": p.Params(), "observables": p.Observables()}, nil
		}),
		"translate": handle("translate", func(_ context.Context, r request, p *sdk.Program) (any, error) {
			code, err := p.Compile(r.Target)
			return map[string]any{"code": code}, err
		}),
	}
	js.Global().Set("quell", js.ValueOf(api))
	if ready := js.Global().Get("__quellReady"); ready.Type() == js.TypeFunction {
		ready.Invoke()
	}
	select {} // keep the exported functions alive
}

// parseSeed accepts a JSON integer or a decimal string (seeds above 2^53 do
// not survive as JavaScript numbers).
func parseSeed(raw json.RawMessage) (int64, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strconv.ParseInt(s, 10, 64)
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err != nil || f != float64(int64(f)) || f > 1<<53 || f < -(1<<53) {
		return 0, fmt.Errorf("seed must be an integer up to 2^53 or a decimal string")
	}
	return int64(f), nil
}
