// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk_test

import (
	"math/rand"
	"testing"

	"github.com/magnobit/quell/sdk"
)

func TestCodeStructure(t *testing.T) {
	for _, tc := range []struct {
		family       string
		size, n, k   int
		xChecks, zCh int
	}{
		{"repetition", 5, 5, 1, 0, 4},
		{"steane", 0, 7, 1, 3, 3},
		{"surface", 3, 9, 1, 4, 4},
		{"surface", 5, 25, 1, 12, 12},
		{"hgp-repetition", 3, 13, 1, 6, 6},
	} {
		c, err := sdk.QECCode(tc.family, tc.size)
		if err != nil {
			t.Fatalf("%s: %v", tc.family, err)
		}
		if c.N != tc.n || c.K != tc.k || len(c.HX) != tc.xChecks || len(c.HZ) != tc.zCh {
			t.Fatalf("%s-%d: n=%d k=%d hx=%d hz=%d", tc.family, tc.size, c.N, c.K, len(c.HX), len(c.HZ))
		}
		// Logical X and Z anticommute pairwise.
		for i := range c.LX {
			var s byte
			for j := range c.LX[i] {
				s ^= c.LX[i][j] & c.LZ[i][j]
			}
			if s != 1 {
				t.Fatalf("%s: logical pair %d commutes", c.Name, i)
			}
		}
	}
	if _, err := sdk.NewCSSCode("bad", sdk.BitMatrix{{1, 0}}, sdk.BitMatrix{{1, 1}}); err == nil {
		t.Fatal("anticommuting checks accepted")
	}
}

// Brute force: the d=3 surface code has no logical X of weight < 3.
func TestSurfaceDistance3(t *testing.T) {
	c, err := sdk.SurfaceCode(3)
	if err != nil {
		t.Fatal(err)
	}
	minW := 99
	for mask := 1; mask < 1<<c.N; mask++ {
		e := make([]byte, c.N)
		w := 0
		for j := range e {
			e[j] = byte(mask >> j & 1)
			w += int(e[j])
		}
		if w >= minW {
			continue
		}
		zero := true
		for _, b := range c.HZ.MulVec(e) {
			if b != 0 {
				zero = false
			}
		}
		if zero && c.LZ.MulVec(e)[0] == 1 {
			minW = w
		}
	}
	if minW != 3 {
		t.Fatalf("distance %d, want 3", minW)
	}
}

func TestBPOSDCorrectsSingleErrors(t *testing.T) {
	for _, name := range []struct {
		family string
		size   int
	}{{"steane", 0}, {"surface", 3}, {"surface", 5}, {"hgp-repetition", 3}} {
		c, _ := sdk.QECCode(name.family, name.size)
		dec, err := sdk.NewBPDecoder(c.HZ, 0.01, true)
		if err != nil {
			t.Fatal(err)
		}
		for j := 0; j < c.N; j++ {
			e := make([]byte, c.N)
			e[j] = 1
			r, err := dec.Decode(c.HZ.MulVec(e))
			if err != nil {
				t.Fatal(err)
			}
			resid := make([]byte, c.N)
			for i := range resid {
				resid[i] = e[i] ^ r.Correction[i]
			}
			for _, b := range c.HZ.MulVec(resid) {
				if b != 0 {
					t.Fatalf("%s: residual has a syndrome", c.Name)
				}
			}
			if c.LZ.MulVec(resid)[0] != 0 {
				t.Fatalf("%s: single X error on qubit %d left a logical error", c.Name, j)
			}
		}
	}
}

func TestOSDAlwaysMatchesSyndrome(t *testing.T) {
	rng := rand.New(rand.NewSource(4))
	h := make(sdk.BitMatrix, 12)
	for i := range h {
		h[i] = make([]byte, 30)
		for k := 0; k < 4; k++ {
			h[i][rng.Intn(30)] = 1
		}
	}
	dec, err := sdk.NewBPDecoder(h, 0.05, true)
	if err != nil {
		t.Fatal(err)
	}
	for trial := 0; trial < 200; trial++ {
		e := make([]byte, 30)
		for j := range e {
			if rng.Float64() < 0.1 {
				e[j] = 1
			}
		}
		s := h.MulVec(e)
		r, err := dec.Decode(s)
		if err != nil {
			t.Fatal(err)
		}
		got := h.MulVec(r.Correction)
		for i := range s {
			if got[i] != s[i] {
				t.Fatalf("trial %d: correction does not match the syndrome", trial)
			}
		}
	}
}

func TestCodeCapacityBelowThreshold(t *testing.T) {
	d3, _ := sdk.SurfaceCode(3)
	d5, _ := sdk.SurfaceCode(5)
	r3, err := sdk.CodeCapacity(ctx, d3, "bit_flip", 0.03, 20000, true, 1)
	if err != nil {
		t.Fatal(err)
	}
	r5, err := sdk.CodeCapacity(ctx, d5, "bit_flip", 0.03, 20000, true, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("p=0.03 bit flip: d=3 %.4f [%.4f, %.4f]; d=5 %.4f [%.4f, %.4f]", r3.LogicalRate, r3.Low, r3.High, r5.LogicalRate, r5.Low, r5.High)
	if r5.High >= r3.Low {
		t.Fatalf("d=5 not better than d=3 below threshold")
	}
	dep, err := sdk.CodeCapacity(ctx, d3, "depolarizing", 0.02, 5000, true, 2)
	if err != nil || dep.LogicalRate <= 0 || dep.LogicalRate > 0.1 {
		t.Fatalf("depolarizing %v %v", dep, err)
	}
}
