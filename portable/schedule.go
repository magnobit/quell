package portable

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/magnobit/quell/compile"
	"time"
)

type GraphOptions struct {
	Workers       int    `json:"workers"`
	MemoryBytes   uint64 `json:"memory_bytes"`
	Deterministic bool   `json:"deterministic"`
}

type TaskReport struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	ResultID      string `json:"result_id,omitempty"`
	Error         string `json:"error,omitempty"`
	DurationNS    int64  `json:"duration_ns"`
	ReservedBytes uint64 `json:"reserved_bytes"`
}

// TypedTask adapts compile-time typed callbacks to the existing JSON boundary.
func TypedTask[I, O any](id string, depends []string, run func(context.Context, map[string]I) (O, error)) Node {
	return Node{ID: id, DependsOn: depends, Classical: func(ctx context.Context, raw map[string]json.RawMessage) (json.RawMessage, error) {
		inputs := make(map[string]I, len(raw))
		for name, data := range raw {
			var value I
			if err := json.Unmarshal(data, &value); err != nil {
				return nil, fmt.Errorf("task %s input %s: %w", id, name, err)
			}
			inputs[name] = value
		}
		value, err := run(ctx, inputs)
		if err != nil {
			return nil, err
		}
		return json.Marshal(value)
	}}
}

type taskDone struct {
	index  int
	value  json.RawMessage
	report TaskReport
	err    error
}

// RunGraphWithOptions returns an explicit partial manifest on failure. Classical
// callbacks are trusted in-process code and must honor their context. Memory
// limits reserve declared workspace; they do not cap arbitrary Go allocations.
func RunGraphWithOptions(ctx context.Context, nodes []Node, opt GraphOptions) (*GraphResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	order, err := graphOrder(nodes)
	if err != nil {
		return nil, err
	}
	if opt.Workers == 0 {
		opt.Workers = 1
	}
	if opt.MemoryBytes == 0 {
		opt.MemoryBytes = 256 << 20
	}
	if opt.Workers < 1 || opt.Workers > 8 {
		return nil, fmt.Errorf("graph workers must be 1..8")
	}
	if opt.Deterministic {
		opt.Workers = 1
	}
	reservations := make([]uint64, len(nodes))
	for i, n := range nodes {
		if n.Timeout < 0 {
			return nil, fmt.Errorf("task %s has negative timeout", n.ID)
		}
		reservations[i] = n.MemoryBytes
		if n.Quantum != nil {
			if dep := n.Quantum.ParametersObjectFrom; dep != "" {
				found := false
				for _, allowed := range n.DependsOn {
					if dep == allowed {
						found = true
					}
				}
				if !found {
					return nil, fmt.Errorf("quantum task %s has undeclared input %s", n.ID, dep)
				}
			}
			for _, dep := range n.Quantum.ParametersFrom {
				found := false
				for _, allowed := range n.DependsOn {
					if dep == allowed {
						found = true
					}
				}
				if !found {
					return nil, fmt.Errorf("quantum task %s has undeclared input %s", n.ID, dep)
				}
			}
			// Every quantum node reserves a conservative default CPU workspace budget.
			if reservations[i] == 0 {
				reservations[i] = n.Quantum.Target.MemoryBytes
				if reservations[i] == 0 {
					reservations[i] = 256 << 20
				}
			}
		}
		if reservations[i] > opt.MemoryBytes {
			return nil, fmt.Errorf("task %s reservation %d exceeds graph budget %d", n.ID, reservations[i], opt.MemoryBytes)
		}
	}
	started := time.Now()
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	out := &GraphResult{Options: opt, Schema: "quell-local-graph-v1", Status: "running", Values: map[string]json.RawMessage{}, Tasks: make([]TaskReport, len(nodes))}
	for i, n := range nodes {
		out.Tasks[i] = TaskReport{ID: n.ID, Status: "pending", ReservedBytes: reservations[i]}
	}
	done := make(chan taskDone, opt.Workers)
	running, finished, total := 0, 0, 0
	reserved := uint64(0)
	var firstErr error
	for finished < len(nodes) {
		if firstErr == nil && ctx.Err() != nil {
			firstErr = ctx.Err()
			cancel()
		}
		if firstErr == nil {
			for _, i := range order {
				if running >= opt.Workers {
					break
				}
				if out.Tasks[i].Status != "pending" || reservations[i] > opt.MemoryBytes-reserved {
					continue
				}
				ready := true
				for _, dep := range nodes[i].DependsOn {
					if _, ok := out.Values[dep]; !ok {
						ready = false
						break
					}
				}
				if !ready {
					continue
				}
				inputs := make(map[string]json.RawMessage, len(nodes[i].DependsOn))
				for _, dep := range nodes[i].DependsOn {
					inputs[dep] = append(json.RawMessage(nil), out.Values[dep]...)
				}
				out.Tasks[i].Status = "running"
				running++
				reserved += reservations[i]
				go func(i int, inputs map[string]json.RawMessage) {
					done <- runTask(child, i, nodes[i], inputs, reservations[i])
				}(i, inputs)
			}
		}
		if running == 0 {
			break
		}
		completed := <-done
		running--
		finished++
		reserved -= reservations[completed.index]
		if completed.err == nil && len(completed.value) > maxGraphResult-total {
			completed.err = fmt.Errorf("graph output exceeds %d bytes", maxGraphResult)
			completed.report.Status = "failed"
			completed.report.Error = completed.err.Error()
		}
		out.Tasks[completed.index] = completed.report
		if completed.err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("graph task %s: %w", nodes[completed.index].ID, completed.err)
				cancel()
			}
		} else {
			total += len(completed.value)
			out.Values[nodes[completed.index].ID] = completed.value
		}
	}
	if firstErr == nil && ctx.Err() != nil {
		firstErr = ctx.Err()
	}
	out.Status = "complete"
	if firstErr != nil {
		out.Status = "partial_failure"
	}
	for _, i := range order {
		if out.Tasks[i].Status == "pending" {
			out.Tasks[i].Status = "blocked"
		}
		if out.Tasks[i].Status == "complete" {
			out.Order = append(out.Order, nodes[i].ID)
		}
	}
	out.DurationNS = time.Since(started).Nanoseconds()
	identity, _ := json.Marshal(struct {
		Options GraphOptions
		Order   []string
		Values  map[string]json.RawMessage
		Status  string
	}{opt, out.Order, out.Values, out.Status})
	out.ID = sourceHash(string(identity))
	return out, firstErr
}

