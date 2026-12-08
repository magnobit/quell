// Copyright 2026 Magnobit, Inc. All rights reserved.

package simulate

import (
	"context"
	"fmt"
	"math/rand"
	"sort"
	"strconv"
	"strings"

	"github.com/magnobit/quell/internal/ir"
)

// StrategyBatchedTrajectories selects pre-trajectory sampling with batch
// execution (the PTSBE idea): when every noise channel is a Pauli channel
// and the circuit has no mid-circuit measurement or classical control, the
// noise draws do not depend on the state. Each shot's error pattern is
// sampled first, every distinct pattern is simulated once, and all its
// shots are drawn from that one state. The output distribution is exactly
// that of per-shot trajectories; only the random stream differs.
const StrategyBatchedTrajectories = "batched-trajectories"

// MethodBatchedTrajectories labels results produced that way.
const MethodBatchedTrajectories = "statevector-batched-trajectories"

// noiseSite is one place a Pauli error can occur: after op, on qubits,
// with probability p, choosing uniformly among choices (each a Pauli per
// qubit: 0=I, 1=X, 2=Y, 3=Z).
type noiseSite struct {
	op      int
	qubits  []int
	p       float64
	choices [][]byte
}

var (
	oneX   = [][]byte{{1}}
	oneZ   = [][]byte{{3}}
	oneXYZ = [][]byte{{1}, {2}, {3}}
	twoAll = func() [][]byte {
		var out [][]byte
		for k := 1; k < 16; k++ {
			out = append(out, []byte{byte(k % 4), byte(k / 4)})
		}
		return out
	}()
)

// flattenStatic returns the gate ops of a static circuit (PAR expanded,
// BARRIER dropped, terminal full-register MEASURE removed) or an error.
func flattenStatic(p *ir.Program, n int) ([]ir.Op, error) {
	var out []ir.Op
	for i, op := range p.Ops {
		switch op.Kind {
		case ir.OpBARRIER:
		case ir.OpPAR:
			for _, b := range op.Then {
				if b.Kind != ir.OpBARRIER {
					out = append(out, b)
				}
			}
		case ir.OpMEASURE:
			if i != len(p.Ops)-1 || len(op.MeasTargets) > 0 || (len(op.Qubits) != 0 && len(op.Qubits) != n) {
				return nil, fmt.Errorf("%s needs a single terminal full-register MEASURE", StrategyBatchedTrajectories)
			}
		case ir.OpRESET, ir.OpIF, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT:
			return nil, fmt.Errorf("%s does not support %s (use the default trajectory sampler)", StrategyBatchedTrajectories, op.Kind)
		default:
			out = append(out, op)
		}
	}
	return out, nil
}

// pauliSites lists every possible error site, or fails when a channel is
// not a Pauli channel (amplitude damping depends on the state).
func pauliSites(ops []ir.Op, noise NoiseModel) ([]noiseSite, error) {
	if noise.AmplitudeDamping > 0 {
		return nil, fmt.Errorf("%s needs Pauli noise only; amplitude damping depends on the state (use the default sampler or the density-matrix engine)", StrategyBatchedTrajectories)
	}
	for _, r := range noise.Rules {
		if r.Channel == "amplitude_damping" {
			return nil, fmt.Errorf("%s needs Pauli noise only; amplitude damping depends on the state", StrategyBatchedTrajectories)
		}
		if r.Channel == ir.MeasureFlipChannel {
			return nil, fmt.Errorf("%s does not model measure_flip; use the default sampler", StrategyBatchedTrajectories)
		}
		if r.Channel == ir.KrausChannel {
			return nil, fmt.Errorf("%s needs Pauli noise only; KRAUS channel %s may depend on the state (use the default sampler or the density-matrix engine)", StrategyBatchedTrajectories, r.Name)
		}
	}
	var sites []noiseSite
	for i, op := range ops {
		seen := map[int]bool{}
		for _, q := range op.Qubits {
			if seen[q] {
				continue
			}
			seen[q] = true
			add := func(p float64, choices [][]byte) {
				if p > 0 {
					sites = append(sites, noiseSite{i, []int{q}, p, choices})
				}
			}
			add(noise.Depolarizing, oneXYZ)
			add(noise.PhaseDamping, oneZ)
			add(noise.BitFlip, oneX)
			add(noise.PhaseFlip, oneZ)
		}
		for _, r := range noise.Rules {
			if r.P <= 0 || !r.MatchesGate(string(op.Kind)) {
				continue
			}
			if r.TwoQubit() {
				if len(op.Qubits) >= 2 && r.OnQubit(op.Qubits[0]) && r.OnQubit(op.Qubits[1]) {
					sites = append(sites, noiseSite{i, []int{op.Qubits[0], op.Qubits[1]}, r.P, twoAll})
				}
				continue
			}
			seenR := map[int]bool{}
			for _, q := range op.Qubits {
				if seenR[q] || !r.OnQubit(q) {
					continue
				}
				seenR[q] = true
				choices := map[string][][]byte{"depolarizing": oneXYZ, "phase_damping": oneZ, "phase_flip": oneZ, "bit_flip": oneX}[r.Channel]
				sites = append(sites, noiseSite{i, []int{q}, r.P, choices})
			}
		}
	}
	return sites, nil
}

