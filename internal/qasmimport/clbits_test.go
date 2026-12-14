package qasmimport_test

import (
	"context"
	"testing"

	"github.com/magnobit/quell/internal/qasmimport"
	"github.com/magnobit/quell/simulate"
)

func classicalCounts(t *testing.T, qasm string) map[string]int {
	t.Helper()
	r, err := qasmimport.Convert(qasm)
	if err != nil || len(r.Warnings) > 0 {
		t.Fatalf("convert: %v %v", err, r.Warnings)
	}
	res, err := simulate.RunContextOpts(context.Background(), r.Quell, simulate.Options{Shots: 16, CaptureClassical: true, Seed: 5})
	if err != nil {
		t.Fatalf("simulate: %v\n%s", err, r.Quell)
	}
	return res.MeasuredCounts()
}

// Bits are numbered across registers in declaration order (a = bits 0..1,
// b = bit 2), and each measurement lands where the source says.
func TestMeasurementDestinationsAcrossRegisters(t *testing.T) {
	got := classicalCounts(t, `OPENQASM 3.0;
include "stdgates.inc";
bit[2] a;
bit[1] b;
qubit[3] q;
x q[0];
b[0] = measure q[0];
a[0] = measure q[2];
a[1] = measure q[1];
`)
	if got["100"] != 16 {
		t.Fatalf("want all 100 (b[0]=1), got %v", got)
	}
	got = classicalCounts(t, `OPENQASM 2.0;
include "qelib1.inc";
qreg q[2];
creg c[2];
x q[1];
measure q[1] -> c[0];
measure q[0] -> c[1];
`)
	if got["01"] != 16 {
		t.Fatalf("want all 01, got %v", got)
	}
}

// An IF on the second register tests its own bit, not bit 0 of the first.
func TestIfOnSecondRegister(t *testing.T) {
	got := classicalCounts(t, `OPENQASM 3.0;
include "stdgates.inc";
bit[1] a;
bit[1] b;
qubit[2] q;
x q[1];
b[0] = measure q[1];
if (b[0] == 1) x q[0];
a[0] = measure q[0];
`)
	if got["11"] != 16 {
		t.Fatalf("want all 11, got %v", got)
	}
}
