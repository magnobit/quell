package cudaq

import (
	"context"
	"os"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
)

func TestGPUResultContract(t *testing.T) {
	for _, target := range []string{"nvidia", "qpp-cpu"} {
		err := validateGPUResult(GPUResult{Target: target, Version: "test", Counts: map[string]int{"01": 8}}, 2, 8)
		if (err == nil) != (target == "nvidia") {
			t.Fatalf("target %s: %v", target, err)
		}
	}
	if err := validateGPUResult(GPUResult{Target: "nvidia", Version: "test", Counts: map[string]int{"01": 7}}, 2, 8); err == nil {
		t.Fatal("accepted incomplete counts")
	}
}

func TestNVIDIAGPUAcceptance(t *testing.T) {
	if os.Getenv("QUELL_TEST_NVIDIA_GPU") != "1" {
		t.Skip("set QUELL_TEST_NVIDIA_GPU=1 on a CUDA-Q NVIDIA runner")
	}
	for _, job := range []struct {
		src   string
		valid func(map[string]int) bool
	}{
		{"H 0\nCNOT 0 1\n", func(c map[string]int) bool { return c["00"] > 0 && c["11"] > 0 && c["00"]+c["11"] == 128 }},
		{"H 0\nCNOT 0 1\nCNOT 0 2\nCNOT 0 3\n", func(c map[string]int) bool { return c["0000"] > 0 && c["1111"] > 0 && c["0000"]+c["1111"] == 128 }},
		{"RY 3.141592653589793 0\n", func(c map[string]int) bool { return c["1"] == 128 }},
		{"X 0\nCNOT 0 1\nX 1\n", func(c map[string]int) bool { return c["01"] == 128 }},
	} {
		c, err := parser.Parse(job.src)
		if err != nil {
			t.Fatal(err)
		}
		r, err := RunGPU(context.Background(), ir.Lower(c), 128, 17)
		if err != nil {
			t.Fatal(err)
		}
		if !job.valid(r.Counts) {
			t.Fatalf("unexpected counts: %+v", r)
		}
	}
}