func runTask(ctx context.Context, index int, n Node, inputs map[string]json.RawMessage, reservation uint64) (result taskDone) {
	started := time.Now()
	result.index = index
	result.report = TaskReport{ID: n.ID, Status: "failed", ReservedBytes: reservation}
	defer func() {
		if panicValue := recover(); panicValue != nil {
			result.err = fmt.Errorf("task panic: %v", panicValue)
		}
		result.report.DurationNS = time.Since(started).Nanoseconds()
		if result.err != nil {
			result.report.Error = result.err.Error()
		}
	}()
	if n.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, n.Timeout)
		defer cancel()
	}
	if n.Quantum != nil {
		target := n.Quantum.Target
		values := map[string]float64{}
		for name, value := range target.Parameters {
			values[name] = value
		}
		if dep := n.Quantum.ParametersObjectFrom; dep != "" {
			if err := json.Unmarshal(inputs[dep], &values); err != nil {
				result.err = err
				return
			}
		}
		for name, dep := range n.Quantum.ParametersFrom {
			var value float64
			if err := json.Unmarshal(inputs[dep], &value); err != nil {
				result.err = err
				return
			}
			values[name] = value
		}
		target.Parameters = values
		if target.Engine == "" || target.Engine == "auto" || target.Engine == "local-statevector" {
			target.MemoryBytes = reservation
		}
		var execution *Execution
		var err error
		if n.Quantum.Prepared != nil {
			if target.Shots > 0 || len(target.ClassicalRegisters) > 0 {
				result.err = fmt.Errorf("prepared quantum tasks evaluate exact observables; sampling and classical views require a source execution task")
				return
			}
			if target.Engine != "" && target.Engine != "auto" && target.Engine != "local-statevector" {
				result.err = fmt.Errorf("prepared quantum task requires local-statevector")
				return
			}
			if target.Device != "" && target.Device != "local-statevector" {
				result.err = fmt.Errorf("prepared quantum task does not route device variants")
				return
			}
			expectations, evalErr := n.Quantum.Prepared.Evaluate(ctx, values, target.Observables, reservation)
			err = evalErr
			meta := n.Quantum.Prepared.Metadata()
			execution = &Execution{Compiler: compile.BuildIdentity().PinnedCompiler(), ActualEngine: "local-statevector", ActualTarget: "go-statevector", Mode: "exact_expectations", SourceHash: "sha256:" + meta.SourceSHA256, Expectations: expectations}
			if err == nil {
				raw, _ := json.Marshal(expectations)
				execution.ResultID = sourceHash(meta.IRSHA256 + string(raw))
			}
		} else {
			execution, err = Run(ctx, n.Quantum.Source, target)
		}
		result.err = err
		if err == nil {
			result.value, result.err = json.Marshal(execution)
		}
	} else {
		result.value, result.err = n.Classical(ctx, inputs)
	}
	if err := ctx.Err(); err != nil {
		result.err = err
	}
	if result.err == nil && !json.Valid(result.value) {
		result.err = fmt.Errorf("invalid JSON task output")
	}
	if result.err == nil {
		result.value = append(json.RawMessage(nil), result.value...)
		result.report.Status = "complete"
		result.report.ResultID = sourceHash(string(result.value))
	}
	return
}
