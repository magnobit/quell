package qec

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/portable"
)

const PlanSchema = "quell-logical-plan-v1"

type Operation struct {
	Kind    string `json:"kind"`
	Logical string `json:"logical"`
}
type Noise struct {
	Model       string  `json:"model"`
	X           float64 `json:"x"`
	Y           float64 `json:"y"`
	Z           float64 `json:"z"`
	Measurement float64 `json:"measurement"`
}
type Injection struct {
	Round int    `json:"round"`
	Shot  int    `json:"shot"`
	Qubit int    `json:"qubit"`
	Pauli string `json:"pauli"`
}
type MeasurementFlip struct {
	Round int    `json:"round"`
	Shot  int    `json:"shot"`
	Check string `json:"check"`
}
type Config struct {
	Code             string            `json:"code"`
	Parameter        int               `json:"parameter"`
	Initial          string            `json:"initial"`
	Operations       []Operation       `json:"operations,omitempty"`
	Rounds           int               `json:"rounds"`
	Shots            int               `json:"shots"`
	Seed             int64             `json:"seed"`
	Engine           string            `json:"engine"`
	Decoder          string            `json:"decoder"`
	Decoding         *DecoderOptions   `json:"decoding,omitempty"`
	Noise            Noise             `json:"noise"`
	Injections       []Injection       `json:"injections,omitempty"`
	MeasurementFlips []MeasurementFlip `json:"measurement_flips,omitempty"`
	MemoryBytes      uint64            `json:"memory_bytes"`
}
type LogicalQubit struct {
	ID       string   `json:"id"`
	Encoding string   `json:"encoding_hash"`
	Data     []string `json:"data"`
}
type Procedure struct {
	Operation         Operation `json:"operation"`
	Encoding          string    `json:"encoding_hash"`
	PhysicalProcedure string    `json:"physical_procedure"`
	FaultTolerant     bool      `json:"fault_tolerant"`
}
type Schedule struct {
	IRHash      string   `json:"physical_round_ir_hash"`
	Kind        string   `json:"kind"`
	Ancilla     Qubit    `json:"ancilla"`
	CheckOrder  []string `json:"check_order"`
	RoundSource string   `json:"round_source"`
	Repeat      int      `json:"repeat"`
	Description string   `json:"description"`
}
type Resources struct {
	EstimatedMemoryBytes uint64 `json:"estimated_memory_bytes"`
	RetainedRounds       int    `json:"retained_rounds"`
	WorkUnits            uint64 `json:"work_units"`
	Kind                 string `json:"kind"`
}
type Plan struct {
	Engine            portable.EngineContract `json:"logical_engine_contract"`
	Schema            string                  `json:"schema"`
	Config            Config                  `json:"config"`
	SeedDefaulted     bool                    `json:"seed_defaulted"`
	Code              Code                    `json:"code"`
	CodeHash          string                  `json:"code_hash"`
	Logical           LogicalQubit            `json:"logical"`
	Compiler          string                  `json:"compiler"`
	PhysicalIR        string                  `json:"physical_ir"`
	Structure         Structure               `json:"structure"`
	Capability        portable.Compatibility  `json:"capability"`
	PreparationSource string                  `json:"preparation_source"`
	Preparation       portable.Plan           `json:"preparation_portable_plan"`
	Procedures        []Procedure             `json:"procedures"`
	Schedule          Schedule                `json:"schedule"`
	Resources         Resources               `json:"resources"`
	Hash              string                  `json:"hash"`
}

