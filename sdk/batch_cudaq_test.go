package sdk_test

import (
	"context"
	"math"
	"os/exec"
	"testing"

	"github.com/magnobit/quell/sdk"
)

// CUDA-Q batches must agree with Quell's own exact engine. Runs on CUDA-Q's
// qpp-cpu target when the cudaq Python module is installed; the GPU targets
// run the same kernel and are exercised only on a machine with a GPU.
func TestObserveBatchCUDAQMatchesNative(t *testing.T) {
	if exec.Command("python3", "-c", "import cudaq").Run() != nil {
		t.Skip("cudaq Python module not installed")
	}
	ctx := context.Background()
	src := `PARAM a
PARAM b
H 0
RY a 0
RX 2*b+0.3 1
CNOT 0 1
S 2
T 1
SDG 0
CZ 1 2
SWAP 0 2
P a 2
U b 0.4 a 1
ISWAP 0 1
CRZ 0.7 1 2
CCX 0 1 2
MEASURE ALL
OBSERVABLE z0 = Z(0)
OBSERVABLE mix = 0.5 * X(0) Z(1) + 0.25 * Y(1) Y(2) - Z(2) + 0.1 * I(0)
`
	p, err := sdk.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	var batch []map[string]float64
	for i := 0; i < 5; i++ {
		batch = append(batch, map[string]float64{"a": 0.37 * float64(i+1), "b": -0.21 * float64(i)})
	}
	obs := []string{"z0", "mix"}
	native, err := p.ObserveBatch(ctx, obs, batch, sdk.BatchOptions{Gradient: true})
	if err != nil {
		t.Fatal(err)
	}
	cq, err := p.ObserveBatch(ctx, obs, batch, sdk.BatchOptions{Gradient: true, Engine: "cudaq:qpp-cpu"})
	if err != nil {
		t.Fatal(err)
	}
	if cq.CUDAQ == nil || cq.CUDAQ.Target != "qpp-cpu" {
		t.Fatalf("target not reported: %+v", cq.CUDAQ)
	}
	for i := range batch {
		for k := range obs {
			if d := math.Abs(cq.Values[i][k] - native.Values[i][k]); d > 1e-6 {
				t.Fatalf("entry %d %s: cudaq %v native %v", i, obs[k], cq.Values[i][k], native.Values[i][k])
			}
			for prm, want := range native.Gradients[i][k] {
				if d := math.Abs(cq.Gradients[i][k][prm] - want); d > 1e-6 {
					t.Fatalf("entry %d d%s/d%s: cudaq %v native %v", i, obs[k], prm, cq.Gradients[i][k][prm], want)
				}
			}
		}
	}
	if _, err := p.ObserveBatch(ctx, obs, batch[:1], sdk.BatchOptions{Engine: "cudaq:nvidia"}); err == nil {
		t.Log("an NVIDIA GPU is present")
	} else {
		t.Logf("nvidia target without GPU: %v", err)
	}
}
