package qec

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/assurance"
	"math"
	"math/bits"
	"runtime"
	"strings"
	"time"
)

const weightScale int64 = 1_000_000
const unreachable int64 = 1 << 60

type DecoderOptions struct {
	Boundary         string   `json:"boundary"`
	YModel           string   `json:"y_model"`
	MaxDefects       int      `json:"max_defects"`
	DataPriorX       *float64 `json:"data_prior_x,omitempty"`
	DataPriorZ       *float64 `json:"data_prior_z,omitempty"`
	MeasurementPrior *float64 `json:"measurement_prior,omitempty"`
}
type VisibleRound struct {
	Time     int    `json:"time"`
	Syndrome string `json:"syndrome"`
	Events   string `json:"events"`
}

// DecodeInput intentionally has no true syndrome, physical error or simulator
// state fields. FinalSyndrome is a separately assumed perfect observable readout.
type DecodeInput struct {
	Schema        string         `json:"schema"`
	Code          string         `json:"code"`
	Parameter     int            `json:"parameter"`
	Decoder       string         `json:"decoder"`
	Options       DecoderOptions `json:"options"`
	Noise         Noise          `json:"noise"`
	Rounds        []VisibleRound `json:"rounds"`
	FinalSyndrome *string        `json:"final_syndrome"`
}
type Frame struct {
	X string `json:"x"`
	Z string `json:"z"`
}
type Match struct {
	First  int   `json:"first"`
	Second int   `json:"second"`
	Edges  []int `json:"edges"`
	Weight int64 `json:"weight"`
}
type SectorResult struct {
	Sector    string  `json:"sector"`
	GraphHash string  `json:"graph_hash"`
	Nodes     int     `json:"nodes"`
	Edges     int     `json:"edges"`
	Defects   []int   `json:"defects"`
	Matches   []Match `json:"matches,omitempty"`
	Weight    int64   `json:"weight"`
	States    []int   `json:"trellis_states,omitempty"`
}
type DecodeResult struct {
	CodeHash                  string           `json:"code_hash"`
	Noise                     Noise            `json:"declared_noise"`
	WeightScale               int64            `json:"weight_scale"`
	Schema                    string           `json:"schema"`
	Decoder                   string           `json:"decoder"`
	Algorithm                 string           `json:"algorithm"`
	HistoryHash               string           `json:"history_hash"`
	GraphVersion              string           `json:"graph_version"`
	Options                   DecoderOptions   `json:"options"`
	Status                    assurance.Status `json:"status"`
	Reason                    string           `json:"reason"`
	Correction                Frame            `json:"correction"`
	PredictedResidualSyndrome string           `json:"predicted_residual_syndrome"`
	Sectors                   []SectorResult   `json:"sectors"`
	Assumptions               []string         `json:"assumptions"`
	ElapsedNS                 int64            `json:"elapsed_ns"`
	ProcessAllocatedBytes     uint64           `json:"process_total_alloc_delta_bytes"`
}

