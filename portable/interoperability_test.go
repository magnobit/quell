package portable

import (
	"context"
	"fmt"
	"maps"
	"math"
	"math/rand"
	"os/exec"
	"strings"
	"testing"
)

func TestCPUInteroperability(t *testing.T) {
	for _, backend := range []struct{ name, module string }{{"density-matrix", "qiskit"}, {"tensor-network", "quimb"}} {
		t.Run(backend.name, func(t *testing.T) {
			if err := exec.Command("python", "-c", "import "+backend.module).Run(); err != nil {
				t.Skipf("BLOCKED_EXTERNAL: %s", backend.module)
			}
			cases := []struct {
				name, src string
				params    map[string]float64
			}{
				{"bell", bell, nil},
				{"ghz", "H 0\nCNOT 0 1\nCNOT 1 2\nMEASURE\n", nil},
				{"qft", "X 1\nH 0\nCRZ 1.5707963267948966 1 0\nH 1\nSWAP 0 1\nMEASURE\n", nil},
				{"clifford", "H 1\nS 0\nCNOT 1 0\nH 0\nCZ 0 1\nMEASURE\n", nil},
				{"nonclifford", "H 0\nT 0\nRY 0.7 1\nCNOT 1 0\nRX -0.3 0\nMEASURE\n", nil},
				{"parameters", "PARAM theta : angle\nRY theta 0\nCNOT 0 1\nMEASURE\n", map[string]float64{"theta": 0.4}},
				{"controlled", "H 0\nCRY 0.9 0 1\nCRX 0.3 1 0\nMEASURE\n", nil},
			}
			for _, clifford := range []bool{true, false} {
				rng := rand.New(rand.NewSource(21))
				var source strings.Builder
				source.WriteString("H 2\n")
				for range 16 {
					q := rng.Intn(3)
					if rng.Intn(3) == 0 {
						fmt.Fprintf(&source, "CNOT %d %d\n", q, (q+1)%3)
					} else if clifford {
						fmt.Fprintf(&source, "H %d\nS %d\n", q, q)
					} else {
						fmt.Fprintf(&source, "RY %.17g %d\nT %d\n", rng.Float64(), q, q)
					}
				}
				source.WriteString("MEASURE\n")
				cases = append(cases, struct {
					name, src string
					params    map[string]float64
				}{fmt.Sprintf("random_clifford_%t_seed21", clifford), source.String(), nil})
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					target := Target{Shots: 256, Seed: 42, Parameters: tc.params}
					local, err := Run(context.Background(), tc.src, target)
					if err != nil {
						t.Fatal(err)
					}
					target.Engine = backend.name
					other, err := Run(context.Background(), tc.src, target)
					if err != nil {
						t.Fatal(err)
					}
					if other.BackendVersion == "" || other.ActualEngine != backend.name || len(other.Probabilities) != len(local.Probabilities) {
						t.Fatalf("missing provenance or probabilities: %+v", other)
					}
					distance := 0.0
					for i, p := range other.Probabilities {
						distance += math.Abs(p - local.Probabilities[i])
					}
					if distance/2 > 1e-10 {
						t.Fatalf("measurement TV=%g", distance/2)
					}
					t.Logf("measurement TV %.3g, backend %s", distance/2, other.BackendVersion)
				})
			}
			src := "PARAM theta : angle\nobservable z = Z(0)\nobservable x = X(0)\nRY theta 0\nMEASURE\n"
			target := Target{Engine: backend.name, Shots: 128, Seed: 42, Parameters: map[string]float64{"theta": 0.4}, Observables: []string{"z", "x"}}
			first, err := Run(context.Background(), src, target)
			if err != nil {
				t.Fatal(err)
			}
			replay, err := Run(context.Background(), src, target)
			if err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(first.Counts, replay.Counts) || math.Abs(first.Expectations["z"]-math.Cos(.4)) > 1e-10 || math.Abs(first.Expectations["x"]-math.Sin(.4)) > 1e-10 {
				t.Fatalf("observable or replay mismatch: %+v", first)
			}
		})
	}
}

func TestDensityNoiseAndDynamic(t *testing.T) {
	if err := exec.Command("python", "-c", "import qiskit").Run(); err != nil {
		t.Skip("BLOCKED_EXTERNAL: qiskit")
	}
	for _, tc := range []struct {
		src  string
		zero float64
	}{
		{"NOISE amplitude_damping 0.3\nX 0\nMEASURE\n", .3},
		{"NOISE bit_flip 0.2\nX 0\nMEASURE\n", .2},
		{"NOISE depolarizing 0.3\nX 0\nMEASURE\n", .2},
		{"NOISE phase_damping 0.2\nH 0\nH 0\nMEASURE\n", .8},
		{"NOISE readout 0.2\nX 0\nMEASURE\n", .2},
		{"H 0\nCNOT 0 1\nRESET 0\nMEASURE\n", .5},
		{"X 0\nMEASURE 0 -> c[0]\nIF c[0] == 1 X 1\nMEASURE\n", 0},
	} {
		result, err := Run(context.Background(), tc.src, Target{Engine: "density-matrix", Shots: 1024, Seed: 42})
		if err != nil {
			t.Fatal(err)
		}
		if math.Abs(result.Probabilities[0]-tc.zero) > 1e-10 {
			t.Fatalf("%s: %v", tc.src, result.Probabilities)
		}
	}
}

func TestDynamicBranchDistribution(t *testing.T) {
	if err := exec.Command("python", "-c", "import qiskit").Run(); err != nil {
		t.Skip("BLOCKED_EXTERNAL: qiskit")
	}
	source := "H 0\nCNOT 0 3\nMEASURE 3 -> c[1]\nRESET 3\nIF c[1]==1 {\nRY 0.4 2\nCNOT 2 0\n}\nELSE {\nX 1\nCNOT 1 3\n}\nMEASURE\n"
	exact, err := Run(context.Background(), source, Target{Engine: "density-matrix", Shots: 4096, Seed: 42})
	if err != nil {
		t.Fatal(err)
	}
	for _, router := range []string{"shortest", "lookahead", "sabre"} {
		result, err := Run(context.Background(), source, Target{Device: "dynamic-linear-5", Router: router, Shots: 4096, Seed: 42})
		if err != nil {
			t.Fatalf("%s: %v", router, err)
		}
		distance := 0.0
		for index, p := range exact.Probabilities {
			bits := fmt.Sprintf("%04b", index)
			distance += math.Abs(float64(result.Counts[bits])/4096 - p)
		}
		if distance/2 > .04 {
			t.Fatalf("%s dynamic measurement TV %g", router, distance/2)
		}
		t.Logf("%s dynamic TV %.5g against exact density mixture", router, distance/2)
	}
}
