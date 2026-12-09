package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/magnobit/quell/assurance"
	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/estimate"
	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/portable"
	"github.com/magnobit/quell/sdk"
	"github.com/spf13/cobra"
)

const sdkSchema = "quell-sdk-v1"

type sdkRequest struct {
	Schema    string             `json:"schema"`
	Operation string             `json:"operation"`
	Source    string             `json:"source,omitempty"`
	Candidate string             `json:"candidate,omitempty"`
	Bindings  map[string]float64 `json:"bindings,omitempty"`
	Shots     int                `json:"shots,omitempty"`
	Seed      string             `json:"seed,omitempty"`
	TimeoutMS int                `json:"timeout_ms"`
	// Fields for the v1.1 operations (sample, observe, gradient, minimize,
	// state, translate). Older clients never send them.
	Engine         string          `json:"engine,omitempty"`
	Observables    []string        `json:"observables,omitempty"`
	Observable     string          `json:"observable,omitempty"`
	Method         string          `json:"method,omitempty"`
	Wrt            []string        `json:"wrt,omitempty"`
	Optimizer      string          `json:"optimizer,omitempty"`
	MaxIterations  int             `json:"max_iterations,omitempty"`
	MaxEvaluations int             `json:"max_evaluations,omitempty"`
	LearningRate   float64         `json:"learning_rate,omitempty"`
	Target         string          `json:"target,omitempty"`
	Sampling       string          `json:"sampling_strategy,omitempty"`
	Evolve         *sdk.EvolveSpec `json:"evolve,omitempty"`
	QEC            *sdk.QECSpec    `json:"qec,omitempty"`
	Name           string          `json:"name,omitempty"`
	Args           map[string]any  `json:"args,omitempty"`
	// observe_batch and kernel.
	Batch    []map[string]float64 `json:"batch,omitempty"`
	Points   []map[string]float64 `json:"points,omitempty"`
	WithGrad bool                 `json:"with_gradient,omitempty"`
}

type sdkProblem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

type sdkResponse struct {
	Schema string      `json:"schema"`
	Data   any         `json:"data,omitempty"`
	Error  *sdkProblem `json:"error,omitempty"`
}

func newSDKCmd() *cobra.Command {
	return &cobra.Command{Use: "sdk", Short: "Read one versioned SDK request from stdin", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		var req sdkRequest
		response := sdkResponse{Schema: sdkSchema}
		raw, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), (1<<20)+1))
		if err != nil || len(raw) > 1<<20 {
			response.Error = &sdkProblem{Code: "invalid_input", Message: "request exceeds 1 MiB or could not be read"}
		} else if err := decodeSDKRequest(raw, &req); err != nil {
			response.Error = &sdkProblem{Code: "invalid_input", Message: err.Error()}
		} else {
			ctx, cancel := context.WithTimeout(cmd.Context(), time.Duration(req.TimeoutMS)*time.Millisecond)
			defer cancel()
			response.Data, response.Error = executeSDK(ctx, req)
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(response)
	}}
}

func decodeSDKRequest(raw []byte, req *sdkRequest) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(req); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return fmt.Errorf("expected one JSON request")
	}
	if req.Schema != sdkSchema || req.TimeoutMS < 1 || req.TimeoutMS > 120000 {
		return fmt.Errorf("expected %s and timeout_ms in 1..120000", sdkSchema)
	}
	if len(req.Source) > 64<<10 || len(req.Candidate) > 64<<10 {
		return fmt.Errorf("source exceeds 64 KiB")
	}
	return nil
}

