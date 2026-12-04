package portable

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"

	"github.com/magnobit/quell/internal/engine"
)

type EngineAvailability struct {
	Contract EngineContract `json:"contract"`
	Status   string         `json:"status"`
	Detail   string         `json:"detail,omitempty"`
	Version  string         `json:"version,omitempty"`
	Device   string         `json:"device,omitempty"`
}

// Engines keeps runtime availability separate from semantic compatibility.
// Probes run a real sample and never replace the selected engine.
func Engines(ctx context.Context, probe bool) ([]EngineAvailability, error) {
	var out []EngineAvailability
	for _, name := range []string{engine.LocalStatevector, engine.Stabilizer, engine.DensityMatrix, engine.TensorNetwork, engine.CUDAQ, engine.CUDAQGPU, engine.CuQuantum} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		contract, _ := engine.Describe(name)
		row := EngineAvailability{Contract: contract, Status: "NOT_PROBED"}
		if probe {
			child, cancel := context.WithTimeout(ctx, 30*time.Second)
			res, err := Run(child, "H 0\nCNOT 0 1\nMEASURE\n", Target{Engine: name, Shots: 64})
			cancel()
			if err != nil {
				row.Status = "FAILED"
				if ExternalUnavailable(err) {
					row.Status = "BLOCKED_EXTERNAL"
				}
				row.Detail = err.Error()
			} else if res.Counts["00"]+res.Counts["11"] != 64 {
				row.Status = "FAILED"
				row.Detail = "Bell samples outside expected support"
			} else {
				row.Status = "AVAILABLE"
				row.Version = res.BackendVersion
				row.Device = res.BackendDevice
			}
		}
		out = append(out, row)
	}
	return out, ctx.Err()
}

// ExternalUnavailable identifies missing dependencies or hardware, rather than
// treating a conversion, protocol or numerical failure as an external gate.
func ExternalUnavailable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, exec.ErrNotFound) {
		return true
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{"modulenotfounderror", "importerror", "no module named", "no cuda-capable", "cuda driver", "cudaerrorinsufficientdriver", "libcuda.so", "nvidia driver"} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}
