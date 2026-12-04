package analysis

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNumericalCancellation(t *testing.T) {
	source := "PARAM theta : angle\nobservable z = Z(0)\n" +
		strings.Repeat("RY theta 0\nH 17\n", 192) + "MEASURE\n"
	model, err := Load(source)
	if err != nil {
		t.Fatal(err)
	}
	params := map[string]float64{"theta": 0.4}
	for _, method := range []string{"finite-difference", "parameter-shift", "adjoint", "reverse-adjoint", "spsa"} {
		t.Run(method, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			start := time.Now()
			result, err := model.DifferentiateContext(ctx, method, "z", params, nil, 17)
			if result != nil || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("result=%+v, err=%v", result, err)
			}
			if elapsed := time.Since(start); elapsed > 2*time.Second {
				t.Fatalf("cancellation took %s", elapsed)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if result, err := model.MinimizeContext(ctx, "z", params, MinOptions{}); result != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("minimize result=%+v, err=%v", result, err)
	}
	if result, err := model.EvaluateBatch(ctx, []map[string]float64{params}, []string{"z"}, "reverse-adjoint"); result != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("batch result=%+v, err=%v", result, err)
	}
}

func TestVariationalObjectiveDeadline(t *testing.T) {
	vqe := "PARAM theta : angle\nobservable z = Z(0)\n" +
		strings.Repeat("RY theta 0\nH 17\n", 192) + "MEASURE\n"
	edges := make([][2]int, 7)
	for i := range edges {
		edges[i] = [2]int{i, i + 1}
	}
	qaoa, err := QAOAMaxCutDepthSource(8, edges, 4)
	if err != nil {
		t.Fatal(err)
	}
	qaoa = "H 17\n" + qaoa
	for _, tc := range []struct{ name, source string }{{"vqe", vqe}, {"qaoa", qaoa}} {
		t.Run(tc.name, func(t *testing.T) {
			model, err := Load(tc.source)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			start := time.Now()
			result, err := model.MinimizeContext(ctx, model.Observables()[0], nil, MinOptions{MaxEvaluations: 128})
			if result != nil || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if elapsed := time.Since(start); elapsed > 2*time.Second {
				t.Fatalf("cancellation took %s", elapsed)
			}
		})
	}
}