type errorEvent struct {
	site   int
	choice int
}

// BatchedEligible reports why a program cannot use batched trajectories
// (nil when it can).
func BatchedEligible(p *ir.Program, extra NoiseModel) error {
	n := max(1, p.NumQubits)
	ops, err := flattenStatic(p, n)
	if err != nil {
		return err
	}
	noise := MergeNoise(NoiseModel{Depolarizing: p.NoiseDepolarizing, AmplitudeDamping: p.NoiseAmplitudeDamping, PhaseDamping: p.NoisePhaseDamping, BitFlip: p.NoiseBitFlip, ReadoutError: p.NoiseReadout, Rules: p.NoiseRules}, extra)
	_, err = pauliSites(ops, noise)
	return err
}

func runBatchedTrajectories(ctx context.Context, p *ir.Program, shots, n int, noise NoiseModel, seed int64) (*Result, error) {
	ops, err := flattenStatic(p, n)
	if err != nil {
		return nil, err
	}
	sites, err := pauliSites(ops, noise)
	if err != nil {
		return nil, err
	}
	seed, generated := resolveSeed(seed)
	rng := rand.New(rand.NewSource(seed))

	// 1. Pre-sample every shot's error pattern and group identical ones.
	type group struct {
		events []errorEvent
		count  int
	}
	groups := map[string]*group{}
	var order []string
	var key strings.Builder
	for s := 0; s < shots; s++ {
		if s&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		key.Reset()
		var events []errorEvent
		for i, site := range sites {
			if rng.Float64() < site.p {
				c := rng.Intn(len(site.choices))
				events = append(events, errorEvent{i, c})
				key.WriteString(strconv.Itoa(i))
				key.WriteByte(':')
				key.WriteString(strconv.Itoa(c))
				key.WriteByte(',')
			}
		}
		k := key.String()
		g, ok := groups[k]
		if !ok {
			g = &group{events: events}
			groups[k] = g
			order = append(order, k)
		}
		g.count++
	}
	sort.Strings(order) // deterministic simulation order for a given seed

	// 2. Simulate each distinct pattern once and draw all of its shots.
	counts := map[string]int{}
	for _, k := range order {
		g := groups[k]
		sv := newExecutionState(ctx, n)
		next := 0
		for i, op := range ops {
			if err := apply(sv, op); err != nil {
				return nil, err
			}
			for next < len(g.events) && sites[g.events[next].site].op == i {
				site := sites[g.events[next].site]
				for j, which := range site.choices[g.events[next].choice] {
					switch which {
					case 1:
						sv.X(site.qubits[j])
					case 2:
						sv.Y(site.qubits[j])
					case 3:
						sv.Z(site.qubits[j])
					}
				}
				next++
			}
		}
		if err := sv.executionError(); err != nil {
			return nil, err
		}
		drawn, err := sv.sampleContext(ctx, g.count, rng)
		if err != nil {
			return nil, err
		}
		keys := make([]string, 0, len(drawn))
		for b := range drawn {
			keys = append(keys, b)
		}
		sort.Strings(keys)
		for _, b := range keys {
			for v := drawn[b]; v > 0; v-- {
				counts[noise.ApplyReadout(b, rng)]++
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &Result{ExecutionMethod: MethodBatchedTrajectories, NumQubits: n, Shots: shots, Counts: counts, Seed: seed, SeedGenerated: generated, Trajectories: len(order)}, nil
}
