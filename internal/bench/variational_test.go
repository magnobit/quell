package bench

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/magnobit/quell/analysis"
)

func BenchmarkGradientMethods(b *testing.B) {
	for _, job := range workloads() {
		if job.Kind != "gradient" {
			continue
		}
		source := "PARAM theta : angle\n" + strings.Replace(job.Source, "RY 0.4 0", "RY theta 0", 1)
		model, err := analysis.Load(source)
		if err != nil {
			b.Fatal(err)
		}
		for _, method := range []string{"finite-difference", "parameter-shift", "adjoint", "spsa"} {
			b.Run(fmt.Sprintf("q%d/%s", job.Qubits, method), func(b *testing.B) {
				params := map[string]float64{"theta": 0.4}
				var got *analysis.DiffResult
				b.ReportAllocs()
				for b.Loop() {
					got, err = model.Differentiate(method, "energy", params, nil, 11)
					if err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(got.Evaluations), "evaluations/op")
				b.ReportMetric(math.Abs(got.Gradient["theta"]+math.Sin(0.4)), "abs-error")
			})
		}
	}
}

func TestVariationalFixtures(t *testing.T) {
	for _, job := range workloads() {
		if job.Kind != "energy" {
			continue
		}
		model, err := analysis.Load("PARAM theta : angle\n" + strings.Replace(job.Source, "RY 0.4 0", "RY theta 0", 1))
		if err != nil {
			t.Fatal(err)
		}
		result, err := model.Minimize("energy", map[string]float64{"theta": 0.4}, analysis.MinOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if math.Abs(result.Value+1) > 1e-7 || !result.Converged {
			t.Fatalf("%s: %+v", job.Name, result)
		}
		t.Logf("%s: energy %.9f, %d evaluations, %s", job.Name, result.Value, result.Evaluations, result.Reason)
	}
}
