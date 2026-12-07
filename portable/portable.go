// Copyright 2026 Magnobit, Inc. All rights reserved.

// Package portable checks and prepares bounded, versioned quantum execution plans.
package portable

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/device"
	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/engine"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/simulate"
)

const Schema = "quell-portable-plan-v1"

type Status string

const (
	Supported        Status = "supported"
	RequiresLowering Status = "requires_lowering"
	Unsupported      Status = "unsupported"
	Unknown          Status = "unknown"
)

type EngineContract = engine.Contract

type Target struct {
	OptimizationLevel  string             `json:"optimization_level,omitempty"`
	SamplingStrategy   string             `json:"sampling_strategy,omitempty"`
	ClassicalRegisters map[string][]int   `json:"classical_registers,omitempty"`
	Parameters         map[string]float64 `json:"parameters,omitempty"`
	Observables        []string           `json:"observables,omitempty"`
	Engine             string             `json:"engine"`
	Device             string             `json:"device"`
	Shots              int                `json:"shots"`
	Seed               int64              `json:"seed,omitempty"`
	MemoryBytes        uint64             `json:"memory_bytes,omitempty"`
	Router             string             `json:"router,omitempty"`
}

type Reason struct {
	Status Status `json:"status"`
	Code   string `json:"code"`
	Path   string `json:"ir_path,omitempty"`
	Detail string `json:"detail"`
}

type Compatibility struct {
	Status  Status   `json:"status"`
	Reasons []Reason `json:"reasons"`
}

func (c *Compatibility) add(status Status, code, path, detail string) {
	rank := []Status{Supported, RequiresLowering, Unknown, Unsupported}
	if slices.Index(rank, status) > slices.Index(rank, c.Status) {
		c.Status = status
	}
	c.Reasons = append(c.Reasons, Reason{status, code, path, detail})
}

type Variant struct {
	Target            Target            `json:"target"`
	Engine            *EngineContract   `json:"engine,omitempty"`
	Device            *device.Profile   `json:"device,omitempty"`
	Compatibility     Compatibility     `json:"compatibility"`
	Resources         *simulate.CPUPlan `json:"cpu_resources,omitempty"`
	IR                string            `json:"canonical_ir,omitempty"`
	IRHash            string            `json:"ir_hash,omitempty"`
	LogicalToPhysical []int             `json:"logical_to_physical,omitempty"`
	Verification      string            `json:"verification"`
}

type Plan struct {
	Schema         string    `json:"schema"`
	Language       string    `json:"language"`
	IRSchema       string    `json:"ir_schema"`
	Compiler       string    `json:"compiler"`
	Optimizer      string    `json:"optimizer"`
	SourceHash     string    `json:"source_hash"`
	OriginalIRHash string    `json:"original_ir_hash"`
	Variants       []Variant `json:"variants"`
}

func sourceHash(source string) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(source)))
}

func parse(ctx context.Context, source string) (*ir.Program, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(source) > simulate.MaxPreparedSource {
		return nil, fmt.Errorf("source exceeds %d bytes", simulate.MaxPreparedSource)
	}
	circuit, err := parser.ParseContext(ctx, source)
	if err != nil {
		return nil, err
	}
	if err := check.Fail(circuit); err != nil {
		return nil, err
	}
	p := ir.Lower(circuit)
	return p, ctx.Err()
}

