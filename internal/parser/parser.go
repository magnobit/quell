// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/magnobit/quell/qerr"
)

// Instruction represents a single parsed gate operation.
type Instruction struct {
	Gate     string
	Qubits   []int
	Args     []float64
	ArgNames []string // parallel to Args; non-empty = unbound symbolic param
	// ArgScale and ArgShift (parallel to Args, or nil) make a symbolic angle
	// scale*param + shift, as written in expressions like theta/2 + PI.
	ArgScale   []float64
	ArgShift   []float64
	QubitNames []string
	Line       int // source line number (1-indexed) for diagnostics
	// Classical condition for IF / WHILE / ASSERT.
	// CondRightBit < 0: c[CondCbit]==CondEq (or register c==CondEq when CondCbit < 0).
	// CondRightBit >= 0: c[CondCbit]==c[CondRightBit].
	CondCbit     int
	CondEq       int
	CondRightBit int // -1 = compare to CondEq
	Body         *Instruction
	ThenBody     []Instruction
	ElseBody     []Instruction
	// WHILE: Cond* + ThenBody; MaxIter caps iterations (required).
	MaxIter int
	// SWITCH: Cases arms; CondCbit selects the discriminant bit (or -1 for int(c)).
	Cases []CaseArm
	// MEASURE: optional classical targets parallel to Qubits (empty → c[q]=measure q).
	MeasTargets []int
	// PARAM type annotation (e.g. "angle"); empty = untyped.
	ParamType string
}

// CaseArm is one SWITCH branch. Value is the match integer; Default marks DEFAULT.
type CaseArm struct {
	Value   int
	Default bool
	Body    []Instruction
}

// Circuit is the parsed representation of a .quell source file.
type Circuit struct {
	Instructions []Instruction
	NumQubits    int
	// NumClbits is the classical register width: at least NumQubits, more
	// when MEASURE q -> c[k] or a condition names a higher bit.
	NumClbits int
	// Detectors and LogicalObservables are QEC annotations over classical
	// bits: DETECTOR c[i] c[j] ... declares a parity that is deterministic
	// without noise; OBSERVABLE_INCLUDE k c[i] ... adds bits to logical
	// observable k. They do not change execution.
	Detectors          [][]int
	LogicalObservables [][]int
	QubitNames         map[string]int
	QubitDecls         []QubitDecl // named qubit declarations, in source order — see Macro's doc comment for why this exists alongside QubitNames
	Params             []string    // unbound symbolic angle names declared/used
	Warnings           []string    // non-fatal issues that compile fine but likely indicate mistakes
	Macros             []Macro     // user-defined gate macros declared in this file, in source order
	// Host is program-scope let and rejected assignment statements.
	// It is not a list of quantum instructions and not PARAM names.
	Host []HostDecl
	// Functions are host functions. They are not gate macros and not IR ops.
	Functions []FnDecl
	// Quantum holds kernels. Calls are inlined into Instructions.
	Quantum []QuantumFn
	// Registers are statically sized qubit collections.
	Registers []QubitRegister
	// Observables are classical values beside the circuit, not IR ops.
	Observables []ObservableDecl
	// Local-sim noise (from NOISE directives). Compile targets ignore these.
	NoiseDepolarizing     float64
	NoiseAmplitudeDamping float64
	NoisePhaseDamping     float64
	NoiseBitFlip          float64
	NoiseReadout          float64
	// NoiseRules are scoped channels (NOISE ... ON ... AT ...) and the
	// channels with no unscoped field (phase_flip, depolarizing2).
	NoiseRules []NoiseRule
}

// Macro describes one `gate NAME p0 p1 { ... }` macro declared in the
// source, for tooling (hover, completion, go-to-definition) that needs to
// resolve a macro invocation back to where it was defined. Macros are
// expanded away during Parse — Instructions never contains the invocation
// in its original form — so this is the only place that information survives.
type Macro struct {
	Name   string
	Params []string
	Line   int // 1-indexed source line of the "gate NAME ... {" header
}

// QubitDecl is one named qubit declared via a "qubit name1, name2" line, for
// the same reason Macro exists: QubitNames alone (name -> index) has no
// line number, and tooling needs one for hover/go-to-definition/rename.
type QubitDecl struct {
	Name string
	Line int // 1-indexed source line of its "qubit ..." declaration
}

// gateDef is a user-defined macro expanded at parse time (not a runtime call).
type gateDef struct {
	params []string
	angles []string // angle parameters: gate name(theta, phi) a b { ... }
	body   []string // one Quell statement per entry
	line   int      // 1-indexed source line of the "gate NAME ... {" header
}

// GateSpec encodes the expected qubit and float-argument count per gate.
// Qubits == -1 means variadic (MEASURE and BARRIER accept 0 or more qubits).
// Exported for tooling (e.g. the LSP's hover/completion) that needs the same
// canonical gate list the parser itself validates against.
type GateSpec struct{ Qubits, Args int }

// GateArity is the canonical table of built-in gates and their arity — the
// single source of truth also used by Parse's own validation below.
var GateArity = map[string]GateSpec{
	"H":       {1, 0},
	"X":       {1, 0},
	"Y":       {1, 0},
	"Z":       {1, 0},
	"S":       {1, 0},
	"T":       {1, 0},
	"SDG":     {1, 0},
	"TDG":     {1, 0},
	"SX":      {1, 0},
	"RX":      {1, 1},
	"RY":      {1, 1},
	"RZ":      {1, 1},
	"P":       {1, 1},
	"U":       {1, 3},
	"CNOT":    {2, 0},
	"CZ":      {2, 0},
	"SWAP":    {2, 0},
	"ISWAP":   {2, 0},
	"CRX":     {2, 1},
	"CRY":     {2, 1},
	"CRZ":     {2, 1},
	"CCX":     {3, 0},
	"CSWAP":   {3, 0},
	"MEASURE": {-1, 0},
	"BARRIER": {-1, 0},
	"RESET":   {1, 0},
}

const validGateNames = "H X Y Z S T SDG TDG SX SXDG RX RY RZ P U CNOT CZ CY CH CP SWAP ISWAP CRX CRY CRZ RXX RYY RZZ CCX CSWAP MCX MCZ EXP_PAULI MEASURE BARRIER RESET IF FOR WHILE SWITCH PAR INV ASSERT"

// simulatorMaxQubits is the maximum supported by the QubitLabs browser simulator.
const simulatorMaxQubits = 12

// depthWarnThreshold is the circuit depth at which we warn about hardware decoherence.
const depthWarnThreshold = 100

// Conditions: c[i]==v | c[i]==c[j] | c==v
var (
	condBitEqInt = regexp.MustCompile(`(?i)^c\[(\d+)\]\s*==\s*(\d+)$`)
	condBitEqBit = regexp.MustCompile(`(?i)^c\[(\d+)\]\s*==\s*c\[(\d+)\]$`)
	condRegEqInt = regexp.MustCompile(`(?i)^c\s*==\s*(\d+)$`)

	condExpr = `(?:c\[\d+\]\s*==\s*(?:c\[\d+\]|\d+)|c\s*==\s*\d+)`

	elseHeadRe    = regexp.MustCompile(`(?i)^ELSE\s*\{\s*(.*)$`)
	forHeadRe     = regexp.MustCompile(`(?i)^FOR\s+(\w+)\s+IN\s+(\d+)\s*\.\.\s*(\d+)\s*\{\s*(.*)$`)
	caseHeadRe    = regexp.MustCompile(`(?i)^CASE\s+(\d+)\s*:\s*(.*)$`)
	defaultHeadRe = regexp.MustCompile(`(?i)^DEFAULT\s*:\s*(.*)$`)
	parHeadRe     = regexp.MustCompile(`(?i)^PAR\s*\{\s*(.*)$`)
	invHeadRe     = regexp.MustCompile(`(?i)^INV\s*\{\s*(.*)$`)
	assertRe      = regexp.MustCompile(`(?i)^ASSERT\s+(.+)$`)
	measArrowRe   = regexp.MustCompile(`(?i)^MEASURE\s+(.+?)\s*->\s*(.+)$`)
	paramTypedRe  = regexp.MustCompile(`(?i)^PARAM\s+(\w+)\s*:\s*(\w+)\s*$`)
)

func init() {
	ifLineRe = regexp.MustCompile(`(?i)^IF\s+(` + condExpr + `)\s+(.+)$`)
	ifBlockHeadRe = regexp.MustCompile(`(?i)^IF\s+(` + condExpr + `)\s*\{\s*(.*)$`)
	whileHeadRe = regexp.MustCompile(`(?i)^WHILE\s+(` + condExpr + `)\s+MAX\s+(\d+)\s*\{\s*(.*)$`)
	switchHeadRe = regexp.MustCompile(`(?i)^SWITCH\s+(c(?:\[\d+\])?)\s*\{\s*(.*)$`)
}

var (
	ifLineRe      *regexp.Regexp
	ifBlockHeadRe *regexp.Regexp
	whileHeadRe   *regexp.Regexp
	switchHeadRe  *regexp.Regexp
)

