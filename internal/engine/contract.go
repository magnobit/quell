// Copyright 2026 Magnobit, Inc. All rights reserved.

package engine

import "github.com/magnobit/quell/simulate"

const (
	CUDAQGPU  = "cudaq-gpu"
	CuQuantum = "cuquantum"
)

// Contract describes the bounded adapter interface. Availability is checked at runtime.
type Contract struct {
	Name          string `json:"name"`
	Processor     string `json:"processor"`
	Target        string `json:"target"`
	MaxQubits     int    `json:"max_qubits"`
	MaxShots      int    `json:"max_shots"`
	Seeded        bool   `json:"seeded"`
	AdapterStatus string `json:"adapter_status"`
	Cancellation  string `json:"cancellation"`
}

func Describe(name string) (Contract, bool) {
	if name == "" || name == Auto {
		name = LocalStatevector
	}
	c := Contract{Name: name, Processor: "cpu", MaxShots: 100000, Cancellation: "cooperative", AdapterStatus: "implemented"}
	switch name {
	case LocalStatevector:
		c.Target, c.MaxQubits, c.Seeded = "go-statevector", simulate.MaxQubits(), true
	case Stabilizer:
		c.Target, c.MaxQubits, c.Seeded = "go-clifford-tableau", 32, true
	case TensorNetwork:
		c.Seeded = true
		c.Target, c.MaxQubits, c.Cancellation = "quimb.tensor", tensorMaxQubits, "owned-process"
	case DensityMatrix:
		c.Seeded = true
		c.Target, c.MaxQubits, c.Cancellation = "qiskit.quantum_info.DensityMatrix", densityMaxQubits, "owned-process"
	case CUDAQ:
		c.Seeded = true
		c.Target, c.MaxQubits, c.Cancellation = "qpp-cpu", 24, "owned-process"
	case CUDAQGPU:
		c.Processor, c.Target, c.MaxQubits, c.MaxShots = "gpu", "nvidia", 24, 1000000
		c.Seeded, c.Cancellation = true, "owned-process"
	case CuQuantum:
		c.Processor, c.Target, c.MaxQubits = "gpu", "cutensornet-cupy", 18
		c.Seeded, c.Cancellation = true, "owned-process"
	default:
		return Contract{}, false
	}
	return c, true
}
