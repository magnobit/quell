// Copyright 2026 Magnobit, Inc. All rights reserved.

// Package simulate is Quell's local state-vector quantum circuit simulator —
// the Go-native equivalent of the JS simulator QubitLabs' Playground runs in
// the browser (qubitlabs-platform/src/simulator), so `quell run` (no backend
// configured, or --backend local) and `quell simulate` can execute a circuit
// without any cloud credentials or network access at all.
//
// Like the Playground's simulator, the default path models a terminal
// measurement (gate application stops at the first MEASURE). When the
// circuit contains IF conditionals or active noise models, RunProgram
// switches to a per-shot trajectory path.
package simulate

import (
	"context"
	"fmt"
	"math"
	"math/cmplx"
	"math/rand"
	"sort"
	"strings"
	"time"

	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
)

// maxQubits caps the simulator at a 2^24-entry state vector (16M complex128
// = 256MB just for amplitudes) — a practical memory limit, not a
// mathematical one. A real circuit needing more qubits than this belongs on
// real hardware or a dedicated HPC simulator, not a CLI's built-in one.
const maxQubits = 24

// MaxQubits is the local simulator's hard amplitude-vector ceiling.
func MaxQubits() int { return maxQubits }

// Amplitudes returns a copy of the dense state vector.
func (sv *StateVector) Amplitudes() []complex128 {
	if sv == nil {
		return nil
	}
	out := make([]complex128, len(sv.amp))
	copy(out, sv.amp)
	return out
}

// StateVector is a dense state-vector simulator: the full 2^N complex
// amplitude vector, with the same single/multi-qubit gate matrix
// conventions used elsewhere in Quell (see internal/compiler's OpenQASM/
// Qiskit code generation — the U-gate matrix and rotation sign conventions
// here match those exactly, so results are consistent with what real
// hardware compiled from the same circuit would implement).
type StateVector struct {
	// ctx is set only on private execution workspaces.
	ctx context.Context
	N   int
	dim int
	amp []complex128
}

// New returns a StateVector initialized to |0...0>. n is clamped to at least 1.
func New(n int) *StateVector {
	if n < 1 {
		n = 1
	}
	dim := 1 << n
	sv := &StateVector{N: n, dim: dim, amp: make([]complex128, dim)}
	sv.amp[0] = 1
	return sv
}

func newExecutionState(ctx context.Context, n int) *StateVector {
	sv := New(n)
	sv.ctx = ctx
	return sv
}

func (sv *StateVector) interrupted(index int) bool {
	return index&4095 == 0 && sv.ctx != nil && sv.ctx.Err() != nil
}

func (sv *StateVector) executionError() error {
	if sv.ctx == nil {
		return nil
	}
	return sv.ctx.Err()
}

// apply1 applies the 2x2 unitary [[a,b],[c,d]] to qubit q across every
// amplitude pair that differ only in qubit q's bit.
func (sv *StateVector) apply1(q int, a, b, c, d complex128) {
	s := 1 << q
	for i := 0; i < sv.dim; i++ {
		if sv.interrupted(i) {
			return
		}
		if i&s != 0 {
			continue
		}
		j := i | s
		ai, aj := sv.amp[i], sv.amp[j]
		sv.amp[i] = a*ai + b*aj
		sv.amp[j] = c*ai + d*aj
	}
}

// applyControlled1 is apply1 restricted to amplitude pairs where the control
// qubit's bit is set — used for CRX/CRY/CRZ.
func (sv *StateVector) applyControlled1(ctrl, q int, a, b, c, d complex128) {
	cm := 1 << ctrl
	s := 1 << q
	for i := 0; i < sv.dim; i++ {
		if sv.interrupted(i) {
			return
		}
		if i&cm == 0 || i&s != 0 {
			continue
		}
		j := i | s
		ai, aj := sv.amp[i], sv.amp[j]
		sv.amp[i] = a*ai + b*aj
		sv.amp[j] = c*ai + d*aj
	}
}

