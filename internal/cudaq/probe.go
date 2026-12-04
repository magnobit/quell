// Copyright 2026 Magnobit, Inc. All rights reserved.

package cudaq

import (
	"bytes"
	"context"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/processio"
	"os/exec"
	"strings"
	"time"
)

// Installation is what this process can actually run.
// qpp-cpu is a CPU target. It is never reported as a GPU.
type Installation struct {
	Installed bool
	CPU       bool
	GPU       bool
	Selected  string
	Engine    string
}

// Probe asks the installed CUDA-Q module which targets it can run.
// A missing module leaves every flag false. A CPU sample that succeeds
// sets Engine to cudaq and Selected to qpp-cpu.
func Probe() Installation {
	return ProbeContext(context.Background())
}

func ProbeContext(ctx context.Context) Installation {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var inst Installation
	py, err := exec.LookPath("python")
	if err != nil {
		py, err = exec.LookPath("python3")
		if err != nil {
			return inst
		}
	}
	cmd := exec.CommandContext(ctx, py, "-I", "-B", "-c", "import cudaq\nprint('installed')\nnames=[]\ntry:\n    names=[getattr(t,'name',str(t)) for t in cudaq.get_targets()]\nexcept Exception:\n    pass\nprint('TARGETS '+','.join(names))\n")
	cmd.WaitDelay = time.Second
	out, _, err := processio.Capture(cmd, cancel)
	if err != nil || !bytes.Contains(out, []byte("installed")) {
		return inst
	}
	inst.Installed = true
	names := ""
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "TARGETS ") {
			names = strings.TrimPrefix(line, "TARGETS ")
		}
	}
	if strings.Contains(names, "qpp-cpu") || names == "" {
		if _, err := RunContext(ctx, "H 0\nMEASURE\n", 8); err == nil {
			inst.CPU = true
			inst.Selected = "qpp-cpu"
			inst.Engine = "cudaq"
		}
	}
	if nvidiaPresent() {
		p := &ir.Program{NumQubits: 2, Ops: []ir.Op{{Kind: ir.OpH, Qubits: []int{0}}, {Kind: ir.OpCNOT, Qubits: []int{0, 1}}}}
		const shots = 64
		if got, err := RunGPU(ctx, p, shots, 17); err == nil {
			inst.GPU = got.Counts["00"] > 0 && got.Counts["11"] > 0 && got.Counts["00"]+got.Counts["11"] == shots
		}
	}
	return inst
}

func nvidiaPresent() bool {
	_, err := exec.LookPath("nvidia-smi")
	return err == nil
}