func executeSDK(ctx context.Context, req sdkRequest) (any, *sdkProblem) {
	problem := func(code string, err error, details any) (any, *sdkProblem) {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			code = "canceled"
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code = "timeout"
		}
		return nil, &sdkProblem{code, err.Error(), details}
	}
	switch req.Operation {
	case "capabilities":
		identity, err := assurance.CurrentExecutionIdentity()
		if err != nil {
			return problem("runtime_unavailable", err, nil)
		}
		return map[string]any{"language": compile.LanguageVersion, "ir": compile.IRVersion, "compiler": compile.CompilerVersion, "cli_version": version, "build": compile.BuildIdentity(), "identity": identity, "operations": []string{"validate", "compile", "convert", "run", "verify", "cpu-plan", "run-native", "sample", "observe", "gradient", "minimize", "state", "translate", "library", "evolve", "qec", "observe_batch", "kernel"}, "library": sdk.LibraryNames(), "targets": []string{"openqasm-3"}, "translate_targets": sdk.Targets(), "engines": sdkEngineNames(), "conversion_schema": assurance.InteropSchema}, nil
	case "validate":
		c, err := parser.ParseContext(ctx, req.Source)
		if err != nil {
			return problem("invalid_input", err, nil)
		}
		if err := check.Fail(c); err != nil {
			return problem("invalid_input", err, nil)
		}
		return map[string]any{"qubits": c.NumQubits, "parameters": c.Params, "warnings": c.Warnings}, nil
	case "compile", "convert":
		report, err := assurance.ExportInterop(ctx, req.Source, req.Bindings)
		if err != nil {
			code := "invalid_input"
			if report.Diagnostic != nil && (report.Diagnostic.Category == "unsupported_operation" || report.Diagnostic.Category == "capability" || report.Diagnostic.Category == "resource_limit") {
				code = "unsupported"
			}
			return problem(code, err, report)
		}
		return report, nil
	case "verify":
		report, err := assurance.VerifyIR(ctx, req.Source, req.Candidate, req.Bindings, 1e-12)
		if err != nil {
			return problem("invalid_input", err, nil)
		}
		return report, nil
	case "run", "cpu-plan", "run-native":
		seed, err := strconv.ParseInt(req.Seed, 10, 64)
		if err != nil || strconv.FormatInt(seed, 10) != req.Seed || req.Shots < 1 || req.Shots > 10000 {
			return problem("invalid_input", fmt.Errorf("run requires a canonical signed int64 seed and 1..10000 shots"), nil)
		}
		c, err := parser.ParseContext(ctx, req.Source)
		if err != nil {
			return problem("invalid_input", err, nil)
		}
		if err := check.Fail(c); err != nil {
			return problem("invalid_input", err, nil)
		}
		if c.NumQubits > 16 {
			return problem("unsupported", fmt.Errorf("SDK v1 run supports at most 16 qubits"), nil)
		}
		bits := make([]int, max(1, c.NumQubits))
		for i := range bits {
			bits[i] = i
		}
		target := portable.Target{Engine: "local-statevector", Device: "local-statevector", Shots: req.Shots, Seed: seed, Parameters: req.Bindings, ClassicalRegisters: map[string][]int{"c": bits}}
		native := req.Operation != "run"
		var stats estimate.CircuitStats
		if native {
			program := ir.Lower(c)
			if err := checkNativeCPU(program); err != nil {
				return problem("unsupported", err, nil)
			}
			stats = estimate.StatsFromProgram(program)
			target.MemoryBytes = 32 << 20
		}
		variant, err := portable.Check(ctx, req.Source, target)
		if err != nil {
			return problem("invalid_input", err, nil)
		}
		if variant.Compatibility.Status != portable.Supported && variant.Compatibility.Status != portable.RequiresLowering {
			return problem("unsupported", fmt.Errorf("local runtime capability check rejected this program"), variant.Compatibility)
		}
		if req.Operation == "cpu-plan" {
			return map[string]any{"schema": "quell-sdk-cpu-plan-v1", "engine": target.Engine, "precision": "complex128", "source_hash": sdkSourceDigest(req.Source), "ir_hash": variant.IRHash, "stats": stats, "resources": variant.Resources, "logical_to_physical": variant.LogicalToPhysical, "classical_registers": target.ClassicalRegisters}, nil
		}
		result, err := portable.Run(ctx, req.Source, target)
		if err != nil {
			return problem("runtime_unavailable", err, nil)
		}
		if result.ActualEngine != "local-statevector" {
			return problem("runtime_unavailable", fmt.Errorf("unexpected execution engine"), nil)
		}
		// Publish an explicit projection so no nested target seed escapes as a JSON number.
		data := map[string]any{"counts": result.Counts, "classical_readouts": result.ClassicalReadouts, "joint_readout_counts": result.JointReadoutCounts, "probabilities": result.Probabilities, "seed": strconv.FormatInt(result.Seed, 10), "seed_generated": result.SeedGenerated, "engine": result.ActualEngine, "target": result.ActualTarget, "result_id": result.ResultID, "source_hash": result.SourceHash, "timings_ns": result.TimingsNS, "ir_hash": result.Variant.IRHash, "logical_to_physical": result.Variant.LogicalToPhysical, "classical_registers": target.ClassicalRegisters}
		if result.ExecutionMethod != "" {
			data["execution_method"] = result.ExecutionMethod
		}
		return data, nil
	case "sample", "observe", "gradient", "minimize", "state", "translate", "observe_batch", "kernel":
		return executeSDKv11(ctx, req, problem)
	case "evolve":
		if req.Evolve == nil {
			return problem("invalid_input", fmt.Errorf("evolve needs an evolve object"), nil)
		}
		res, err := sdk.EvolveFromSpec(ctx, *req.Evolve)
		if err != nil {
			return problem("invalid_input", err, nil)
		}
		data := map[string]any{"times": res.Times, "expectations": res.Expectations, "steps": res.Steps, "method": res.Method}
		if len(res.Probabilities) <= 1<<sdkMaxReturnedQubits {
			data["probabilities"] = res.Probabilities
		}
		return data, nil
	case "qec":
		if req.QEC == nil {
			return problem("invalid_input", fmt.Errorf("qec needs a qec object"), nil)
		}
		data, err := sdk.QECFromSpec(ctx, *req.QEC)
		if err != nil {
			return problem("invalid_input", err, nil)
		}
		return data, nil
	case "library":
		c, err := sdk.Library(req.Name, req.Args)
		if err != nil {
			return problem("invalid_input", err, nil)
		}
		p, err := c.Program()
		if err != nil {
			return problem("invalid_input", err, nil)
		}
		return map[string]any{"name": req.Name, "source": p.Source(), "qubits": p.NumQubits(), "parameters": p.Params(), "observables": p.Observables()}, nil
	default:
		return problem("unsupported", fmt.Errorf("unsupported SDK operation %q", req.Operation), nil)
	}
}