func (sv *StateVector) H(q int) {
	v := complex(math.Sqrt2/2, 0)
	sv.apply1(q, v, v, v, -v)
}
func (sv *StateVector) X(q int)   { sv.apply1(q, 0, 1, 1, 0) }
func (sv *StateVector) Y(q int)   { sv.apply1(q, 0, complex(0, -1), complex(0, 1), 0) }
func (sv *StateVector) Z(q int)   { sv.apply1(q, 1, 0, 0, -1) }
func (sv *StateVector) S(q int)   { sv.apply1(q, 1, 0, 0, complex(0, 1)) }
func (sv *StateVector) SDG(q int) { sv.apply1(q, 1, 0, 0, complex(0, -1)) }
func (sv *StateVector) T(q int) {
	sv.apply1(q, 1, 0, 0, cmplx.Exp(complex(0, math.Pi/4)))
}
func (sv *StateVector) TDG(q int) {
	sv.apply1(q, 1, 0, 0, cmplx.Exp(complex(0, -math.Pi/4)))
}
func (sv *StateVector) SX(q int) {
	a, b := complex(0.5, 0.5), complex(0.5, -0.5)
	sv.apply1(q, a, b, b, a)
}
func (sv *StateVector) RX(q int, theta float64) {
	c, s := complex(math.Cos(theta/2), 0), complex(0, -math.Sin(theta/2))
	sv.apply1(q, c, s, s, c)
}
func (sv *StateVector) RY(q int, theta float64) {
	c, s := complex(math.Cos(theta/2), 0), complex(math.Sin(theta/2), 0)
	sv.apply1(q, c, -s, s, c)
}
func (sv *StateVector) RZ(q int, theta float64) {
	sv.apply1(q, cmplx.Exp(complex(0, -theta/2)), 0, 0, cmplx.Exp(complex(0, theta/2)))
}
func (sv *StateVector) P(q int, phi float64) {
	sv.apply1(q, 1, 0, 0, cmplx.Exp(complex(0, phi)))
}

// U applies the standard U(theta,phi,lambda) single-qubit gate:
// [[cos(θ/2), -e^{iλ}sin(θ/2)], [e^{iφ}sin(θ/2), e^{i(φ+λ)}cos(θ/2)]] — the
// same convention internal/compiler.go's toOpenQASM/toQiskit target.
func (sv *StateVector) U(q int, theta, phi, lambda float64) {
	ct, st := complex(math.Cos(theta/2), 0), complex(math.Sin(theta/2), 0)
	a := ct
	b := -cmplx.Exp(complex(0, lambda)) * st
	c := cmplx.Exp(complex(0, phi)) * st
	d := cmplx.Exp(complex(0, phi+lambda)) * ct
	sv.apply1(q, a, b, c, d)
}

func (sv *StateVector) CRX(ctrl, q int, theta float64) {
	c, s := complex(math.Cos(theta/2), 0), complex(0, -math.Sin(theta/2))
	sv.applyControlled1(ctrl, q, c, s, s, c)
}
func (sv *StateVector) CRY(ctrl, q int, theta float64) {
	c, s := complex(math.Cos(theta/2), 0), complex(math.Sin(theta/2), 0)
	sv.applyControlled1(ctrl, q, c, -s, s, c)
}
func (sv *StateVector) CRZ(ctrl, q int, theta float64) {
	sv.applyControlled1(ctrl, q, cmplx.Exp(complex(0, -theta/2)), 0, 0, cmplx.Exp(complex(0, theta/2)))
}

func (sv *StateVector) swap(i, j int) { sv.amp[i], sv.amp[j] = sv.amp[j], sv.amp[i] }

func (sv *StateVector) CNOT(ctrl, tgt int) {
	cm, tm := 1<<ctrl, 1<<tgt
	for i := 0; i < sv.dim; i++ {
		if sv.interrupted(i) {
			return
		}
		if i&cm == 0 {
			continue
		}
		if j := i ^ tm; j > i {
			sv.swap(i, j)
		}
	}
}

func (sv *StateVector) CZ(ctrl, tgt int) {
	cm, tm := 1<<ctrl, 1<<tgt
	for i := 0; i < sv.dim; i++ {
		if sv.interrupted(i) {
			return
		}
		if i&cm != 0 && i&tm != 0 {
			sv.amp[i] = -sv.amp[i]
		}
	}
}

func (sv *StateVector) SWAP(a, b int) {
	am, bm := 1<<a, 1<<b
	for i := 0; i < sv.dim; i++ {
		if sv.interrupted(i) {
			return
		}
		if i&am != 0 && i&bm == 0 {
			sv.swap(i, i^am^bm)
		}
	}
}

// ISWAP swaps |01> and |10> with an extra i phase: |01>→i|10>, |10>→i|01>.
func (sv *StateVector) ISWAP(a, b int) {
	am, bm := 1<<a, 1<<b
	for i := 0; i < sv.dim; i++ {
		if sv.interrupted(i) {
			return
		}
		if i&am != 0 && i&bm == 0 {
			j := i ^ am ^ bm
			ai, aj := sv.amp[i], sv.amp[j]
			sv.amp[i] = complex(0, 1) * aj
			sv.amp[j] = complex(0, 1) * ai
		}
	}
}

func (sv *StateVector) CCX(c1, c2, tgt int) {
	m1, m2, tm := 1<<c1, 1<<c2, 1<<tgt
	for i := 0; i < sv.dim; i++ {
		if sv.interrupted(i) {
			return
		}
		if i&m1 == 0 || i&m2 == 0 {
			continue
		}
		if j := i ^ tm; j > i {
			sv.swap(i, j)
		}
	}
}

func (sv *StateVector) CSWAP(ctrl, a, b int) {
	cm, am, bm := 1<<ctrl, 1<<a, 1<<b
	for i := 0; i < sv.dim; i++ {
		if sv.interrupted(i) {
			return
		}
		if i&cm == 0 {
			continue
		}
		if i&am != 0 && i&bm == 0 {
			sv.swap(i, i^am^bm)
		}
	}
}