func Build(ctx context.Context, source string, targets []Target) (*Plan, error) {
	if len(targets) == 0 || len(targets) > 16 {
		return nil, fmt.Errorf("expected 1..16 portable targets")
	}
	p, err := parse(ctx, source)
	if err != nil {
		return nil, err
	}
	id := compile.BuildIdentity()
	result := &Plan{
		Schema: Schema, Language: compile.LanguageVersion, IRSchema: ir.CanonicalVersion,
		Compiler: id.PinnedCompiler(), Optimizer: id.PinnedOptimizer(),
		SourceHash: sourceHash(source), OriginalIRHash: ir.Hash(p),
	}
	for _, target := range targets {
		if err := validateObservables(ctx, source, p, target); err != nil {
			return nil, err
		}
		variant, _, err := prepare(ctx, p, target)
		if err != nil {
			return nil, err
		}
		result.Variants = append(result.Variants, variant)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func Check(ctx context.Context, source string, target Target) (Variant, error) {
	p, err := parse(ctx, source)
	if err != nil {
		return Variant{}, err
	}
	if err := validateObservables(ctx, source, p, target); err != nil {
		return Variant{}, err
	}
	v, _, err := prepare(ctx, p, target)
	return v, err
}

func prepare(ctx context.Context, p *ir.Program, target Target) (Variant, *ir.Program, error) {
	if target.Device == "" {
		target.Device = engine.LocalStatevector
	}
	if target.Engine == "" {
		target.Engine = engine.Auto
	}
	if target.Router == "" {
		target.Router = "shortest"
	}
	if target.Shots == 0 {
		target.Shots = 1000
	}
	if len(target.Observables) > 16 {
		return Variant{}, nil, fmt.Errorf("at most 16 observables are supported")
	}
	if len(target.Parameters) > 0 {
		names := ir.UnboundParams(p)
		for name, value := range target.Parameters {
			if !slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) }) || math.IsNaN(value) || math.IsInf(value, 0) {
				return Variant{}, nil, fmt.Errorf("invalid parameter %q", name)
			}
			for other := range target.Parameters {
				if name != other && strings.EqualFold(name, other) {
					return Variant{}, nil, fmt.Errorf("duplicate parameter %q", name)
				}
			}
		}
		bound, err := ir.Bind(p, target.Parameters)
		if err != nil {
			return Variant{}, nil, err
		}
		p = bound
	}
	v := Variant{Target: target, Verification: "not_verified", Compatibility: Compatibility{Status: Supported, Reasons: []Reason{}}}
	c := &v.Compatibility
	if target.OptimizationLevel != "" {
		if ir.NeedsBind(p) {
			c.add(Unsupported, "optimizer_binding_required", "", "bind parameters before selecting portable optimization levels")
			return v, nil, nil
		}
		static := !ir.HasNoise(p) && len(p.Host)+len(p.Funcs) == 0
		terminal := false
		for _, op := range p.Ops {
			if op.Kind == ir.OpMEASURE {
				terminal = true
				continue
			}
			if terminal && op.Kind != ir.OpBARRIER {
				static = false
			}
			switch op.Kind {
			case ir.OpRESET, ir.OpIF, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT, ir.OpPAR:
				static = false
			}
		}
		if !static && target.OptimizationLevel != "O0" {
			c.add(Unsupported, "optimizer_semantics_unestablished", "", "non-O0 portable optimization requires static noiseless quantum IR")
			return v, nil, nil
		}
		before := ir.Hash(p)
		optimized, _, err := optimizer.OptimizeLevelContext(ctx, p, target.OptimizationLevel)
		if err != nil {
			return v, nil, err
		}
		p = optimized
		if ir.Hash(p) != before {
			c.add(RequiresLowering, "optimization_applied", "", "requested optimization level transformed the bound IR")
		}
	}
	if target.SamplingStrategy == simulate.StrategyBatchedTrajectories {
		if target.Engine != engine.LocalStatevector || len(target.ClassicalRegisters) > 0 {
			c.add(Unsupported, "sampling_policy_unsupported", "", "batched trajectories run on local-statevector without classical register views")
		} else if err := simulate.BatchedEligible(p, simulate.NoiseModel{}); err != nil {
			c.add(Unsupported, "sampling_policy_unsupported", "", err.Error())
		}
	} else if target.SamplingStrategy != "" && target.SamplingStrategy != "auto" {
		if target.SamplingStrategy != "linear" && target.SamplingStrategy != "cdf" {
			return v, nil, fmt.Errorf("unknown sampling strategy")
		}
		allowed := target.Engine == engine.LocalStatevector && len(target.ClassicalRegisters) == 0 && !ir.HasGateNoise(p)
		for i, op := range p.Ops {
			switch op.Kind {
			case ir.OpRESET, ir.OpIF, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT:
				allowed = false
			case ir.OpMEASURE:
				if i != len(p.Ops)-1 || len(op.MeasTargets) > 0 {
					allowed = false
				}
			}
		}
		if !allowed {
			c.add(Unsupported, "sampling_policy_unsupported", "", "explicit sampling policy requires local static statevector execution")
		}
	}
	contract, engineKnown := engine.Describe(target.Engine)
	if engineKnown {
		v.Engine = &contract
		if contract.Name == engine.CuQuantum && len(p.Ops) > 10000 {
			c.add(Unsupported, "engine_operation_limit", "", "cuQuantum accepts at most 10000 operations")
		}
		if contract.AdapterStatus != "implemented" {
			c.add(Unknown, "engine_adapter_pending", "", fmt.Sprintf("%s has no executable adapter or validated limits", contract.Name))
		}
		if contract.MaxQubits > 0 && max(1, p.NumQubits) > contract.MaxQubits {
			c.add(Unsupported, "engine_qubit_limit", "", fmt.Sprintf("%s supports at most %d qubits; requires %d", contract.Name, contract.MaxQubits, p.NumQubits))
		}
		if contract.MaxShots > 0 && (target.Shots < 1 || target.Shots > contract.MaxShots) {
			c.add(Unsupported, "engine_shot_limit", "", fmt.Sprintf("%s requires 1..%d shots", contract.Name, contract.MaxShots))
		}
		if contract.AdapterStatus == "implemented" && target.Seed != 0 && !contract.Seeded {
			c.add(Unsupported, "engine_seed_unsupported", "", "adapter cannot honor the requested seed")
		}
		if contract.Name == engine.LocalStatevector {
			resources, err := simulate.PlanCPU(p.NumQubits, target.Shots, len(target.Observables) > 0, target.MemoryBytes)
			if resources.BudgetBytes != 0 {
				v.Resources = &resources
			}
			if err != nil && resources.BudgetBytes != 0 {
				c.add(Unsupported, "cpu_memory_budget", "", err.Error())
			}
		} else if target.MemoryBytes != 0 {
			c.add(Unknown, "engine_memory_budget_unknown", "", "adapter has no enforceable memory estimate")
		}
	} else {
		c.add(Unknown, "unknown_engine", "", fmt.Sprintf("no engine contract for %q", target.Engine))
	}
	if ir.NeedsBind(p) {
		c.add(Unsupported, "unbound_parameters", "", fmt.Sprintf("bind parameters %v before building this execution plan", ir.UnboundParams(p)))
	}
	switch target.Router {
	case "shortest", "lookahead", "sabre":
	default:
		c.add(Unsupported, "unknown_router", "", fmt.Sprintf("unknown router %q", target.Router))
	}
	profile, deviceErr := device.Get(target.Device)
	if deviceErr != nil {
		c.add(Unknown, "unknown_device", "", deviceErr.Error())
	} else {
		v.Device = &profile
		if profile.QubitState != "known" {
			c.add(Unknown, "device_capacity_unknown", "", "device qubit capacity is unknown")
		} else if p.NumQubits > profile.Qubits {
			c.add(Unsupported, "device_qubit_limit", "", fmt.Sprintf("device provides %d qubits; requires %d", profile.Qubits, p.NumQubits))
		}
		if profile.MaxShots != nil && target.Shots > *profile.MaxShots {
			c.add(Unsupported, "device_shot_limit", "", fmt.Sprintf("device permits at most %d shots", *profile.MaxShots))
		}
		if profile.Kind == "hardware" && profile.MaxShots == nil {
			// Built-in teaching profiles describe semantics, not deployment limits.
			c.Reasons = append(c.Reasons, Reason{Supported, "simulation_scope", "", "teaching profile is checked for local emulation; hardware limits and deployment remain unverified"})
		}
	}

	if len(target.ClassicalRegisters) > 0 {
		if len(target.ClassicalRegisters) > 16 {
			return Variant{}, nil, fmt.Errorf("at most 16 classical register views")
		}
		if !engineKnown || contract.Name != engine.LocalStatevector {
			c.add(Unsupported, "engine_classical_readout_unsupported", "", "named classical readout requires local-statevector")
		}
		measured := false
		for _, op := range p.Ops {
			if op.Kind == ir.OpMEASURE {
				measured = true
			}
		}
		if !measured {
			c.add(Unsupported, "classical_measurement_required", "", "classical register views require explicit MEASURE operations")
		}
		if p.NoiseReadout != 0 {
			c.add(Unsupported, "classical_readout_noise_unsupported", "", "classical register views with final readout noise are unsupported")
		}
		totalBits := 0
		for name, bits := range target.ClassicalRegisters {
			if len(name) == 0 || len(name) > 128 || len(bits) == 0 || len(bits) > max(1, p.NumQubits) {
				return Variant{}, nil, fmt.Errorf("invalid classical register %q", name)
			}
			seen := map[int]bool{}
			for _, bit := range bits {
				if bit < 0 || bit >= max(1, p.NumQubits) || seen[bit] {
					return Variant{}, nil, fmt.Errorf("invalid classical bit %d in %q", bit, name)
				}
				seen[bit] = true
			}
			totalBits += len(bits)
		}
		if v.Resources != nil {
			extra := uint64(max(0, target.Shots)) * uint64(192+4*max(1, p.NumQubits)+96*len(target.ClassicalRegisters)+2*totalBits)
			v.Resources.SamplingBytes += extra
			v.Resources.EstimatedBytes += extra
			if v.Resources.EstimatedBytes > v.Resources.BudgetBytes {
				c.add(Unsupported, "classical_readout_memory_budget", "", fmt.Sprintf("classical workspace estimate %d exceeds budget %d", v.Resources.EstimatedBytes, v.Resources.BudgetBytes))
			}
		}
	}
	for i, op := range p.Ops {
		if err := ctx.Err(); err != nil {
			return Variant{}, nil, err
		}
		path := fmt.Sprintf("ops[%d]", i)
		adapter := v.Engine
		if adapter != nil && adapter.AdapterStatus != "implemented" {
			adapter = nil
		}
		checkOperation(c, adapter, v.Device, op, path, i == len(p.Ops)-1, len(target.ClassicalRegisters) > 0)
	}
	noise := ir.HasNoise(p)
	if noise && (engineKnown && contract.AdapterStatus == "implemented" && contract.Name != engine.LocalStatevector && contract.Name != engine.DensityMatrix || deviceErr == nil && profile.Topology != "none") {
		c.add(Unsupported, "noise_unsupported", "", "requested variant cannot preserve source noise")
	}
	if len(target.Observables) > 0 && contract.Name != engine.LocalStatevector && contract.Name != engine.DensityMatrix && contract.Name != engine.TensorNetwork {
		c.add(Unsupported, "engine_observable_unsupported", "", "named observables are supported by local-statevector, density-matrix and tensor-network")
	}
	if c.Status == Unsupported || c.Status == Unknown {
		return v, nil, ctx.Err()
	}
	if p.NumQubits == 0 && contract.Name != engine.LocalStatevector {
		c.add(Unsupported, "engine_empty_register", "", "adapter requires an explicit quantum register")
		return v, nil, nil
	}
	if len(target.Observables) > 0 {
		for index, op := range p.Ops {
			if (contract.Name == engine.LocalStatevector && (noise || op.Kind == ir.OpRESET || op.Kind == ir.OpIF || op.Kind == ir.OpWHILE || op.Kind == ir.OpSWITCH || op.Kind == ir.OpMEASURE && index != len(p.Ops)-1)) || (op.Kind == ir.OpMEASURE && index == len(p.Ops)-1 && (len(op.Qubits) > 0 || len(op.MeasTargets) > 0)) {
				c.add(Unsupported, "observable_semantics_unsupported", "", "exact local observables require a noiseless static circuit and terminal full-register measurement")
				return v, nil, nil
			}
		}
	}
	selected := p
	if deviceErr == nil && profile.Topology != "" && profile.Topology != "none" {
		view, err := device.RoutingView(profile)
		if err != nil {
			c.add(Unknown, "device_topology_unknown", "", err.Error())
			return v, nil, nil
		}
		for i, op := range p.Ops {
			path := fmt.Sprintf("ops[%d]", i)
			if op.Kind == ir.OpMEASURE {
				continue
			}
			if len(profile.Native) > 0 && !slices.ContainsFunc(profile.Native, func(gate string) bool { return strings.EqualFold(gate, string(op.Kind)) }) {
				c.add(RequiresLowering, "non_native_gate", path, fmt.Sprintf("%s is outside the native gate basis", op.Kind))
			}
			if len(op.Qubits) == 2 {
				edge := [2]int{op.Qubits[0], op.Qubits[1]}
				if !view.Coupling.Connected(edge[0], edge[1]) || profile.Directed && !slices.Contains(view.DirectedEdges, edge) {
					c.add(RequiresLowering, "non_native_edge", path, fmt.Sprintf("%s %v requires routing or direction lowering", op.Kind, edge))
				}
			}
		}
		if c.Status == RequiresLowering {
			routed, routing, err := compile.RouteDeviceContext(ctx, p, profile.ID, target.Router, target.Seed, false)
			if ctx.Err() != nil {
				return Variant{}, nil, ctx.Err()
			}
			if err != nil {
				c.add(Unsupported, "lowering_unavailable", "", err.Error())
				return v, nil, nil
			}
			if contract.Name != engine.LocalStatevector {
				c.add(Unsupported, "routed_adapter_unsupported", "", "routed portable execution currently requires the local statevector adapter")
			}
			for i, op := range routed.Ops {
				if op.Kind != ir.OpMEASURE {
					checkOperation(c, v.Engine, v.Device, op, fmt.Sprintf("lowered_ops[%d]", i), i == len(routed.Ops)-1)
				}
			}
			if c.Status == Unsupported || c.Status == Unknown {
				return v, nil, nil
			}
			v.LogicalToPhysical = routing.FinalLayout
			selected = routed
		}
	}
	v.IR = string(ir.CanonicalBytes(selected))
	v.IRHash = ir.Hash(selected)
	v.Verification = "compiler_checked"
	return v, selected, ctx.Err()
}

func validateObservables(ctx context.Context, source string, p *ir.Program, target Target) error {
	if len(target.Observables) == 0 {
		return nil
	}
	circuit, err := parser.ParseContext(ctx, source)
	if err != nil {
		return err
	}
	for _, name := range target.Observables {
		found := false
		for _, obs := range circuit.Observables {
			if obs.Name != name {
				continue
			}
			found = true
			for _, term := range obs.Terms {
				seen := map[int]bool{}
				for _, op := range term.Ops {
					if op.Qubit >= max(1, p.NumQubits) {
						return fmt.Errorf("observable %s addresses qubit %d outside the circuit register", name, op.Qubit)
					}
					if seen[op.Qubit] {
						return fmt.Errorf("portable observable %s has repeated Pauli operands on qubit %d", name, op.Qubit)
					}
					seen[op.Qubit] = true
				}
			}
		}
		if !found {
			return fmt.Errorf("unknown observable %q", name)
		}
	}
	return nil
}
