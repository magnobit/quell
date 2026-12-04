// Copyright 2026 Magnobit, Inc. All rights reserved.

package engine

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"sync"
	"time"

	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/internal/processio"
)

const (
	tensorMaxQubits  = 12
	densityMaxQubits = 6
)

var (
	externalOnce sync.Once
	tensorInfo   Info
	densityInfo  Info
)

func externalStatus() (Info, Info) {
	externalOnce.Do(func() {
		tensorInfo = Info{Name: TensorNetwork, Status: StatusUnavailable, Detail: "quimb is not importable"}
		if out, err := python(`import quimb.tensor as qtn
c = qtn.Circuit(2)
c.apply_gate('H', 0)
c.apply_gate('CNOT', 0, 1)
print('ok')
`); err == nil && bytes.Contains(out, []byte("ok")) {
			tensorInfo = Info{Name: TensorNetwork, Status: StatusAvailable, Detail: "quimb.tensor.Circuit, at most 12 qubits"}
		}
		densityInfo = Info{Name: DensityMatrix, Status: StatusUnavailable, Detail: "qiskit.quantum_info.DensityMatrix is not importable"}
		if out, err := python(`from qiskit import QuantumCircuit
from qiskit.quantum_info import DensityMatrix
qc = QuantumCircuit(1)
qc.h(0)
dm = DensityMatrix.from_instruction(qc)
print('ok' if abs(float(dm.probabilities()[0]) - 0.5) < 1e-6 else 'bad')
`); err == nil && bytes.Contains(out, []byte("ok")) {
			densityInfo = Info{Name: DensityMatrix, Status: StatusAvailable, Detail: "qiskit DensityMatrix, at most 6 qubits"}
		}
	})
	return tensorInfo, densityInfo
}

func python(script string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	return pythonStdin(ctx, script, nil)
}

type gateJSON struct {
	Kind   string `json:"kind"`
	Qubits []int  `json:"qubits"`
}

func runTensor(ctx context.Context, src string, shots int) (map[string]int, error) {
	return runLegacyCPU(ctx, TensorNetwork, src, shots)
}
func runDensity(ctx context.Context, src string, shots int) (map[string]int, error) {
	return runLegacyCPU(ctx, DensityMatrix, src, shots)
}
func runLegacyCPU(ctx context.Context, name, src string, shots int) (map[string]int, error) {
	circuit, err := parser.ParseContext(ctx, src)
	if err != nil {
		return nil, err
	}
	if err := check.Fail(circuit); err != nil {
		return nil, err
	}
	p := ir.Lower(circuit)
	if ir.NeedsBind(p) {
		return nil, fmt.Errorf("engine %s requires bound parameters; use portable run --parameters", name)
	}
	contract, _ := Describe(name)
	if p.NumQubits < 1 || p.NumQubits > contract.MaxQubits || shots < 1 || shots > contract.MaxShots {
		return nil, fmt.Errorf("engine %s resource limits exceeded", name)
	}
	// The same compatibility check is applied to every operation before Python.
	for i, op := range p.Ops {
		if op.Kind == ir.OpMEASURE && (i != len(p.Ops)-1 || len(op.Qubits) > 0 || len(op.MeasTargets) > 0) {
			return nil, fmt.Errorf("legacy engine entry requires terminal full-register readout; use portable run for dynamic requests")
		}
	}
	if name == TensorNetwork && (p.NoiseDepolarizing != 0 || p.NoiseAmplitudeDamping != 0 || p.NoisePhaseDamping != 0 || p.NoiseBitFlip != 0 || p.NoiseReadout != 0) {
		return nil, fmt.Errorf("quimb adapter does not support noise channels")
	}
	child, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	result, err := runCPUProgram(child, name, src, p, shots, 1, nil)
	if err != nil {
		return nil, err
	}
	return result.Counts, nil
}

func cliffordish(ctx context.Context, src string) ([]gateJSON, int, error) {
	c, err := parser.ParseContext(ctx, src)
	if err != nil {
		return nil, 0, err
	}
	p := ir.Lower(c)
	var gates []gateJSON
	for _, op := range p.Ops {
		if op.Kind == ir.OpMEASURE || op.Kind == ir.OpBARRIER {
			continue
		}
		switch op.Kind {
		case ir.OpH, ir.OpX, ir.OpY, ir.OpZ, ir.OpCNOT:
			gates = append(gates, gateJSON{Kind: string(op.Kind), Qubits: append([]int(nil), op.Qubits...)})
		default:
			return nil, 0, fmt.Errorf("engine adapter does not lower %s", op.Kind)
		}
	}
	n := p.NumQubits
	if n < 1 {
		n = 1
	}
	return gates, n, nil
}

func pythonStdin(ctx context.Context, script string, payload []byte) ([]byte, error) {
	py, err := exec.LookPath("python")
	if err != nil {
		py, err = exec.LookPath("python3")
		if err != nil {
			return nil, err
		}
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(child, py, "-I", "-B", "-c", script)
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(payload)
	out, stderr, err := processio.Capture(cmd, cancel)
	if cause := ctx.Err(); cause != nil {
		return nil, cause
	}
	if err != nil {
		out = append(out, stderr...)
	}
	return out, err
}

func lastJSON(out []byte) []byte {
	i := bytes.LastIndex(out, []byte("{"))
	if i < 0 {
		return out
	}
	return out[i:]
}
