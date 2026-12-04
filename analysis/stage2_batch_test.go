package analysis

import (
	"context"
	"math"
	"testing"
)

func TestStage2BatchAndGroups(t *testing.T) {
	m := mustLoad(t, "PARAM theta : angle\nobservable energy = Z(0) + Z(0) * Z(1) + X(0)\nobservable z = Z(0)\nRY theta 0\n")
	groups, err := m.MeasurementGroups("energy")
	if err != nil || len(groups) != 2 || len(groups[0].Terms) != 2 {
		t.Fatalf("%+v %v", groups, err)
	}
	points, err := m.EvaluateBatch(context.Background(), []map[string]float64{{"theta": .2}, {"theta": .6}}, []string{"energy", "z"}, "reverse-adjoint")
	if err != nil {
		t.Fatal(err)
	}
	for i, angle := range []float64{.2, .6} {
		if math.Abs(points[i].Expectations["energy"]-(2*math.Cos(angle)+math.Sin(angle))) > 1e-9 || math.Abs(points[i].Gradients["z"].Gradient["theta"]+math.Sin(angle)) > 1e-9 {
			t.Fatalf("%+v", points[i])
		}
	}
	min, err := m.Minimize("z", map[string]float64{"theta": .2}, MinOptions{MaxEvaluations: 1})
	if err != nil || min.Evaluations != 1 || min.Reason != "evaluation budget" || math.Abs(min.Value-math.Cos(.2)) > 1e-9 {
		t.Fatalf("%+v %v", min, err)
	}
}

func BenchmarkStage2Expectations(b *testing.B) {
	m, err := Load("PARAM theta : angle\nobservable x = X(0)\nobservable z = Z(0)\nRY theta 0\nCNOT 0 8\n")
	if err != nil {
		b.Fatal(err)
	}
	sets := make([]map[string]float64, 32)
	for i := range sets {
		sets[i] = map[string]float64{"theta": float64(i) / 32}
	}
	for _, batch := range []bool{false, true} {
		name := "independent"
		if batch {
			name = "shared-state"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if batch {
					if _, err := m.EvaluateBatch(context.Background(), sets, []string{"x", "z"}, ""); err != nil {
						b.Fatal(err)
					}
				} else {
					for _, params := range sets {
						for _, name := range []string{"x", "z"} {
							if _, err := m.Expectation(name, params); err != nil {
								b.Fatal(err)
							}
						}
					}
				}
			}
		})
	}
}
