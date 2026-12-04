package simulate

import "fmt"

type CPUPlan struct {
	Qubits               int    `json:"qubits"`
	StatevectorBytes     uint64 `json:"statevector_bytes"`
	GradientScratchBytes uint64 `json:"gradient_scratch_bytes"`
	CheckpointBytes      uint64 `json:"checkpoint_bytes"`
	SamplingBytes        uint64 `json:"sampling_bytes"`
	EstimatedBytes       uint64 `json:"estimated_bytes"`
	BudgetBytes          uint64 `json:"budget_bytes"`
}

// PlanCPU estimates dense workspace, excluding parser and process overhead.
// Reverse adjoint uses no checkpoints; it reverses evolution in place.
func PlanCPU(qubits, shots int, gradient bool, budget uint64) (CPUPlan, error) {
	if qubits < 0 || qubits > MaxQubits() || shots < 0 || shots > 100000 {
		return CPUPlan{}, fmt.Errorf("CPU plan: unsupported qubit or shot count")
	}
	qubits = max(1, qubits)
	if budget == 0 {
		budget = 256 << 20
	}
	dim := uint64(1) << qubits
	p := CPUPlan{Qubits: qubits, StatevectorBytes: 16 * dim, BudgetBytes: budget}
	if shots > 0 {
		// The terminal-prefix lane fits its immutable copy and final sampling
		// buffers within this existing allowance alongside the shot state.
		p.SamplingBytes = 32*dim + uint64(shots)*256
	}
	if gradient {
		p.GradientScratchBytes = 3 * p.StatevectorBytes
	}
	p.EstimatedBytes = p.StatevectorBytes + p.SamplingBytes + p.GradientScratchBytes
	if p.EstimatedBytes > budget {
		return p, fmt.Errorf("CPU workspace requires %d bytes, exceeds budget of %d bytes", p.EstimatedBytes, budget)
	}
	return p, nil
}
