package simulate

import (
	"context"
	"errors"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"math"
	"math/cmplx"
	"math/rand"
	"reflect"
	"testing"
	"time"
)

func TestRH1ExportedResetNormalization(t *testing.T) {
	for _, phase := range []bool{false, true} {
		sv := New(3)
		sv.H(0)
		if phase {
			sv.Z(0)
		}
		sv.Reset(0)
		norm := 0.0
		for _, p := range sv.Probs() {
			norm += p
		}
		if math.Abs(norm-1) > 1e-12 || math.Abs(sv.Probs()[0]-1) > 1e-12 {
			t.Fatalf("phase=%v: invalid reset probabilities %v", phase, sv.Probs())
		}
	}
}

// Both Kraus branches are exercised deterministically, then combined with
// independently computed Born weights, not a Monte Carlo tolerance.
type resetSource int64

func (s resetSource) Int63() int64 { return int64(s) }
func (s resetSource) Seed(int64)   {}

func TestRH1ResetKrausChannel(t *testing.T) {
	for n := 1; n <= 4; n++ {
		for q := 0; q < n; q++ {
			sv := New(n)
			rng := rand.New(rand.NewSource(int64(19 + n)))
			norm := 0.0
			for i := range sv.amp {
				sv.amp[i] = complex(rng.Float64()-.5, rng.Float64()-.5)
				norm += cmplx.Abs(sv.amp[i]) * cmplx.Abs(sv.amp[i])
			}
			for i := range sv.amp {
				sv.amp[i] /= complex(math.Sqrt(norm), 0)
			}
			input := sv.Amplitudes()
			dim := len(input)
			want := make([]complex128, dim*dim)
			got := make([]complex128, dim*dim)
			mask := 1 << q
			for i := 0; i < dim; i++ {
				for j := 0; j < dim; j++ {
					if i&mask == 0 && j&mask == 0 {
						want[i*dim+j] = input[i]*cmplx.Conj(input[j]) + input[i|mask]*cmplx.Conj(input[j|mask])
					}
				}
			}
			for branch := 0; branch < 2; branch++ {
				weight := 0.0
				for i, a := range input {
					if (i>>q)&1 == branch {
						weight += cmplx.Abs(a) * cmplx.Abs(a)
					}
				}
				copy(sv.amp, input)
				// Fixtures have both non-negligible branches. Low draw selects one;
				// a draw near one selects zero without Float64's rounded-one retry.
				draw := resetSource(0)
				if branch == 0 {
					draw = resetSource(math.MaxInt64 - 2048)
				}
				if err := sv.ResetWithRNG(q, rand.New(draw)); err != nil {
					t.Fatal(err)
				}
				trace := 0.0
				for i, a := range sv.amp {
					trace += cmplx.Abs(a) * cmplx.Abs(a)
					if i&mask != 0 && cmplx.Abs(a) > 1e-14 {
						t.Fatal("reset target not zero")
					}
					for j, b := range sv.amp {
						got[i*dim+j] += complex(weight, 0) * a * cmplx.Conj(b)
					}
				}
				if math.Abs(trace-1) > 1e-12 {
					t.Fatalf("branch norm %g", trace)
				}
			}
			for i := range want {
				if cmplx.Abs(got[i]-want[i]) > 1e-12 {
					t.Fatalf("n=%d q=%d channel element %d: %v != %v", n, q, i, got[i], want[i])
				}
			}
		}
	}
}

func TestRH1ResetValidationCancellationAndReplay(t *testing.T) {
	sv := New(2)
	sv.H(0)
	before := sv.Amplitudes()
	for _, q := range []int{-1, 2} {
		if sv.ResetWithRNG(q, rand.New(rand.NewSource(1))) == nil {
			t.Fatal("invalid operand accepted")
		}
	}
	if sv.ResetWithRNG(0, nil) == nil || !reflect.DeepEqual(before, sv.Amplitudes()) {
		t.Fatal("invalid reset mutated state")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sv.ctx = ctx
	if err := sv.ResetWithRNG(0, rand.New(rand.NewSource(1))); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, sv.Amplitudes()) {
		t.Fatal("pre-canceled reset mutated state")
	}
	for _, seed := range []int64{1, 42} {
		a, b := New(3), New(3)
		a.H(1)
		b.H(1)
		a.CNOT(1, 2)
		b.CNOT(1, 2)
		if a.ResetWithRNG(1, rand.New(rand.NewSource(seed))) != nil || b.ResetWithRNG(1, rand.New(rand.NewSource(seed))) != nil || !reflect.DeepEqual(a.amp, b.amp) {
			t.Fatal("seeded replay differs")
		}
	}
}