// parseCond parses a classical condition expression.
// Returns cbit (-1 = whole register c), eq, rightBit (-1 = int compare).
func parseCond(expr string) (cbit, eq, rightBit int, err error) {
	expr = strings.TrimSpace(expr)
	rightBit = -1
	if m := condBitEqBit.FindStringSubmatch(expr); m != nil {
		a, _ := strconv.Atoi(m[1])
		b, _ := strconv.Atoi(m[2])
		return a, 0, b, nil
	}
	if m := condBitEqInt.FindStringSubmatch(expr); m != nil {
		a, _ := strconv.Atoi(m[1])
		v, _ := strconv.Atoi(m[2])
		return a, v, -1, nil
	}
	if m := condRegEqInt.FindStringSubmatch(expr); m != nil {
		v, _ := strconv.Atoi(m[1])
		return -1, v, -1, nil
	}
	return 0, 0, -1, fmt.Errorf("invalid condition %q — use c[i]==v, c[i]==c[j], or c==v", expr)
}

// Parse parses Quell source code and returns a Circuit.
//
// Named qubit declarations:
//
//	qubit alice          → alice=0
//	qubit bob, charlie   → bob=1, charlie=2
//
// Rotation-gate angles may use PI notation: PI/2, 2*PI, or plain floats.
// Angle arguments come before qubit indices (e.g. RX PI/2 0).
//
// Non-fatal semantic issues are returned in Circuit.Warnings.
func Parse(src string) (*Circuit, error) {
	return ParseContext(context.Background(), src)
}

// ParseContext parses source with cancellation between source statements.
func ParseContext(ctx context.Context, src string) (*Circuit, error) {
	return parseContext(ctx, src, nil)
}

var errEmptyCircuit = errors.New("empty circuit: no gate instructions found")