// Reset samples one pure-state trajectory of the trace-preserving reset channel
// E(rho) = |0><0|_q tensor Tr_q(rho). The sampled branch is normalized; an
// entangled input generally has a mixed ensemble output, not a single pure state.
// This compatibility API uses an unrecorded RNG. Use ResetWithRNG for replay.
// Like the low-level gate methods, invalid operands panic.
func (sv *StateVector) Reset(q int) {
	if err := sv.ResetWithRNG(q, rand.New(rand.NewSource(rand.Int63()))); err != nil {
		panic(err)
	}
}

// ResetWithRNG performs a computational-basis measurement followed by X when
// the sampled outcome is one. It discards that outcome without changing any
// classical register. The caller owns rng; do not share it concurrently.
func (sv *StateVector) ResetWithRNG(q int, rng *rand.Rand) error {
	if sv == nil || q < 0 || q >= sv.N {
		return fmt.Errorf("simulate: invalid reset operand")
	}
	if rng == nil {
		return fmt.Errorf("simulate: reset requires an explicit RNG")
	}
	if err := sv.executionError(); err != nil {
		return err
	}
	bit := sv.MeasureBit(q, rng)
	if err := sv.executionError(); err != nil {
		return err
	}
	if bit == 1 {
		sv.X(q)
	}
	return sv.executionError()
}

// Probs returns the measurement probability of every computational basis
// state, len 2^N.
func (sv *StateVector) Probs() []float64 {
	probs, _ := sv.probsContext(context.Background())
	return probs
}

func (sv *StateVector) probsContext(ctx context.Context) ([]float64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p := make([]float64, sv.dim)
	for i, a := range sv.amp {
		if i&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		p[i] = real(a)*real(a) + imag(a)*imag(a)
	}
	return p, ctx.Err()
}

// MeasureBit collapses qubit q onto a sampled 0/1 outcome and returns that bit.
// Used for mid-circuit MEASURE when IF conditionals follow.
func (sv *StateVector) MeasureBit(q int, rng *rand.Rand) int {
	s := 1 << q
	p1 := 0.0
	for i, a := range sv.amp {
		if sv.interrupted(i) {
			return 0
		}
		if i&s != 0 {
			p1 += real(a)*real(a) + imag(a)*imag(a)
		}
	}
	bit := 0
	if rng.Float64() < p1 {
		bit = 1
	}
	// Project and renormalize
	norm := 0.0
	for i := range sv.amp {
		if sv.interrupted(i) {
			return 0
		}
		if ((i >> q) & 1) != bit {
			sv.amp[i] = 0
		} else {
			norm += real(sv.amp[i])*real(sv.amp[i]) + imag(sv.amp[i])*imag(sv.amp[i])
		}
	}
	if norm > 0 {
		scale := 1 / math.Sqrt(norm)
		for i := range sv.amp {
			if sv.interrupted(i) {
				return 0
			}
			sv.amp[i] *= complex(scale, 0)
		}
	}
	return bit
}

// Sample draws `shots` measurement outcomes from the current state,
// returning bit-string → count (e.g. "00" → 512), MSB-first with qubit 0 as
// the rightmost character — the same convention internal/backends uses for
// real hardware results (see backends.hexCountsToStr).
func (sv *StateVector) Sample(shots int, rng *rand.Rand) map[string]int {
	counts, _ := sv.sampleContext(context.Background(), shots, rng)
	return counts
}

func (sv *StateVector) sampleContext(ctx context.Context, shots int, rng *rand.Rand) (map[string]int, error) {
	return sv.SampleContextStrategy(ctx, shots, rng, "")
}

