package portable

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/magnobit/quell/analysis"
)

func TestGraphBudgetsTimeoutAndFailure(t *testing.T) {
	var active, peak atomic.Int32
	nodes := make([]Node, 6)
	for i := range nodes {
		nodes[i] = TypedTask[any, int](string(rune('a'+i)), nil, func(ctx context.Context, _ map[string]any) (int, error) {
			now := active.Add(1)
			defer active.Add(-1)
			for old := peak.Load(); now > old && !peak.CompareAndSwap(old, now); old = peak.Load() {
			}
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(10 * time.Millisecond):
				return 1, nil
			}
		})
		nodes[i].MemoryBytes = 32
	}
	out, err := RunGraphWithOptions(context.Background(), nodes, GraphOptions{Workers: 4, MemoryBytes: 64})
	if err != nil || len(out.Values) != 6 || peak.Load() > 2 || peak.Load() < 2 {
		t.Fatalf("memory scheduler: %v %v peak %d", out, err, peak.Load())
	}
	nodes[0].Timeout = time.Millisecond
	out, err = RunGraphWithOptions(context.Background(), nodes, GraphOptions{Workers: 1, MemoryBytes: 64, Deterministic: true})
	if !errors.Is(err, context.DeadlineExceeded) || out == nil || out.Status != "partial_failure" || out.Tasks[1].Status != "blocked" || active.Load() != 0 {
		t.Fatalf("timeout: %v %v", out, err)
	}
	if _, err := RunGraphWithOptions(context.Background(), nodes, GraphOptions{Workers: 1, MemoryBytes: 1}); err == nil {
		t.Fatal("resource exhaustion accepted")
	}
	bad := TypedTask[any, int]("panic", nil, func(context.Context, map[string]any) (int, error) { panic("test") })
	out, err = RunGraphWithOptions(context.Background(), []Node{bad}, GraphOptions{})
	if err == nil || !strings.Contains(err.Error(), "panic") || out.Tasks[0].Status != "failed" {
		t.Fatalf("panic: %v %v", out, err)
	}
}

func TestHybridOptimization(t *testing.T) {
	source := "PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\n"
	out, err := HybridMinimize(context.Background(), source, "z", map[string]float64{"theta": .4}, analysis.MinOptions{MaxEvaluations: 80}, 1<<20)
	if err != nil || out.Optimization.Value > -.99999 || len(out.Evaluations) != out.Optimization.Evaluations || out.ActualEngine != "local-statevector" {
		t.Fatalf("hybrid: %+v %v", out, err)
	}
	t.Logf("objective %.12g evaluations %d stop %s workspace %d", out.Optimization.Value, out.Optimization.Evaluations, out.Optimization.Reason, out.EstimatedWorkspace.EstimatedBytes)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if result, err := HybridMinimize(ctx, source, "z", nil, analysis.MinOptions{}, 0); result != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled hybrid returned success")
	}
}

func TestHybridQAOA(t *testing.T) {
	source, err := analysis.QAOAMaxCutSource(2, [][2]int{{0, 1}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := HybridMinimize(context.Background(), source, "cost", map[string]float64{"gamma": .4, "beta": .4}, analysis.MinOptions{MaxEvaluations: 100}, 1<<20)
	if err != nil || result.Optimization.Value > -.4 {
		t.Fatalf("QAOA: %+v %v", result, err)
	}
	t.Logf("QAOA objective %.12g evaluations %d stop %s", result.Optimization.Value, result.Optimization.Evaluations, result.Optimization.Reason)
}
