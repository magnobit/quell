// Copyright 2026 Magnobit, Inc. All rights reserved.

// Package device names hardware and simulator profiles.
// It is not the compile --target language (qiskit, openqasm, cirq, …).
package device

import (
	"fmt"
	"sort"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/internal/topology"
)

// SchemaV1 is the device profile document version.
const SchemaV1 = "quell-device-profile-v1"

// Profile is one device or simulator picture the optimizer may see.
// Qubits is a count only when QubitState is "known". Zero with state
// "unknown" is not unlimited capacity. Nil pointers are unknown, not zero.
type Profile struct {
	ID            string
	Schema        string
	Provider      string
	Kind          string // simulator or hardware
	Revision      string
	Source        string
	Qubits        int
	QubitState    string // known or unknown
	Native        []string
	Topology      string
	Directed      bool
	Dynamic       bool
	Reset         *bool
	MidCircuit    *bool
	FeedForward   *bool
	MaxShots      *int
	ReadoutError  *float64
	TwoQubitError *float64
	Calibration   string
	Note          string
}

// Get returns a built-in profile. Calibration and error maps are not
// filled yet; callers must not invent them.
func Get(id string) (Profile, error) {
	p, ok := builtins[id]
	if !ok {
		return Profile{}, fmt.Errorf("unknown device profile %q (this is not a compile --target language)", id)
	}
	p.Native = append([]string(nil), p.Native...)
	p.Schema = SchemaV1
	if p.Calibration == "" {
		p.Calibration = "not loaded"
	}
	return p, nil
}