func parseContext(ctx context.Context, src string, trace *macroTrace) (*Circuit, error) {
	frame, _ := ctx.Value(parseLimitKey{}).(parseLimitFrame)
	if frame.work == nil {
		frame.work = &parseWork{}
	}
	frame.depth++
	if len(src) > 1<<20 || frame.depth > 64 {
		return nil, fmt.Errorf("parser source/depth resource limit exceeded")
	}
	ctx = context.WithValue(ctx, parseLimitKey{}, frame)

	var instructions []Instruction
	maxQubit := -1
	maxCbit := -1 // classical bits are sized separately from qubits
	var detectors, logicalObs [][]int
	namedQubits := map[string]int{}
	var qubitDecls []QubitDecl // source order — a map here would lose ordering among names declared on the same line
	nextNamedIdx := 0
	paramSet := map[string]bool{}
	var host []HostDecl
	var fns []FnDecl
	var quantum []QuantumFn
	qfns := map[string]*QuantumFn{}
	regs := map[string]QubitRegister{}
	var observables []ObservableDecl
	gateDefs := map[string]gateDef{}
	krausDefs := map[string]NoiseRule{}
	if outer, ok := ctx.Value(inheritedGatesKey{}).(map[string]gateDef); ok {
		// A nested block (gate body, FOR, IF, PAR, INV) sees the enclosing
		// program's gate definitions.
		for k, v := range outer {
			gateDefs[k] = v
		}
	}
	ctx = context.WithValue(ctx, inheritedGatesKey{}, gateDefs)
	noiseDep := 0.0
	noiseAmp := 0.0
	noisePhase := 0.0
	noiseBit := 0.0
	noiseReadout := 0.0
	var noiseRules []NoiseRule

	// Nested bodies (FOR, gate expansion) see the enclosing program's gates,
	// quantum fns, named qubits and registers. They are copied in, so a
	// definition made inside a body stays local to that body.
	if outer, ok := ctx.Value(scopeKey{}).(*scopeDefs); ok && outer != nil {
		for k, v := range outer.gates {
			gateDefs[k] = v
		}
		for k, v := range outer.qfns {
			qfns[k] = v
		}
		for k, v := range outer.named {
			namedQubits[k] = v
			if v >= nextNamedIdx {
				nextNamedIdx = v + 1
			}
		}
		for k, v := range outer.regs {
			regs[k] = v
		}
	}
	ctx = context.WithValue(ctx, scopeKey{}, &scopeDefs{gates: gateDefs, qfns: qfns, named: namedQubits, regs: regs})

	allLines := strings.Split(src, "\n")
	i := 0

	for i < len(allLines) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lineNum := i + 1
		raw := allLines[i]
		i++
		if ci := strings.Index(raw, "//"); ci >= 0 {
			raw = raw[:ci]
		}
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}

		tokens := strings.Fields(line)
		if word, ok := hostOnlyWord(tokens[0]); ok {
			return nil, hostOnlyRejected(lineNum, word)
		}
		keyword := strings.ToUpper(tokens[0])

		// NOISE depolarizing 0.01 | amplitude_damping | phase_damping | bit_flip | readout
		if keyword == "NOISE" && len(tokens) >= 2 {
			if def, ok := krausDefs[strings.ToUpper(tokens[1])]; ok {
				rule, err := scopeKraus(def, tokens[2:], namedQubits, lineNum)
				if err != nil {
					return nil, err
				}
				noiseRules = append(noiseRules, rule)
				continue
			}
		}
		if keyword == "KRAUS" {
			rule, err := parseKrausDecl(line, allLines, &i)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNum, err)
			}
			if _, dup := krausDefs[rule.Name]; dup {
				return nil, fmt.Errorf("line %d: channel %s is already declared", lineNum, rule.Name)
			}
			krausDefs[rule.Name] = rule
			continue
		}
		if keyword == "NOISE" {
			if len(tokens) < 3 {
				return nil, fmt.Errorf("line %d: NOISE expects <model> <rate> (e.g. NOISE depolarizing 0.01)", lineNum)
			}
			model := strings.ToLower(strings.ReplaceAll(tokens[1], "-", "_"))
			rate, err := strconv.ParseFloat(tokens[2], 64)
			if err != nil || math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate > 1 {
				return nil, fmt.Errorf("line %d: NOISE rate must be a float in [0,1], got %q", lineNum, tokens[2])
			}
			if ch := canonicalNoiseChannel(model); len(tokens) > 3 || ch == "phase_flip" || ch == "depolarizing2" || ch == MeasureFlipChannel {
				rule, err := parseNoiseRule(model, rate, tokens[3:], namedQubits, lineNum)
				if err != nil {
					return nil, err
				}
				if rule.Channel == MeasureFlipChannel && len(rule.Gates) > 0 {
					return nil, fmt.Errorf("line %d: measure_flip applies to MEASURE results; scope it with AT <qubits>, not ON", lineNum)
				}
				if rate > 0 {
					noiseRules = append(noiseRules, rule)
				}
				continue
			}
			switch model {
			case "depolarizing", "depolarising", "dep":
				noiseDep = rate
			case "amplitude_damping", "amp", "t1":
				noiseAmp = rate
			case "phase_damping", "dephasing", "t2":
				noisePhase = rate
			case "bit_flip", "bitflip":
				noiseBit = rate
			case "readout", "readout_error", "spam":
				noiseReadout = rate
			default:
				return nil, fmt.Errorf("line %d: unknown noise model %q (depolarizing|amplitude_damping|phase_damping|bit_flip|readout)", lineNum, tokens[1])
			}
			continue
		}

		// UNITARY name q0 [q1 [q2]] = [[...]] — exact decomposition, used like a gate
		if keyword == "UNITARY" {
			start := lineNum
			before := i
			name, def, err := parseUnitaryDecl(line, allLines, &i)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNum, err)
			}
			lineNum += i - before
			if _, builtin := GateArity[name]; builtin {
				return nil, fmt.Errorf("line %d: cannot redefine built-in gate %s", start, name)
			}
			if _, dup := gateDefs[name]; dup {
				return nil, fmt.Errorf("line %d: gate %s is already defined", start, name)
			}
			def.line = start
			gateDefs[name] = def
			trace.add(start, start, true)
			continue
		}

		// gate name p0 p1 { … } — macro expanded at parse time
		if keyword == "GATE" {
			name, def, err := parseGateDefLines(tokens, line, allLines, &i, lineNum)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNum, err)
			}
			if _, builtin := GateArity[name]; builtin {
				return nil, fmt.Errorf("line %d: cannot redefine built-in gate %s", lineNum, name)
			}
			gateDefs[name] = def
			trace.add(lineNum, lineNum, true)
			continue
		}

		// PARAM theta [, phi]  or  PARAM theta : angle
		if keyword == "PARAM" {
			if m := paramTypedRe.FindStringSubmatch(line); m != nil {
				name, typ := m[1], strings.ToLower(m[2])
				if !isIdent(name) {
					return nil, fmt.Errorf("line %d: invalid param name %q", lineNum, name)
				}
				switch typ {
				case "angle", "float", "real":
					// accepted type annotations (documentation / future binding)
				default:
					return nil, fmt.Errorf("line %d: unknown PARAM type %q (angle|float|real)", lineNum, m[2])
				}
				paramSet[name] = true
				continue
			}
			for _, tok := range tokens[1:] {
				name := strings.Trim(tok, ", \t")
				if name == "" {
					continue
				}
				if !isIdent(name) {
					return nil, fmt.Errorf("line %d: invalid param name %q", lineNum, name)
				}
				paramSet[name] = true
			}
			continue
		}

		if keyword == "OBSERVABLE" {
			ob, err := parseObservable(line, lineNum)
			if err != nil {
				return nil, err
			}
			for _, prev := range observables {
				if prev.Name == ob.Name {
					return nil, fmt.Errorf("line %d: duplicate observable %q", lineNum, ob.Name)
				}
			}
			observables = append(observables, ob)
			continue
		}

		if isQuantumFnLine(line) {
			qfn, err := parseQuantumAt(allLines, &i, line, lineNum)
			if err != nil {
				return nil, err
			}
			if _, exists := qfns[qfn.Name]; exists {
				return nil, fmt.Errorf("line %d: duplicate quantum fn %q", lineNum, qfn.Name)
			}
			cp := qfn
			qfns[qfn.Name] = &cp
			quantum = append(quantum, qfn)
			if trace != nil {
				source := quantumSource{line, lineNum, len(raw) - len(strings.TrimLeft(raw, " \t")) + 1}
				trace.addQuantum(&qfn, source, source.column+qfn.nameColumn-1, true)
			}
			continue
		}
		if isFnLine(line) {
			if len(fns) >= MaxFunctions {
				return nil, qerr.New(qerr.KindParse, qerr.Diagnostic{
					Code: qerr.CodeLimit, Severity: qerr.SeverityError,
					Message: fmt.Sprintf("more than %d host functions", MaxFunctions),
					Line:    lineNum, Column: 1, EndLine: lineNum, EndColumn: 2,
					SuggestedFix: "Split the program. Host functions are a single file-level list.",
					DocsURL:      qerr.DocsHostFunctions,
				})
			}
			fn, err := parseFunctionAt(allLines, &i, line, lineNum)
			if err != nil {
				return nil, err
			}
			fns = append(fns, fn)
			continue
		}
		if isReturnLine(line) {
			return nil, fnSyntax(lineNum, 1, 7, "return is only allowed inside fn", "Move return into a function body.")
		}

		// let name: type = expr — host local, not a gate and not a PARAM.
		if keyword == "LET" || strings.HasPrefix(strings.ToLower(line), "let ") || strings.HasPrefix(strings.ToLower(line), "let\t") {
			if len(host) >= MaxHostDecls {
				return nil, qerr.New(qerr.KindParse, qerr.Diagnostic{
					Code: qerr.CodeLimit, Severity: qerr.SeverityError,
					Message: fmt.Sprintf("more than %d host declarations", MaxHostDecls),
					Line:    lineNum, Column: 1, EndLine: lineNum, EndColumn: 2,
					SuggestedFix: "Split the program. Phase 3 locals are a single file-level list.",
				})
			}
			decl, err := parseHostLetAt(allLines, &i, line, lineNum)
			if err != nil {
				return nil, err
			}
			host = append(host, decl)
			continue
		}

		if decl, ok, err := parseAssignLine(line, lineNum); ok {
			if err != nil {
				return nil, err
			}
			host = append(host, decl)
			continue
		}

		// FOR i IN 0..3 { … } — inclusive range, unrolled at parse time
		if keyword == "FOR" {
			m := forHeadRe.FindStringSubmatch(line)
			if m == nil {
				return nil, fmt.Errorf("line %d: invalid FOR — use FOR i IN 0..3 { ... }", lineNum)
			}
			varName := m[1]
			lo, _ := strconv.Atoi(m[2])
			hi, _ := strconv.Atoi(m[3])
			if hi < lo {
				return nil, fmt.Errorf("line %d: FOR range %d..%d is empty/invalid", lineNum, lo, hi)
			}
			if hi-lo > 64 {
				return nil, fmt.Errorf("line %d: FOR range too large (max 65 iterations)", lineNum)
			}
			bodyLines, err := readBraceBlockLines(allLines, &i, m[4])
			if err != nil {
				return nil, fmt.Errorf("line %d: FOR: %w", lineNum, err)
			}
			for v := lo; v <= hi; v++ {
				expanded := expandLoopVar(bodyLines, varName, v)
				sub, err := ParseContext(ctx, expanded)
				if err != nil {
					return nil, fmt.Errorf("line %d: FOR body (i=%d): %w", lineNum, v, err)
				}
				if err := noNestedHost(sub, lineNum, "FOR"); err != nil {
					return nil, err
				}
				for _, inst := range sub.Instructions {
					for _, q := range inst.Qubits {
						if q > maxQubit {
							maxQubit = q
						}
					}
					trackIFQubits(&inst, &maxQubit, &maxCbit, paramSet)
					if err := chargeParseWork(frame.work); err != nil {
						return nil, err
					}
					instructions = append(instructions, inst)
				}
			}
			continue
		}

		// WHILE <cond> MAX n { … }
		if keyword == "WHILE" {
			m := whileHeadRe.FindStringSubmatch(line)
			if m == nil {
				return nil, fmt.Errorf("line %d: invalid WHILE — use WHILE c[i]==v MAX n { ... }", lineNum)
			}
			cbit, eq, rightBit, err := parseCond(m[1])
			if err != nil {
				return nil, fmt.Errorf("line %d: WHILE: %w", lineNum, err)
			}
			maxIt, _ := strconv.Atoi(m[2])
			if maxIt < 1 || maxIt > 256 {
				return nil, fmt.Errorf("line %d: WHILE MAX must be 1..256", lineNum)
			}
			bodyLines, err := readBraceBlockLines(allLines, &i, m[3])
			if err != nil {
				return nil, fmt.Errorf("line %d: WHILE: %w", lineNum, err)
			}
			bodyCirc, err := ParseContext(ctx, strings.Join(bodyLines, "\n")+"\n")
			if err != nil {
				return nil, fmt.Errorf("line %d: WHILE body: %w", lineNum, err)
			}
			if err := noNestedHost(bodyCirc, lineNum, "WHILE"); err != nil {
				return nil, err
			}
			for _, inst := range bodyCirc.Instructions {
				if inst.Gate == "WHILE" {
					return nil, fmt.Errorf("line %d: nested WHILE not supported", lineNum)
				}
				trackIFQubits(&inst, &maxQubit, &maxCbit, paramSet)
			}
			trackCondQubits(cbit, rightBit, &maxCbit)
			if err := chargeParseWork(frame.work); err != nil {
				return nil, err
			}
			instructions = append(instructions, Instruction{
				Gate: "WHILE", CondCbit: cbit, CondEq: eq, CondRightBit: rightBit, MaxIter: maxIt,
				ThenBody: bodyCirc.Instructions, Line: lineNum,
			})
			continue
		}

		// SWITCH c[i] | c { CASE n: … DEFAULT: … }
		if keyword == "SWITCH" {
			m := switchHeadRe.FindStringSubmatch(line)
			if m == nil {
				return nil, fmt.Errorf("line %d: invalid SWITCH — use SWITCH c[i] { CASE 0: … DEFAULT: … }", lineNum)
			}
			disc := strings.TrimSpace(m[1])
			cbit := -1
			if strings.EqualFold(disc, "c") {
				cbit = -1
			} else if cm := regexp.MustCompile(`(?i)^c\[(\d+)\]$`).FindStringSubmatch(disc); cm != nil {
				cbit, _ = strconv.Atoi(cm[1])
			} else {
				return nil, fmt.Errorf("line %d: SWITCH discriminant must be c or c[i]", lineNum)
			}
			bodyLines, err := readBraceBlockLines(allLines, &i, m[2])
			if err != nil {
				return nil, fmt.Errorf("line %d: SWITCH: %w", lineNum, err)
			}
			cases, err := parseSwitchCases(ctx, bodyLines, lineNum, &maxQubit, &maxCbit, paramSet)
			if err != nil {
				return nil, err
			}
			trackCondQubits(cbit, -1, &maxCbit)
			if err := chargeParseWork(frame.work); err != nil {
				return nil, err
			}
			instructions = append(instructions, Instruction{
				Gate: "SWITCH", CondCbit: cbit, CondRightBit: -1, Cases: cases, Line: lineNum,
			})
			continue
		}

		// INV { … } — the inverse (adjoint) of a block of gates
		if keyword == "INV" || strings.HasPrefix(keyword, "INV{") {
			m := invHeadRe.FindStringSubmatch(line)
			if m == nil {
				return nil, fmt.Errorf("line %d: invalid INV — use INV { GATE …; … }", lineNum)
			}
			bodyLines, err := readBraceBlockLines(allLines, &i, m[1])
			if err != nil {
				return nil, fmt.Errorf("line %d: INV: %w", lineNum, err)
			}
			bodyCirc, err := ParseContext(ctx, strings.Join(bodyLines, "\n")+"\n")
			if err != nil {
				return nil, fmt.Errorf("line %d: INV body: %w", lineNum, err)
			}
			if err := noNestedHost(bodyCirc, lineNum, "INV"); err != nil {
				return nil, err
			}
			inverse, err := adjointInstructions(bodyCirc.Instructions, lineNum)
			if err != nil {
				return nil, fmt.Errorf("%w (INV takes unitary gates only)", err)
			}
			for j := range inverse {
				trackIFQubits(&inverse[j], &maxQubit, &maxCbit, paramSet)
				if err := chargeParseWork(frame.work); err != nil {
					return nil, err
				}
			}
			instructions = append(instructions, inverse...)
			continue
		}

		// PAR { … } — commuting parallel layer (sim runs sequentially; depth = 1 layer)
		if keyword == "PAR" {
			m := parHeadRe.FindStringSubmatch(line)
			if m == nil {
				return nil, fmt.Errorf("line %d: invalid PAR — use PAR { GATE …; … }", lineNum)
			}
			bodyLines, err := readBraceBlockLines(allLines, &i, m[1])
			if err != nil {
				return nil, fmt.Errorf("line %d: PAR: %w", lineNum, err)
			}
			bodyCirc, err := ParseContext(ctx, strings.Join(bodyLines, "\n")+"\n")
			if err != nil {
				return nil, fmt.Errorf("line %d: PAR body: %w", lineNum, err)
			}
			if err := noNestedHost(bodyCirc, lineNum, "PAR"); err != nil {
				return nil, err
			}
			seenQ := map[int]int{} // qubit -> source line of the gate that uses it
			for j := range bodyCirc.Instructions {
				inst := &bodyCirc.Instructions[j]
				switch inst.Gate {
				case "IF", "WHILE", "SWITCH", "PAR", "MEASURE", "ASSERT":
					return nil, fmt.Errorf("line %d: PAR body cannot contain %s", lineNum, inst.Gate)
				}
				for _, q := range inst.Qubits {
					// Core gates expanded from one standard-library gate share its line.
					if prev, ok := seenQ[q]; ok && prev != inst.Line {
						return nil, fmt.Errorf("line %d: PAR body has overlapping qubit %d — gates must be disjoint", lineNum, q)
					}
					seenQ[q] = inst.Line
					if q > maxQubit {
						maxQubit = q
					}
				}
				trackIFQubits(inst, &maxQubit, &maxCbit, paramSet)
			}
			if err := chargeParseWork(frame.work); err != nil {
				return nil, err
			}
			instructions = append(instructions, Instruction{
				Gate: "PAR", ThenBody: bodyCirc.Instructions, CondRightBit: -1, Line: lineNum,
			})
			continue
		}

		// ASSERT <cond> — local sim only
		if keyword == "ASSERT" {
			m := assertRe.FindStringSubmatch(line)
			if m == nil {
				return nil, fmt.Errorf("line %d: invalid ASSERT — use ASSERT c[i]==v", lineNum)
			}
			cbit, eq, rightBit, err := parseCond(m[1])
			if err != nil {
				return nil, fmt.Errorf("line %d: ASSERT: %w", lineNum, err)
			}
			trackCondQubits(cbit, rightBit, &maxCbit)
			if err := chargeParseWork(frame.work); err != nil {
				return nil, err
			}
			instructions = append(instructions, Instruction{
				Gate: "ASSERT", CondCbit: cbit, CondEq: eq, CondRightBit: rightBit, Line: lineNum,
			})
			continue
		}

		// DETECTOR c[i] c[j] ...  /  OBSERVABLE_INCLUDE k c[i] ...
		if keyword == "DETECTOR" || keyword == "OBSERVABLE_INCLUDE" {
			args := tokens[1:]
			k := -1
			if keyword == "OBSERVABLE_INCLUDE" {
				if len(args) == 0 {
					return nil, fmt.Errorf("line %d: OBSERVABLE_INCLUDE needs an observable index and classical bits (OBSERVABLE_INCLUDE 0 c[4] c[7])", lineNum)
				}
				v, err := strconv.Atoi(args[0])
				if err != nil || v < 0 || v > 63 {
					return nil, fmt.Errorf("line %d: OBSERVABLE_INCLUDE index must be 0..63", lineNum)
				}
				k, args = v, args[1:]
			}
			if len(args) == 0 {
				return nil, fmt.Errorf("line %d: %s needs at least one classical bit c[i]", lineNum, keyword)
			}
			var bits []int
			for _, a := range args {
				m := cbitTargetRe.FindStringSubmatch(strings.TrimRight(a, ","))
				if m == nil {
					return nil, fmt.Errorf("line %d: %s takes classical bits written c[i], got %q", lineNum, keyword, a)
				}
				b, _ := strconv.Atoi(m[1])
				if b > maxCbit {
					maxCbit = b
				}
				bits = append(bits, b)
			}
			if k < 0 {
				detectors = append(detectors, bits)
			} else {
				for len(logicalObs) <= k {
					logicalObs = append(logicalObs, nil)
				}
				logicalObs[k] = append(logicalObs[k], bits...)
			}
			continue
		}

		// MEASURE q -> c[i]  (or MEASURE q0 q1 -> c[0] c[1])
		if keyword == "MEASURE" {
			if m := measArrowRe.FindStringSubmatch(line); m != nil {
				leftCirc, err := ParseContext(ctx, "MEASURE "+strings.TrimSpace(m[1])+"\n")
				if err != nil {
					return nil, fmt.Errorf("line %d: MEASURE: %w", lineNum, err)
				}
				if len(leftCirc.Instructions) != 1 || leftCirc.Instructions[0].Gate != "MEASURE" {
					return nil, fmt.Errorf("line %d: MEASURE left side must be qubit list", lineNum)
				}
				left := leftCirc.Instructions[0]
				targets, err := parseMeasTargets(m[2], len(left.Qubits))
				if err != nil {
					return nil, fmt.Errorf("line %d: MEASURE: %w", lineNum, err)
				}
				for _, q := range left.Qubits {
					if q > maxQubit {
						maxQubit = q
					}
				}
				for _, t := range targets {
					if t > maxCbit {
						maxCbit = t
					}
				}
				if err := chargeParseWork(frame.work); err != nil {
					return nil, err
				}
				instructions = append(instructions, Instruction{
					Gate: "MEASURE", Qubits: left.Qubits, QubitNames: left.QubitNames,
					MeasTargets: targets, CondRightBit: -1, Line: lineNum,
				})
				continue
			}
		}

		// Lowercase if is a host conditional, never QPU IF and never a gate.
		if isHostIfStatement(line) {
			return nil, hostIfStatementRejected(lineNum)
		}

		// IF — block form or line form. Only uppercase IF (and other casings
		// that are not the exact keyword "if") stay on this path.
		if keyword == "IF" {
			if m := ifBlockHeadRe.FindStringSubmatch(line); m != nil {
				cbit, eq, rightBit, err := parseCond(m[1])
				if err != nil {
					return nil, fmt.Errorf("line %d: IF: %w", lineNum, err)
				}
				thenLines, err := readBraceBlockLines(allLines, &i, m[2])
				if err != nil {
					return nil, fmt.Errorf("line %d: IF: %w", lineNum, err)
				}
				thenCirc, err := ParseContext(ctx, strings.Join(thenLines, "\n")+"\n")
				if err != nil {
					return nil, fmt.Errorf("line %d: IF then-body: %w", lineNum, err)
				}
				if err := noNestedHost(thenCirc, lineNum, "IF"); err != nil {
					return nil, err
				}
				for j := range thenCirc.Instructions {
					if thenCirc.Instructions[j].Gate == "MEASURE" {
						return nil, fmt.Errorf("line %d: IF body cannot contain MEASURE", lineNum)
					}
					trackIFQubits(&thenCirc.Instructions[j], &maxQubit, &maxCbit, paramSet)
				}
				var elseBody []Instruction
				for i < len(allLines) {
					peek := strings.TrimSpace(allLines[i])
					if ci := strings.Index(peek, "//"); ci >= 0 {
						peek = strings.TrimSpace(peek[:ci])
					}
					if peek == "" {
						i++
						continue
					}
					if em := elseHeadRe.FindStringSubmatch(peek); em != nil {
						i++
						elseLines, err := readBraceBlockLines(allLines, &i, em[1])
						if err != nil {
							return nil, fmt.Errorf("line %d: ELSE: %w", lineNum, err)
						}
						elseCirc, err := ParseContext(ctx, strings.Join(elseLines, "\n")+"\n")
						if err != nil {
							return nil, fmt.Errorf("line %d: ELSE body: %w", lineNum, err)
						}
						if err := noNestedHost(elseCirc, lineNum, "ELSE"); err != nil {
							return nil, err
						}
						for j := range elseCirc.Instructions {
							if elseCirc.Instructions[j].Gate == "MEASURE" {
								return nil, fmt.Errorf("line %d: ELSE body cannot contain MEASURE", lineNum)
							}
							trackIFQubits(&elseCirc.Instructions[j], &maxQubit, &maxCbit, paramSet)
						}
						elseBody = elseCirc.Instructions
					}
					break
				}
				trackCondQubits(cbit, rightBit, &maxCbit)
				if err := chargeParseWork(frame.work); err != nil {
					return nil, err
				}
				instructions = append(instructions, Instruction{
					Gate: "IF", CondCbit: cbit, CondEq: eq, CondRightBit: rightBit,
					ThenBody: thenCirc.Instructions, ElseBody: elseBody, Line: lineNum,
				})
				continue
			}

			m := ifLineRe.FindStringSubmatch(line)
			if m == nil {
				return nil, fmt.Errorf("line %d: invalid IF — use IF c[i]==v GATE or IF c[i]==v { ... }", lineNum)
			}
			cbit, eq, rightBit, err := parseCond(m[1])
			if err != nil {
				return nil, fmt.Errorf("line %d: IF: %w", lineNum, err)
			}
			bodyCirc, err := ParseContext(ctx, m[2])
			if err != nil {
				return nil, fmt.Errorf("line %d: IF body: %w", lineNum, err)
			}
			if err := noNestedHost(bodyCirc, lineNum, "IF"); err != nil {
				return nil, err
			}
			if len(bodyCirc.Instructions) != 1 && !sameSourceLine(bodyCirc.Instructions) {
				return nil, fmt.Errorf("line %d: IF line-form body must be a single gate", lineNum)
			}
			if len(bodyCirc.Instructions) > 1 {
				// A standard-library gate expanded into several core gates.
				for j := range bodyCirc.Instructions {
					trackIFQubits(&bodyCirc.Instructions[j], &maxQubit, &maxCbit, paramSet)
				}
				trackCondQubits(cbit, rightBit, &maxCbit)
				if err := chargeParseWork(frame.work); err != nil {
					return nil, err
				}
				instructions = append(instructions, Instruction{
					Gate: "IF", CondCbit: cbit, CondEq: eq, CondRightBit: rightBit, ThenBody: bodyCirc.Instructions, Line: lineNum,
				})
				continue
			}
			body := bodyCirc.Instructions[0]
			if body.Gate == "IF" || body.Gate == "MEASURE" || body.Gate == "WHILE" || body.Gate == "SWITCH" || body.Gate == "PAR" {
				return nil, fmt.Errorf("line %d: IF body cannot be IF, WHILE, SWITCH, PAR, or MEASURE", lineNum)
			}
			trackIFQubits(&body, &maxQubit, &maxCbit, paramSet)
			trackCondQubits(cbit, rightBit, &maxCbit)
			bodyCopy := body
			if err := chargeParseWork(frame.work); err != nil {
				return nil, err
			}
			instructions = append(instructions, Instruction{
				Gate: "IF", CondCbit: cbit, CondEq: eq, CondRightBit: rightBit, Body: &bodyCopy, Line: lineNum,
			})
			continue
		}

		// Named qubit declaration
		if keyword == "QUBIT" {
			for _, tok := range tokens[1:] {
				name := strings.Trim(tok, ", \t")
				if name == "" {
					continue
				}
				if baseName, n, ok := splitRegister(name); ok {
					if n > maxQubitRegister || n > 65536-nextNamedIdx {
						return nil, fmt.Errorf("line %d: QL2602: qubit register %s[%d] exceeds the limit of %d", lineNum, baseName, n, maxQubitRegister)
					}
					if _, exists := regs[baseName]; exists {
						return nil, fmt.Errorf("line %d: duplicate qubit register %q", lineNum, baseName)
					}
					if _, exists := namedQubits[baseName]; exists {
						return nil, fmt.Errorf("line %d: qubit register %q hides an existing qubit", lineNum, baseName)
					}
					reg := QubitRegister{Name: baseName, Size: n, Base: nextNamedIdx, Line: lineNum}
					for k := 0; k < n; k++ {
						slot := fmt.Sprintf("%s[%d]", baseName, k)
						namedQubits[slot] = nextNamedIdx
						qubitDecls = append(qubitDecls, QubitDecl{Name: slot, Line: lineNum})
						if nextNamedIdx > maxQubit {
							maxQubit = nextNamedIdx
						}
						nextNamedIdx++
					}
					regs[baseName] = reg
					continue
				}
				if _, exists := namedQubits[name]; !exists {
					namedQubits[name] = nextNamedIdx
					qubitDecls = append(qubitDecls, QubitDecl{Name: name, Line: lineNum})
					if nextNamedIdx > maxQubit {
						maxQubit = nextNamedIdx
					}
					nextNamedIdx++
				}
			}
			continue
		}

		if keyword == "IMPORT" {
			return nil, fmt.Errorf("line %d: import requires a file on disk to resolve paths against — use parser.ParseFile (or the CLI, which always does) instead of Parse on a bare source string", lineNum)
		}

		gate := keyword
		var angleArgs []string
		if open := strings.Index(gate, "("); open > 0 {
			if def, ok := gateDefs[gate[:open]]; ok && len(def.angles) > 0 {
				joined := strings.Join(tokens, " ")
				start := strings.Index(joined, "(")
				end := strings.Index(joined, ")")
				if end < start {
					return nil, fmt.Errorf("line %d: gate %s: missing ) after angle arguments", lineNum, gate[:open])
				}
				for _, a := range strings.Split(joined[start+1:end], ",") {
					angleArgs = append(angleArgs, strings.ReplaceAll(strings.TrimSpace(a), " ", ""))
				}
				gate = gate[:open]
				tokens = append([]string{tokens[0][:open]}, strings.Fields(joined[end+1:])...)
			}
		}
		if def, ok := gateDefs[gate]; ok {
			trace.add(def.line, lineNum, false)
			if len(angleArgs) != len(def.angles) {
				return nil, fmt.Errorf("line %d: gate %s takes %d angle argument(s) in parentheses, got %d", lineNum, gate, len(def.angles), len(angleArgs))
			}
			callArgs := tokens[1:]
			if len(callArgs) != len(def.params) {
				return nil, fmt.Errorf("line %d: gate %s requires %d qubit arg(s), got %d", lineNum, gate, len(def.params), len(callArgs))
			}
			subst := map[string]string{}
			for i, p := range def.params {
				arg := strings.TrimRight(callArgs[i], ",")
				if idx, ok := namedQubits[arg]; ok {
					arg = strconv.Itoa(idx)
				} else if _, err := strconv.Atoi(arg); err != nil {
					return nil, fmt.Errorf("line %d: gate %s arg %q is not a qubit index or name", lineNum, gate, arg)
				}
				subst[p] = arg
			}
			body := def.body
			if len(def.angles) > 0 {
				body = substituteAngles(def.body, def.angles, angleArgs)
			}
			expanded := expandGateBody(body, subst)
			chain, _ := ctx.Value(expandingGatesKey{}).([]string)
			for _, g := range chain {
				if g == gate {
					return nil, fmt.Errorf("line %d: gate %s calls itself (%s -> %s); gates cannot be recursive", lineNum, gate, strings.Join(chain, " -> "), gate)
				}
			}
			sub, err := ParseContext(context.WithValue(ctx, expandingGatesKey{}, append(append([]string(nil), chain...), gate)), expanded)
			if err != nil {
				var rec *recursionError
				if errors.As(err, &rec) {
					return nil, err
				}
				if strings.Contains(err.Error(), "gates cannot be recursive") {
					return nil, &recursionError{err}
				}
				return nil, fmt.Errorf("line %d: expanding gate %s: %w", lineNum, gate, err)
			}
			if err := noNestedHost(sub, lineNum, "gate"); err != nil {
				return nil, err
			}
			for _, inst := range sub.Instructions {
				for _, q := range inst.Qubits {
					if q > maxQubit {
						maxQubit = q
					}
				}
				trackIFQubits(&inst, &maxQubit, &maxCbit, paramSet)
				for _, an := range inst.ArgNames {
					addArgParams(paramSet, an)
				}
				inst.Line = lineNum
				if err := chargeParseWork(frame.work); err != nil {
					return nil, err
				}
				instructions = append(instructions, inst)
			}
			continue
		}

		if _, ok := qfns[tokens[0]]; ok || isQuantumModifier(tokens[0]) {
			if trace != nil {
				source := quantumSource{line, lineNum, len(raw) - len(strings.TrimLeft(raw, " \t")) + 1}
				name, col := quantumCallee(source)
				if fn := qfns[name]; fn != nil {
					trace.addQuantum(fn, source, col, false)
				}
			}
			insts, err := lowerQuantumStatement(tokens, qfns, nil, namedQubits, regs, lineNum)
			if err != nil {
				return nil, err
			}
			for _, inst := range insts {
				for _, q := range inst.Qubits {
					if q > maxQubit {
						maxQubit = q
					}
				}
				if err := chargeParseWork(frame.work); err != nil {
					return nil, err
				}
				instructions = append(instructions, inst)
			}
			continue
		}

		if gate == "EXP_PAULI" {
			insts, err := parseExpPauli(tokens, namedQubits, paramSet, lineNum)
			if err != nil {
				return nil, err
			}
			for _, in := range insts {
				for _, q := range in.Qubits {
					maxQubit = max(maxQubit, q)
				}
				if err := chargeParseWork(frame.work); err != nil {
					return nil, err
				}
			}
			instructions = append(instructions, insts...)
			continue
		}

		spec, known := GateArity[gate]
		if !known {
			return nil, fmt.Errorf("line %d: unknown gate %q (valid gates: %s)", lineNum, gate, validGateNames)
		}

		// Each qubit operand is a group: one qubit, a whole register, a
		// register slice q[a..b] (inclusive), or ALL (resolved once the
		// circuit width is known).
		var groups [][]int
		var groupNames [][]string
		var args []float64
		var argNames []string
		var argScale, argShift []float64

		for _, tok := range tokens[1:] {
			tok = strings.TrimRight(tok, ",")
			if tok == "" {
				continue
			}

			// Named qubit reference — always a qubit regardless of position
			if idx, ok := namedQubits[tok]; ok {
				if idx > maxQubit {
					maxQubit = idx
				}
				groups = append(groups, []int{idx})
				groupNames = append(groupNames, []string{tok})
				continue
			}
			if strings.EqualFold(tok, "ALL") {
				groups = append(groups, []int{allQubits})
				groupNames = append(groupNames, []string{"ALL"})
				continue
			}
			if reg, ok := regs[tok]; ok {
				g, names := registerGroup(reg, 0, reg.Size-1)
				if reg.Base+reg.Size-1 > maxQubit {
					maxQubit = reg.Base + reg.Size - 1
				}
				groups = append(groups, g)
				groupNames = append(groupNames, names)
				continue
			}
			if m := sliceRe.FindStringSubmatch(tok); m != nil {
				reg, ok := regs[m[1]]
				if !ok {
					return nil, fmt.Errorf("line %d: %q is not a qubit register", lineNum, m[1])
				}
				lo, _ := strconv.Atoi(m[2])
				hi, _ := strconv.Atoi(m[3])
				if lo > hi || hi >= reg.Size {
					return nil, fmt.Errorf("line %d: slice %s is outside %s[0..%d]", lineNum, tok, reg.Name, reg.Size-1)
				}
				g, names := registerGroup(reg, lo, hi)
				if reg.Base+hi > maxQubit {
					maxQubit = reg.Base + hi
				}
				groups = append(groups, g)
				groupNames = append(groupNames, names)
				continue
			}

			// If gate expects more angle args, consume as angle or symbolic param.
			if spec.Args > 0 && len(args) < spec.Args {
				if f, ok := evalAngle(tok); ok {
					args = append(args, f)
					argNames = append(argNames, "")
					argScale, argShift = append(argScale, 1), append(argShift, 0)
					continue
				}
				if isIdent(tok) && !isGateName(tok) {
					args = append(args, 0)
					argNames = append(argNames, tok)
					argScale, argShift = append(argScale, 1), append(argShift, 0)
					paramSet[tok] = true
					continue
				}
				if strings.ContainsAny(tok, "+-*/()") {
					a, err := parseAffine(tok)
					if err == nil {
						if a.name != "" && isGateName(a.name) {
							return nil, fmt.Errorf("line %d: %q is a gate name, not a parameter", lineNum, a.name)
						}
						if a.name == "" {
							args = append(args, a.shift)
							argNames = append(argNames, "")
							argScale, argShift = append(argScale, 1), append(argShift, 0)
						} else {
							args = append(args, 0)
							argNames = append(argNames, a.name)
							argScale, argShift = append(argScale, a.scale), append(argShift, a.shift)
							paramSet[a.name] = true
						}
						continue
					}
					// Not affine (e.g. theta*gamma): keep the whole expression,
					// evaluated at bind time by angleexpr.
					names, ok := symbolicAngleNames(tok)
					if !ok {
						return nil, fmt.Errorf("line %d: %v", lineNum, err)
					}
					args = append(args, 0)
					argNames = append(argNames, tok)
					argScale, argShift = append(argScale, 1), append(argShift, 0)
					for _, n := range names {
						paramSet[n] = true
					}
					continue
				}
			}

			// Integer qubit index
			if n, err := strconv.Atoi(tok); err == nil {
				if n < 0 {
					return nil, fmt.Errorf("line %d: qubit index %d is negative", lineNum, n)
				}
				if n > maxQubit {
					maxQubit = n
				}
				groups = append(groups, []int{n})
				groupNames = append(groupNames, []string{tok})
				continue
			}

			// Float angle in non-standard position
			if f, ok := evalAngle(tok); ok {
				args = append(args, f)
				argNames = append(argNames, "")
				argScale, argShift = append(argScale, 1), append(argShift, 0)
				continue
			}

			return nil, fmt.Errorf("line %d: unexpected token %q", lineNum, tok)
		}

		// Validate angle arg count
		if len(args) != spec.Args {
			return nil, fmt.Errorf("line %d: %s requires %d angle argument(s), got %d — use float, PI notation, or a param name (e.g. theta)", lineNum, gate, spec.Args, len(args))
		}
		if plainArgs(argScale, argShift) {
			argScale, argShift = nil, nil
		}
		calls, err := broadcastOperands(gate, spec, groups, groupNames, lineNum)
		if err != nil {
			return nil, err
		}
		for _, call := range calls {
			qubits, qubitNames := call.qubits, call.names
			// Validate qubit count
			if spec.Qubits >= 0 && len(qubits) != spec.Qubits {
				return nil, fmt.Errorf("line %d: %s requires %d qubit(s), got %d", lineNum, gate, spec.Qubits, len(qubits))
			}
			// Validate no duplicate qubits on multi-qubit gates (CNOT 0 0 is invalid)
			if spec.Qubits >= 2 {
				seen := map[int]bool{}
				for _, q := range qubits {
					if seen[q] {
						return nil, fmt.Errorf("line %d: %s has duplicate qubit %d — control and target must differ", lineNum, gate, q)
					}
					seen[q] = true
				}
			}
			if err := chargeParseWork(frame.work); err != nil {
				return nil, err
			}
			instructions = append(instructions, Instruction{
				Gate:       gate,
				Qubits:     qubits,
				Args:       append([]float64(nil), args...),
				ArgNames:   append([]string(nil), argNames...),
				ArgScale:   append([]float64(nil), argScale...),
				ArgShift:   append([]float64(nil), argShift...),
				QubitNames: qubitNames,
				Line:       lineNum,
			})
		}
	}

	if trace != nil {
		for _, kernel := range quantum {
			for _, source := range kernel.bodySources {
				name, col := quantumCallee(source)
				if fn := qfns[name]; fn != nil {
					// An inline body is relative to the trimmed header.
					if source.line == kernel.Line {
						raw := trace.lines[source.line-1].Text
						col += len(raw) - len(strings.TrimLeft(raw, " \t"))
					}
					trace.addQuantum(fn, source, col, false)
				}
			}
		}
	}

	expanded, err := expandStdGates(instructions)
	if err != nil {
		return nil, err
	}
	instructions = expanded

	if len(instructions) == 0 && len(host) == 0 && len(fns) == 0 {
		return nil, errEmptyCircuit
	}

	if maxQubit >= 65536 || nextNamedIdx > 65536 {
		return nil, fmt.Errorf("parser qubit resource limit exceeded (65536)")
	}
	nq := maxQubit + 1
	if nq < nextNamedIdx {
		nq = nextNamedIdx
	}
	if frame.depth == 1 {
		// ALL resolves against the whole program's width, so only the
		// outermost parse expands it (nested bodies keep the marker).
		instructions = expandAll(instructions, max(1, nq))
	}

	warnings := validateCircuit(instructions, nq)

	params := make([]string, 0, len(paramSet))
	for name := range paramSet {
		params = append(params, name)
	}

	macros := make([]Macro, 0, len(gateDefs))
	for name, def := range gateDefs {
		macros = append(macros, Macro{Name: name, Params: append([]string(nil), def.params...), Line: def.line})
	}
	sort.Slice(macros, func(i, j int) bool { return macros[i].Line < macros[j].Line })

	return &Circuit{
		Instructions:          instructions,
		NumQubits:             nq,
		NumClbits:             max(nq, maxCbit+1),
		Detectors:             detectors,
		LogicalObservables:    logicalObs,
		QubitNames:            namedQubits,
		QubitDecls:            qubitDecls,
		Params:                params,
		Warnings:              warnings,
		Macros:                macros,
		Host:                  host,
		Functions:             fns,
		Quantum:               quantum,
		Registers:             registerSlice(regs),
		Observables:           observables,
		NoiseDepolarizing:     noiseDep,
		NoiseAmplitudeDamping: noiseAmp,
		NoisePhaseDamping:     noisePhase,
		NoiseBitFlip:          noiseBit,
		NoiseReadout:          noiseReadout,
		NoiseRules:            noiseRules,
	}, nil
}

