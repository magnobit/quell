package cudaq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/processio"
)

// RunCPUProgram consumes the bound compiler IR and selects qpp-cpu explicitly.
// A real module and a successful sample are required to return a result.
func RunCPUProgram(ctx context.Context, p *ir.Program, shots int, seed int64) (GPUResult, error) {
	var result GPUResult
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if p == nil || p.NumQubits < 1 || p.NumQubits > 24 || shots < 1 || shots > 100000 {
		return result, fmt.Errorf("cudaq CPU resource limits exceeded")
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
		return result, err
	}
	dir, err := os.MkdirTemp("", "quell-cudaq-cpu-")
	if err != nil {
		return result, err
	}
	defer os.Remove(dir)
	path := filepath.Join(dir, "kernel.py")
	defer os.Remove(path)
	code := fmt.Sprintf("%s\ncudaq.set_target('qpp-cpu')\nif cudaq.get_target().name != 'qpp-cpu':\n    raise RuntimeError('qpp-cpu was not selected')\ncudaq.set_random_seed(%d)\nresult=cudaq.sample(quell, shots_count=%d)\nimport json\nprint(json.dumps({'target':'qpp-cpu','version':cudaq.__version__,'counts':{bits[::-1]:int(n) for bits,n in result.items()}}))\n", kernel, uint64(seed), shots)
	if err := os.WriteFile(path, []byte(code), 0600); err != nil {
		return result, err
	}
	child, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(child, py, "-I", "-B", path)
	cmd.WaitDelay = time.Second
	out, stderr, err := processio.Capture(cmd, cancel)
	if errors.Is(err, processio.ErrOutputLimit) {
		return result, err
	}
	if child.Err() != nil {
		return GPUResult{}, child.Err()
	}
	if err != nil {
		return result, fmt.Errorf("cudaq CPU: %w: %s", err, string(stderr))
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return GPUResult{}, err
	}
	if result.Target != "qpp-cpu" || result.Version == "" {
		return GPUResult{}, fmt.Errorf("invalid CUDA-Q CPU provenance")
	}
	return result, nil
}
