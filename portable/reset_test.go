package portable

import (
	"context"
	"math"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestRH1PortableResetAndRejections(t *testing.T) {
	src := "H 0\nCNOT 0 1\nRESET 0\nH 1\nMEASURE\n"
	r, err := Run(context.Background(), src, Target{Shots: 4096, Seed: 42})
	if err != nil {
		t.Fatal(err)
	}
	if r.Counts["00"]+r.Counts["10"] != 4096 || math.Abs(float64(r.Counts["00"])/4096-.5) > .04 {
		t.Fatal(r.Counts)
	}
	for _, engine := range []string{"stabilizer", "tensor-network", "cudaq", "cuquantum"} {
		if result, err := Run(context.Background(), src, Target{Engine: engine, Shots: 8, Seed: 42}); err == nil || result != nil {
			t.Fatalf("unsupported RESET accepted by %s", engine)
		}
	}
	for _, source := range []string{strings.Replace(src, "RESET 0", "PAR { RESET 0 }", 1), strings.Replace(src, "RESET 0", "IF c[0]==0 RESET 0", 1)} {
		if result, err := Run(context.Background(), source, Target{Shots: 8, Seed: 42}); err == nil || result != nil || !strings.Contains(err.Error(), "nested_dynamic_unsupported") {
			t.Fatalf("nested portable restriction changed: %v", err)
		}
	}
}

func TestRH1DensityMatrixResetReference(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "python", "-B", "-c", "import qiskit").Run(); err != nil {
		t.Skipf("Qiskit reference unavailable: %v", err)
	}
	src := "observable energy = Z(1)\nH 0\nCNOT 0 1\nRESET 0\nH 1\n"
	r, err := Run(ctx, src, Target{Engine: "density-matrix", Shots: 128, Seed: 42, Observables: []string{"energy"}})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []float64{.5, 0, .5, 0} {
		if math.Abs(r.Probabilities[i]-want) > 1e-12 {
			t.Fatal(r.Probabilities)
		}
	}
	if math.Abs(r.Expectations["energy"]) > 1e-12 {
		t.Fatal(r.Expectations)
	}
}
