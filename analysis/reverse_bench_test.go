package analysis

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

func reverseFixture(n, depth int) string {
	var src strings.Builder
	for q := range n {
		fmt.Fprintf(&src, "PARAM a%d : angle\n", q)
	}
	src.WriteString("observable energy = 0.7 * X(0) + 0.2 * Z(1)\nSX 0\nISWAP 0 1\n")
	for layer := range depth {
		for q := range n {
			fmt.Fprintf(&src, "RY a%d %d\n", q, q)
		}
		for q := 0; q < n-1; q++ {
			fmt.Fprintf(&src, "CRZ a%d %d %d\n", q, q, q+1)
		}
		fmt.Fprintf(&src, "U 0.2 0.3 0.4 %d\n", layer%n)
	}
	return src.String()
}

func TestReverseAdjointMatchesIndependentMethods(t *testing.T) {
	m := mustLoad(t, reverseFixture(4, 4))
	params := map[string]float64{"a0": .18, "a1": .3, "a2": .42, "a3": .55}
	got, err := m.Differentiate("reverse-adjoint", "energy", params, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"adjoint", "finite-difference", "parameter-shift"} {
		want, err := m.Differentiate(method, "energy", params, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for key, v := range want.Gradient {
			if math.Abs(got.Gradient[key]-v) > 1e-6 {
				t.Fatalf("%s %s: got %g want %g", method, key, got.Gradient[key], v)
			}
		}
	}
	if got.Evaluations != 1 {
		t.Fatalf("%+v", got)
	}
}

func BenchmarkJointGradient(b *testing.B) {
	for _, n := range []int{4, 8, 12} {
		m, err := Load(reverseFixture(n, n))
		if err != nil {
			b.Fatal(err)
		}
		params := map[string]float64{}
		for q := range n {
			params[fmt.Sprintf("a%d", q)] = 0.2
		}
		for _, method := range []string{"adjoint", "reverse-adjoint"} {
			b.Run(fmt.Sprintf("q%d/%s", n, method), func(b *testing.B) {
				b.ReportAllocs()
				var res *DiffResult
				for b.Loop() {
					res, err = m.Differentiate(method, "energy", params, nil, 0)
					if err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(res.Evaluations), "evals/op")
			})
		}
	}
}
