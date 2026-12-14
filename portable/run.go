// Copyright 2026 Magnobit, Inc. All rights reserved.

package portable

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"github.com/magnobit/quell/internal/parser"
	"reflect"
	"strings"
	"time"

	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/engine"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/simulate"
)

// Execution reports the actual local target and the seed that can replay it.
type Execution struct {
	ExecutionMethod     string                    `json:"execution_method,omitempty"`
	ClassicalReadouts   map[string]map[string]int `json:"classical_readouts,omitempty"`
	JointReadoutCounts  map[string]int            `json:"joint_readout_counts,omitempty"`
	BackendPeakRSSBytes uint64                    `json:"backend_peak_rss_bytes,omitempty"`
	Probabilities       []float64                 `json:"probabilities,omitempty"`
	Expectations        map[string]float64        `json:"expectations,omitempty"`
	TimingsNS           map[string]int64          `json:"timings_ns"`
	ResultID            string                    `json:"result_id"`
	Variant             Variant                   `json:"variant"`
	SourceHash          string                    `json:"source_hash"`
	Compiler            string                    `json:"compiler"`
	ActualEngine        string                    `json:"actual_engine"`
	ActualTarget        string                    `json:"actual_target"`
	Counts              map[string]int            `json:"counts"`
	Seed                int64                     `json:"seed"`
	SeedGenerated       bool                      `json:"seed_generated"`
	BackendDevice       string                    `json:"backend_device,omitempty"`
	BackendVersion      string                    `json:"backend_version,omitempty"`
	Mode                string                    `json:"mode"`
}

// Run checks the source against the target before allocating or executing.
// A routed device profile is emulated on the selected local engine.
func Run(ctx context.Context, source string, target Target) (*Execution, error) {
	started := time.Now()
	p, err := parse(ctx, source)
	if err != nil {
		return nil, err
	}
	if err := validateObservables(ctx, source, p, target); err != nil {
		return nil, err
	}
	parsed := time.Now()
	v, selected, err := prepare(ctx, p, target)
	if err != nil {
		return nil, err
	}
	prepared := time.Now()
	result, err := execute(ctx, source, v, selected)
	if err != nil {
		return nil, err
	}
	result.TimingsNS["parsing_and_checking"] = parsed.Sub(started).Nanoseconds()
	result.TimingsNS["compatibility_and_lowering"] = prepared.Sub(parsed).Nanoseconds()
	result.TimingsNS["end_to_end"] = time.Since(started).Nanoseconds()
	return result, nil
}

// RunPlan revalidates the selected variant against the current compiler and
// exact source bytes. Serialized IR is never accepted as executable input.
func RunPlan(ctx context.Context, source string, plan Plan, index int) (*Execution, error) {
	if plan.Schema != Schema || !compile.LanguageCompatible(plan.Language) || plan.IRSchema != ir.CanonicalVersion {
		return nil, fmt.Errorf("incompatible portable plan schema, language or IR")
	}
	if index < 0 || index >= len(plan.Variants) || len(plan.Variants) > 16 {
		return nil, fmt.Errorf("portable plan variant index out of range")
	}
	id := compile.BuildIdentity()
	if plan.Compiler != id.PinnedCompiler() || plan.Optimizer != id.PinnedOptimizer() {
		return nil, fmt.Errorf("portable plan compiler or optimizer identity mismatch; rebuild the plan")
	}
	if plan.SourceHash != sourceHash(source) {
		return nil, fmt.Errorf("portable plan source hash mismatch")
	}
	p, err := parse(ctx, source)
	if err != nil {
		return nil, err
	}
	if plan.OriginalIRHash != ir.Hash(p) {
		return nil, fmt.Errorf("portable plan original IR hash mismatch")
	}
	expected := plan.Variants[index]
	if err := validateObservables(ctx, source, p, expected.Target); err != nil {
		return nil, err
	}
	v, selected, err := prepare(ctx, p, expected.Target)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(v, expected) {
		return nil, fmt.Errorf("portable plan variant does not match its recompiled source and target")
	}
	return execute(ctx, source, v, selected)
}