func sdkEngineNames() []string {
	var out []string
	for _, e := range sdk.Engines() {
		out = append(out, string(e))
	}
	return out
}

// sdkMaxReturnedQubits bounds dense probability and amplitude payloads.
const sdkMaxReturnedQubits = 16

// executeSDKv11 serves the in-process SDK operations added in v1.1. They
// share the public Go SDK (package sdk), so Go and Python see one behaviour.
func executeSDKv11(ctx context.Context, req sdkRequest, problem func(string, error, any) (any, *sdkProblem)) (any, *sdkProblem) {
	p, err := sdk.Parse(req.Source)
	if err != nil {
		return problem("invalid_input", err, nil)
	}
	classify := func(err error) (any, *sdkProblem) {
		msg := err.Error()
		if strings.Contains(msg, "unsupported") || strings.Contains(msg, "not supported") || strings.Contains(msg, "exceeds") || strings.Contains(msg, "limit") {
			return problem("unsupported", err, nil)
		}
		return problem("invalid_input", err, nil)
	}
	switch req.Operation {
	case "sample":
		seed := int64(0)
		if req.Seed != "" {
			seed, err = strconv.ParseInt(req.Seed, 10, 64)
			if err != nil || strconv.FormatInt(seed, 10) != req.Seed {
				return problem("invalid_input", fmt.Errorf("seed must be a canonical signed int64 decimal string"), nil)
			}
		}
		if req.Shots < 1 || req.Shots > 1_000_000 {
			return problem("invalid_input", fmt.Errorf("sample requires 1..1000000 shots"), nil)
		}
		res, err := p.Sample(ctx, sdk.RunOptions{Shots: req.Shots, Seed: seed, Engine: sdk.Engine(req.Engine), Params: req.Bindings, Observables: req.Observables, Sampling: req.Sampling})
		if err != nil {
			return classify(err)
		}
		data := map[string]any{"counts": res.Counts, "expectations": res.Expectations, "engine": res.Engine, "seed": strconv.FormatInt(res.Seed, 10), "seed_generated": res.SeedGenerated, "method": res.Method, "qubits": p.NumQubits(), "source_hash": sdkSourceDigest(req.Source)}
		if len(res.Probabilities) > 0 && len(res.Probabilities) <= 1<<sdkMaxReturnedQubits {
			data["probabilities"] = res.Probabilities
		}
		return data, nil
	case "observe":
		v, err := p.Observe(ctx, req.Observable, req.Bindings, sdk.Engine(req.Engine))
		if err != nil {
			return classify(err)
		}
		return map[string]any{"observable": req.Observable, "value": v, "engine": firstNonEmpty(req.Engine, string(sdk.StateVector))}, nil
	case "gradient":
		g, err := p.Gradient(ctx, req.Observable, req.Bindings, req.Method, req.Wrt...)
		if err != nil {
			return classify(err)
		}
		return map[string]any{"observable": req.Observable, "gradient": g, "method": firstNonEmpty(req.Method, "auto")}, nil
	case "minimize":
		res, err := p.Minimize(ctx, req.Observable, req.Bindings, sdk.MinimizeOptions{Optimizer: req.Optimizer, Gradient: req.Method, MaxIterations: req.MaxIterations, MaxEvaluations: req.MaxEvaluations, LearningRate: req.LearningRate})
		if err != nil {
			return classify(err)
		}
		return map[string]any{"observable": req.Observable, "value": res.Value, "parameters": res.Params, "evaluations": res.Evaluations, "iterations": res.Iterations, "converged": res.Converged, "reason": res.Reason, "history": res.History, "optimizer": firstNonEmpty(req.Optimizer, "nelder-mead")}, nil
	case "state":
		if p.NumQubits() > sdkMaxReturnedQubits {
			return problem("unsupported", fmt.Errorf("state returns at most %d qubits over the SDK transport", sdkMaxReturnedQubits), nil)
		}
		amp, err := p.State(ctx, req.Bindings)
		if err != nil {
			return classify(err)
		}
		pairs := make([][2]float64, len(amp))
		for i, a := range amp {
			pairs[i] = [2]float64{real(a), imag(a)}
		}
		return map[string]any{"qubits": p.NumQubits(), "amplitudes": pairs}, nil
	case "observe_batch":
		res, err := p.ObserveBatch(ctx, req.Observables, req.Batch, sdk.BatchOptions{Gradient: req.WithGrad, Method: req.Method, Wrt: req.Wrt, Engine: req.Engine})
		if err != nil {
			return classify(err)
		}
		data := map[string]any{"observables": req.Observables, "values": res.Values, "engine": "quell-exact"}
		if res.CUDAQ != nil {
			data["engine"] = "cudaq"
			data["cudaq"] = map[string]any{"target": res.CUDAQ.Target, "version": res.CUDAQ.Version, "device": res.CUDAQ.Device}
		}
		if req.WithGrad {
			data["gradients"] = res.Gradients
			data["method"] = firstNonEmpty(req.Method, "auto")
		}
		return data, nil
	case "kernel":
		k, err := p.Kernel(ctx, req.Batch, req.Points)
		if err != nil {
			return classify(err)
		}
		return map[string]any{"kernel": k, "kind": "fidelity"}, nil
	case "translate":
		out, err := p.Compile(req.Target)
		if err != nil {
			return classify(err)
		}
		return map[string]any{"target": req.Target, "code": out, "source_hash": sdkSourceDigest(req.Source)}, nil
	}
	return problem("unsupported", fmt.Errorf("unsupported SDK operation %q", req.Operation), nil)
}

