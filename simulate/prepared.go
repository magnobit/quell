package simulate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strings"

	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
)

const MaxPreparedSource = 64 << 10

type PreparedMetadata struct {
	SourceSHA256 string   `json:"source_sha256"`
	IRSHA256     string   `json:"ir_sha256"`
	IRVersion    string   `json:"ir_version"`
	Qubits       int      `json:"qubits"`
	Parameters   []string `json:"parameters"`
}

// PreparedProgram retains checked, unoptimized IR for the local CPU simulator.
// No caller can obtain a mutable reference to the retained IR.
type PreparedProgram struct {
	circuit    *parser.Circuit
	prog       *ir.Program
	metadata   PreparedMetadata
	names      map[string]string
	operations int
}

type BoundProgram struct{ prog *ir.Program }

func Prepare(src string) (*PreparedProgram, error) {
	if len(src) == 0 || len(src) > MaxPreparedSource {
		return nil, fmt.Errorf("prepare: source must be 1..%d bytes", MaxPreparedSource)
	}
	circ, err := parser.Parse(src)
	if err != nil {
		return nil, err
	}
	if err := check.Fail(circ); err != nil {
		return nil, err
	}
	p := ir.Lower(circ)
	if p.NumQubits > MaxQubits() || len(p.Ops) > 10000 {
		return nil, fmt.Errorf("prepare: exceeds CPU circuit limits")
	}
	operations := 0
	var count func([]ir.Op, int) bool
	count = func(ops []ir.Op, depth int) bool {
		if depth > 64 {
			return false
		}
		operations += len(ops)
		if operations > 10000 {
			return false
		}
		for _, op := range ops {
			if op.Body != nil && !count([]ir.Op{*op.Body}, depth+1) {
				return false
			}
			if len(op.Then) > 0 && !count(op.Then, depth+1) {
				return false
			}
			if len(op.Else) > 0 && !count(op.Else, depth+1) {
				return false
			}
			for _, arm := range op.Cases {
				if !count(arm.Body, depth+1) {
					return false
				}
			}
		}
		return true
	}
	if !count(p.Ops, 0) {
		return nil, fmt.Errorf("prepare: exceeds nested operation limits")
	}
	params := ir.UnboundParams(p)
	names := make(map[string]string, len(params))
	for _, name := range params {
		key := strings.ToLower(name)
		if old, ok := names[key]; ok && old != name {
			return nil, fmt.Errorf("prepare: ambiguous parameters %q and %q", old, name)
		}
		names[key] = name
	}
	sourceHash := sha256.Sum256([]byte(src))
	irHash := sha256.Sum256(ir.CanonicalBytes(p))
	return &PreparedProgram{circuit: circ, prog: p, metadata: PreparedMetadata{hex.EncodeToString(sourceHash[:]), hex.EncodeToString(irHash[:]), ir.CanonicalVersion, max(1, p.NumQubits), params}, names: names, operations: operations}, nil
}

func (p *PreparedProgram) Metadata() PreparedMetadata {
	meta := p.metadata
	meta.Parameters = append([]string(nil), meta.Parameters...)
	return meta
}

func (p *PreparedProgram) Bind(values map[string]float64) (*BoundProgram, error) {
	if p == nil || p.prog == nil {
		return nil, fmt.Errorf("bind: nil prepared program")
	}
	bound := make(map[string]float64, len(p.names))
	for supplied, v := range values {
		name, ok := p.names[strings.ToLower(supplied)]
		if !ok {
			return nil, fmt.Errorf("bind: unknown parameter %q", supplied)
		}
		if _, ok := bound[name]; ok {
			return nil, fmt.Errorf("bind: duplicate parameter %q", name)
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("bind: %q must be finite", name)
		}
		bound[name] = v
	}
	if len(p.names) == 0 {
		return &BoundProgram{p.prog}, nil
	}
	prog, err := ir.Bind(p.prog, bound)
	if err != nil {
		return nil, err
	}
	return &BoundProgram{prog}, nil
}

type PreparedRunOptions struct {
	Options
	// MaxMemoryBytes limits the conservative dense CPU workspace estimate.
	// Zero uses 256 MiB. This is not a process RSS limit.
	MaxMemoryBytes uint64
}

func (b *BoundProgram) Execute(ctx context.Context, opt PreparedRunOptions) (*Result, error) {
	if b == nil || b.prog == nil {
		return nil, fmt.Errorf("execute: nil bound program")
	}
	if opt.Shots < 0 || opt.Shots > 100000 {
		return nil, fmt.Errorf("execute: shots must be 0..100000")
	}
	shots := opt.Shots
	if shots == 0 {
		shots = 1000
	}
	if _, err := PlanCPU(b.prog.NumQubits, shots, false, opt.MaxMemoryBytes); err != nil {
		return nil, err
	}

	return RunProgramContext(ctx, b.prog, opt.Options)
}

func estimatedBytes(qubits, shots int) uint64 {
	if shots == 0 {
		shots = 1000
	}
	// Amplitudes, probability buffers, hit counts and conservative output overhead.
	return uint64(48)<<max(1, qubits) + uint64(shots)*256
}

// Evaluate reuses checked parameterized IR for exact static observables.
func (p *PreparedProgram) Evaluate(ctx context.Context, values map[string]float64, names []string, budget uint64) (map[string]float64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil || p.circuit == nil || len(names) < 1 || len(names) > 16 {
		return nil, fmt.Errorf("prepared evaluation requires 1..16 observable names")
	}
	if _, err := PlanCPU(p.prog.NumQubits, 0, true, budget); err != nil {
		return nil, err
	}
	seenMeasurement := false
	for _, op := range p.prog.Ops {
		if op.Kind == ir.OpMEASURE {
			seenMeasurement = true
			continue
		}
		if seenMeasurement && op.Kind != ir.OpBARRIER {
			return nil, fmt.Errorf("prepared exact evaluation requires terminal measurements")
		}
	}
	if p.prog.NoiseDepolarizing != 0 || p.prog.NoiseAmplitudeDamping != 0 || p.prog.NoisePhaseDamping != 0 || p.prog.NoiseBitFlip != 0 || p.prog.NoiseReadout != 0 {
		return nil, fmt.Errorf("prepared exact evaluation requires noiseless input")
	}
	bound, err := p.Bind(values)
	if err != nil {
		return nil, err
	}
	state, err := EvolveUnitaryContext(ctx, bound.prog)
	if err != nil {
		return nil, err
	}
	out := make(map[string]float64, len(names))
	for _, name := range names {
		value, err := ExpectationFromStateContext(ctx, state, p.circuit, name)
		if err != nil {
			return nil, err
		}
		out[name] = value
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
