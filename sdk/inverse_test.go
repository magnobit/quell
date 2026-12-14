package sdk_test

import (
	"github.com/magnobit/quell/sdk"
	"math/cmplx"
	"testing"
)

func TestInverseAndExpPauliBuilders(t *testing.T) {
	body := func(b *sdk.Circuit) { b.H(0).CRZ("theta", 0, 1).ExpPauli(0.4, "XY", 0, 1).T(1) }
	c := sdk.NewCircuit(2)
	body(c)
	p, err := c.Inverse(body).Program()
	if err != nil {
		t.Fatal(err)
	}
	amp, err := p.State(ctx, map[string]float64{"theta": 0.7})
	if err != nil {
		t.Fatal(err)
	}
	if cmplx.Abs(amp[0]-1) > 1e-12 {
		t.Fatalf("amp %v", amp[0])
	}
	if _, err := sdk.NewCircuit(2).ExpPauli(1, "XQ", 0, 1).Program(); err == nil {
		t.Fatal("bad word accepted")
	}
}
