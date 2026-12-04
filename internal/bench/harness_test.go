// Copyright 2026 Magnobit, Inc. All rights reserved.

package bench

import (
	"math/rand"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/simulate"
)

func TestLocalBenchMarksOnlyWhatRan(t *testing.T) {
	rep := runSuite(workloads()[:4])
	if rep.Schema != SchemaV2 || rep.CPUs < 1 {
		t.Fatalf("%+v", rep.Schema)
	}
	var quell, qiskit int
	for _, row := range rep.Rows {
		if row.Framework == "quell" && row.Status == "measured" {
			quell++
			if row.Correctness != "pass" || (row.ExecuteMedianMS <= 0 && row.SwapCount == 0) {
				t.Fatalf("%+v", row)
			}
		}
		if row.Framework == "qiskit" && (row.Status == "error" || row.Status == "measured" && row.Correctness != "pass") {
			t.Fatalf("%+v", row)
		}
		if row.Status == "skipped" && row.ExecuteMedianMS != 0 {
			t.Fatalf("skipped row has a time: %+v", row)
		}
		if row.Framework == "qiskit" && row.Status == "measured" {
			qiskit++
		}
	}
	if quell < 4 {
		t.Fatalf("quell rows %d", quell)
	}
	if qiskit == 0 {
		t.Log("qiskit runner did not measure; skipped or unavailable is acceptable")
	}
}

func BenchmarkBellExecute(b *testing.B) {
	circ, err := parser.Parse("H 0\nCNOT 0 1\nMEASURE\n")
	if err != nil {
		b.Fatal(err)
	}
	prog := ir.Lower(circ)
	optimizer.Optimize(prog)
	rng := rand.New(rand.NewSource(1))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sv, err := simulate.EvolveUnitary(prog)
		if err != nil {
			b.Fatal(err)
		}
		sv.Sample(200, rng)
	}
}
