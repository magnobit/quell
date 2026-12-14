package sdk_test

import (
	"context"
	"math"
	"testing"

	"github.com/magnobit/quell/sdk"
)

const batchSrc = `PARAM a
PARAM b
RY a 0
RX b 1
CNOT 0 1
OBSERVABLE z0 = Z(0)
OBSERVABLE zz = Z(0) Z(1)
`

func TestObserveBatchMatchesObserveAndGradient(t *testing.T) {
	ctx := context.Background()
	p, err := sdk.Parse(batchSrc)
	if err != nil {
		t.Fatal(err)
	}
	var batch []map[string]float64
	for i := 0; i < 37; i++ {
		batch = append(batch, map[string]float64{"a": 0.1 * float64(i), "b": 0.3 - 0.05*float64(i)})
	}
	obs := []string{"z0", "zz"}
	res, err := p.ObserveBatch(ctx, obs, batch, sdk.BatchOptions{Gradient: true})
	if err != nil {
		t.Fatal(err)
	}
	for i, params := range batch {
		for k, name := range obs {
			v, err := p.Observe(ctx, name, params)
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(v-res.Values[i][k]) > 1e-12 {
				t.Fatalf("entry %d %s: batch %v, observe %v", i, name, res.Values[i][k], v)
			}
			g, err := p.Gradient(ctx, name, params, "")
			if err != nil {
				t.Fatal(err)
			}
			for prm, want := range g {
				if math.Abs(res.Gradients[i][k][prm]-want) > 1e-9 {
					t.Fatalf("entry %d d%s/d%s: %v vs %v", i, name, prm, res.Gradients[i][k][prm], want)
				}
			}
		}
		// <Z0> = cos a analytically.
		if math.Abs(res.Values[i][0]-math.Cos(params["a"])) > 1e-12 {
			t.Fatalf("entry %d: <Z0> %v, want cos a", i, res.Values[i][0])
		}
	}
	if _, err := p.ObserveBatch(ctx, []string{"nope"}, batch[:1], sdk.BatchOptions{}); err == nil {
		t.Fatal("expected unknown-observable error")
	}
}

func TestFidelityKernel(t *testing.T) {
	ctx := context.Background()
	// Angle-encoding feature map: |psi(x)> = RY(x0)|0> (x) RY(x1)|0>, so
	// K(x, y) = cos^2((x0-y0)/2) cos^2((x1-y1)/2).
	p, err := sdk.Parse("PARAM x0\nPARAM x1\nRY x0 0\nRY x1 1\n")
	if err != nil {
		t.Fatal(err)
	}
	xs := []map[string]float64{{"x0": 0, "x1": 0}, {"x0": 1, "x1": 0.5}, {"x0": -2, "x1": 3}}
	ys := []map[string]float64{{"x0": 0.4, "x1": -1}, {"x0": 1, "x1": 0.5}}
	want := func(x, y map[string]float64) float64 {
		c0 := math.Cos((x["x0"] - y["x0"]) / 2)
		c1 := math.Cos((x["x1"] - y["x1"]) / 2)
		return c0 * c0 * c1 * c1
	}
	gram, err := p.Kernel(ctx, xs, nil)
	if err != nil {
		t.Fatal(err)
	}
	cross, err := p.Kernel(ctx, xs, ys)
	if err != nil {
		t.Fatal(err)
	}
	for i := range xs {
		for j := range xs {
			if math.Abs(gram[i][j]-want(xs[i], xs[j])) > 1e-12 {
				t.Fatalf("gram[%d][%d] = %v, want %v", i, j, gram[i][j], want(xs[i], xs[j]))
			}
		}
		for j := range ys {
			if math.Abs(cross[i][j]-want(xs[i], ys[j])) > 1e-12 {
				t.Fatalf("cross[%d][%d] = %v, want %v", i, j, cross[i][j], want(xs[i], ys[j]))
			}
		}
	}
}