func sdkSourceDigest(source string) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(source)))
}

// The first native Cloud contract bounds cost without relying on an exporter.
// Dynamic programs continue to use the independently qualified C1 fixtures.
func checkNativeCPU(p *ir.Program) error {
	if len(p.Ops) < 2 || len(p.Ops) > 128 || p.Ops[len(p.Ops)-1].Kind != ir.OpMEASURE {
		return fmt.Errorf("native CPU requires 2..128 operations ending in one measurement")
	}
	if ir.HasNoise(p) {
		return fmt.Errorf("native CPU v1 does not admit noise")
	}
	for _, op := range p.Ops[:len(p.Ops)-1] {
		switch op.Kind {
		case ir.OpH, ir.OpX, ir.OpY, ir.OpZ, ir.OpS, ir.OpSDG, ir.OpT, ir.OpTDG, ir.OpSX,
			ir.OpRX, ir.OpRY, ir.OpRZ, ir.OpP, ir.OpU, ir.OpCNOT, ir.OpCZ, ir.OpSWAP,
			ir.OpISWAP, ir.OpCRX, ir.OpCRY, ir.OpCRZ, ir.OpCCX, ir.OpCSWAP, ir.OpBARRIER:
		default:
			return fmt.Errorf("native CPU v1 does not admit %s before terminal measurement", op.Kind)
		}
	}
	return nil
}