// SampleContextStrategy selects an existing sampling kernel without changing
// random draws or strict CDF boundaries. Empty/auto retains the measured policy.
func (sv *StateVector) SampleContextStrategy(ctx context.Context, shots int, rng *rand.Rand, strategy string) (map[string]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rng == nil {
		return nil, fmt.Errorf("sampling requires an explicit RNG")
	}
	if strategy != "" && strategy != "auto" && strategy != "linear" && strategy != "cdf" {
		return nil, fmt.Errorf("unsupported sampling strategy %q", strategy)
	}
	if shots <= 0 {
		return map[string]int{}, nil
	}
	p, err := sv.probsContext(ctx)
	if err != nil {
		return nil, err
	}
	// Keep the original walk on tiny states and for a single draw.
	cdf := len(p) >= 64 && shots >= 16
	if strategy == "linear" {
		cdf = false
	}
	if strategy == "cdf" {
		cdf = true
	}
	if cdf {
		for i := 1; i < len(p); i++ {
			if i&4095 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			p[i] += p[i-1]
		}
	}
	var hits []int
	var sparse map[int]int
	if len(p)/8 > shots {
		sparse = make(map[int]int)
	} else {
		hits = make([]int, len(p))
	}
	for s := 0; s < shots; s++ {
		if s%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		r := rng.Float64()
		chosen := len(p) - 1
		if cdf {
			// Same strict threshold and random draw as the linear walk.
			lo, hi := 0, chosen
			for lo < hi {
				mid := lo + (hi-lo)/2
				if r < p[mid] {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			chosen = lo
		} else {
			acc := 0.0
			for i, pi := range p {
				if i&4095 == 0 && ctx.Err() != nil {
					return nil, ctx.Err()
				}
				acc += pi
				if r < acc {
					chosen = i
					break
				}
			}
		}
		if sparse != nil {
			sparse[chosen]++
		} else {
			hits[chosen]++
		}
	}
	counts := make(map[string]int)
	for i, n := range sparse {
		counts[bitString(sv.N, i)] = n
	}
	for i, n := range hits {
		if i&4095 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if n > 0 {
			counts[bitString(sv.N, i)] = n
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return counts, nil
}

// bitString prints value with qubit 0 as the rightmost character.
func bitString(n, value int) string {
	if n <= 0 {
		return ""
	}
	buf := make([]byte, n)
	for i := n - 1; i >= 0; i-- {
		if value&1 == 1 {
			buf[i] = '1'
		} else {
			buf[i] = '0'
		}
		value >>= 1
	}
	return string(buf)
}

// Result is the outcome of simulating a circuit.
type Result struct {
	ExecutionMethod    string           `json:"execution_method,omitempty"`
	ClassicalCounts    map[string]int   `json:"classical_counts,omitempty"`
	JointReadoutCounts map[string]int   `json:"joint_readout_counts,omitempty"`
	PhasesNS           map[string]int64 `json:"phases_ns,omitempty"`
	NumQubits          int
	Shots              int
	Counts             map[string]int // bit-string → count, over Shots samples
	Probs              []float64      // probability of each computational basis state, len 2^NumQubits
	// Seed is the RNG seed this run used. SeedGenerated is true when the
	// caller passed 0 and the simulator chose one.
	Seed          int64
	SeedGenerated bool
	// Trajectories is the number of distinct noise patterns simulated by
	// the batched-trajectories strategy (0 otherwise).
	Trajectories int `json:"trajectories,omitempty"`
}

// Options configures local simulation (shots, optional noise override).
type Options struct {
	SamplingStrategy string
	CaptureClassical bool

	Shots int
	// Noise overrides/merges with Program.Noise* when Active.
	Noise NoiseModel
	// Seed, when non-zero, seeds the RNG. Zero asks the simulator to choose
	// a seed and record it on Result.
	Seed int64
	// TerminalSampling lets a circuit whose measurements all come at the
	// end (any number, any destinations) be sampled from one evolved state
	// instead of one trajectory per shot. The distribution is the same; the
	// seeded sample stream is not, which is why it is opt-in.
	TerminalSampling bool
	// Params binds PARAM names. Only RunContextOpts reads it; the other
	// entry points take an already-bound program.
	Params map[string]float64
}

func resolveSeed(seed int64) (int64, bool) {
	if seed != 0 {
		return seed, false
	}
	for {
		n := rand.Int63()
		if n != 0 {
			return n, true
		}
	}
}

// Run parses and simulates Quell source, sampling shots measurement
// outcomes from the final state. shots <= 0 defaults to 1000.
func Run(src string, shots int) (*Result, error) {
	return RunContext(context.Background(), src, shots)
}

// RunContext parses and executes source with cooperative cancellation.
func RunContext(ctx context.Context, src string, shots int) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, err := parser.ParseContext(ctx, src)
	if err != nil {
		return nil, err
	}
	if err := check.Fail(c); err != nil {
		return nil, err
	}
	return RunProgramContext(ctx, ir.Lower(c), Options{Shots: shots})
}

// RunContextOpts is RunContext with explicit Options, for callers outside
// this module (which cannot name ir.Program). It does not resolve imports.
func RunContextOpts(ctx context.Context, src string, opt Options) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, err := parser.ParseContext(ctx, src)
	if err != nil {
		return nil, err
	}
	if err := check.Fail(c); err != nil {
		return nil, err
	}
	p := ir.Lower(c)
	if len(opt.Params) > 0 || len(ir.UnboundParams(p)) > 0 {
		if p, err = ir.Bind(p, opt.Params); err != nil {
			return nil, err
		}
	}
	return RunProgramContext(ctx, p, opt)
}

// MeasuredCounts returns counts keyed by the classical bits each MEASURE
// wrote, which is what hardware and SDKs such as Qiskit report. It needs a
// run with CaptureClassical; without one it falls back to Counts, which are
// keyed by qubit and agree only when every qubit is measured into the
// classical bit of the same index.
func (r *Result) MeasuredCounts() map[string]int {
	if r == nil {
		return nil
	}
	if len(r.ClassicalCounts) > 0 {
		return r.ClassicalCounts
	}
	return r.Counts
}

// RunFile parses and simulates the .quell file at path — resolving any
// "import" lines relative to its directory, or against an installed
// package (see parser.ParseFile) — the file-based counterpart to Run, for
// callers (like the CLI) that need import support rather than working from
// an in-memory source string.
func RunFile(path string, shots int) (*Result, error) {
	return RunFileOpts(path, Options{Shots: shots})
}

// RunFileOpts is RunFile with an explicit Options, including noise.
func RunFileOpts(path string, opt Options) (*Result, error) {
	c, err := parser.ParseFile(path)
	if err != nil {
		return nil, err
	}
	if err := check.Fail(c); err != nil {
		return nil, err
	}
	return RunProgramOpts(ir.Lower(c), opt)
}

// RunProgram simulates an already-lowered IR program — the entry point for
// callers (like the CLI's `run`/`simulate` commands) that already have a
// parsed *parser.Circuit and want to reuse the same ir.Lower step the
// compiler uses, rather than re-parsing from source.
func RunProgram(p *ir.Program, shots int) (*Result, error) {
	return RunProgramOpts(p, Options{Shots: shots})
}

// RunProgramOpts is RunProgram with explicit Options (noise, seed).
func RunProgramOpts(p *ir.Program, opt Options) (*Result, error) {
	return RunProgramContext(context.Background(), p, opt)
}

// RunProgramContext executes a bound program and discards canceled results.
func RunProgramContext(ctx context.Context, p *ir.Program, opt Options) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("simulate: nil program")
	}

	shots := opt.Shots
	if opt.SamplingStrategy != "" && opt.SamplingStrategy != "auto" && opt.SamplingStrategy != "linear" && opt.SamplingStrategy != "cdf" && opt.SamplingStrategy != StrategyBatchedTrajectories {
		return nil, fmt.Errorf("unsupported sampling strategy %q", opt.SamplingStrategy)
	}
	if shots <= 0 {
		shots = 1000
	}
	if ir.NeedsBind(p) {
		return nil, fmt.Errorf("simulate: circuit has unbound parameters %v — bind with --param name=value first", ir.UnboundParams(p))
	}
	n := p.NumQubits
	if n < 1 {
		n = 1
	}
	if n > maxQubits {
		return nil, fmt.Errorf("simulate: %d qubits exceeds the local simulator's limit of %d (a 2^%d-entry state vector would exhaust memory) — use a real backend instead", n, maxQubits, n)
	}

	noise := NoiseModel{
		Depolarizing:     p.NoiseDepolarizing,
		AmplitudeDamping: p.NoiseAmplitudeDamping,
		PhaseDamping:     p.NoisePhaseDamping,
		BitFlip:          p.NoiseBitFlip,
		ReadoutError:     p.NoiseReadout,
		Rules:            p.NoiseRules,
	}
	noise = MergeNoise(noise, opt.Noise)
	if err := noise.Validate(); err != nil {
		return nil, err
	}

	if opt.SamplingStrategy == StrategyBatchedTrajectories {
		if opt.CaptureClassical {
			return nil, fmt.Errorf("%s does not capture classical registers", StrategyBatchedTrajectories)
		}
		return runBatchedTrajectories(ctx, p, shots, n, noise, opt.Seed)
	}

	hasIF := opt.CaptureClassical || needsTrajectories(p.Ops)
	if hasIF && opt.TerminalSampling && terminalOnly(ctx, p, noise) {
		return runTerminalMeasurements(ctx, p, shots, n, noise, opt)
	}
	// Stochastic gate noise / IF require per-shot trajectories.
	if hasIF || noise.GateNoise() {
		if opt.SamplingStrategy != "" && opt.SamplingStrategy != "auto" {
			return nil, fmt.Errorf("explicit sampling strategies require static statevector execution")
		}
		reuse := canReuseTerminalPrefix(p, shots, n, noise, opt.CaptureClassical)
		return runTrajectoryShots(ctx, p, shots, n, noise, opt.Seed, opt.CaptureClassical, reuse)
	}

	preparedAt := time.Now()
	sv := newExecutionState(ctx, n)
	evolvedAt := time.Now()
	for _, op := range p.Ops {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if op.Kind == ir.OpMEASURE {
			break
		}
		if op.Kind == ir.OpPAR {
			for _, bop := range op.Then {
				if err := apply(sv, bop); err != nil {
					return nil, err
				}
			}
			continue
		}
		if op.Kind == ir.OpASSERT {
			continue // no classical bits yet in unitary path
		}
		if err := apply(sv, op); err != nil {
			return nil, err
		}
	}

	sampledAt := time.Now()
	seed, generated := resolveSeed(opt.Seed)
	rng := rand.New(rand.NewSource(seed))
	counts, err := sv.SampleContextStrategy(ctx, shots, rng, opt.SamplingStrategy)
	if err != nil {
		return nil, err
	}
	counts, err = noise.corruptCountsContext(ctx, counts, rng)
	if err != nil {
		return nil, err
	}
	finishedSampling := time.Now()
	probs, err := sv.probsContext(ctx)
	if err != nil {
		return nil, err
	}
	return &Result{
		ExecutionMethod: MethodStaticStatevector,
		PhasesNS:        map[string]int64{"initialization": evolvedAt.Sub(preparedAt).Nanoseconds(), "evolution": sampledAt.Sub(evolvedAt).Nanoseconds(), "sampling_and_readout": finishedSampling.Sub(sampledAt).Nanoseconds(), "probabilities": time.Since(finishedSampling).Nanoseconds()},
		NumQubits:       n,
		Shots:           shots,
		Counts:          counts,
		Probs:           probs,
		Seed:            seed, SeedGenerated: generated,
	}, nil
}

