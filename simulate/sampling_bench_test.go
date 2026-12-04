package simulate

import (
	"fmt"
	"math/rand"
	"sort"
	"testing"
)

// BenchmarkSamplingStrategies includes probability preparation, draws and counts.
// The alias table is experimental and intentionally stays outside the runtime.
func BenchmarkSamplingStrategies(b *testing.B) {
	for _, n := range []int{2, 8, 14} {
		for _, dense := range []bool{false, true} {
			sv := New(n)
			if dense {
				for q := range n {
					sv.H(q)
				}
			} else {
				sv.H(0)
				for q := 1; q < n; q++ {
					sv.CNOT(0, q)
				}
			}
			for _, shots := range []int{16, 256, 4096} {
				for _, method := range []string{"linear", "cdf", "alias"} {
					b.Run(fmt.Sprintf("q%d/dense=%t/shots=%d/%s", n, dense, shots, method), func(b *testing.B) {
						rng := rand.New(rand.NewSource(1))
						b.ReportAllocs()
						for b.Loop() {
							benchmarkDraw(sv, rng, shots, method)
						}
					})
				}
			}
		}
	}
}

func benchmarkDraw(sv *StateVector, rng *rand.Rand, shots int, method string) map[string]int {
	p := sv.Probs()
	var aliases []int
	if method == "cdf" {
		for i := 1; i < len(p); i++ {
			p[i] += p[i-1]
		}
	} else if method == "alias" {
		aliases = aliasTable(p)
	}
	hits := make([]int, len(p))
	for range shots {
		r := rng.Float64()
		chosen := len(p) - 1
		switch method {
		case "linear":
			acc := 0.0
			for i, prob := range p {
				acc += prob
				if r < acc {
					chosen = i
					break
				}
			}
		case "cdf":
			chosen = min(chosen, sort.Search(len(p), func(i int) bool { return r < p[i] }))
		case "alias":
			scaled := r * float64(len(p))
			chosen = int(scaled)
			if scaled-float64(chosen) >= p[chosen] {
				chosen = aliases[chosen]
			}
		}
		hits[chosen]++
	}
	counts := make(map[string]int)
	for i, count := range hits {
		if count > 0 {
			counts[bitString(sv.N, i)] = count
		}
	}
	return counts
}

func aliasTable(p []float64) []int {
	aliases := make([]int, len(p))
	small, large := make([]int, 0, len(p)), make([]int, 0, len(p))
	for i := range p {
		p[i] *= float64(len(p))
		if p[i] < 1 {
			small = append(small, i)
		} else {
			large = append(large, i)
		}
	}
	for len(small) > 0 && len(large) > 0 {
		lo, hi := small[len(small)-1], large[len(large)-1]
		small, large = small[:len(small)-1], large[:len(large)-1]
		aliases[lo] = hi
		p[hi] -= 1 - p[lo]
		if p[hi] < 1 {
			small = append(small, hi)
		} else {
			large = append(large, hi)
		}
	}
	for _, i := range small {
		p[i] = 1
	}
	for _, i := range large {
		p[i] = 1
	}
	return aliases
}