// parseGateDef parses `gate name p0 p1 { body }` spanning one or more lines.
// lineNum points at the GATE line on entry and is advanced for body lines.
func parseGateDef(tokens []string, line string, scanner *bufio.Scanner, lineNum *int) (string, gateDef, error) {
	// gate name(theta, phi) a b { ... }: peel off the angle parameters.
	if m := gateAngleHeadRe.FindStringSubmatch(line); m != nil {
		var angles []string
		for _, a := range strings.Split(m[2], ",") {
			a = strings.TrimSpace(a)
			if !isIdent(a) || isGateName(a) {
				return "", gateDef{}, fmt.Errorf("invalid gate angle parameter %q", a)
			}
			for _, prev := range angles {
				if prev == a {
					return "", gateDef{}, fmt.Errorf("gate angle parameter %q repeated", a)
				}
			}
			angles = append(angles, a)
		}
		rest := "gate " + m[1] + " " + m[3]
		name, def, err := parseGateDef(strings.Fields(rest), rest, scanner, lineNum)
		if err != nil {
			return "", gateDef{}, err
		}
		for _, a := range angles {
			for _, q := range def.params {
				if q == a {
					return "", gateDef{}, fmt.Errorf("gate %s: %q is both an angle and a qubit parameter", name, a)
				}
			}
		}
		def.angles = angles
		return name, def, nil
	}
	if len(tokens) < 2 {
		return "", gateDef{}, fmt.Errorf("gate requires a name")
	}
	name := strings.ToUpper(strings.TrimRight(tokens[1], "{,"))
	if !isIdent(name) {
		return "", gateDef{}, fmt.Errorf("invalid gate name %q", tokens[1])
	}

	idx := strings.Index(strings.ToUpper(line), "GATE")
	if idx < 0 {
		return "", gateDef{}, fmt.Errorf("malformed gate header")
	}
	afterGate := strings.TrimSpace(line[idx+4:])
	// drop name
	if !strings.HasPrefix(strings.ToUpper(afterGate), name) {
		// name may be mixed case in source
		parts := strings.Fields(afterGate)
		if len(parts) == 0 {
			return "", gateDef{}, fmt.Errorf("malformed gate header")
		}
		afterGate = strings.TrimSpace(afterGate[len(parts[0]):])
	} else {
		// strip case-insensitively by original token length
		origName := tokens[1]
		afterGate = strings.TrimSpace(afterGate[len(origName):])
	}

	brace := strings.Index(afterGate, "{")
	if brace < 0 {
		return "", gateDef{}, fmt.Errorf("gate %s: expected { … } body", name)
	}
	paramPart := strings.TrimSpace(afterGate[:brace])
	bodyText := afterGate[brace+1:]

	var params []string
	for _, tok := range strings.Fields(strings.ReplaceAll(paramPart, ",", " ")) {
		tok = strings.Trim(tok, ", \t")
		if tok == "" {
			continue
		}
		if !isIdent(tok) {
			return "", gateDef{}, fmt.Errorf("invalid gate param %q", tok)
		}
		params = append(params, tok)
	}

	if j := strings.Index(bodyText, "}"); j >= 0 {
		bodyText = bodyText[:j]
	} else {
		var b strings.Builder
		b.WriteString(bodyText)
		b.WriteByte('\n')
		for scanner.Scan() {
			*lineNum++
			raw := scanner.Text()
			if ci := strings.Index(raw, "//"); ci >= 0 {
				raw = raw[:ci]
			}
			if j := strings.Index(raw, "}"); j >= 0 {
				b.WriteString(raw[:j])
				bodyText = b.String()
				goto parsedBody
			}
			b.WriteString(raw)
			b.WriteByte('\n')
		}
		return "", gateDef{}, fmt.Errorf("gate %s: missing closing }", name)
	}

parsedBody:
	var body []string
	for _, part := range strings.FieldsFunc(bodyText, func(r rune) bool {
		return r == ';' || r == '\n'
	}) {
		s := strings.TrimSpace(part)
		if s != "" {
			body = append(body, s)
		}
	}
	if len(body) == 0 {
		return "", gateDef{}, fmt.Errorf("gate %s: empty body", name)
	}
	return name, gateDef{params: params, body: body}, nil
}