// EvolveUnitary applies the unitary prefix of p (gates until the first
// MEASURE) and returns the resulting state. RESET, mid-circuit measure,
// and classical control are rejected — callers that need those must use
// RunProgramOpts / trajectories instead of pretending the circuit is
// a pure-state unitary.
func EvolveUnitary(p *ir.Program) (*StateVector, error) {
	return EvolveUnitaryContext(context.Background(), p)
}

// EvolveUnitaryContext abandons its private state when cancellation is observed.
func EvolveUnitaryContext(ctx context.Context, p *ir.Program) (*StateVector, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("simulate: nil program")
	}
	if ir.NeedsBind(p) {
		return nil, fmt.Errorf("simulate: circuit has unbound parameters %v", ir.UnboundParams(p))
	}
	n := p.NumQubits
	if n < 1 {
		n = 1
	}
	if n > maxQubits {
		return nil, fmt.Errorf("simulate: %d qubits exceeds the local simulator's limit of %d", n, maxQubits)
	}
	sv := newExecutionState(ctx, n)
	if err := sv.applyUnitaryPrefix(ctx, p); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sv.ctx = nil
	return sv, nil
}

// ApplyUnitaryPrefix evolves an existing state through a bound program up to
// its first measurement. Reuse the state to time evolution separately from allocation.
func (sv *StateVector) ApplyUnitaryPrefix(p *ir.Program) error {
	return sv.applyUnitaryPrefix(context.Background(), p)
}

