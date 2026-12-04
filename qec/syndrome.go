package qec

import (
	"context"
	"fmt"
	"math/rand"
	"runtime"
	"time"

	"github.com/magnobit/quell/assurance"
)

type Round struct {
	Time            int    `json:"time"`
	TrueSyndrome    string `json:"true_syndrome"`
	Observed        string `json:"observed"`
	DetectionEvents string `json:"detection_events"`
	ErrorX          string `json:"error_x"`
	ErrorZ          string `json:"error_z"`
}
type Residual struct {
	InCodeSpace  bool   `json:"in_codespace"`
	AntiLogicalX *bool  `json:"anticommutes_logical_x,omitempty"`
	AntiLogicalZ *bool  `json:"anticommutes_logical_z,omitempty"`
	Meaning      string `json:"meaning"`
}
type Shot struct {
	FinalSyndrome *string            `json:"perfect_final_syndrome,omitempty"`
	Decoded       *DecodeResult      `json:"decoded,omitempty"`
	Correction    *CorrectionOutcome `json:"correction,omitempty"`
	Index         int                `json:"index"`
	Rounds        []Round            `json:"rounds"`
	Residual      Residual           `json:"residual"`
}
type Result struct {
	Statistics            *CorrectionStatistics       `json:"statistics,omitempty"`
	DecoderMetrics        *DecoderMetrics             `json:"decoder_metrics,omitempty"`
	Identity              assurance.ExecutionIdentity `json:"identity"`
	Schema                string                      `json:"schema"`
	PlanHash              string                      `json:"plan_hash"`
	Status                assurance.Status            `json:"status"`
	Seed                  int64                       `json:"seed"`
	RNG                   string                      `json:"rng"`
	Runtime               string                      `json:"runtime"`
	Engine                string                      `json:"engine"`
	Assumptions           []string                    `json:"assumptions"`
	Shots                 []Shot                      `json:"shots"`
	OutputHash            string                      `json:"output_hash"`
	ElapsedNS             int64                       `json:"elapsed_ns"`
	ProcessAllocatedBytes uint64                      `json:"process_total_alloc_delta_bytes"`
	Resources             Resources                   `json:"resources"`
}