func expandGateBody(body []string, subst map[string]string) string {
	var b strings.Builder
	for _, line := range body {
		toks := strings.Fields(line)
		for i, tok := range toks {
			clean := strings.TrimRight(tok, ",")
			if repl, ok := subst[clean]; ok {
				toks[i] = repl
			}
		}
		b.WriteString(strings.Join(toks, " "))
		b.WriteByte('\n')
	}
	return b.String()
}

// validateCircuit runs semantic checks on a complete parsed circuit and returns
// non-fatal warnings. These are issues that compile successfully but likely
// indicate a mistake or will produce unexpected results on real hardware.
func validateCircuit(instructions []Instruction, nq int) []string {
	var w []string

	// No MEASURE — simulation results will all be |0⟩
	hasMeasure := false
	for _, inst := range instructions {
		if inst.Gate == "MEASURE" {
			hasMeasure = true
			break
		}
	}
	if !hasMeasure {
		w = append(w, "no MEASURE instruction — simulation results will all be |0⟩ (add MEASURE at the end)")
	}

	// Qubit count exceeds simulator limit
	if nq > simulatorMaxQubits {
		w = append(w, fmt.Sprintf(
			"circuit uses %d qubits — the QubitLabs simulator supports ≤%d; "+
				"real hardware limits vary (IBM Quantum free tier: 5–127 qubits depending on device)",
			nq, simulatorMaxQubits))
	}

	// Circuit depth exceeds decoherence warning threshold
	depth := calcDepth(instructions, nq)
	if depth > depthWarnThreshold {
		w = append(w, fmt.Sprintf(
			"circuit depth is %d — real quantum hardware decoherence typically limits useful depth to ~%d layers; "+
				"use the simulator for accurate results with deep circuits",
			depth, depthWarnThreshold))
	}

	// No-op rotation gates (angle == 0)
	for _, inst := range instructions {
		switch inst.Gate {
		case "RX", "RY", "RZ", "P":
			if len(inst.Args) > 0 && inst.Args[0] == 0 {
				w = append(w, fmt.Sprintf(
					"line %d: %s(0) is a no-op — it has no effect on the qubit state",
					inst.Line, inst.Gate))
			}
		}
	}

	// Angle > 4π — almost certainly a mistake (common error: using degrees instead of radians)
	for _, inst := range instructions {
		switch inst.Gate {
		case "RX", "RY", "RZ", "P", "CRX", "CRY", "CRZ":
			if len(inst.Args) > 0 {
				angle := inst.Args[0]
				if math.Abs(angle) > 4*math.Pi {
					period, label := 2*math.Pi, "2π"
					if strings.HasPrefix(inst.Gate, "CR") {
						period, label = 4*math.Pi, "4π" // 2π flips the control's phase
					}
					normalized := math.Mod(angle, period)
					w = append(w, fmt.Sprintf(
						"line %d: %s angle %.4g rad is unusually large — if you meant degrees, divide by 57.296; "+
							"modulo %s this is equivalent to %.4g rad",
						inst.Line, inst.Gate, angle, label, normalized))
				}
			}
		}
	}

	// RESET with no subsequent gates on that qubit (reset at end of circuit = no effect)
	resetIdx := map[int]int{} // qubit → instruction index of last RESET
	for i, inst := range instructions {
		if inst.Gate == "RESET" && len(inst.Qubits) == 1 {
			resetIdx[inst.Qubits[0]] = i
		} else {
			for _, q := range inst.Qubits {
				delete(resetIdx, q) // qubit was used after reset — fine
			}
		}
	}
	for q := range resetIdx {
		w = append(w, fmt.Sprintf(
			"RESET on qubit %d is the last operation on that qubit — resetting without subsequent gates has no useful effect",
			q))
	}

	return w
}