func (sv *StateVector) applyUnitaryPrefix(ctx context.Context, p *ir.Program) error {
	if p == nil || max(1, p.NumQubits) != sv.N || ir.NeedsBind(p) {
		return fmt.Errorf("simulate: incompatible or unbound unitary program")
	}
	if err := validateUnitaryOps(ctx, p.Ops, false); err != nil {
		return err
	}
	var evolve func([]ir.Op) error
	evolve = func(ops []ir.Op) error {
		for _, op := range ops {
			if err := ctx.Err(); err != nil {
				return err
			}
			if op.Kind == ir.OpMEASURE {
				return nil
			}
			if op.Kind == ir.OpPAR {
				if err := evolve(op.Then); err != nil {
					return err
				}
			} else if err := apply(sv, op); err != nil {
				return err
			}
		}
		return nil
	}
	return evolve(p.Ops)
}

// Validate the entire input before mutating a caller-owned pure state, including
// operations after a measurement and nonunitary operations hidden inside PAR.
func validateUnitaryOps(ctx context.Context, ops []ir.Op, nested bool) error {
	measured := false
	for _, op := range ops {
		if err := ctx.Err(); err != nil {
			return err
		}
		if measured && op.Kind != ir.OpMEASURE && op.Kind != ir.OpBARRIER {
			return fmt.Errorf("simulate: mid-circuit measurement is not a unitary prefix operation")
		}
		switch op.Kind {
		case ir.OpRESET:
			return fmt.Errorf("simulate: RESET is not a unitary prefix operation")
		case ir.OpIF, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT:
			return fmt.Errorf("simulate: classical control %q is not a unitary prefix operation", op.Kind)
		case ir.OpMEASURE:
			if nested {
				return fmt.Errorf("simulate: nested measurement is not a unitary prefix operation")
			}
			measured = true
		case ir.OpPAR:
			if err := validateUnitaryOps(ctx, op.Then, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func needsTrajectories(ops []ir.Op) bool {
	for i, op := range ops {
		switch op.Kind {
		case ir.OpRESET, ir.OpIF, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT:
			return true
		case ir.OpMEASURE:
			if i != len(ops)-1 || len(op.MeasTargets) > 0 {
				return true
			}
		case ir.OpPAR:
			if needsTrajectories(op.Then) {
				return true
			}
		}
	}
	return false
}

func runTrajectoryShots(ctx context.Context, p *ir.Program, shots, n int, noise NoiseModel, seed int64, captureClassical, reuse bool) (*Result, error) {
	seed, generated := resolveSeed(seed)
	rng := rand.New(rand.NewSource(seed))
	counts := make(map[string]int)
	var classicalCounts, jointReadoutCounts map[string]int
	if captureClassical {
		classicalCounts = map[string]int{}
		jointReadoutCounts = map[string]int{}
	}
	ops := p.Ops
	width := p.ClassicalWidth()
	method := MethodTrajectory
	var prefix, workspace *StateVector
	var record []int
	if reuse {
		method = MethodTerminalPrefixReuse
		prefix = newExecutionState(ctx, n)
		// No operation in this prefix draws from the RNG. The suffix below
		// keeps the original collapse and final sampling calls in shot order.
		for _, op := range ops[:len(ops)-1] {
			if err := applyTrajectory(ctx, prefix, op, nil, noise, rng, 0, 0); err != nil {
				return nil, err
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		workspace = newExecutionState(ctx, n)
		record = make([]int, width)
		ops = ops[len(ops)-1:]
	}
	for s := 0; s < shots; s++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sv, creg := workspace, record
		if reuse {
			copy(sv.amp, prefix.amp)
			clear(creg)
		} else {
			sv = newExecutionState(ctx, n)
			creg = make([]int, width)
		}
		for _, op := range ops {
			if err := applyTrajectory(ctx, sv, op, creg, noise, rng, s, 0); err != nil {
				return nil, err
			}
		}
		// Final sample of full register (+ optional readout error)
		one, err := sv.sampleContext(ctx, 1, rng)
		if err != nil {
			return nil, err
		}
		for k, v := range one {
			k = noise.ApplyReadout(k, rng)
			counts[k] += v
			if captureClassical {
				bits := make([]byte, width)
				for q, bit := range creg {
					bits[width-1-q] = byte('0' + bit)
				}
				classical := string(bits)
				classicalCounts[classical] += v
				jointReadoutCounts[k+"/"+classical] += v
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &Result{ExecutionMethod: method, ClassicalCounts: classicalCounts, JointReadoutCounts: jointReadoutCounts, NumQubits: n, Shots: shots, Counts: counts, Seed: seed, SeedGenerated: generated}, nil
}

func applyMeasure(sv *StateVector, op ir.Op, creg []int, n int, rng *rand.Rand) error {
	qs := op.Qubits
	if len(qs) == 0 {
		qs = make([]int, n)
		for i := range qs {
			qs[i] = i
		}
	}
	for i, q := range qs {
		if q < 0 || q >= n {
			return fmt.Errorf("simulate: MEASURE qubit %d out of range", q)
		}
		bit := sv.MeasureBit(q, rng)
		if err := sv.executionError(); err != nil {
			return err
		}
		dst := q
		if i < len(op.MeasTargets) {
			dst = op.MeasTargets[i]
		}
		if dst < 0 || dst >= len(creg) {
			return fmt.Errorf("simulate: MEASURE target c[%d] out of range", dst)
		}
		creg[dst] = bit
	}
	return nil
}

func evalCond(creg []int, op ir.Op) (bool, error) {
	if op.CondRightBit >= 0 {
		if op.CondCbit < 0 || op.CondCbit >= len(creg) {
			return false, fmt.Errorf("simulate: condition c[%d] out of range", op.CondCbit)
		}
		if op.CondRightBit >= len(creg) {
			return false, fmt.Errorf("simulate: condition c[%d] out of range", op.CondRightBit)
		}
		return creg[op.CondCbit] == creg[op.CondRightBit], nil
	}
	if op.CondCbit < 0 {
		// int(c) == CondEq — little-endian bits
		v := 0
		for i := 0; i < len(creg); i++ {
			if creg[i] != 0 {
				v |= 1 << i
			}
		}
		return v == op.CondEq, nil
	}
	if op.CondCbit >= len(creg) {
		return false, fmt.Errorf("simulate: condition c[%d] out of range", op.CondCbit)
	}
	return creg[op.CondCbit] == op.CondEq, nil
}

func switchDisc(creg []int, op ir.Op) (int, error) {
	if op.CondCbit < 0 {
		v := 0
		for i := 0; i < len(creg); i++ {
			if creg[i] != 0 {
				v |= 1 << i
			}
		}
		return v, nil
	}
	if op.CondCbit >= len(creg) {
		return 0, fmt.Errorf("simulate: SWITCH c[%d] out of range", op.CondCbit)
	}
	return creg[op.CondCbit], nil
}

func formatCond(op ir.Op) string {
	if op.CondRightBit >= 0 {
		return fmt.Sprintf("c[%d]==c[%d]", op.CondCbit, op.CondRightBit)
	}
	if op.CondCbit < 0 {
		return fmt.Sprintf("c==%d", op.CondEq)
	}
	return fmt.Sprintf("c[%d]==%d", op.CondCbit, op.CondEq)
}

func apply(sv *StateVector, op ir.Op) error {
	q, a := op.Qubits, op.Args
	need := func(nq, na int) error {
		if len(q) < nq {
			return fmt.Errorf("simulate: gate %s needs %d qubit(s), got %d", op.Kind, nq, len(q))
		}
		if len(a) < na {
			return fmt.Errorf("simulate: gate %s needs %d angle arg(s), got %d", op.Kind, na, len(a))
		}
		return nil
	}

	switch op.Kind {
	case ir.OpH:
		if err := need(1, 0); err != nil {
			return err
		}
		sv.H(q[0])
	case ir.OpX:
		if err := need(1, 0); err != nil {
			return err
		}
		sv.X(q[0])
	case ir.OpY:
		if err := need(1, 0); err != nil {
			return err
		}
		sv.Y(q[0])
	case ir.OpZ:
		if err := need(1, 0); err != nil {
			return err
		}
		sv.Z(q[0])
	case ir.OpS:
		if err := need(1, 0); err != nil {
			return err
		}
		sv.S(q[0])
	case ir.OpSDG:
		if err := need(1, 0); err != nil {
			return err
		}
		sv.SDG(q[0])
	case ir.OpT:
		if err := need(1, 0); err != nil {
			return err
		}
		sv.T(q[0])
	case ir.OpTDG:
		if err := need(1, 0); err != nil {
			return err
		}
		sv.TDG(q[0])
	case ir.OpSX:
		if err := need(1, 0); err != nil {
			return err
		}
		sv.SX(q[0])
	case ir.OpRX:
		if err := need(1, 1); err != nil {
			return err
		}
		sv.RX(q[0], a[0])
	case ir.OpRY:
		if err := need(1, 1); err != nil {
			return err
		}
		sv.RY(q[0], a[0])
	case ir.OpRZ:
		if err := need(1, 1); err != nil {
			return err
		}
		sv.RZ(q[0], a[0])
	case ir.OpP:
		if err := need(1, 1); err != nil {
			return err
		}
		sv.P(q[0], a[0])
	case ir.OpU:
		if err := need(1, 3); err != nil {
			return err
		}
		sv.U(q[0], a[0], a[1], a[2])
	case ir.OpCNOT:
		if err := need(2, 0); err != nil {
			return err
		}
		sv.CNOT(q[0], q[1])
	case ir.OpCZ:
		if err := need(2, 0); err != nil {
			return err
		}
		sv.CZ(q[0], q[1])
	case ir.OpSWAP:
		if err := need(2, 0); err != nil {
			return err
		}
		sv.SWAP(q[0], q[1])
	case ir.OpISWAP:
		if err := need(2, 0); err != nil {
			return err
		}
		sv.ISWAP(q[0], q[1])
	case ir.OpCRX:
		if err := need(2, 1); err != nil {
			return err
		}
		sv.CRX(q[0], q[1], a[0])
	case ir.OpCRY:
		if err := need(2, 1); err != nil {
			return err
		}
		sv.CRY(q[0], q[1], a[0])
	case ir.OpCRZ:
		if err := need(2, 1); err != nil {
			return err
		}
		sv.CRZ(q[0], q[1], a[0])
	case ir.OpCCX:
		if err := need(3, 0); err != nil {
			return err
		}
		sv.CCX(q[0], q[1], q[2])
	case ir.OpCSWAP:
		if err := need(3, 0); err != nil {
			return err
		}
		sv.CSWAP(q[0], q[1], q[2])
	case ir.OpRESET:
		return fmt.Errorf("simulate: RESET requires stochastic trajectory execution")
	case ir.OpBARRIER:
		// no-op for simulation — only affects optimizer/scheduling.
	default:
		return fmt.Errorf("simulate: unsupported operation %q", op.Kind)
	}
	return sv.executionError()
}

// Print writes a terminal histogram to stdout, in the same visual format
// internal/backends.RunResult.Print uses for real-hardware results, so
// `quell run --backend local` and `quell run --backend ibm` (etc.) output
// look consistent.
func (r *Result) Print() {
	origin := "supplied"
	if r.SeedGenerated {
		origin = "generated"
	}
	fmt.Printf("\nResults — local simulator  (%d shots, %d qubits, seed %d %s)\n\n", r.Shots, r.NumQubits, r.Seed, origin)

	type kv struct {
		k string
		v int
	}
	pairs := make([]kv, 0, len(r.Counts))
	for k, v := range r.Counts {
		pairs = append(pairs, kv{k, v})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].v != pairs[j].v {
			return pairs[i].v > pairs[j].v
		}
		return pairs[i].k < pairs[j].k
	})

	maxCount := 0
	if len(pairs) > 0 {
		maxCount = pairs[0].v
	}
	for _, p := range pairs {
		barLen := 0
		if maxCount > 0 {
			barLen = p.v * 30 / maxCount
		}
		bar := strings.Repeat("█", barLen)
		pct := float64(p.v) / float64(r.Shots) * 100
		fmt.Printf("  |%s⟩  %6.2f%%  %s\n", p.k, pct, bar)
	}
	fmt.Println()
}
