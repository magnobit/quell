// Copyright 2026 Magnobit, Inc. All rights reserved.

package portable

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/magnobit/quell/simulate"
)

const maxGraphNodes = 64
const maxGraphResult = 1 << 20

// Node defines one trusted classical callback or one portable quantum step.
type Node struct {
	ID          string
	DependsOn   []string
	Classical   func(context.Context, map[string]json.RawMessage) (json.RawMessage, error)
	Quantum     *QuantumStep
	Timeout     time.Duration
	MemoryBytes uint64
}

type QuantumStep struct {
	Source               string
	Target               Target
	Prepared             *simulate.PreparedProgram
	ParametersObjectFrom string
	ParametersFrom       map[string]string
}

type GraphResult struct {
	Options    GraphOptions               `json:"options"`
	Schema     string                     `json:"schema"`
	ID         string                     `json:"id"`
	Status     string                     `json:"status"`
	Tasks      []TaskReport               `json:"tasks"`
	DurationNS int64                      `json:"duration_ns"`
	Order      []string                   `json:"order"`
	Values     map[string]json.RawMessage `json:"values"`
}

// RunGraph retains the original deterministic API and discards partial results
// on failure. RunGraphWithOptions exposes the explicit failure manifest.
func RunGraph(ctx context.Context, nodes []Node) (*GraphResult, error) {
	result, err := RunGraphWithOptions(ctx, nodes, GraphOptions{Workers: 1, Deterministic: true})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func graphOrder(nodes []Node) ([]int, error) {
	if len(nodes) == 0 || len(nodes) > maxGraphNodes {
		return nil, fmt.Errorf("graph requires 1..%d tasks", maxGraphNodes)
	}
	indices := make(map[string]int, len(nodes))
	for i, n := range nodes {
		if n.ID == "" || len(n.ID) > 128 || (n.Classical == nil) == (n.Quantum == nil) {
			return nil, fmt.Errorf("graph task %d requires an ID of 1..128 bytes and exactly one action", i)
		}
		if _, exists := indices[n.ID]; exists {
			return nil, fmt.Errorf("duplicate graph task %q", n.ID)
		}
		if len(n.DependsOn) > len(nodes) {
			return nil, fmt.Errorf("too many dependencies for graph task %q", n.ID)
		}
		indices[n.ID] = i
	}
	var order []int
	const visiting = 1
	const done = 2
	state := make([]byte, len(nodes))
	var visit func(int) error
	visit = func(i int) error {
		switch state[i] {
		case visiting:
			return fmt.Errorf("graph cycle at task %q", nodes[i].ID)
		case done:
			return nil
		}
		state[i] = visiting
		seen := make(map[string]bool)
		for _, dep := range nodes[i].DependsOn {
			j, ok := indices[dep]
			if !ok || seen[dep] {
				return fmt.Errorf("graph task %q has unknown or duplicate dependency %q", nodes[i].ID, dep)
			}
			seen[dep] = true
			if err := visit(j); err != nil {
				return err
			}
		}
		state[i] = done
		order = append(order, i)
		return nil
	}
	for i := range nodes {
		if err := visit(i); err != nil {
			return nil, err
		}
	}
	return order, nil
}