// calcDepth computes the critical-path depth of a circuit using per-qubit layer tracking.
// Depth = the length of the longest sequential chain of gates on any qubit path.
func calcDepth(instructions []Instruction, nq int) int {
	if nq <= 0 {
		return len(instructions)
	}
	qubitDepth := make([]int, nq)

	for _, inst := range instructions {
		if len(inst.Qubits) == 0 {
			// Global gate (MEASURE all, BARRIER all) — synchronises all qubits
			maxD := 0
			for _, d := range qubitDepth {
				if d > maxD {
					maxD = d
				}
			}
			for i := range qubitDepth {
				qubitDepth[i] = maxD + 1
			}
			continue
		}
		maxD := 0
		for _, q := range inst.Qubits {
			if q < nq && qubitDepth[q] > maxD {
				maxD = qubitDepth[q]
			}
		}
		for _, q := range inst.Qubits {
			if q < nq {
				qubitDepth[q] = maxD + 1
			}
		}
	}

	maxD := 0
	for _, d := range qubitDepth {
		if d > maxD {
			maxD = d
		}
	}
	return maxD
}

// evalAngle parses an angle token that may contain PI.
// Supports: plain float, integer, PI, PI/2, 2*PI, PI/4, and any constant
// arithmetic of those with + - * / and parentheses (no spaces), such as
// PI/2/2, (PI/2)/2 or 0.5*PI+0.1.
func evalAngle(tok string) (float64, bool) {
	if v, ok := evalConstAngle(tok); ok {
		return v, true
	}
	upper := strings.ToUpper(tok)
	s := strings.ReplaceAll(upper, "PI", strconv.FormatFloat(math.Pi, 'f', -1, 64))

	// a*b
	if i := strings.Index(s, "*"); i > 0 {
		a, err1 := strconv.ParseFloat(s[:i], 64)
		b, err2 := strconv.ParseFloat(s[i+1:], 64)
		if err1 == nil && err2 == nil {
			return a * b, true
		}
	}
	// a/b
	if i := strings.LastIndex(s, "/"); i > 0 {
		a, err1 := strconv.ParseFloat(s[:i], 64)
		b, err2 := strconv.ParseFloat(s[i+1:], 64)
		if err1 == nil && err2 == nil && b != 0 {
			return a / b, true
		}
	}
	// plain number (includes the PI replacement itself)
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f, true
	}
	return 0, false
}