// CheckProgram rejects a circuit the profile cannot represent.
// It does not rewrite the circuit and does not invent a qubit count.
func CheckProgram(p Profile, prog *ir.Program) error {
	if prog == nil {
		return fmt.Errorf("device %s: nil program", p.ID)
	}
	if p.QubitState == "known" && prog.NumQubits > p.Qubits {
		return fmt.Errorf("device %s: circuit uses %d qubits and the profile knows %d", p.ID, prog.NumQubits, p.Qubits)
	}
	if p.QubitState != "known" && p.QubitState != "unknown" {
		return fmt.Errorf("device %s has qubit state %q", p.ID, p.QubitState)
	}
	var checkReset func([]ir.Op) error
	checkReset = func(ops []ir.Op) error {
		for _, op := range ops {
			if op.Kind == ir.OpRESET && (p.Reset != nil && !*p.Reset || p.Reset == nil && !p.Dynamic) {
				return fmt.Errorf("device %s: RESET capability is unsupported or unknown", p.ID)
			}
			if op.Body != nil {
				if err := checkReset([]ir.Op{*op.Body}); err != nil {
					return err
				}
			}
			if err := checkReset(op.Then); err != nil {
				return err
			}
			if err := checkReset(op.Else); err != nil {
				return err
			}
			for _, arm := range op.Cases {
				if err := checkReset(arm.Body); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := checkReset(prog.Ops); err != nil {
		return err
	}
	if !p.Dynamic && hasDynamic(prog) {
		return fmt.Errorf("device %s: circuit uses mid-circuit measurement or feed-forward, which this profile does not support", p.ID)
	}
	return nil
}

func hasDynamic(prog *ir.Program) bool {
	for i, op := range prog.Ops {
		switch op.Kind {
		case ir.OpIF, ir.OpWHILE, ir.OpSWITCH:
			return true
		case ir.OpMEASURE:
			for _, later := range prog.Ops[i+1:] {
				if later.Kind != ir.OpMEASURE && later.Kind != ir.OpBARRIER {
					return true
				}
			}
		}
	}
	return false
}

// List returns profiles in a stable order.
func List() []Profile {
	ids := make([]string, 0, len(builtins))
	for id := range builtins {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]Profile, 0, len(ids))
	for _, id := range ids {
		p, _ := Get(id)
		out = append(out, p)
	}
	return out
}

// OptimizerView is the subset of the profile the optimizer may use.
// An unknown qubit count does not become a coupling map.
func OptimizerView(p Profile) (optimizer.TargetProfile, error) {
	if p.QubitState != "known" && p.QubitState != "unknown" {
		return optimizer.TargetProfile{}, fmt.Errorf("device %s has qubit state %q", p.ID, p.QubitState)
	}
	if p.Directed {
		return optimizer.TargetProfile{}, fmt.Errorf("device %s: directed coupling maps are unsupported; select an undirected profile", p.ID)
	}
	tp := optimizer.TargetProfile{
		Native:    append([]string(nil), p.Native...),
		MaxQubits: p.Qubits,
		Dynamic:   p.Dynamic,
	}
	if p.QubitState != "known" {
		tp.MaxQubits = 0
	}
	if p.Topology != "" && p.Topology != "none" {
		m, err := topology.Preset(p.Topology)
		if err != nil {
			return optimizer.TargetProfile{}, err
		}
		tp.Coupling = m
	}
	return tp, nil
}

// RoutingView enables directed edges only for the explicit static routing path.
func RoutingView(p Profile) (optimizer.TargetProfile, error) {
	if !p.Directed {
		return OptimizerView(p)
	}
	p.Directed = false
	view, err := OptimizerView(p)
	if err != nil {
		return view, err
	}
	if view.Coupling == nil {
		return view, fmt.Errorf("device %s has no directed coupling map", p.ID)
	}
	view.DirectedEdges = append([][2]int(nil), view.Coupling.Edges...)
	return view, nil
}

var builtins = map[string]Profile{
	"dynamic-linear-5": {
		ID: "dynamic-linear-5", Kind: "simulator", Provider: "local", Qubits: 5, QubitState: "known", Topology: "linear-5", Dynamic: true,
		Native: []string{"H", "X", "Y", "Z", "S", "SDG", "T", "TDG", "SX", "RX", "RY", "RZ", "P", "U", "CNOT"},
		Note:   "Local dynamic routing fixture. Logical layout is restored at classical boundaries; hardware timing is unknown.",
	},
	"local-statevector": {
		ID: "local-statevector", Kind: "simulator",
		Qubits: 24, QubitState: "known", Topology: "none", Dynamic: true,
		Note: "Pure-Go statevector cap. Not a QPU and not a GPU.",
	},
	"local-tensor-network": {
		ID: "local-tensor-network", Kind: "simulator",
		Qubits: 256, QubitState: "known", Topology: "none", Dynamic: false,
		Note: "Pure-Go matrix-product-state cap (tensor-network engine). Cost grows with entanglement. Not a QPU and not a GPU.",
	},
	"heavyhex-toy": {
		ID: "heavyhex-toy", Provider: "teaching", Kind: "hardware",
		Revision: "toy", Source: "builtin",
		Qubits: 12, QubitState: "known",
		Native:   []string{"rz", "sx", "x", "cz"},
		Topology: "heavyhex-toy", Dynamic: false,
		Note: "Teaching fragment. Not a live IBM device and not a claim of calibration.",
	},
	"linear-5": {
		ID: "linear-5", Provider: "teaching", Kind: "hardware",
		Revision: "toy", Source: "builtin",
		Qubits: 5, QubitState: "known",
		Native:   []string{"RZ", "SX", "X", "CNOT"},
		Topology: "linear-5", Dynamic: false,
		Note: "Five-qubit line. Not a live device and not a claim of calibration.",
	},
	"directed-ring-5": {ID: "directed-ring-5", Kind: "hardware", Provider: "teaching", Qubits: 5, QubitState: "known", Topology: "ring-5", Directed: true, Native: []string{"RZ", "SX", "CNOT"}},

	"directed-linear-5": {
		ID: "directed-linear-5", Kind: "hardware", Provider: "teaching", Qubits: 5, QubitState: "known",
		Topology: "linear-5", Directed: true, Native: []string{"H", "RZ", "CNOT"},
		Note: "Teaching device with increasing-index native CNOT edges; use explicit routing.",
	},

	"fully-connected-5": {
		ID: "fully-connected-5", Provider: "teaching", Kind: "simulator",
		Revision: "toy", Source: "builtin",
		Qubits: 5, QubitState: "known",
		Native:   []string{"RX", "RY", "RZ", "H", "CNOT"},
		Topology: "fully-connected-5", Dynamic: false,
		Note: "Complete graph for routing comparisons. Not a QPU.",
	},
}