func TestRH1ResetReadoutAndRepeatedReset(t *testing.T) {
	c, err := parser.Parse("X 0\nMEASURE 0 -> c[0]\nRESET 0\nRESET 0\nH 1\n")
	if err != nil {
		t.Fatal(err)
	}
	r, err := RunProgramOpts(ir.Lower(c), Options{Shots: 1024, Seed: 42, CaptureClassical: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.ClassicalCounts["01"] != 1024 || r.Counts["00"]+r.Counts["10"] != 1024 {
		t.Fatalf("classical reset side effect: %+v", r)
	}
}

func TestRH1ExactResetRejectedBeforeMutation(t *testing.T) {
	for _, ops := range [][]ir.Op{
		{{Kind: ir.OpH, Qubits: []int{0}}, {Kind: ir.OpPAR, Then: []ir.Op{{Kind: ir.OpRESET, Qubits: []int{0}}}}},
		{{Kind: ir.OpMEASURE}, {Kind: ir.OpRESET, Qubits: []int{0}}},
	} {
		sv := New(1)
		before := sv.Amplitudes()
		if sv.ApplyUnitaryPrefix(&ir.Program{NumQubits: 1, Ops: ops}) == nil || !reflect.DeepEqual(before, sv.amp) {
			t.Fatal("nonunitary input accepted or mutated exact state")
		}
	}
}

func TestRH1EntangledResetControlFlow(t *testing.T) {
	for _, body := range []string{
		"RESET 0", "IF c[0]==0 RESET 0", "PAR { RESET 0 }", "IF c[0]==0 {\nIF c[1]==0 RESET 0\n}",
		"WHILE c[0]==0 MAX 2 {\nRESET 0\n}",
		"SWITCH c[0] {\nCASE 0: RESET 0\nDEFAULT: X 0\n}",
	} {
		t.Run(body, func(t *testing.T) {
			src := "H 0\nCNOT 0 1\n" + body + "\nH 1\nMEASURE\n"
			c, err := parser.Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			r, err := RunProgramOpts(ir.Lower(c), Options{Shots: 4096, Seed: 42})
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Counts) != 2 || r.Counts["00"]+r.Counts["10"] != 4096 || math.Abs(float64(r.Counts["00"])/4096-.5) > .04 {
				t.Fatalf("not the reset channel: %v", r.Counts)
			}
		})
	}
}

func TestRH1ExactNestedResetRejected(t *testing.T) {
	p, err := Prepare("observable energy = Z(1)\nH 0\nCNOT 0 1\nPAR { RESET 0 }\nH 1\n")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := p.Evaluate(context.Background(), nil, []string{"energy"}, 0); err == nil {
		t.Fatalf("nonunitary exact path succeeded: %v", out)
	}
}

func TestRH1ResetMidKernelAndDeadlineCancellation(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &cancelAtAmplitudeCheckpoint{Context: parent, cancel: cancel, left: 20}
	sv := New(16)
	sv.H(0)
	sv.ctx = ctx
	if err := sv.ResetWithRNG(0, rand.New(rand.NewSource(42))); !errors.Is(err, context.Canceled) {
		t.Fatalf("mid-reset cancellation: %v", err)
	}
	deadline, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	r, err := RunProgramContext(deadline, &ir.Program{NumQubits: 2, Ops: []ir.Op{{Kind: ir.OpRESET, Qubits: []int{0}}}}, Options{Shots: 4, Seed: 42})
	if r != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline published result: %v %v", r, err)
	}
}
