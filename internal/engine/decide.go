// Copyright 2026 Magnobit, Inc. All rights reserved.

package engine

import (
	"context"
	"fmt"

	"github.com/magnobit/quell/internal/cudaq"
)

// Decision records which engine ran. Fallback is true only when the caller
// allowed a different engine after the requested one failed its check.
type Decision struct {
	Requested string
	Actual    string
	Fallback  bool
	GPU       bool
	Reason    string
}

// Decide checks an engine name. auto and local-statevector stay on the
// pure-Go statevector. cudaq is selected only when the package imports, and
// GPU is true only when Probe saw a GPU sample. A missing engine is an error
// unless allowFallback is set, in which case the actual engine is
// local-statevector and Fallback is true.
// DecideFor applies Decide and then the published qubit ceilings.
// A ceiling is a resource limit, not a claim that a larger device exists.
func DecideFor(requested string, allowFallback bool, qubits int) (Decision, error) {
	return DecideForContext(context.Background(), requested, allowFallback, qubits)
}

func DecideForContext(ctx context.Context, requested string, allowFallback bool, qubits int) (Decision, error) {
	d, err := decideContext(ctx, requested, allowFallback)
	if err != nil || qubits <= 0 {
		return d, err
	}
	contract, _ := Describe(d.Actual)
	limit := contract.MaxQubits
	if limit > 0 && qubits > limit {
		reason := fmt.Sprintf("%s accepts at most %d qubits and this circuit has %d", d.Actual, limit, qubits)
		if !allowFallback || d.Actual == LocalStatevector || qubits > localQubitLimit() {
			return Decision{}, fmt.Errorf("engine %s is unavailable: %s", d.Requested, reason)
		}
		d.Actual = LocalStatevector
		d.Fallback = true
		d.GPU = false
		d.Reason = reason
	}
	return d, nil
}

func Decide(requested string, allowFallback bool) (Decision, error) {
	return decideContext(context.Background(), requested, allowFallback)
}

func decideContext(ctx context.Context, requested string, allowFallback bool) (Decision, error) {
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	if requested == "" || requested == Auto || requested == LocalStatevector {
		return Decision{Requested: requestedOr(requested), Actual: LocalStatevector}, nil
	}
	d := Decision{Requested: requested}
	switch requested {
	case Stabilizer:
		d.Actual = Stabilizer
		return d, nil
	case TensorNetwork:
		d.Actual = TensorNetwork
		return d, nil
	case DensityMatrix:
		d.Actual = DensityMatrix
		return d, nil
	case CUDAQ:
		probe := cudaq.ProbeContext(ctx)
		if err := ctx.Err(); err != nil {
			return Decision{}, err
		}
		if !probe.CPU {
			return fallbackOrError(d, allowFallback, "CUDA-Q qpp-cpu sample probe failed")
		}
		d.Actual = CUDAQ
		d.Reason = "CUDA-Q qpp-cpu target"
		return d, nil
	default:
		return Decision{}, fmt.Errorf("engine %s is unavailable", requested)
	}
}

func localQubitLimit() int {
	contract, _ := Describe(LocalStatevector)
	return contract.MaxQubits
}

func requestedOr(name string) string {
	if name == "" {
		return Auto
	}
	return name
}

func fallbackOrError(d Decision, allow bool, reason string) (Decision, error) {
	if !allow {
		return Decision{}, fmt.Errorf("engine %s is unavailable: %s; local-statevector was not substituted", d.Requested, reason)
	}
	d.Actual = LocalStatevector
	d.Fallback = true
	d.Reason = reason
	return d, nil
}
