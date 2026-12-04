package cudaq

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/processio"
)

// GPUResult is returned only after sampling on the selected GPU target.
type GPUResult struct {
	Device  string         `json:"device,omitempty"`
	Target  string         `json:"target"`
	Version string         `json:"version"`
	Counts  map[string]int `json:"counts"`
}

//go:embed identity.py
var gpuIdentityScript string

// RunGPU uses the NVIDIA statevector target with explicit resource limits.
// This first adapter supports static circuits with full-register readout.
func RunGPU(ctx context.Context, p *ir.Program, shots int, seed uint64) (GPUResult, error) {
	var result GPUResult
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if p == nil || p.NumQubits < 1 || p.NumQubits > 24 || shots < 1 || shots > 1000000 {
		return result, fmt.Errorf("cudaq-gpu: requires 1..24 qubits and 1..1000000 shots")
	}
	measured := false
	for i, op := range p.Ops {
		if op.Kind == ir.OpMEASURE {
			if measured || len(op.Qubits) != 0 || len(op.MeasTargets) != 0 || i != len(p.Ops)-1 {
				return result, fmt.Errorf("cudaq-gpu: only terminal full-register measurement is supported")
			}
			measured = true
		}
	}
	kernel, err := Emit(p)
	if err != nil {
		return result, err
	}
	py, err := exec.LookPath("python")
	if err != nil {
		py, err = exec.LookPath("python3")
	}
	if err != nil {
		return result, fmt.Errorf("cudaq-gpu: Python is unavailable")
	}
	dir, err := os.MkdirTemp("", "quell-cudaq-")
	if err != nil {
		return result, err
	}
	// Only the single script and its directory are owned by this invocation.
	script := filepath.Join(dir, "kernel.py")
	defer os.Remove(dir)
	defer os.Remove(script)
	code := fmt.Sprintf(`import cudaq
import json
if cudaq.num_available_gpus() < 1:
    raise RuntimeError("No NVIDIA GPU detected")
cudaq.set_target("nvidia")
target = cudaq.get_target()
if target.name != "nvidia" or target.num_qpus() < 1:
    raise RuntimeError("NVIDIA target was not selected")
cudaq.set_random_seed(%d)
%s
sample = cudaq.sample(quell, shots_count=%d)
%s
print(json.dumps({"target": target.name, "version": cudaq.__version__,
				  "device": quell_gpu_identity(),
                  "counts": {bits[::-1]: int(n) for bits, n in sample.items()}}))
`, seed, kernel, shots, gpuIdentityScript)
	if err := os.WriteFile(script, []byte(code), 0600); err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, "-I", "-B", script)
	cmd.WaitDelay = time.Second
	out, stderr, err := processio.Capture(cmd, cancel)
	if errors.Is(err, processio.ErrOutputLimit) {
		return result, err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return result, fmt.Errorf("cudaq-gpu: %w", ctxErr)
	}
	if err != nil {
		return result, fmt.Errorf("cudaq-gpu: %w: %s", err, strings.TrimSpace(string(stderr)))
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return GPUResult{}, fmt.Errorf("cudaq-gpu: invalid response: %w", err)
	}
	if err := validateGPUResult(result, p.NumQubits, shots); err != nil {
		return GPUResult{}, err
	}
	return result, nil
}

func validateGPUResult(result GPUResult, qubits, shots int) error {
	if result.Target != "nvidia" || result.Version == "" {
		return fmt.Errorf("cudaq-gpu: invalid target metadata")
	}
	total := 0
	for bits, count := range result.Counts {
		if len(bits) != qubits || strings.Trim(bits, "01") != "" || count < 1 || count > shots-total {
			return fmt.Errorf("cudaq-gpu: invalid count for %q", bits)
		}
		total += count
	}
	if total != shots {
		return fmt.Errorf("cudaq-gpu: received %d of %d shots", total, shots)
	}
	return nil
}