func isInt(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil
}

func isIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && r != '_' {
				return false
			}
			continue
		}
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

func isGateName(s string) bool {
	_, ok := GateArity[strings.ToUpper(s)]
	return ok
}

func trackIFQubits(inst *Instruction, maxQubit, maxCbit *int, paramSet map[string]bool) {
	for _, q := range inst.Qubits {
		if q > *maxQubit {
			*maxQubit = q
		}
	}
	for _, t := range inst.MeasTargets {
		if t > *maxCbit {
			*maxCbit = t
		}
	}
	for _, name := range inst.ArgNames {
		addArgParams(paramSet, name)
	}
	if inst.Body != nil {
		trackIFQubits(inst.Body, maxQubit, maxCbit, paramSet)
	}
	for i := range inst.ThenBody {
		trackIFQubits(&inst.ThenBody[i], maxQubit, maxCbit, paramSet)
	}
	for i := range inst.ElseBody {
		trackIFQubits(&inst.ElseBody[i], maxQubit, maxCbit, paramSet)
	}
	for _, arm := range inst.Cases {
		for i := range arm.Body {
			trackIFQubits(&arm.Body[i], maxQubit, maxCbit, paramSet)
		}
	}
	trackCondQubits(inst.CondCbit, inst.CondRightBit, maxCbit)
}

