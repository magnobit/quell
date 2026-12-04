package qec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/magnobit/quell/assurance"
	"math"
	"math/bits"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

func referenceSyndrome(c Code, x, z uint32) string {
	b := make([]byte, len(c.Checks))
	for i, s := range c.Checks {
		v := byte('0')
		for q, a := range s.Pauli {
			if (a == 'Z' && x&(1<<q) != 0) || (a == 'X' && z&(1<<q) != 0) {
				v ^= 1
			}
		}
		b[i] = v
	}
	return string(b)
}
func decoderFixture(c Code, name string, observations []string, final string) DecodeInput {
	in := DecodeInput{Schema: "quell-qec-decoder-input-v1", Code: c.Family, Parameter: c.Parameter, Decoder: name, Noise: Noise{X: .05, Measurement: .05}, FinalSyndrome: &final}
	last := strings.Repeat("0", len(c.Checks))
	for i, s := range observations {
		events := []byte(s)
		for j := range events {
			events[j] = '0' + (last[j] ^ s[j])
		}
		in.Rounds = append(in.Rounds, VisibleRound{i + 1, s, string(events)})
		last = s
	}
	return in
}
func TestRepetitionAllPatternsAgainstIndependentMajority(t *testing.T) {
	count := 0
	for _, n := range []int{3, 5} {
		c, e := NewCode(context.Background(), "repetition", n)
		if e != nil {
			t.Fatal(e)
		}
		for _, name := range []string{"repetition-reference-v1", "repetition-mwpm-v1"} {
			for mask := 0; mask < 1<<n; mask++ {
				observed := referenceSyndrome(c, uint32(mask), 0)
				in := decoderFixture(c, name, []string{observed}, observed)
				in.Noise.Measurement = 0
				decoded, e := Decode(context.Background(), in)
				if e != nil || decoded.Status != assurance.Tested {
					t.Fatal(decoded, e)
				}
				out, e := EvaluateCorrection(c, Frame{maskString(uint32(mask), n), strings.Repeat("0", n)}, *decoded)
				if e != nil {
					t.Fatal(e)
				}
				wantFailure := bits.OnesCount(uint(mask)) > n/2
				if (out.Status == "logical_failure") != wantFailure || out.LogicalX == nil || *out.LogicalX != wantFailure || out.LogicalZ == nil || *out.LogicalZ {
					t.Fatalf("n%d mask%d %s: %+v", n, mask, name, out)
				}
				count++
			}
		}
	}
	t.Logf("%d exhaustive repetition pattern/decoder cases, all match independent majority outcome", count)
}
func TestRepetitionNoisyHistoriesAgainstExhaustivePathReference(t *testing.T) {
	c, _ := NewCode(context.Background(), "repetition", 3)
	count := 0
	for a := 0; a < 4; a++ {
		for b := 0; b < 4; b++ {
			for finalBits := 0; finalBits < 4; finalBits++ {
				observations := []string{maskString(uint32(a), 2), maskString(uint32(b), 2)}
				final := maskString(uint32(finalBits), 2)
				in := decoderFixture(c, "repetition-reference-v1", observations, final)
				in.Noise.X = .1
				in.Noise.Measurement = .15
				o, _ := decoderOptions(nil)
				px, _, pm, _ := priors(in.Noise, o)
				wd, _ := edgeWeight(px)
				wm, _ := edgeWeight(pm)
				best := unreachable
				for first := 0; first < 8; first++ {
					for second := 0; second < 8; second++ {
						if referenceSyndrome(c, uint32(second), 0) != final {
							continue
						}
						cost := wd * int64(bits.OnesCount(uint(first))+bits.OnesCount(uint(first^second)))
						for time, state := range []int{first, second} {
							syndrome := referenceSyndrome(c, uint32(state), 0)
							for j := range syndrome {
								if syndrome[j] != observations[time][j] {
									cost += wm
								}
							}
						}
						if cost < best {
							best = cost
						}
					}
				}
				for _, name := range []string{"repetition-reference-v1", "repetition-mwpm-v1"} {
					in.Decoder = name
					decoded, e := Decode(context.Background(), in)
					if e != nil || decoded.Status != assurance.Tested || decoded.Sectors[0].Weight != best {
						t.Fatalf("%v/%s %s: want %d got %+v err %v", observations, final, name, best, decoded, e)
					}
					count++
				}
			}
		}
	}
	t.Logf("%d noisy-history decoder cases match exhaustive 64-path references", count)
}
func TestMatchingAgainstIndependentEdgeSubsetEnumeration(t *testing.T) {
	g := DetectionGraph{Sector: "X", Schema: "test", Boundary: 4, Nodes: make([]DetectionNode, 5)}
	for _, edge := range []struct {
		a, b int
		w    int64
	}{{0, 1, 3}, {0, 4, 2}, {1, 4, 4}, {0, 2, 1}, {1, 3, 1}, {2, 3, 3}, {2, 4, 2}, {3, 4, 4}} {
		g.Edges = append(g.Edges, DetectionEdge{ID: len(g.Edges), A: edge.a, B: edge.b, Weight: edge.w, Qubit: 0, Kind: "data"})
	}
	for desired := 0; desired < 16; desired++ {
		best := unreachable
		for selected := 0; selected < 1<<len(g.Edges); selected++ {
			var degrees uint32
			var cost int64
			for i, edge := range g.Edges {
				if selected&(1<<i) != 0 {
					degrees ^= 1 << edge.A
					degrees ^= 1 << edge.B
					cost += edge.Weight
				}
			}
			if int(degrees&15) == desired && cost < best {
				best = cost
			}
		}
		var defects []int
		for i := 0; i < 4; i++ {
			if desired&(1<<i) != 0 {
				defects = append(defects, i)
			}
		}
		r, _, e := solveGraph(context.Background(), g, defects, 16)
		if e != nil || r.Weight != best {
			t.Fatal(desired, r.Weight, best, e)
		}
	}
}
func TestSurfaceEverySingleDataAndMeasurementFault(t *testing.T) {
	dataCases, measurementCases := 0, 0
	for _, distance := range []int{3, 5} {
		c, e := NewCode(context.Background(), "rotated-surface", distance)
		if e != nil {
			t.Fatal(e)
		}
		for at := 1; at <= 3; at++ {
			for q := 0; q < c.N; q++ {
				for _, axis := range []byte{'X', 'Y', 'Z'} {
					var x, z uint32
					switch axis {
					case 'X':
						x = 1 << q
					case 'Y':
						x = 1 << q
						z = 1 << q
					case 'Z':
						z = 1 << q
					}
					truth := referenceSyndrome(c, x, z)
					observed := []string{}
					for time := 1; time <= 3; time++ {
						s := strings.Repeat("0", len(c.Checks))
						if time >= at {
							s = truth
						}
						observed = append(observed, s)
					}
					in := decoderFixture(c, "surface-mwpm-v1", observed, truth)
					in.Noise = Noise{X: .01, Y: .01, Z: .01, Measurement: .01}
					decoded, e := Decode(context.Background(), in)
					if e != nil || decoded.Status != assurance.Tested {
						t.Fatal(decoded, e)
					}
					out, e := EvaluateCorrection(c, Frame{maskString(x, c.N), maskString(z, c.N)}, *decoded)
					if e != nil || out.Status != "success" || !allZero(out.ResidualSyndrome) {
						t.Fatalf("d%d %c%d t%d: %+v %v", distance, axis, q, at, out, e)
					}
					// Independently execute actual Clifford encoding, error and correction,
					// then test a logical observable on both logical basis preparations.
					for _, initial := range []string{"zero", "plus"} {
						p, e := Build(context.Background(), Config{Code: "rotated-surface", Parameter: distance, Initial: initial, Seed: 42})
						if e != nil {
							t.Fatal(e)
						}
						tableau, e := encodedTableau(context.Background(), *p)
						if e != nil {
							t.Fatal(e)
						}
						switch axis {
						case 'X':
							tableau.X(q)
						case 'Y':
							tableau.Y(q)
						case 'Z':
							tableau.Z(q)
						}
						cx, cz, _ := frameMasks(decoded.Correction, c.N)
						for bit := 0; bit < c.N; bit++ {
							if cx&(1<<bit) != 0 {
								tableau.X(bit)
							}
							if cz&(1<<bit) != 0 {
								tableau.Z(bit)
							}
						}
						logical := c.LogicalZ
						if initial == "plus" {
							logical = c.LogicalX
						}
						if parityMeasurement(tableau, logical, c.N, rand.New(rand.NewSource(42))) != 0 {
							t.Fatal("actual corrected encoded state fails logical observable", distance, q, axis, initial)
						}
					}
					dataCases++
				}
			}
		}
		for at := 1; at <= 3; at++ {
			for check := range c.Checks {
				observed := []string{strings.Repeat("0", len(c.Checks)), strings.Repeat("0", len(c.Checks)), strings.Repeat("0", len(c.Checks))}
				b := []byte(observed[at-1])
				b[check] = '1'
				observed[at-1] = string(b)
				in := decoderFixture(c, "surface-mwpm-v1", observed, strings.Repeat("0", len(c.Checks)))
				in.Noise = Noise{X: .01, Z: .01, Measurement: .01}
				decoded, e := Decode(context.Background(), in)
				if e != nil || decoded.Status != assurance.Tested {
					t.Fatal(decoded, e)
				}
				out, e := EvaluateCorrection(c, Frame{strings.Repeat("0", c.N), strings.Repeat("0", c.N)}, *decoded)
				if e != nil || out.Status != "success" {
					t.Fatal(distance, at, check, out, e)
				}
				measurementCases++
			}
		}
	}
	t.Logf("surface single faults: %d data/time/Pauli cases, %d measurement/time cases; 2 actual logical-state checks per data case", dataCases, measurementCases)
}
func TestDecoderCannotSeeHiddenFramesAndDeterministicTies(t *testing.T) {
	p, e := Build(context.Background(), Config{Code: "repetition", Parameter: 3, Rounds: 3, Shots: 1, Seed: 42, Decoder: "repetition-reference-v1", Noise: Noise{X: .05, Measurement: .05}})
	if e != nil {
		t.Fatal(e)
	}
	r, e := Run(context.Background(), *p)
	if e != nil {
		t.Fatal(e)
	}
	shot := r.Shots[0]
	before := visibleInput(*p, shot)
	for i := range shot.Rounds {
		shot.Rounds[i].ErrorX = "111"
		shot.Rounds[i].ErrorZ = "111"
		shot.Rounds[i].TrueSyndrome = "11"
	}
	after := visibleInput(*p, shot)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("hidden error leaked into decoder input")
	}
	a, e := Decode(context.Background(), before)
	if e != nil {
		t.Fatal(e)
	}
	b, e := Decode(context.Background(), after)
	if e != nil || a.HistoryHash != b.HistoryHash || a.Correction != b.Correction {
		t.Fatal(a, b, e)
	}
	g := DetectionGraph{Sector: "X", Boundary: 2, Nodes: make([]DetectionNode, 3), Edges: []DetectionEdge{{0, 0, 2, 1, 0, "data"}, {1, 1, 2, 1, 1, "data"}, {2, 0, 1, 2, 2, "data"}}}
	first, mask, e := solveGraph(context.Background(), g, []int{0, 1}, 16)
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 5; i++ {
		next, m, e := solveGraph(context.Background(), g, []int{0, 1}, 16)
		if e != nil || m != mask || !reflect.DeepEqual(first, next) {
			t.Fatal("matching tie is nondeterministic")
		}
	}
}
func TestDecoderBoundariesRejectionsAndCancellation(t *testing.T) {
	c, _ := NewCode(context.Background(), "rotated-surface", 3)
	zero := strings.Repeat("0", len(c.Checks))
	base := decoderFixture(c, "surface-mwpm-v1", []string{zero}, zero)
	for _, kind := range []string{"wrong-code", "missing-final", "events", "time", "open-boundary", "correlated", "prior", "too-many-rounds"} {
		in := base
		in.Rounds = append([]VisibleRound(nil), base.Rounds...)
		switch kind {
		case "wrong-code":
			in.Decoder = "repetition-reference-v1"
		case "missing-final":
			in.FinalSyndrome = nil
		case "events":
			in.Rounds[0].Events = "bad"
		case "time":
			in.Rounds[0].Time = 2
		case "open-boundary":
			in.Options.Boundary = "open"
		case "correlated":
			in.Noise.Model = "correlated"
		case "prior":
			in.Noise.X = .5
		case "too-many-rounds":
			in.Rounds = make([]VisibleRound, 33)
		}
		if _, e := Decode(context.Background(), in); e == nil {
			t.Fatal("unsupported decoder input accepted", kind)
		}
	}
	g, e := BuildDetectionGraph(context.Background(), c, base.Noise, DecoderOptions{}, 3, "X")
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = solveGraph(context.Background(), g, []int{0, 1}, 1); e == nil {
		t.Fatal("defect bound ignored")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r, e := Decode(ctx, base); r != nil || !errors.Is(e, context.Canceled) {
		t.Fatal(r, e)
	}
	poll := &pollContext{Context: context.Background(), stop: 3}
	if _, _, e = solveGraph(poll, g, []int{0, 1}, 16); !errors.Is(e, context.Canceled) {
		t.Fatal("matching cancellation lost cause", e)
	}
}
func TestCorrectionClassificationAndConfidenceUnknowns(t *testing.T) {
	c, _ := NewCode(context.Background(), "repetition", 3)
	zero := Frame{"000", "000"}
	decoded := DecodeResult{Status: assurance.Tested, Correction: zero}
	decoded.CodeHash, _ = hash(c)
	out, e := EvaluateCorrection(c, Frame{"111", "000"}, decoded)
	if e != nil || out.Status != "logical_failure" || !*out.LogicalX || *out.LogicalZ {
		t.Fatal(out, e)
	}
	out, e = EvaluateCorrection(c, Frame{"010", "000"}, decoded)
	if e != nil || out.Status != "detected_failure" || out.LogicalX != nil {
		t.Fatal(out, e)
	}
	estimate, e := EstimateBinomial(0, 0, 100)
	if e != nil || estimate.Upper <= 0 || estimate.Rate == nil || *estimate.Rate != 0 {
		t.Fatal(estimate, e)
	}
	unknown, e := EstimateBinomial(2, 3, 10)
	if e != nil || unknown.Rate != nil || unknown.RateLower != .2 || unknown.RateUpper != .5 || unknown.Lower > unknown.RateLower || unknown.Upper < unknown.RateUpper {
		t.Fatal(unknown, e)
	}
	if math.Abs(estimate.Upper-0.03699349820698568) > 1e-12 {
		t.Fatal("Wilson analytic boundary wrong", estimate)
	}
}
func TestDecodedReplayAndComparison(t *testing.T) {
	cfg := Config{Code: "repetition", Parameter: 5, Decoder: "repetition-reference-v1", Rounds: 4, Shots: 8, Seed: 11, Noise: Noise{X: .08, Measurement: .04}}
	p, e := Build(context.Background(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	lock, e := Lock(context.Background(), *p)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(lock)
	var restored Experiment
	if e = json.Unmarshal(raw, &restored); e != nil {
		t.Fatal(e)
	}
	replay, e := Replay(context.Background(), restored)
	if e != nil || replay.OutputHash != lock.Result.OutputHash {
		t.Fatal(e)
	}
	restored.Result.Statistics.Successes++
	restored.Checksum = ""
	restored.Checksum, _ = hash(restored)
	if _, e = Replay(context.Background(), restored); e == nil {
		t.Fatal("rehashed statistics tamper accepted")
	}
	comparison, e := CompareDecoders(context.Background(), cfg, []string{"repetition-reference-v1", "repetition-mwpm-v1"})
	if e != nil || len(comparison.Results) != 2 || comparison.SharedVisibleHistoryHash == "" {
		t.Fatal(comparison, e)
	}
	t.Logf("comparison truth-evaluated failures: reference %d, MWPM %d", comparison.Results[0].Statistics.LogicalFailures, comparison.Results[1].Statistics.LogicalFailures)
}
func ExampleDecode() {
	fmt.Println("quell qec run examples/qec/repetition-decoded.json")
	// Output: quell qec run examples/qec/repetition-decoded.json
}
