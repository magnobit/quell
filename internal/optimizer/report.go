// Copyright 2026 Magnobit, Inc. All rights reserved.

package optimizer

import "github.com/magnobit/quell/internal/ir"

const ExplainSchema = "quell-optimizer-explain-v1"

// ExplainReport is the machine-readable explain log.
// Counts come from the IR the passes actually saw.
type ExplainReport struct {
	Routing       *RoutingReport `json:"routing,omitempty"`
	SchemaVersion string         `json:"schema_version"`
	DeviceProfile string         `json:"device_profile"`
	Original      CircuitMetrics `json:"original"`
	Passes        []PassView     `json:"passes"`
	Final         CircuitMetrics `json:"final"`
	Warnings      []string       `json:"warnings,omitempty"`
}

// CircuitMetrics is a top-level IR summary.
type CircuitMetrics struct {
	GateCount     int `json:"gate_count"`
	Depth         int `json:"depth"`
	TwoQubitGates int `json:"two_qubit_gates"`
	SwapCount     int `json:"swap_count"`
}

// PassView is one pass in the JSON log.
type PassView struct {
	Name            string   `json:"name"`
	Changed         bool     `json:"changed"`
	GatesBefore     int      `json:"gates_before"`
	GatesAfter      int      `json:"gates_after"`
	DepthBefore     int      `json:"depth_before"`
	DepthAfter      int      `json:"depth_after"`
	TwoQubitBefore  int      `json:"two_qubit_before"`
	TwoQubitAfter   int      `json:"two_qubit_after"`
	SwapBefore      int      `json:"swap_before"`
	SwapAfter       int      `json:"swap_after"`
	DurationMS      float64  `json:"duration_ms"`
	TargetDependent bool     `json:"target_dependent"`
	Transformations []string `json:"transformations"`
	Skipped         string   `json:"skipped,omitempty"`
}

// Report builds a JSON document from measured steps.
func Report(device string, original *ir.Program, steps []Step) ExplainReport {
	if device == "" {
		device = "none"
	}
	g, d, t, s := circuitStats(original)
	rep := ExplainReport{
		SchemaVersion: ExplainSchema,
		DeviceProfile: device,
		Passes:        []PassView{},
		Original:      CircuitMetrics{GateCount: g, Depth: d, TwoQubitGates: t, SwapCount: s},
		Final:         CircuitMetrics{GateCount: g, Depth: d, TwoQubitGates: t, SwapCount: s},
	}
	for _, step := range steps {
		view := PassView{
			Name: step.Name, Changed: step.Skipped == "" && step.changedCounts(),
			GatesBefore: step.GatesBefore, GatesAfter: step.GatesAfter,
			DepthBefore: step.DepthBefore, DepthAfter: step.DepthAfter,
			TwoQubitBefore: step.TwoQubitBefore, TwoQubitAfter: step.TwoQubitAfter,
			SwapBefore: step.SwapBefore, SwapAfter: step.SwapAfter,
			DurationMS:      float64(step.Elapsed.Microseconds()) / 1000,
			TargetDependent: step.Target != "" && step.Target != "none",
			Transformations: append([]string(nil), step.Notes...),
			Skipped:         step.Skipped,
		}
		rep.Passes = append(rep.Passes, view)
		if step.Skipped != "" {
			rep.Warnings = append(rep.Warnings, step.Name+": "+step.Skipped)
			continue
		}
		rep.Final = CircuitMetrics{
			GateCount: step.GatesAfter, Depth: step.DepthAfter,
			TwoQubitGates: step.TwoQubitAfter, SwapCount: step.SwapAfter,
		}
	}
	return rep
}
