package engine

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"

	"github.com/magnobit/quell/internal/ir"
)

//go:embed cuquantum.py
var cuQuantumScript string

type cuQuantumGate struct {
	Kind   ir.OpKind `json:"kind"`
	Qubits []int     `json:"qubits"`
	Args   []float64 `json:"args"`
}

func cuQuantumPayload(p *ir.Program, shots int, seed int64) ([]byte, error) {
	if p == nil || p.NumQubits < 1 || p.NumQubits > 18 || shots < 1 || shots > 100000 {
		return nil, fmt.Errorf("cuquantum requires 1..18 qubits and 1..100000 shots")
	}
	if ir.NeedsBind(p) || p.NoiseDepolarizing != 0 || p.NoiseAmplitudeDamping != 0 || p.NoisePhaseDamping != 0 || p.NoiseBitFlip != 0 || p.NoiseReadout != 0 {
		return nil, fmt.Errorf("cuquantum requires bound parameters and noiseless operations")
	}
	if len(p.Ops) > 10000 {
		return nil, fmt.Errorf("cuquantum operation limit is 10000")
	}
	gates := make([]cuQuantumGate, 0, len(p.Ops))
	for i, op := range p.Ops {
		if op.Body != nil || len(op.Then)+len(op.Else)+len(op.Cases) != 0 {
			return nil, fmt.Errorf("cuquantum does not support nested operations")
		}
		arity, arguments := 1, 0
		switch op.Kind {
		case ir.OpH, ir.OpX, ir.OpY, ir.OpZ:
		case ir.OpRX, ir.OpRY, ir.OpRZ:
			arguments = 1
		case ir.OpCNOT:
			arity = 2
		case ir.OpMEASURE:
			if i != len(p.Ops)-1 || len(op.Qubits)+len(op.MeasTargets) != 0 {
				return nil, fmt.Errorf("cuquantum requires terminal full-register measurement")
			}
			arity = 0
		case ir.OpBARRIER:
			arity = len(op.Qubits)
		default:
			return nil, fmt.Errorf("cuquantum does not support %s", op.Kind)
		}
		if len(op.Qubits) != arity || len(op.Args) != arguments {
			return nil, fmt.Errorf("cuquantum invalid operands for %s", op.Kind)
		}
		seen := make(map[int]bool)
		for _, q := range op.Qubits {
			if q < 0 || q >= p.NumQubits || seen[q] {
				return nil, fmt.Errorf("cuquantum invalid qubit %d", q)
			}
			seen[q] = true
		}
		for _, arg := range op.Args {
			if math.IsNaN(arg) || math.IsInf(arg, 0) {
				return nil, fmt.Errorf("cuquantum non-finite angle")
			}
		}
		gates = append(gates, cuQuantumGate{op.Kind, op.Qubits, op.Args})
	}
	return json.Marshal(struct {
		Qubits int             `json:"qubits"`
		Shots  int             `json:"shots"`
		Seed   int64           `json:"seed"`
		Gates  []cuQuantumGate `json:"gates"`
	}{p.NumQubits, shots, seed, gates})
}

func runCuQuantum(ctx context.Context, p *ir.Program, shots int, seed int64) (AdapterResult, error) {
	payload, err := cuQuantumPayload(p, shots, seed)
	if err != nil {
		return AdapterResult{}, err
	}
	out, err := pythonStdin(ctx, cuQuantumScript, payload)
	if err != nil {
		return AdapterResult{}, fmt.Errorf("cuquantum GPU execution: %w: %s", err, out)
	}
	var result struct {
		Target  string         `json:"target"`
		Version string         `json:"version"`
		Device  string         `json:"device"`
		Counts  map[string]int `json:"counts"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return AdapterResult{}, fmt.Errorf("cuquantum response: %w", err)
	}
	if result.Target != "cutensornet-cupy" || result.Version == "" || result.Device == "" {
		return AdapterResult{}, fmt.Errorf("cuquantum missing GPU provenance")
	}
	return AdapterResult{Counts: result.Counts, Version: result.Version, Device: result.Device}, nil
}