func hash(value any) (string, error) {
	b, e := json.Marshal(value)
	if e != nil {
		return "", e
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(b)), nil
}
func probability(p float64) bool { return !math.IsNaN(p) && !math.IsInf(p, 0) && p >= 0 && p <= 1 }
func normalize(c Config) (Config, bool, error) {
	defaulted := c.Seed == 0
	if c.Seed == 0 {
		c.Seed = 42
	}
	if c.Engine == "" {
		c.Engine = "pauli-frame"
	}
	if c.Decoder == "" {
		c.Decoder = "none"
	}
	if c.Initial == "" {
		c.Initial = "zero"
	}
	if c.Rounds == 0 {
		c.Rounds = 3
	}
	if c.Shots == 0 {
		c.Shots = 1
	}
	if c.MemoryBytes == 0 {
		c.MemoryBytes = 64 << 20
	}
	if c.Noise.Model == "" {
		c.Noise.Model = "phenomenological-pauli-v1"
	}
	if c.Rounds < 1 || c.Rounds > 128 || c.Shots < 1 || c.Shots > 256 || len(c.Injections)+len(c.MeasurementFlips) > 4096 || len(c.Operations) > 16 || c.MemoryBytes > 256<<20 {
		return c, defaulted, fmt.Errorf("QEC limits: 1..128 rounds, 1..256 shots, <=4096 injections, <=16 operations, <=256 MiB declared budget")
	}
	if c.Engine != "pauli-frame" || c.Decoder != "none" && c.Decoder != "repetition-reference-v1" && c.Decoder != "repetition-mwpm-v1" && c.Decoder != "surface-mwpm-v1" {
		return c, defaulted, fmt.Errorf("unsupported QEC engine/decoder; select none, repetition-reference-v1, repetition-mwpm-v1 or surface-mwpm-v1; no fallback")
	}
	if c.Decoder == "none" && c.Decoding != nil {
		return c, defaulted, fmt.Errorf("decoder options require an explicit decoder")
	}
	if c.Decoder != "none" {
		if c.Rounds > 32 {
			return c, defaulted, fmt.Errorf("decoded experiments support at most 32 syndrome rounds")
		}
		o, e := decoderOptions(c.Decoding)
		if e != nil {
			return c, defaulted, e
		}
		c.Decoding = &o
	}
	if c.Initial != "zero" && c.Initial != "one" && c.Initial != "plus" {
		return c, defaulted, fmt.Errorf("encoded preparation supports zero, one or plus")
	}
	if c.Noise.Model != "phenomenological-pauli-v1" || !probability(c.Noise.X) || !probability(c.Noise.Y) || !probability(c.Noise.Z) || !probability(c.Noise.Measurement) || c.Noise.X+c.Noise.Y+c.Noise.Z > 1 {
		return c, defaulted, fmt.Errorf("require categorical IID Pauli probabilities summing <=1 and independent measurement flip probability in [0,1]; no circuit-level or device noise claim")
	}
	return c, defaulted, nil
}
func preparation(c Code, initial string) string {
	var rows []uint32
	for _, s := range c.Checks {
		x, _, _ := pauli(s.Pauli, c.N)
		if x != 0 {
			rows = append(rows, x)
		}
	}
	if initial == "plus" {
		x, _, _ := pauli(c.LogicalX, c.N)
		rows = append(rows, x)
	}
	var source strings.Builder
	fmt.Fprintf(&source, "Z %d\nZ %d\n", c.N-1, c.N-1) // preserve explicit register width
	for _, row := range reduce(rows, c.N) {
		pivot := 0
		for row&(1<<pivot) == 0 {
			pivot++
		}
		fmt.Fprintf(&source, "H %d\n", pivot)
		for q := pivot + 1; q < c.N; q++ {
			if row&(1<<q) != 0 {
				fmt.Fprintf(&source, "CNOT %d %d\n", pivot, q)
			}
		}
	}
	if initial == "one" {
		source.WriteString(pauliSource(c.LogicalX))
	}
	return source.String()
}
func pauliSource(p string) string {
	var b strings.Builder
	for q, a := range p {
		if a != 'I' {
			fmt.Fprintf(&b, "%c %d\n", a, q)
		}
	}
	return b.String()
}
func schedule(c Code, rounds int) Schedule {
	s := Schedule{Kind: "serial-shared-ancilla-ideal-v1", Ancilla: Qubit{"m0", c.N, -1, -1, "measurement"}, Repeat: rounds, Description: "ordered ideal parity measurements with reset/reused ancilla; not a hook-safe circuit-level FT schedule"}
	var b strings.Builder
	for i, check := range c.Checks {
		s.CheckOrder = append(s.CheckOrder, check.ID)
		fmt.Fprintf(&b, "RESET %d\n", c.N)
		x, _, _ := pauli(check.Pauli, c.N)
		if x != 0 {
			fmt.Fprintf(&b, "H %d\n", c.N)
		}
		for q, a := range check.Pauli {
			if a == 'X' {
				fmt.Fprintf(&b, "CNOT %d %d\n", c.N, q)
			} else if a == 'Z' {
				fmt.Fprintf(&b, "CNOT %d %d\n", q, c.N)
			}
		}
		if x != 0 {
			fmt.Fprintf(&b, "H %d\n", c.N)
		}
		fmt.Fprintf(&b, "MEASURE %d -> c[%d]\n", c.N, i)
	}
	s.RoundSource = b.String()
	return s
}
func Build(ctx context.Context, input Config) (*Plan, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	cfg, defaulted, e := normalize(input)
	if e != nil {
		return nil, e
	}
	code, e := NewCode(ctx, cfg.Code, cfg.Parameter)
	if e != nil {
		return nil, e
	}
	if cfg.Decoder != "none" {
		if e := validateDecoder(code, cfg.Decoder, cfg.Noise, *cfg.Decoding); e != nil {
			return nil, e
		}
		if code.Family == "repetition" {
			for _, inj := range cfg.Injections {
				if inj.Pauli != "I" && inj.Pauli != "X" {
					return nil, fmt.Errorf("repetition decoding does not support injected phase/Y errors")
				}
			}
		}
	}
	p := &Plan{Schema: PlanSchema, Config: cfg, SeedDefaulted: defaulted, Code: code, Compiler: compile.BuildIdentity().PinnedCompiler(), PhysicalIR: compile.IRVersion, Capability: portable.Compatibility{Status: portable.Supported, Reasons: []portable.Reason{}}}
	p.Engine = portable.EngineContract{Name: "qec-pauli-frame-v1", Processor: "cpu", Target: "binary-symplectic-css-phenomenological", MaxQubits: 25, MaxShots: 256, Seeded: true, AdapterStatus: "implemented", Cancellation: "cooperative"}
	p.CodeHash, e = hash(code)
	if e != nil {
		return nil, e
	}
	p.Structure, e = ValidateCode(ctx, code)
	if e != nil {
		return nil, e
	}
	p.Logical = LogicalQubit{ID: "L0", Encoding: p.CodeHash}
	for _, q := range code.Data {
		p.Logical.Data = append(p.Logical.Data, q.ID)
	}
	p.PreparationSource = preparation(code, cfg.Initial)
	for _, op := range cfg.Operations {
		if op.Logical != "L0" || (op.Kind != "I" && op.Kind != "X" && op.Kind != "Z") {
			return nil, fmt.Errorf("unsupported logical operation %s on %s; only ideal I/X/Z on L0 with recorded encoding/procedure", op.Kind, op.Logical)
		}
		source := ""
		if op.Kind == "X" {
			source = pauliSource(code.LogicalX)
		} else if op.Kind == "Z" {
			source = pauliSource(code.LogicalZ)
		}
		p.Procedures = append(p.Procedures, Procedure{op, p.CodeHash, source, false})
		p.PreparationSource += source
	}
	for _, inj := range cfg.Injections {
		if inj.Round < 1 || inj.Round > cfg.Rounds || inj.Shot < -1 || inj.Shot >= cfg.Shots || inj.Qubit < 0 || inj.Qubit >= code.N || len(inj.Pauli) != 1 || !strings.Contains("IXYZ", inj.Pauli) {
			return nil, fmt.Errorf("invalid injection (round 1-based; shot -1 means all shots; data qubits zero-based)")
		}
	}
	for _, f := range cfg.MeasurementFlips {
		valid := false
		for _, s := range code.Checks {
			valid = valid || f.Check == s.ID
		}
		if !valid || f.Round < 1 || f.Round > cfg.Rounds || f.Shot < -1 || f.Shot >= cfg.Shots {
			return nil, fmt.Errorf("invalid measurement flip/check identity")
		}
	}
	records := cfg.Rounds * cfg.Shots
	p.Resources = Resources{uint64(8<<20) + uint64(records)*uint64(1024+8*len(code.Checks)), records, uint64(records) * uint64(code.N+len(code.Checks)+len(cfg.Injections)+len(cfg.MeasurementFlips)), "conservative retained-output/scratch allocation guard, not observed RSS or FT cost"}
	if p.Resources.EstimatedMemoryBytes > cfg.MemoryBytes || p.Resources.WorkUnits > 8_000_000 {
		return nil, fmt.Errorf("QEC resource limit: estimated %d bytes, budget %d, work %d (cap 8000000)", p.Resources.EstimatedMemoryBytes, cfg.MemoryBytes, p.Resources.WorkUnits)
	}
	if cfg.Decoder != "none" {
		p.Resources.EstimatedMemoryBytes += 8 << 20
		p.Resources.WorkUnits += uint64(cfg.Shots) * uint64(1<<cfg.Decoding.MaxDefects)
		p.Resources.Kind += "; includes bounded decoder scratch, excludes process/runtime startup"
		if p.Resources.EstimatedMemoryBytes > cfg.MemoryBytes || p.Resources.WorkUnits > 24_000_000 {
			return nil, fmt.Errorf("decoded experiment resource budget exceeded")
		}
	}
	p.Schedule = schedule(code, cfg.Rounds)
	round, e := parser.ParseContext(ctx, p.PreparationSource+p.Schedule.RoundSource)
	if e != nil {
		return nil, e
	}
	if e = check.Fail(round); e != nil {
		return nil, e
	}
	p.Schedule.IRHash = ir.Hash(ir.Lower(round))
	portablePlan, e := portable.Build(ctx, p.PreparationSource, []portable.Target{{Engine: "stabilizer", Shots: 1, Seed: cfg.Seed}})
	if e != nil {
		return nil, e
	}
	p.Preparation = *portablePlan // retain explicit unsupported device capacity at d=5; no fallback
	p.Hash, e = hash(p)
	if cancel := ctx.Err(); cancel != nil {
		return nil, cancel
	}
	return p, e
}
func ValidatePlan(ctx context.Context, p Plan) error {
	if p.SeedDefaulted && p.Config.Seed != 42 {
		return fmt.Errorf("inconsistent defaulted seed provenance")
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if len(p.PreparationSource) > 65536 || len(p.Schedule.RoundSource) > 65536 || len(p.Code.Checks) > 24 || len(p.Code.Data) > 25 || len(p.Preparation.Variants) > 1 {
		return fmt.Errorf("logical plan envelope exceeds bounded representation")
	}
	saved := p.Hash
	p.Hash = ""
	got, e := hash(p)
	if e != nil || saved != got {
		return fmt.Errorf("logical plan checksum mismatch")
	}
	fresh, e := Build(ctx, p.Config)
	if e != nil {
		return e
	}
	fresh.SeedDefaulted = p.SeedDefaulted
	fresh.Hash = ""
	want, e := hash(fresh)
	if e != nil || want != saved {
		return fmt.Errorf("logical plan differs from compiler/code/encoding/schedule reconstruction")
	}
	return ctx.Err()
}