func trackCondQubits(cbit, rightBit int, maxCbit *int) {
	if cbit > *maxCbit {
		*maxCbit = cbit
	}
	if rightBit > *maxCbit {
		*maxCbit = rightBit
	}
}

var cbitTargetRe = regexp.MustCompile(`(?i)^c\[(\d+)\]$`)

func parseMeasTargets(s string, nQ int) ([]int, error) {
	toks := strings.Fields(strings.ReplaceAll(s, ",", " "))
	if nQ == 0 {
		return nil, fmt.Errorf("MEASURE … -> … requires explicit qubit list on the left")
	}
	if len(toks) != nQ {
		return nil, fmt.Errorf("target count %d != qubit count %d", len(toks), nQ)
	}
	out := make([]int, nQ)
	for i, tok := range toks {
		if m := cbitTargetRe.FindStringSubmatch(tok); m != nil {
			out[i], _ = strconv.Atoi(m[1])
			continue
		}
		if n, err := strconv.Atoi(tok); err == nil && n >= 0 {
			out[i] = n
			continue
		}
		return nil, fmt.Errorf("invalid measure target %q (use c[i] or integer bit index)", tok)
	}
	return out, nil
}

func parseSwitchCases(ctx context.Context, bodyLines []string, lineNum int, maxQubit, maxCbit *int, paramSet map[string]bool) ([]CaseArm, error) {
	var cases []CaseArm
	var cur *CaseArm
	var bodyAcc []string
	flush := func() error {
		if cur == nil {
			return nil
		}
		src := strings.Join(bodyAcc, "\n")
		if strings.TrimSpace(src) != "" {
			circ, err := ParseContext(ctx, src+"\n")
			if err != nil {
				return fmt.Errorf("line %d: SWITCH case body: %w", lineNum, err)
			}
			if err := noNestedHost(circ, lineNum, "SWITCH"); err != nil {
				return err
			}
			for j := range circ.Instructions {
				g := circ.Instructions[j].Gate
				if g == "MEASURE" || g == "SWITCH" {
					return fmt.Errorf("line %d: SWITCH case cannot contain %s", lineNum, g)
				}
				trackIFQubits(&circ.Instructions[j], maxQubit, maxCbit, paramSet)
			}
			cur.Body = circ.Instructions
		}
		cases = append(cases, *cur)
		cur = nil
		bodyAcc = nil
		return nil
	}
	for _, raw := range bodyLines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if m := caseHeadRe.FindStringSubmatch(line); m != nil {
			if err := flush(); err != nil {
				return nil, err
			}
			v, _ := strconv.Atoi(m[1])
			cur = &CaseArm{Value: v}
			if rest := strings.TrimSpace(m[2]); rest != "" {
				bodyAcc = append(bodyAcc, rest)
			}
			continue
		}
		if m := defaultHeadRe.FindStringSubmatch(line); m != nil {
			if err := flush(); err != nil {
				return nil, err
			}
			cur = &CaseArm{Default: true}
			if rest := strings.TrimSpace(m[1]); rest != "" {
				bodyAcc = append(bodyAcc, rest)
			}
			continue
		}
		if cur == nil {
			return nil, fmt.Errorf("line %d: SWITCH body must start with CASE or DEFAULT", lineNum)
		}
		bodyAcc = append(bodyAcc, line)
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if len(cases) == 0 {
		return nil, fmt.Errorf("line %d: SWITCH has no CASE arms", lineNum)
	}
	return cases, nil
}

// readBraceBlockLines collects lines until the matching closing }.
// firstInner is text after "{" on the opening line. *idx is the next line to read.
func readBraceBlockLines(lines []string, idx *int, firstInner string) ([]string, error) {
	var buf []string
	depth := 1
	firstInner = strings.TrimSpace(firstInner)
	if firstInner != "" {
		if strings.HasSuffix(firstInner, "}") && !strings.Contains(strings.TrimSuffix(firstInner, "}"), "{") {
			inner := strings.TrimSpace(strings.TrimSuffix(firstInner, "}"))
			if inner != "" {
				buf = append(buf, strings.TrimSuffix(inner, ";"))
			}
			return buf, nil
		}
		// count braces on first remainder
		for _, r := range firstInner {
			if r == '{' {
				depth++
			} else if r == '}' {
				depth--
			}
		}
		if depth == 0 {
			inner := firstInner
			if j := strings.LastIndex(inner, "}"); j >= 0 {
				inner = inner[:j]
			}
			inner = strings.TrimSpace(inner)
			if inner != "" {
				buf = append(buf, strings.TrimSuffix(inner, ";"))
			}
			return buf, nil
		}
		buf = append(buf, strings.TrimSuffix(firstInner, ";"))
	}
	for *idx < len(lines) {
		raw := lines[*idx]
		*idx++
		if ci := strings.Index(raw, "//"); ci >= 0 {
			raw = raw[:ci]
		}
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		for _, r := range s {
			if r == '{' {
				depth++
			} else if r == '}' {
				depth--
			}
		}
		if depth == 0 {
			if strings.HasPrefix(s, "}") {
				rem := strings.TrimSpace(strings.TrimPrefix(s, "}"))
				if rem != "" {
					// put remainder back
					*idx = *idx - 1
					lines[*idx] = rem
				}
				return buf, nil
			}
			// } at end of line with content before
			if j := strings.LastIndex(s, "}"); j >= 0 {
				before := strings.TrimSpace(s[:j])
				if before != "" {
					buf = append(buf, strings.TrimSuffix(before, ";"))
				}
			}
			return buf, nil
		}
		buf = append(buf, strings.TrimSuffix(s, ";"))
	}
	return nil, fmt.Errorf("unclosed {")
}

func expandLoopVar(bodyLines []string, varName string, val int) string {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(varName) + `\b`)
	repl := strconv.Itoa(val)
	var b strings.Builder
	for _, line := range bodyLines {
		b.WriteString(re.ReplaceAllString(line, repl))
		b.WriteByte('\n')
	}
	return b.String()
}

// expandingGatesKey carries the chain of gates being expanded.
type expandingGatesKey struct{}

// recursionError reports a recursive gate once, without the nesting chain.
type recursionError struct{ err error }

func (e *recursionError) Error() string { return e.err.Error() }
func (e *recursionError) Unwrap() error { return e.err }

// inheritedGatesKey carries gate definitions into nested block parses.
type inheritedGatesKey struct{}

// parseGateDefLines is parseGateDef for the line-index based Parse loop.
func parseGateDefLines(tokens []string, line string, lines []string, idx *int, lineNum int) (string, gateDef, error) {
	// Reuse scanner-based logic by synthesizing a reader from remaining lines.
	rest := strings.Join(lines[*idx:], "\n")
	full := line + "\n" + rest
	sc := bufio.NewScanner(strings.NewReader(full))
	ln := lineNum
	if !sc.Scan() {
		return "", gateDef{}, fmt.Errorf("empty gate")
	}
	name, def, err := parseGateDef(tokens, sc.Text(), sc, &ln)
	if err != nil {
		return "", gateDef{}, err
	}
	def.line = lineNum
	// Advance idx by how many extra lines were consumed (ln - lineNum)
	consumed := ln - lineNum
	*idx += consumed
	return name, def, nil
}
