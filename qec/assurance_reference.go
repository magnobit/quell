package qec

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/assurance"
	"math"
	"math/bits"
	"strings"
)

type EvidenceCheck struct {
	Category string `json:"category"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	Cases    int    `json:"cases"`
	Detail   string `json:"detail"`
}

// Independent character-level parity reference, deliberately not syndrome(),
// anticommutes(), the decoder trellis or the matching solver.
func auditParity(c Code, x, z uint32) string {
	b := make([]byte, len(c.Checks))
	for i, check := range c.Checks {
		b[i] = '0'
		for q, p := range check.Pauli {
			if (p == 'Z' && x&(1<<q) != 0) || (p == 'X' && z&(1<<q) != 0) {
				b[i] ^= 1
			}
		}
	}
	return string(b)
}
func auditHistory(c Code, name string, obs []string, final string, noise Noise) DecodeInput {
	in := DecodeInput{Schema: "quell-qec-decoder-input-v1", Code: c.Family, Parameter: c.Parameter, Decoder: name, Noise: noise, FinalSyndrome: &final}
	last := strings.Repeat("0", len(c.Checks))
	for i, s := range obs {
		ev := []byte(s)
		for j := range ev {
			ev[j] = '0' + (last[j] ^ s[j])
		}
		in.Rounds = append(in.Rounds, VisibleRound{i + 1, s, string(ev)})
		last = s
	}
	return in
}
func auditOutcome(c Code, x, z uint32, d DecodeResult) (CorrectionOutcome, error) {
	o, e := EvaluateCorrection(c, Frame{maskString(x, c.N), maskString(z, c.N)}, d)
	if e != nil {
		return o, e
	}
	var cx, cz uint32
	for q := 0; q < c.N; q++ {
		if d.Correction.X[q] == '1' {
			cx |= 1 << q
		}
		if d.Correction.Z[q] == '1' {
			cz |= 1 << q
		}
	}
	x ^= cx
	z ^= cz
	syn := auditParity(c, x, z)
	if syn != o.ResidualSyndrome {
		return o, fmt.Errorf("independent residual syndrome mismatch")
	}
	if strings.Contains(syn, "1") {
		if o.Status != "detected_failure" {
			return o, fmt.Errorf("independent failure class mismatch")
		}
		return o, nil
	}
	parity := func(word string) bool {
		v := false
		for q, p := range word {
			if ((p == 'Z' || p == 'Y') && x&(1<<q) != 0) != ((p == 'X' || p == 'Y') && z&(1<<q) != 0) {
				v = !v
			}
		}
		return v
	}
	lx, lz := parity(c.LogicalZ), parity(c.LogicalX)
	if o.LogicalX == nil || o.LogicalZ == nil || *o.LogicalX != lx || *o.LogicalZ != lz || (o.Status == "logical_failure") != (lx || lz) {
		return o, fmt.Errorf("independent logical class mismatch")
	}
	return o, nil
}

// ReferenceAudit runs fixed, eligible exhaustive references. It never estimates
// correctness from empirical syndrome frequency or passes truth into Decode.
func ReferenceAudit(ctx context.Context) ([]EvidenceCheck, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	checks := []EvidenceCheck{}
	count := 0
	for _, n := range []int{3, 5} {
		c, e := NewCode(ctx, "repetition", n)
		if e != nil {
			return nil, e
		}
		for mask := 0; mask < 1<<n; mask++ {
			s := auditParity(c, uint32(mask), 0)
			for _, name := range []string{"repetition-reference-v1", "repetition-mwpm-v1"} {
				d, e := Decode(ctx, auditHistory(c, name, []string{s}, s, Noise{X: .05}))
				if e != nil {
					return nil, e
				}
				if d.Status != assurance.Tested {
					return nil, fmt.Errorf("repetition reference decode not established")
				}
				o, e := auditOutcome(c, uint32(mask), 0, *d)
				if e != nil {
					return nil, e
				}
				if *o.LogicalX != (bits.OnesCount(uint(mask)) > n/2) || *o.LogicalZ {
					return nil, fmt.Errorf("majority-reference mismatch")
				}
				count++
			}
		}
	}
	checks = append(checks, EvidenceCheck{"mathematical-reference", "exhaustive repetition patterns", "TESTED", count, "all X patterns n3/5, both decoders; independent majority and residual Pauli checks"})
	c, _ := NewCode(ctx, "repetition", 3)
	wd := int64(math.Round(1e6 * math.Log(9)))
	wm := int64(math.Round(1e6 * math.Log(.85/.15)))
	count = 0
	for a := 0; a < 4; a++ {
		for b := 0; b < 4; b++ {
			for f := 0; f < 4; f++ {
				obs := []string{maskString(uint32(a), 2), maskString(uint32(b), 2)}
				final := maskString(uint32(f), 2)
				best := int64(1 << 60)
				for first := 0; first < 8; first++ {
					for second := 0; second < 8; second++ {
						if auditParity(c, uint32(second), 0) != final {
							continue
						}
						cost := wd * int64(bits.OnesCount(uint(first))+bits.OnesCount(uint(first^second)))
						for t, state := range []int{first, second} {
							s := auditParity(c, uint32(state), 0)
							for j := range s {
								if s[j] != obs[t][j] {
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
					d, e := Decode(ctx, auditHistory(c, name, obs, final, Noise{X: .1, Measurement: .15}))
					if e != nil {
						return nil, e
					}
					if d.Status != assurance.Tested || d.Sectors[0].Weight != best {
						return nil, fmt.Errorf("exhaustive noisy-history weight mismatch")
					}
					count++
				}
			}
		}
	}
	checks = append(checks, EvidenceCheck{"mathematical-reference", "exhaustive noisy repetition paths", "TESTED", count, "two noisy rounds plus perfect terminal readout; all 64 observation/final histories, independent 64-path enumeration"})
	c, _ = NewCode(ctx, "rotated-surface", 3)
	count = 0
	for _, axis := range []byte{'X', 'Z'} {
		best := map[string]int{}
		for m := 0; m < 512; m++ {
			x, z := uint32(m), uint32(0)
			if axis == 'Z' {
				x, z = 0, uint32(m)
			}
			s := auditParity(c, x, z)
			w := bits.OnesCount(uint(m))
			v, ok := best[s]
			if !ok || w < v {
				best[s] = w
			}
		}
		for m := 0; m < 512; m++ {
			x, z := uint32(m), uint32(0)
			noise := Noise{X: .05}
			if axis == 'Z' {
				x, z = 0, uint32(m)
				noise = Noise{Z: .05}
			}
			s := auditParity(c, x, z)
			d, e := Decode(ctx, auditHistory(c, "surface-mwpm-v1", []string{s}, s, noise))
			if e != nil {
				return nil, e
			}
			var cost int64
			for _, sector := range d.Sectors {
				cost += sector.Weight
			}
			if d.Status != assurance.Tested || cost != int64(best[s])*int64(math.Round(1e6*math.Log(19))) {
				return nil, fmt.Errorf("surface exhaustive data-subset cost mismatch")
			}
			if _, e = auditOutcome(c, x, z, *d); e != nil {
				return nil, e
			}
			count++
		}
	}
	checks = append(checks, EvidenceCheck{"mathematical-reference", "surface d3 exhaustive one-sector patterns", "TESTED", count, "independent enumeration of all 512 data subsets per CSS sector; compares minimum quantized objective, not unique correction or joint Y maximum likelihood"})
	count = 0
	measurement := 0
	for _, distance := range []int{3, 5} {
		c, e := NewCode(ctx, "rotated-surface", distance)
		if e != nil {
			return nil, e
		}
		zero := strings.Repeat("0", len(c.Checks))
		for at := 1; at <= 3; at++ {
			for q := 0; q < c.N; q++ {
				for _, axis := range []byte{'X', 'Y', 'Z'} {
					var x, z uint32
					if axis != 'Z' {
						x = 1 << q
					}
					if axis != 'X' {
						z = 1 << q
					}
					s := auditParity(c, x, z)
					obs := []string{zero, zero, zero}
					for t := at - 1; t < 3; t++ {
						obs[t] = s
					}
					in := auditHistory(c, "surface-mwpm-v1", obs, s, Noise{X: .01, Y: .01, Z: .01, Measurement: .01})
					d, e := Decode(ctx, in)
					if e != nil {
						return nil, e
					}
					if d.Status != assurance.Tested {
						return nil, fmt.Errorf("single fault decode unestablished")
					}
					o, e := auditOutcome(c, x, z, *d)
					if e != nil || o.Status != "success" {
						return nil, fmt.Errorf("surface single-fault reference failed: %v", e)
					}
					again, e := Decode(ctx, in)
					if e != nil {
						return nil, e
					}
					h1, _ := hash(d.Sectors)
					h2, _ := hash(again.Sectors)
					if again.Correction != d.Correction || h1 != h2 {
						return nil, fmt.Errorf("decoder tie/repeat nondeterministic")
					}
					count++
				}
			}
			for check := range c.Checks {
				obs := []string{zero, zero, zero}
				v := []byte(zero)
				v[check] = '1'
				obs[at-1] = string(v)
				d, e := Decode(ctx, auditHistory(c, "surface-mwpm-v1", obs, zero, Noise{X: .01, Z: .01, Measurement: .01}))
				if e != nil {
					return nil, e
				}
				o, e := auditOutcome(c, 0, 0, *d)
				if e != nil || o.Status != "success" {
					return nil, fmt.Errorf("measurement-boundary reference failed: %v", e)
				}
				measurement++
			}
		}
	}
	checks = append(checks, EvidenceCheck{"mathematical-reference", "surface spacetime and deterministic correction", "TESTED", count + measurement, "306 data X/Y/Z faults and 96 measurement faults at all three rounds in d3/5; spatial/initial/closing boundaries and repeated matching identities"})
	// Independent Wilson boundary number and full-denominator unknown behavior.
	ci, e := EstimateBinomial(0, 0, 100)
	if e != nil || math.Abs(ci.Upper-.03699349820698568) > 1e-12 {
		return nil, fmt.Errorf("Wilson reference mismatch")
	}
	unknown, e := EstimateBinomial(2, 3, 10)
	if e != nil || unknown.Rate != nil || unknown.RateLower != .2 || unknown.RateUpper != .5 {
		return nil, fmt.Errorf("unknown-trial reference mismatch")
	}
	checks = append(checks, EvidenceCheck{"statistical-reference", "binomial interval boundaries", "TESTED", 2, "independent Wilson 0/100 upper=.03699349820698568; 2 failures+3 unknown/10 identification [.2,.5], no point estimate"})
	return checks, ctx.Err()
}