func maskString(mask uint32, n int) string {
	b := make([]byte, n)
	for q := range b {
		b[q] = '0' + byte(mask>>q&1)
	}
	return string(b)
}
func syndrome(c Code, x, z uint32) string {
	b := make([]byte, len(c.Checks))
	for i, s := range c.Checks {
		a, d, _ := pauli(s.Pauli, c.N)
		b[i] = '0' + byte(parity(x&d^z&a))
	}
	return string(b)
}
func inject(x, z *uint32, q int, p byte) {
	switch p {
	case 'X':
		*x ^= 1 << q
	case 'Y':
		*x ^= 1 << q
		*z ^= 1 << q
	case 'Z':
		*z ^= 1 << q
	}
}
func resultHash(r Result) (string, error) {
	shots := append([]Shot(nil), r.Shots...)
	for i := range shots {
		if shots[i].Decoded != nil {
			decoded := *shots[i].Decoded
			decoded.ElapsedNS = 0
			decoded.ProcessAllocatedBytes = 0
			shots[i].Decoded = &decoded
		}
	}
	return hash(struct {
		Statistics           *CorrectionStatistics
		Identity             assurance.ExecutionIdentity
		Schema, PlanHash     string
		Seed                 int64
		RNG, Runtime, Engine string
		Assumptions          []string
		Shots                []Shot
	}{r.Statistics, r.Identity, r.Schema, r.PlanHash, r.Seed, r.RNG, r.Runtime, r.Engine, r.Assumptions, shots})
}
func Run(ctx context.Context, p Plan) (*Result, error) {
	if e := ValidatePlan(ctx, p); e != nil {
		return nil, e
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	identity, identityErr := assurance.CurrentExecutionIdentity()
	if identityErr != nil {
		return nil, identityErr
	}
	started := time.Now()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	r := &Result{Schema: "quell-syndrome-run-v1", PlanHash: p.Hash, Status: assurance.Tested, Seed: p.Config.Seed, RNG: "Go math/rand.NewSource sequential shot/round/data/check order", Runtime: runtime.Version(), Engine: "qec-pauli-frame-v1", Resources: p.Resources, Assumptions: []string{"IID mutually exclusive data X/Y/Z error per qubit before each ideal round; Pauli frames persist between rounds", "independent classical measurement bit flips; explicit injections XOR with sampled errors", "time zero is known +1 syndrome; events compare consecutive observed rounds; no synthetic final perfect boundary", "ideal encoding and ideal commuting parity measurements; not circuit-level noise, hook-safe extraction or hardware calibration", "no decoder, correction, logical-state fidelity or statistical logical-error-rate estimate; residual commutation is algebra only"}}
	r.Identity = identity
	if p.Config.Decoder != "none" {
		r.Assumptions[2] = "known +1 initial syndrome plus an extra perfect final syndrome measurement, with no intervening data faults"
		r.Assumptions[4] = "actual bounded decoder and Pauli correction run; residual logical classes use separate post-run ground-truth evaluation; no circuit-level/hardware claim"
		r.DecoderMetrics = &DecoderMetrics{Scope: "sum of decoder wallclock/process TotalAlloc deltas, not exclusive peak RSS; excludes post-run evaluation"}
	}
	rng := rand.New(rand.NewSource(p.Config.Seed))
	cfg := p.Config
	for shot := 0; shot < cfg.Shots; shot++ {
		history := Shot{Index: shot}
		var x, z uint32
		previous := make([]byte, len(p.Code.Checks))
		for i := range previous {
			previous[i] = '0'
		}
		for t := 1; t <= cfg.Rounds; t++ {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			for q := 0; q < p.Code.N; q++ {
				u := rng.Float64()
				if u < cfg.Noise.X {
					inject(&x, &z, q, 'X')
				} else if u < cfg.Noise.X+cfg.Noise.Y {
					inject(&x, &z, q, 'Y')
				} else if u < cfg.Noise.X+cfg.Noise.Y+cfg.Noise.Z {
					inject(&x, &z, q, 'Z')
				}
			}
			for _, err := range cfg.Injections {
				if err.Round == t && (err.Shot == -1 || err.Shot == shot) {
					inject(&x, &z, err.Qubit, err.Pauli[0])
				}
			}
			truth := syndrome(p.Code, x, z)
			observed := []byte(truth)
			for i := range observed {
				if rng.Float64() < cfg.Noise.Measurement {
					observed[i] ^= 1
				}
			}
			for _, flip := range cfg.MeasurementFlips {
				if flip.Round == t && (flip.Shot == -1 || flip.Shot == shot) {
					for i, s := range p.Code.Checks {
						if s.ID == flip.Check {
							observed[i] ^= 1
						}
					}
				}
			}
			events := make([]byte, len(observed))
			for i := range events {
				events[i] = '0' + (observed[i] ^ previous[i])
			}
			history.Rounds = append(history.Rounds, Round{t, truth, string(observed), string(events), maskString(x, p.Code.N), maskString(z, p.Code.N)})
			copy(previous, observed)
		}
		lx, lxz, _ := pauli(p.Code.LogicalX, p.Code.N)
		lzx, lz, _ := pauli(p.Code.LogicalZ, p.Code.N)
		space := true
		for _, b := range syndrome(p.Code, x, z) {
			if b != '0' {
				space = false
			}
		}
		history.Residual = Residual{InCodeSpace: space, Meaning: "uncorrected Pauli commutation only; not decoded failure or logical-state fidelity"}
		if space {
			a, b := anticommutes(x, z, lx, lxz), anticommutes(x, z, lzx, lz)
			history.Residual.AntiLogicalX = &a
			history.Residual.AntiLogicalZ = &b
		} else {
			history.Residual.Meaning = "outside codespace: no logical operator class assigned"
		}
		if cfg.Decoder != "none" { // a new observable measurement, not decoder access to stored truth
			terminal := syndrome(p.Code, x, z)
			history.FinalSyndrome = &terminal
		}
		r.Shots = append(r.Shots, history)
	}
	if cfg.Decoder != "none" {
		for i := range r.Shots {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			if e := correctShot(ctx, p, &r.Shots[i], r.DecoderMetrics); e != nil {
				return nil, e
			}
		}
		var e error
		r.Statistics, e = summarizeCorrections(r.Shots)
		if e != nil {
			return nil, e
		}
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	var e error
	r.OutputHash, e = resultHash(*r)
	if e != nil {
		return nil, e
	}
	runtime.ReadMemStats(&after)
	r.ProcessAllocatedBytes = after.TotalAlloc - before.TotalAlloc
	r.ElapsedNS = time.Since(started).Nanoseconds()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return r, nil
}
func VerifyResult(p Plan, r Result) error {
	if r.Schema != "quell-syndrome-run-v1" || r.PlanHash != p.Hash || r.Status != assurance.Tested {
		return fmt.Errorf("incompatible syndrome result")
	}
	h, e := resultHash(r)
	if e != nil || h != r.OutputHash {
		return fmt.Errorf("syndrome output checksum mismatch")
	}
	return nil
}