func execute(ctx context.Context, source string, v Variant, selected *ir.Program) (*Execution, error) {
	if selected == nil {
		return nil, fmt.Errorf("target %s/%s is %s: %v", v.Target.Engine, v.Target.Device, v.Compatibility.Status, v.Compatibility.Reasons)
	}
	started := time.Now()
	result := &Execution{
		TimingsNS:  map[string]int64{},
		SourceHash: sourceHash(source), Compiler: compile.BuildIdentity().PinnedCompiler(),
		ActualEngine: v.Engine.Name, ActualTarget: v.Engine.Target, Mode: "local_simulation",
	}
	var counts map[string]int
	if v.Engine.Name == engine.LocalStatevector {
		// Keep the exact routed readout in the plan. CPU execution samples the
		// physical register implicitly and applies the layout below.
		program := *selected
		if len(v.Target.ClassicalRegisters) == 0 && len(v.LogicalToPhysical) != 0 && len(program.Ops) != 0 && program.Ops[len(program.Ops)-1].Kind == ir.OpMEASURE {
			program.Ops = program.Ops[:len(program.Ops)-1]
		}
		res, err := simulate.RunProgramContext(ctx, &program, simulate.Options{Shots: v.Target.Shots, Seed: v.Target.Seed, CaptureClassical: len(v.Target.ClassicalRegisters) > 0, SamplingStrategy: v.Target.SamplingStrategy})
		if err != nil {
			return nil, err
		}
		counts, result.Seed, result.SeedGenerated = res.Counts, res.Seed, res.SeedGenerated
		result.ExecutionMethod = res.ExecutionMethod
		result.Probabilities = res.Probs
		result.JointReadoutCounts = res.JointReadoutCounts
		if len(v.Target.ClassicalRegisters) > 0 {
			result.ClassicalReadouts = map[string]map[string]int{}
			for name, bits := range v.Target.ClassicalRegisters {
				histogram := map[string]int{}
				for classical, count := range res.ClassicalCounts {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
					view := make([]byte, len(bits))
					for i, bit := range bits {
						view[len(bits)-1-i] = classical[len(classical)-1-bit]
					}
					histogram[string(view)] += count
				}
				result.ClassicalReadouts[name] = histogram
			}
		}
		for phase, value := range res.PhasesNS {
			result.TimingsNS[phase] = value
		}
		result.TimingsNS["execution_and_sampling"] = time.Since(started).Nanoseconds()
	} else {
		seed := v.Target.Seed
		if seed == 0 && v.Engine.Seeded {
			var bytes [8]byte
			if _, err := rand.Read(bytes[:]); err != nil {
				return nil, err
			}
			seed = int64(binary.LittleEndian.Uint64(bytes[:]))
			if seed == 0 {
				seed = 1
			}
			result.SeedGenerated = true
		}
		res, err := engine.RunAdapter(ctx, *v.Engine, source, selected, v.Target.Shots, seed, v.Target.Observables...)
		if err != nil {
			return nil, fmt.Errorf("execute %s on %s: %w", v.Engine.Name, v.Engine.Target, err)
		}
		counts, result.Seed, result.BackendVersion = res.Counts, seed, res.Version
		result.BackendDevice = res.Device
		result.BackendPeakRSSBytes = res.PeakRSSBytes
		result.Probabilities, result.Expectations = res.Probabilities, res.Expectations
		for key, value := range res.TimingsNS {
			result.TimingsNS[key] = value
		}
	}
	if v.Engine.Name == engine.LocalStatevector && len(v.Target.Observables) > 0 {
		observableStarted := time.Now()
		circuit, err := parser.ParseContext(ctx, source)
		if err != nil {
			return nil, err
		}
		if len(v.LogicalToPhysical) > 0 {
			for i := range circuit.Observables {
				for j := range circuit.Observables[i].Terms {
					for k := range circuit.Observables[i].Terms[j].Ops {
						op := &circuit.Observables[i].Terms[j].Ops[k]
						op.Qubit = v.LogicalToPhysical[op.Qubit]
					}
				}
			}
		}
		sv, err := simulate.EvolveUnitaryContext(ctx, selected)
		if err != nil {
			return nil, err
		}
		result.Expectations = map[string]float64{}
		for _, name := range v.Target.Observables {
			value, err := simulate.ExpectationFromStateContext(ctx, sv, circuit, name)
			if err != nil {
				return nil, err
			}
			result.Expectations[name] = value
		}
		result.TimingsNS["observables"] = time.Since(observableStarted).Nanoseconds()
	}
	if len(v.LogicalToPhysical) != 0 {
		// Probability indices follow the same logical mapping as counts.
		if len(result.Probabilities) > 0 {
			physical := result.Probabilities
			result.Probabilities = make([]float64, len(physical))
			for index, value := range physical {
				logical := 0
				for q, location := range v.LogicalToPhysical {
					logical |= ((index >> location) & 1) << q
				}
				result.Probabilities[logical] = value
			}
		}
		if len(result.JointReadoutCounts) > 0 {
			physical := result.JointReadoutCounts
			result.JointReadoutCounts = map[string]int{}
			for pair, count := range physical {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				quantum, classical, _ := strings.Cut(pair, "/")
				logical := []byte(quantum)
				for q, location := range v.LogicalToPhysical {
					logical[len(quantum)-1-q] = quantum[len(quantum)-1-location]
				}
				result.JointReadoutCounts[string(logical)+"/"+classical] += count
			}
		}
		physicalCounts := counts
		counts = make(map[string]int, len(physicalCounts))
		for bits, count := range physicalCounts {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			logical := []byte(bits)
			for i, physical := range v.LogicalToPhysical {
				logical[len(bits)-1-i] = bits[len(bits)-1-physical]
			}
			counts[string(logical)] += count
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	v.Verification = "executed_locally"
	result.Variant, result.Counts = v, counts
	result.ResultID = sourceHash(fmt.Sprintf("%s/%s/%s/%d/%v/%v", result.SourceHash, v.IRHash, result.ActualEngine, result.Seed, counts, result.Expectations))
	if len(result.ClassicalReadouts) > 0 {
		result.ResultID = sourceHash(fmt.Sprintf("%s/%v/%v", result.ResultID, result.ClassicalReadouts, result.JointReadoutCounts))
	}
	result.TimingsNS["adapter_total"] = time.Since(started).Nanoseconds()
	return result, nil
}