func decoderOptions(options *DecoderOptions) (DecoderOptions, error) {
	o := DecoderOptions{Boundary: "perfect-final-v1", YModel: "independent-css-marginals-v1", MaxDefects: 16}
	if options != nil {
		o = *options
		if o.Boundary == "" {
			o.Boundary = "perfect-final-v1"
		}
		if o.YModel == "" {
			o.YModel = "independent-css-marginals-v1"
		}
		if o.MaxDefects == 0 {
			o.MaxDefects = 16
		}
	}
	if o.Boundary != "perfect-final-v1" || o.YModel != "independent-css-marginals-v1" || o.MaxDefects < 1 || o.MaxDefects > 16 {
		return o, fmt.Errorf("decoder supports known initial and perfect final syndrome boundaries, independent CSS marginals, and 1..16 defects per sector")
	}
	return o, nil
}
func edgeWeight(p float64) (int64, error) {
	if !probability(p) || p >= .5 {
		return 0, fmt.Errorf("decoder priors must satisfy 0 <= p < 0.5")
	}
	if p == 0 {
		return unreachable, nil
	}
	w := int64(math.Round(float64(weightScale) * (math.Log1p(-p) - math.Log(p))))
	if w < 1 {
		return 0, fmt.Errorf("prior is unresolved by the versioned 1e6 log-odds weight quantization")
	}
	return w, nil
}
func priors(noise Noise, o DecoderOptions) (x, z, m float64, e error) {
	if noise.Model != "" && noise.Model != "phenomenological-pauli-v1" || !probability(noise.X) || !probability(noise.Y) || !probability(noise.Z) || !probability(noise.Measurement) || noise.X+noise.Y+noise.Z > 1 {
		return 0, 0, 0, fmt.Errorf("unsupported/correlated noise model or invalid probabilities")
	}
	x, z, m = noise.X+noise.Y, noise.Z+noise.Y, noise.Measurement
	if o.DataPriorX != nil {
		x = *o.DataPriorX
	}
	if o.DataPriorZ != nil {
		z = *o.DataPriorZ
	}
	if o.MeasurementPrior != nil {
		m = *o.MeasurementPrior
	}
	for _, p := range []float64{x, z, m} {
		if _, err := edgeWeight(p); err != nil {
			return 0, 0, 0, err
		}
	}
	return
}
func validateDecoder(c Code, name string, noise Noise, o DecoderOptions) error {
	if c.Family == "repetition" {
		if name != "repetition-reference-v1" && name != "repetition-mwpm-v1" {
			return fmt.Errorf("decoder is incompatible with repetition code")
		}
		if noise.Y != 0 || noise.Z != 0 {
			return fmt.Errorf("repetition decoding supports bit-flip X noise only; no arbitrary Pauli protection")
		}
		if o.DataPriorZ != nil && *o.DataPriorZ != 0 {
			return fmt.Errorf("repetition decoder does not support a phase-error prior")
		}
	} else if name != "surface-mwpm-v1" {
		return fmt.Errorf("decoder is incompatible with rotated surface code")
	}
	_, _, _, e := priors(noise, o)
	return e
}
func validBits(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, b := range s {
		if b != '0' && b != '1' {
			return false
		}
	}
	return true
}
func frameMasks(f Frame, n int) (uint32, uint32, error) {
	if !validBits(f.X, n) || !validBits(f.Z, n) {
		return 0, 0, fmt.Errorf("invalid correction/frame width or bits")
	}
	var x, z uint32
	for i := 0; i < n; i++ {
		if f.X[i] == '1' {
			x |= 1 << i
		}
		if f.Z[i] == '1' {
			z |= 1 << i
		}
	}
	return x, z, nil
}
func xorBits(a, b string) string {
	out := []byte(a)
	for i := range out {
		out[i] = '0' + (a[i] ^ b[i])
	}
	return string(out)
}
func visibleHash(in DecodeInput) (string, error) {
	return hash(struct {
		Code      string
		Parameter int
		Rounds    []VisibleRound
		Final     *string
		Boundary  string
	}{in.Code, in.Parameter, in.Rounds, in.FinalSyndrome, in.Options.Boundary})
}
func validateVisible(c Code, in DecodeInput) error {
	if in.Schema != "quell-qec-decoder-input-v1" || len(in.Rounds) < 1 || len(in.Rounds) > 32 || in.FinalSyndrome == nil || !validBits(*in.FinalSyndrome, len(c.Checks)) {
		return fmt.Errorf("decoder needs 1..32 ordered rounds and an explicit perfect final syndrome; open/insufficient history unsupported")
	}
	previous := strings.Repeat("0", len(c.Checks))
	for i, r := range in.Rounds {
		if r.Time != i+1 || !validBits(r.Syndrome, len(c.Checks)) || !validBits(r.Events, len(c.Checks)) || r.Events != xorBits(previous, r.Syndrome) {
			return fmt.Errorf("malformed or inconsistent time-indexed detection events at round %d", i+1)
		}
		previous = r.Syndrome
	}
	return nil
}
func Decode(ctx context.Context, in DecodeInput) (*DecodeResult, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	started := time.Now()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	c, e := NewCode(ctx, in.Code, in.Parameter)
	if e != nil {
		return nil, e
	}
	o, e := decoderOptions(&in.Options)
	if e != nil {
		return nil, e
	}
	in.Options = o
	if e = validateDecoder(c, in.Decoder, in.Noise, o); e != nil {
		return nil, e
	}
	if e = validateVisible(c, in); e != nil {
		return nil, e
	}
	r := &DecodeResult{Schema: "quell-qec-decoder-result-v1", Decoder: in.Decoder, Options: o, Status: assurance.Tested, GraphVersion: "quell-qec-detection-graph-v1", Assumptions: []string{"known +1 initial boundary and an extra perfect final syndrome measurement, with no intervening data faults", "integer weights round(1e6*log((1-p)/p)); p=0 disables fault edges; exactness refers to this quantized objective", "deterministic graph/edge order and strict minimum-cost tie breaking; not maximum-likelihood logical-class decoding", "surface X/Z sectors use independent marginal weights; correlated Y mechanisms are approximated, not exact joint-likelihood decoding", "optional prior overrides are declared assumptions, not fitted physical noise; no circuit-level or hardware claim", "decoder input contains observable syndromes/events only; ground truth is used solely after correction"}}
	r.HistoryHash, e = visibleHash(in)
	if e != nil {
		return nil, e
	}
	r.CodeHash, _ = hash(c)
	r.Noise = in.Noise
	r.WeightScale = weightScale
	var x, z uint32
	if in.Decoder == "repetition-reference-v1" {
		r.Algorithm = "exact finite-state minimum-weight error-history trellis"
		sector, mask, err := decodeRepetition(ctx, c, in)
		e = err
		if err == nil {
			r.Sectors = append(r.Sectors, sector)
			x = mask
		}
	} else {
		r.Algorithm = "exact bounded subset-DP MWPM on shortest-path metric closure with free spatial-boundary matches"
		axes := []string{"X"}
		if c.Family == "rotated-surface" {
			axes = append(axes, "Z")
		}
		for _, axis := range axes {
			if e = ctx.Err(); e != nil {
				return nil, e
			}
			g, err := BuildDetectionGraph(ctx, c, in.Noise, o, len(in.Rounds), axis)
			if err != nil {
				return nil, err
			}
			defects := graphDefects(g, in)
			sector, mask, err := solveGraph(ctx, g, defects, o.MaxDefects)
			if err != nil {
				e = err
				break
			}
			r.Sectors = append(r.Sectors, sector)
			if axis == "X" {
				x = mask
			} else {
				z = mask
			}
		}
	}
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		r.Status = assurance.NotEstablished
		r.Reason = e.Error()
		x, z = 0, 0
	}
	r.Correction = Frame{maskString(x, c.N), maskString(z, c.N)}
	if r.Status == assurance.Tested {
		r.PredictedResidualSyndrome = xorBits(*in.FinalSyndrome, syndrome(c, x, z))
		if strings.Trim(r.PredictedResidualSyndrome, "0") != "" {
			r.Status = assurance.Failed
			r.Reason = "selected correction does not satisfy the observable final stabilizer syndrome"
		} else {
			r.Reason = "minimum supported objective solved; observable correction syndrome verified; logical correctness requires separate ground-truth evaluation"
		}
	}
	runtime.ReadMemStats(&after)
	r.ProcessAllocatedBytes = after.TotalAlloc - before.TotalAlloc
	r.ElapsedNS = time.Since(started).Nanoseconds()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return r, nil
}
func decodeRepetition(ctx context.Context, c Code, in DecodeInput) (SectorResult, uint32, error) {
	sector := SectorResult{Sector: "X"}
	px, _, pm, e := priors(in.Noise, in.Options)
	if e != nil {
		return sector, 0, e
	}
	wd, _ := edgeWeight(px)
	wm, _ := edgeWeight(pm)
	size := 1 << c.N
	previous := make([]int64, size)
	for i := 1; i < size; i++ {
		previous[i] = unreachable
	}
	back := make([][]int, len(in.Rounds))
	tableHash, _ := hash(struct {
		Code Code
		D, M int64
	}{c, wd, wm})
	sector.GraphHash = tableHash
	sector.Nodes = (len(in.Rounds) + 1) * size
	sector.Edges = len(in.Rounds) * size * size
	for time, round := range in.Rounds {
		if e := ctx.Err(); e != nil {
			return sector, 0, e
		}
		next := make([]int64, size)
		back[time] = make([]int, size)
		for state := 0; state < size; state++ {
			next[state] = unreachable
			back[time][state] = -1
			syndromeState := syndrome(c, uint32(state), 0)
			measurementErrors := 0
			for j := range syndromeState {
				if syndromeState[j] != round.Syndrome[j] {
					measurementErrors++
				}
			}
			measurementCost := faultCost(wm, measurementErrors)
			for old := 0; old < size; old++ {
				candidate := addCost(previous[old], faultCost(wd, bits.OnesCount32(uint32(old^state))), measurementCost)
				if candidate < next[state] {
					next[state] = candidate
					back[time][state] = old
				}
			}
		}
		previous = next
	}
	best, weight := -1, unreachable
	for state, cost := range previous {
		if syndrome(c, uint32(state), 0) == *in.FinalSyndrome && cost < weight {
			best, weight = state, cost
		}
	}
	if best < 0 {
		return sector, 0, fmt.Errorf("history unreachable under configured zero-probability assumptions")
	}
	mask := uint32(best)
	sector.Weight = weight
	sector.States = make([]int, len(in.Rounds))
	for t := len(in.Rounds) - 1; t >= 0; t-- {
		sector.States[t] = best
		best = back[t][best]
	}
	return sector, mask, nil
}
func faultCost(w int64, n int) int64 {
	if n == 0 {
		return 0
	}
	if w >= unreachable {
		return unreachable
	}
	return w * int64(n)
}
func addCost(values ...int64) int64 {
	var n int64
	for _, v := range values {
		if v >= unreachable || n >= unreachable-v {
			return unreachable
		}
		n += v
	}
	return n
}
