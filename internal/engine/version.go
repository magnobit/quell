package engine

import (
	"context"
	"encoding/json"
	"fmt"
)

func InstalledPythonVersion(ctx context.Context) (string, error) {
	raw, e := pythonStdin(ctx, "import sys,json; print(json.dumps(sys.version.split()[0]))", nil)
	if e != nil {
		return "", e
	}
	var version string
	e = json.Unmarshal(raw, &version)
	return version, e
}

// InstalledCPUVersion observes package identity without selecting a substitute
// engine or claiming hardware certification.
func InstalledCPUVersion(ctx context.Context, name string) (string, error) {
	var script string
	switch name {
	case DensityMatrix:
		script = "import importlib.metadata,json; print(json.dumps(importlib.metadata.version('qiskit')))"
	case TensorNetwork:
		script = "import importlib.metadata,json; print(json.dumps(importlib.metadata.version('quimb')))"
	case CUDAQ:
		script = "import cudaq,json; print(json.dumps(cudaq.__version__))"
	default:
		return "", fmt.Errorf("no CPU version probe for %s", name)
	}
	raw, e := pythonStdin(ctx, script, nil)
	if e != nil {
		return "", fmt.Errorf("backend version: %w: %s", e, raw)
	}
	var version string
	if e = json.Unmarshal(raw, &version); e != nil {
		return "", e
	}
	if version == "" {
		return "", fmt.Errorf("empty backend version")
	}
	return version, ctx.Err()
}
