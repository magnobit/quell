// Copyright 2026 Magnobit, Inc. All rights reserved.

package compiler

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/internal/parser"
)

// Target represents a supported compilation target.
type Target string

const (
	TargetOpenQASM  Target = "openqasm"
	TargetOpenQASM2 Target = "openqasm2"
	TargetQiskit    Target = "qiskit"
	TargetCirq      Target = "cirq"
	TargetBraket    Target = "braket"
	TargetQSharp    Target = "qsharp"
)

// CompileProgram generates target code from an already-lowered IR program.
// This is the adapter contract path: Quell → IR → (optional optimize) → backend text.
func CompileProgram(prog *ir.Program, target Target, optimize bool) (string, []string, error) {
	return CompileProgramOpts(prog, target, optimize, optimizer.Options{})
}

// CompileProgramOpts is CompileProgram with optional coupling-aware routing.
// When opts.Coupling is nil this is identical to CompileProgram.
func CompileProgramOpts(prog *ir.Program, target Target, optimize bool, opts optimizer.Options) (string, []string, error) {
	if prog == nil {
		return "", nil, fmt.Errorf("nil program")
	}
	if ir.NeedsBind(prog) {
		return "", nil, fmt.Errorf("circuit has unbound parameters %v — bind with concrete angles before compile", ir.UnboundParams(prog))
	}

	p := prog
	var notes []string
	if optimize {
		if opts.Coupling != nil || opts.NoiseAware {
			p, notes = optimizer.OptimizeWithOptions(prog, opts)
		} else {
			p, notes = optimizer.Optimize(prog)
		}
	}

	var code string
	var err error
	switch target {
	case TargetOpenQASM:
		code, err = toOpenQASM(p)
	case TargetOpenQASM2:
		code, err = toOpenQASM2(p)
	case TargetQiskit:
		code, err = toQiskit(p)
	case TargetCirq:
		code, err = toCirq(p)
	case TargetBraket:
		code, err = toBraket(p)
	case TargetQSharp:
		code, err = toQSharp(p)
	default:
		return "", nil, fmt.Errorf("unknown target: %s (valid: openqasm, openqasm2, qiskit, cirq, braket, qsharp)", target)
	}
	if err != nil {
		return "", nil, err
	}
	return code, notes, nil
}

// Compile lowers a parsed Circuit to the Quell IR (internal/ir), optionally
// runs the conservative optimizer passes (internal/optimizer) over it, and
// generates code for the specified target language.
//
// It returns the compiled code, any optimizer notes describing changes made
// (nil when optimize is false or nothing changed), and an error.
func Compile(c *parser.Circuit, target Target, optimize bool) (string, []string, error) {
	if err := check.Fail(c); err != nil {
		return "", nil, err
	}
	prog := ir.Lower(c)
	return CompileProgram(prog, target, optimize)
}

// CompileOpts is Compile plus optional coupling-aware routing.
func CompileOpts(c *parser.Circuit, target Target, optimize bool, opts optimizer.Options) (string, []string, error) {
	if err := check.Fail(c); err != nil {
		return "", nil, err
	}
	prog := ir.Lower(c)
	return CompileProgramOpts(prog, target, optimize, opts)
}

func numQubits(p *ir.Program) int {
	if p.NumQubits < 1 {
		return 1
	}
	return p.NumQubits
}

// checkOp validates qubit and arg counts before any array access.
// The parser already validates, so this only fires if the compiler is called
// without going through Parse (defensive check).
func checkOp(op ir.Op, qubits, args int) error {
	if qubits >= 0 && len(op.Qubits) < qubits {
		return fmt.Errorf("gate %s: need %d qubit(s), got %d", op.Kind, qubits, len(op.Qubits))
	}
	if len(op.Args) < args {
		return fmt.Errorf("gate %s: need %d angle arg(s), got %d", op.Kind, args, len(op.Args))
	}
	return nil
}

// ── OpenQASM 3 ────────────────────────────────────────────────────────────────

func toOpenQASM(p *ir.Program) (string, error) {
	n := numQubits(p)
	var b strings.Builder
	fmt.Fprintf(&b, "OPENQASM 3;\n")
	fmt.Fprintf(&b, "include \"stdgates.inc\";\n")
	fmt.Fprintf(&b, "qubit[%d] q;\n", n)
	width := max(n, p.ClassicalWidth())
	fmt.Fprintf(&b, "bit[%d] c;\n\n", width)
	ops := p.Ops
	if width != n {
		ops = explicitMeasures(ops, n) // "c = measure q" needs equal widths
	}
	for _, op := range ops {
		line, err := opToOpenQASM(op)
		if err != nil {
			return "", err
		}
		b.WriteString(line + "\n")
	}
	return b.String(), nil
}

func opToOpenQASM(op ir.Op) (string, error) {
	q := func(i int) string { return fmt.Sprintf("q[%d]", i) }
	switch op.Kind {
	case ir.OpH:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("h %s;", q(op.Qubits[0])), nil
	case ir.OpX:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("x %s;", q(op.Qubits[0])), nil
	case ir.OpY:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("y %s;", q(op.Qubits[0])), nil
	case ir.OpZ:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("z %s;", q(op.Qubits[0])), nil
	case ir.OpS:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("s %s;", q(op.Qubits[0])), nil
	case ir.OpT:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("t %s;", q(op.Qubits[0])), nil
	case ir.OpSDG:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("sdg %s;", q(op.Qubits[0])), nil
	case ir.OpTDG:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("tdg %s;", q(op.Qubits[0])), nil
	case ir.OpSX:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("sx %s;", q(op.Qubits[0])), nil
	case ir.OpRX:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("rx(%g) %s;", op.Args[0], q(op.Qubits[0])), nil
	case ir.OpRY:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("ry(%g) %s;", op.Args[0], q(op.Qubits[0])), nil
	case ir.OpRZ:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("rz(%g) %s;", op.Args[0], q(op.Qubits[0])), nil
	case ir.OpP:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("p(%g) %s;", op.Args[0], q(op.Qubits[0])), nil
	case ir.OpU:
		if err := checkOp(op, 1, 3); err != nil {
			return "", err
		}
		return fmt.Sprintf("U(%g, %g, %g) %s;", op.Args[0], op.Args[1], op.Args[2], q(op.Qubits[0])), nil
	case ir.OpCNOT:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("cx %s, %s;", q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpCZ:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("cz %s, %s;", q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpSWAP:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("swap %s, %s;", q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpISWAP:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		// stdgates.inc has no iswap: write its exact Clifford expansion.
		x, y := q(op.Qubits[0]), q(op.Qubits[1])
		return fmt.Sprintf("s %s;\ns %s;\nh %s;\ncx %s, %s;\ncx %s, %s;\nh %s;", x, y, x, x, y, y, x, y), nil
	case ir.OpCRX:
		if err := checkOp(op, 2, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("crx(%g) %s, %s;", op.Args[0], q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpCRY:
		if err := checkOp(op, 2, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("cry(%g) %s, %s;", op.Args[0], q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpCRZ:
		if err := checkOp(op, 2, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("crz(%g) %s, %s;", op.Args[0], q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpCCX:
		if err := checkOp(op, 3, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ccx %s, %s, %s;", q(op.Qubits[0]), q(op.Qubits[1]), q(op.Qubits[2])), nil
	case ir.OpCSWAP:
		if err := checkOp(op, 3, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("cswap %s, %s, %s;", q(op.Qubits[0]), q(op.Qubits[1]), q(op.Qubits[2])), nil
	case ir.OpMEASURE:
		if len(op.Qubits) == 0 {
			return "c = measure q;", nil
		}
		var parts []string
		for i, qi := range op.Qubits {
			ci := qi
			if i < len(op.MeasTargets) {
				ci = op.MeasTargets[i]
			}
			parts = append(parts, fmt.Sprintf("c[%d] = measure q[%d];", ci, qi))
		}
		return strings.Join(parts, "\n"), nil
	case ir.OpBARRIER:
		if len(op.Qubits) == 0 {
			return "barrier q;", nil
		}
		var qs []string
		for _, qi := range op.Qubits {
			qs = append(qs, q(qi))
		}
		return fmt.Sprintf("barrier %s;", strings.Join(qs, ", ")), nil
	case ir.OpRESET:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("reset %s;", q(op.Qubits[0])), nil
	case ir.OpIF:
		if len(op.Then) == 0 && op.Body == nil {
			return "", fmt.Errorf("IF missing body")
		}
		thenOps := op.Then
		if len(thenOps) == 0 {
			thenOps = []ir.Op{*op.Body}
		}
		then, err := openQASMBlock(thenOps)
		if err != nil {
			return "", err
		}
		out := fmt.Sprintf("if (%s) %s", openQASMCond(op), then)
		if len(op.Else) > 0 {
			els, err := openQASMBlock(op.Else)
			if err != nil {
				return "", err
			}
			out += " else " + els
		}
		return out, nil
	case ir.OpWHILE:
		if len(op.Then) == 0 {
			return "", fmt.Errorf("WHILE missing body")
		}
		if op.MaxIter < 1 {
			return "", fmt.Errorf("WHILE requires MAX >= 1")
		}
		body, err := openQASMBlock(op.Then)
		if err != nil {
			return "", err
		}
		// WHILE … MAX n tests before each of at most n passes. Once the test
		// fails nothing in the loop can change it, so a counted loop around an
		// if is the same program and keeps the bound.
		return fmt.Sprintf("for int %s in [0:%d] { if (%s) %s }", whileCounter, op.MaxIter-1, openQASMCond(op), body), nil
	case ir.OpSWITCH:
		disc := "c"
		if op.CondCbit >= 0 {
			disc = fmt.Sprintf("c[%d]", op.CondCbit)
		}
		var arms []string
		deflt := ""
		for _, arm := range op.Cases {
			body, err := openQASMBlock(arm.Body)
			if err != nil {
				return "", err
			}
			if arm.Default {
				deflt = "default " + body // must come last
			} else {
				arms = append(arms, fmt.Sprintf("case %d %s", arm.Value, body))
			}
		}
		if deflt != "" {
			arms = append(arms, deflt)
		}
		return fmt.Sprintf("switch (%s) { %s }", disc, strings.Join(arms, " ")), nil
	case ir.OpPAR:
		var parts []string
		for _, b := range op.Then {
			s, err := opToOpenQASM(b)
			if err != nil {
				return "", err
			}
			parts = append(parts, s)
		}
		return fmt.Sprintf("// PAR (commuting)\n%s", strings.Join(parts, "\n")), nil
	case ir.OpASSERT:
		return fmt.Sprintf("// ASSERT %s (local sim only)", openQASMCond(op)), nil
	default:
		return "", fmt.Errorf("unsupported gate %q", op.Kind)
	}
}

// whileCounter names the loop variable of an exported WHILE. The importer
// recognises it and restores WHILE … MAX.
const whileCounter = "quell_while"

// openQASMBlock writes ops as a one-line { … } block. Comments are dropped: a
// line comment would swallow the rest of the block.
func openQASMBlock(ops []ir.Op) (string, error) {
	var parts []string
	for _, op := range ops {
		s, err := opToOpenQASM(op)
		if err != nil {
			return "", err
		}
		for _, line := range strings.Split(s, "\n") {
			if i := strings.Index(line, "//"); i >= 0 {
				line = line[:i]
			}
			if line = strings.TrimSpace(line); line != "" {
				parts = append(parts, line)
			}
		}
	}
	return "{ " + strings.Join(parts, " ") + " }", nil
}

// mapOps applies fn to every op, branches and loop bodies included.
func mapOps(ops []ir.Op, fn func(ir.Op) ir.Op) []ir.Op {
	if ops == nil {
		return nil
	}
	out := make([]ir.Op, len(ops))
	for i, op := range ops {
		op = fn(op)
		if op.Body != nil {
			op.Body = &mapOps([]ir.Op{*op.Body}, fn)[0]
		}
		op.Then, op.Else = mapOps(op.Then, fn), mapOps(op.Else, fn)
		if len(op.Cases) > 0 {
			cases := make([]ir.CaseArm, len(op.Cases))
			for j, arm := range op.Cases {
				arm.Body = mapOps(arm.Body, fn)
				cases[j] = arm
			}
			op.Cases = cases
		}
		out[i] = op
	}
	return out
}

// explicitMeasures spells a bare MEASURE as qubits 0..n-1 into c[0..n-1].
func explicitMeasures(ops []ir.Op, n int) []ir.Op {
	return mapOps(ops, func(op ir.Op) ir.Op {
		if op.Kind == ir.OpMEASURE && len(op.Qubits) == 0 {
			op.Qubits, op.MeasTargets = make([]int, n), nil
			for i := range op.Qubits {
				op.Qubits[i] = i
			}
		}
		return op
	})
}

// measuredBit is the classical bit that op's i-th measured qubit writes.
func measuredBit(op ir.Op, i int) int {
	if i < len(op.MeasTargets) {
		return op.MeasTargets[i]
	}
	return op.Qubits[i]
}

// branchOps is the taken side of an IF.
func branchOps(op ir.Op) []ir.Op {
	if len(op.Then) == 0 && op.Body != nil {
		return []ir.Op{*op.Body}
	}
	return op.Then
}

func openQASMCond(op ir.Op) string {
	if op.CondRightBit >= 0 {
		return fmt.Sprintf("c[%d] == c[%d]", op.CondCbit, op.CondRightBit)
	}
	if op.CondCbit < 0 {
		return fmt.Sprintf("c == %d", op.CondEq)
	}
	return fmt.Sprintf("c[%d] == %d", op.CondCbit, op.CondEq)
}

// ── OpenQASM 2.0 (qreg / creg / measure q -> c) ───────────────────────────────

// OpenQASM 2 can only test a whole classical register (if(c==v)). When a
// program branches on single bits, each Quell classical bit gets its own
// one-bit register c0, c1, …, so if(ck==v) tests exactly bit k.
func toOpenQASM2(p *ir.Program) (string, error) {
	n := numQubits(p)
	nc := max(n, p.ClassicalWidth())
	perBit := false
	for _, op := range p.Ops {
		perBit = perBit || op.Kind == ir.OpIF
	}
	var b strings.Builder
	fmt.Fprintf(&b, "OPENQASM 2.0;\n")
	fmt.Fprintf(&b, "include \"qelib1.inc\";\n")
	fmt.Fprintf(&b, "qreg q[%d];\n", n)
	if perBit {
		for k := 0; k < nc; k++ {
			fmt.Fprintf(&b, "creg c%d[1];\n", k)
		}
		b.WriteString("\n")
	} else {
		fmt.Fprintf(&b, "creg c[%d];\n\n", nc)
	}
	ops := p.Ops
	if nc != n {
		ops = explicitMeasures(ops, n) // "measure q -> c" needs equal widths
	}
	for _, op := range ops {
		line, err := opToOpenQASM2Mode(op, perBit, n)
		if err != nil {
			return "", err
		}
		b.WriteString(line + "\n")
	}
	return b.String(), nil
}

func opToOpenQASM2(op ir.Op) (string, error) { return opToOpenQASM2Mode(op, false, 0) }

func opToOpenQASM2Mode(op ir.Op, perBit bool, nq int) (string, error) {
	q := func(i int) string { return fmt.Sprintf("q[%d]", i) }
	cbit := func(k int) string {
		if perBit {
			return fmt.Sprintf("c%d[0]", k)
		}
		return fmt.Sprintf("c[%d]", k)
	}
	switch op.Kind {
	case ir.OpH:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("h %s;", q(op.Qubits[0])), nil
	case ir.OpX:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("x %s;", q(op.Qubits[0])), nil
	case ir.OpY:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("y %s;", q(op.Qubits[0])), nil
	case ir.OpZ:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("z %s;", q(op.Qubits[0])), nil
	case ir.OpS:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("s %s;", q(op.Qubits[0])), nil
	case ir.OpT:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("t %s;", q(op.Qubits[0])), nil
	case ir.OpSDG:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("sdg %s;", q(op.Qubits[0])), nil
	case ir.OpTDG:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("tdg %s;", q(op.Qubits[0])), nil
	case ir.OpSX:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("rx(pi/2) %s; // sx up to global phase", q(op.Qubits[0])), nil
	case ir.OpRX:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("rx(%g) %s;", op.Args[0], q(op.Qubits[0])), nil
	case ir.OpRY:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("ry(%g) %s;", op.Args[0], q(op.Qubits[0])), nil
	case ir.OpRZ:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("rz(%g) %s;", op.Args[0], q(op.Qubits[0])), nil
	case ir.OpP:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("u1(%g) %s;", op.Args[0], q(op.Qubits[0])), nil
	case ir.OpU:
		if err := checkOp(op, 1, 3); err != nil {
			return "", err
		}
		return fmt.Sprintf("u3(%g,%g,%g) %s;", op.Args[0], op.Args[1], op.Args[2], q(op.Qubits[0])), nil
	case ir.OpCNOT:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("cx %s, %s;", q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpCZ:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("cz %s, %s;", q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpSWAP:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		// qelib1.inc has no swap: three CNOTs
		a, b := q(op.Qubits[0]), q(op.Qubits[1])
		return fmt.Sprintf("cx %s, %s;\ncx %s, %s;\ncx %s, %s;", a, b, b, a, a, b), nil
	case ir.OpCCX:
		if err := checkOp(op, 3, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ccx %s, %s, %s;", q(op.Qubits[0]), q(op.Qubits[1]), q(op.Qubits[2])), nil
	case ir.OpCRZ:
		if err := checkOp(op, 2, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("crz(%g) %s, %s;", op.Args[0], q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpMEASURE:
		if len(op.Qubits) == 0 {
			if !perBit {
				return "measure q -> c;", nil
			}
			var parts []string
			for qi := 0; qi < nq; qi++ {
				parts = append(parts, fmt.Sprintf("measure q[%d] -> %s;", qi, cbit(qi)))
			}
			return strings.Join(parts, "\n"), nil
		}
		var parts []string
		for i, qi := range op.Qubits {
			ci := qi
			if i < len(op.MeasTargets) {
				ci = op.MeasTargets[i]
			}
			parts = append(parts, fmt.Sprintf("measure q[%d] -> %s;", qi, cbit(ci)))
		}
		return strings.Join(parts, "\n"), nil
	case ir.OpBARRIER:
		if len(op.Qubits) == 0 {
			return "barrier q;", nil
		}
		var qs []string
		for _, qi := range op.Qubits {
			qs = append(qs, q(qi))
		}
		return fmt.Sprintf("barrier %s;", strings.Join(qs, ",")), nil
	case ir.OpRESET:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("reset %s;", q(op.Qubits[0])), nil
	case ir.OpIF:
		if op.Body == nil && len(op.Then) == 0 {
			return "", fmt.Errorf("IF missing body")
		}
		if op.CondRightBit >= 0 || op.CondCbit < 0 {
			return "", fmt.Errorf("OpenQASM 2 only supports IF c[i]==v — use openqasm (3) for richer conditions")
		}
		for _, b := range append(append([]ir.Op(nil), branchOps(op)...), op.Else...) {
			if b.Kind == ir.OpIF { // if(…) can only guard a single operation
				return "", fmt.Errorf("OpenQASM 2 cannot nest IF — use openqasm (3)")
			}
		}
		emitBody := func(body ir.Op) (string, error) {
			s, err := opToOpenQASM2Mode(body, perBit, nq)
			if err != nil {
				return "", err
			}
			return strings.TrimSuffix(strings.TrimSpace(s), ";"), nil
		}
		bodies := op.Then
		if len(bodies) == 0 && op.Body != nil {
			bodies = []ir.Op{*op.Body}
		}
		var parts []string
		cond := func(v int) string { return fmt.Sprintf("if(c%d==%d)", op.CondCbit, v) }
		for _, b := range bodies {
			s, err := emitBody(b)
			if err != nil {
				return "", err
			}
			parts = append(parts, guardEach(cond(op.CondEq), s)...)
		}
		for _, b := range op.Else {
			s, err := emitBody(b)
			if err != nil {
				return "", err
			}
			elseEq := 0
			if op.CondEq == 0 {
				elseEq = 1
			}
			parts = append(parts, guardEach(cond(elseEq), s)...)
		}
		return strings.Join(parts, "\n"), nil
	case ir.OpWHILE:
		return "", fmt.Errorf("WHILE is not representable in OpenQASM 2.0 subset — use openqasm (3)")
	case ir.OpSWITCH, ir.OpPAR, ir.OpASSERT:
		return "", fmt.Errorf("%s is not representable in OpenQASM 2.0 subset — use openqasm (3)", op.Kind)
	case ir.OpISWAP, ir.OpCRX, ir.OpCRY, ir.OpCSWAP:
		return "", fmt.Errorf("gate %s is not representable in OpenQASM 2.0 subset — use openqasm (3)", op.Kind)
	default:
		return "", fmt.Errorf("unsupported gate %q for OpenQASM 2", op.Kind)
	}
}

// ── Qiskit (IBM) ──────────────────────────────────────────────────────────────

func toQiskit(p *ir.Program) (string, error) {
	n := numQubits(p)
	var b strings.Builder
	b.WriteString("from qiskit import QuantumCircuit\n")
	if hasKind(p.Ops, ir.OpISWAP) {
		b.WriteString("from qiskit.circuit.library import iSwapGate\n")
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "qc = QuantumCircuit(%d, %d)\n", n, max(n, p.ClassicalWidth()))
	all := make([]string, n)
	for i := range all {
		all[i] = strconv.Itoa(i)
	}
	measureAll := fmt.Sprintf("qc.measure([%s], [%s])", strings.Join(all, ", "), strings.Join(all, ", "))
	for _, op := range p.Ops {
		line, err := opToQiskit(op)
		if err != nil {
			return "", err
		}
		// measure every qubit into the matching classical bit, written out
		line = strings.ReplaceAll(line, qiskitMeasureAll, measureAll)
		b.WriteString(line + "\n")
	}
	return b.String(), nil
}

func opToQiskit(op ir.Op) (string, error) { return opToQiskitAt(op, 0) }

// qiskitBlock indents ops as the body of a with statement at nesting depth.
func qiskitBlock(ops []ir.Op, depth int) (string, error) {
	var b strings.Builder
	statements := false
	for _, op := range ops {
		s, err := opToQiskitAt(op, depth)
		if err != nil {
			return "", err
		}
		for _, line := range strings.Split(s, "\n") {
			statements = statements || !strings.HasPrefix(strings.TrimSpace(line), "#")
			b.WriteString("\n    " + line)
		}
	}
	if !statements { // Python needs at least one statement
		b.WriteString("\n    pass")
	}
	return b.String(), nil
}

func opToQiskitAt(op ir.Op, depth int) (string, error) {
	q := op.Qubits
	switch op.Kind {
	case ir.OpH:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.h(%d)", q[0]), nil
	case ir.OpX:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.x(%d)", q[0]), nil
	case ir.OpY:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.y(%d)", q[0]), nil
	case ir.OpZ:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.z(%d)", q[0]), nil
	case ir.OpS:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.s(%d)", q[0]), nil
	case ir.OpT:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.t(%d)", q[0]), nil
	case ir.OpSDG:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.sdg(%d)", q[0]), nil
	case ir.OpTDG:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.tdg(%d)", q[0]), nil
	case ir.OpSX:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.sx(%d)", q[0]), nil
	case ir.OpRX:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.rx(%g, %d)", op.Args[0], q[0]), nil
	case ir.OpRY:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.ry(%g, %d)", op.Args[0], q[0]), nil
	case ir.OpRZ:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.rz(%g, %d)", op.Args[0], q[0]), nil
	case ir.OpP:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.p(%g, %d)", op.Args[0], q[0]), nil
	case ir.OpU:
		if err := checkOp(op, 1, 3); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.u(%g, %g, %g, %d)", op.Args[0], op.Args[1], op.Args[2], q[0]), nil
	case ir.OpCNOT:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.cx(%d, %d)", q[0], q[1]), nil
	case ir.OpCZ:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.cz(%d, %d)", q[0], q[1]), nil
	case ir.OpSWAP:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.swap(%d, %d)", q[0], q[1]), nil
	case ir.OpISWAP:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.append(iSwapGate(), [%d, %d])", q[0], q[1]), nil
	case ir.OpCRX:
		if err := checkOp(op, 2, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.crx(%g, %d, %d)", op.Args[0], q[0], q[1]), nil
	case ir.OpCRY:
		if err := checkOp(op, 2, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.cry(%g, %d, %d)", op.Args[0], q[0], q[1]), nil
	case ir.OpCRZ:
		if err := checkOp(op, 2, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.crz(%g, %d, %d)", op.Args[0], q[0], q[1]), nil
	case ir.OpCCX:
		if err := checkOp(op, 3, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.ccx(%d, %d, %d)", q[0], q[1], q[2]), nil
	case ir.OpCSWAP:
		if err := checkOp(op, 3, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.cswap(%d, %d, %d)", q[0], q[1], q[2]), nil
	case ir.OpMEASURE:
		if len(q) == 0 {
			// measure into the declared register; measure_all() would add a
			// second register and leave c empty
			return qiskitMeasureAll, nil
		}
		targets := make([]int, len(q))
		for i, qi := range q {
			targets[i] = qi
			if i < len(op.MeasTargets) {
				targets[i] = op.MeasTargets[i]
			}
		}
		if len(q) == 1 {
			return fmt.Sprintf("qc.measure(%d, %d)", q[0], targets[0]), nil
		}
		qs := make([]string, len(q))
		cs := make([]string, len(q))
		for i := range q {
			qs[i] = fmt.Sprintf("%d", q[i])
			cs[i] = fmt.Sprintf("%d", targets[i])
		}
		return fmt.Sprintf("qc.measure([%s], [%s])", strings.Join(qs, ", "), strings.Join(cs, ", ")), nil
	case ir.OpBARRIER:
		if len(q) == 0 {
			return "qc.barrier()", nil
		}
		indices := make([]string, len(q))
		for i, qi := range q {
			indices[i] = fmt.Sprintf("%d", qi)
		}
		return fmt.Sprintf("qc.barrier(%s)", strings.Join(indices, ", ")), nil
	case ir.OpRESET:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("qc.reset(%d)", q[0]), nil
	case ir.OpIF:
		if len(op.Then) == 0 && op.Body == nil {
			return "", fmt.Errorf("IF missing body")
		}
		if op.CondRightBit >= 0 || op.CondCbit < 0 {
			return "", fmt.Errorf("Qiskit export only supports IF c[i]==v — use OpenQASM 3 for richer conditions")
		}
		then, err := qiskitBlock(branchOps(op), depth+1)
		if err != nil {
			return "", err
		}
		head := fmt.Sprintf("with qc.if_test((qc.clbits[%d], %d))", op.CondCbit, op.CondEq)
		if len(op.Else) == 0 {
			return head + ":" + then, nil
		}
		els, err := qiskitBlock(op.Else, depth+1)
		if err != nil {
			return "", err
		}
		// A nested if must not rebind the name the outer else still needs.
		name := "else_"
		if depth > 0 {
			name = fmt.Sprintf("else_%d", depth)
		}
		return fmt.Sprintf("%s as %s:%s\nwith %s:%s", head, name, then, name, els), nil
	case ir.OpWHILE:
		if len(op.Then) == 0 {
			return "", fmt.Errorf("WHILE missing body")
		}
		if op.CondRightBit >= 0 || op.CondCbit < 0 {
			return "", fmt.Errorf("Qiskit export only supports WHILE c[i]==v — use OpenQASM 3 for richer conditions")
		}
		// At most MAX passes, each run only while the test holds. The test is
		// evaluated on the device, not by Python while building the circuit.
		body, err := qiskitBlock(op.Then, depth+2)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("with qc.for_loop(range(%d)):\n    with qc.if_test((qc.clbits[%d], %d)):%s",
			op.MaxIter, op.CondCbit, op.CondEq, strings.ReplaceAll(body, "\n", "\n    ")), nil
	case ir.OpSWITCH:
		return "", fmt.Errorf("SWITCH is not exported to Qiskit yet — use OpenQASM 3")
	case ir.OpPAR:
		var parts []string
		for _, b := range op.Then {
			s, err := opToQiskitAt(b, depth)
			if err != nil {
				return "", err
			}
			parts = append(parts, s)
		}
		return "# PAR\n" + strings.Join(parts, "\n"), nil
	case ir.OpASSERT:
		return fmt.Sprintf("# ASSERT %s (local sim only)", openQASMCond(op)), nil
	default:
		return "", fmt.Errorf("unsupported gate %q", op.Kind)
	}
}

// ── Cirq (Google) ─────────────────────────────────────────────────────────────

func toCirq(p *ir.Program) (string, error) {
	n := numQubits(p)
	w := cirqWriter{n: n, keys: map[int]string{}, writes: map[int]int{}}
	// A circuit whose only readout is one final bare MEASURE keeps the single
	// key 'result'. Anything else gets one key per classical bit.
	if k := len(p.Ops); k > 0 && p.Ops[k-1].Kind == ir.OpMEASURE && len(p.Ops[k-1].Qubits) == 0 {
		w.single = true
		for _, op := range p.Ops[:k-1] {
			if op.Kind == ir.OpMEASURE || op.Kind == ir.OpIF || op.Kind == ir.OpPAR {
				w.single = false
			}
		}
	}
	if err := w.ops(p.Ops, nil); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("import cirq\n")
	if w.sympy {
		b.WriteString("import sympy\n")
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "q = cirq.LineQubit.range(%d)\n", n)
	b.WriteString("ops = []\n")
	b.WriteString(w.b.String())
	for k, count := range w.writes {
		if count > 1 {
			w.renamed = append(w.renamed, k)
		}
	}
	sort.Ints(w.renamed)
	for _, k := range w.renamed {
		fmt.Fprintf(&b, "# c[%d] is measured more than once: its final value has key '%s'\n", k, w.keys[k])
	}
	b.WriteString("\ncircuit = cirq.Circuit(ops)\n")
	b.WriteString("print(circuit)\n")
	return b.String(), nil
}

// cirqWriter maps Quell classical bits to Cirq measurement keys. Every write
// to a bit gets a fresh key ('c3', then 'c3_1'), and a condition names the
// latest one. Measurements cannot sit inside a Cirq condition, so which write
// is the latest is known here.
type cirqWriter struct {
	b       strings.Builder
	n       int
	keys    map[int]string // classical bit → key of its latest write
	writes  map[int]int
	renamed []int
	single  bool
	sympy   bool
}

func (w *cirqWriter) ops(ops []ir.Op, conds []string) error {
	for _, op := range ops {
		if err := w.op(op, conds); err != nil {
			return err
		}
	}
	return nil
}

func (w *cirqWriter) op(op ir.Op, conds []string) error {
	switch op.Kind {
	case ir.OpMEASURE:
		if len(conds) > 0 {
			return fmt.Errorf("Cirq cannot measure inside IF — use openqasm")
		}
		if w.single {
			w.b.WriteString("ops.append(cirq.measure(*q, key='result'))\n")
			return nil
		}
		op = explicitMeasures([]ir.Op{op}, w.n)[0]
		for i, qi := range op.Qubits {
			k := measuredBit(op, i)
			key := fmt.Sprintf("c%d", k)
			if w.writes[k] > 0 {
				key = fmt.Sprintf("c%d_%d", k, w.writes[k])
			}
			w.writes[k]++
			w.keys[k] = key
			fmt.Fprintf(&w.b, "ops.append(cirq.measure(q[%d], key='%s'))\n", qi, key)
		}
		return nil
	case ir.OpIF:
		if op.Body == nil && len(op.Then) == 0 {
			return fmt.Errorf("IF missing body")
		}
		if op.CondRightBit >= 0 || op.CondCbit < 0 {
			return fmt.Errorf("Cirq export supports only IF c[i]==v — use openqasm")
		}
		key, measured := w.keys[op.CondCbit]
		if !measured || op.CondEq < 0 || op.CondEq > 1 { // the outcome is already known
			if !measured && op.CondEq == 0 {
				return w.ops(branchOps(op), conds)
			}
			return w.ops(op.Else, conds)
		}
		isOne := fmt.Sprintf("'%s'", key)
		isZero := fmt.Sprintf("sympy.Eq(sympy.Symbol('%s'), 0)", key)
		then, els := isOne, isZero
		if op.CondEq == 0 {
			then, els = isZero, isOne
		}
		w.sympy = w.sympy || op.CondEq == 0 || len(op.Else) > 0
		with := func(c string) []string { return append(append([]string(nil), conds...), c) }
		if err := w.ops(branchOps(op), with(then)); err != nil {
			return err
		}
		return w.ops(op.Else, with(els))
	case ir.OpPAR:
		w.b.WriteString("# PAR\n")
		return w.ops(op.Then, conds)
	case ir.OpU:
		if err := checkOp(op, 1, 3); err != nil {
			return err
		}
		// U(θ,φ,λ) = Rz(φ)·Ry(θ)·Rz(λ) up to a global phase
		for _, g := range []ir.Op{
			{Kind: ir.OpRZ, Qubits: op.Qubits, Args: op.Args[2:3]},
			{Kind: ir.OpRY, Qubits: op.Qubits, Args: op.Args[:1]},
			{Kind: ir.OpRZ, Qubits: op.Qubits, Args: op.Args[1:2]},
		} {
			if err := w.op(g, conds); err != nil {
				return err
			}
		}
		return nil
	}
	line, err := opToCirq(op)
	if err != nil {
		return err
	}
	if expr, ok := strings.CutPrefix(line, "ops.append("); ok && len(conds) > 0 {
		expr = strings.TrimSuffix(expr, ")")
		line = fmt.Sprintf("ops.append((%s).with_classical_controls(%s))", expr, strings.Join(conds, ", "))
	}
	w.b.WriteString(line + "\n")
	return nil
}

// opToCirq writes one gate, reset or barrier. cirqWriter handles the rest.
func opToCirq(op ir.Op) (string, error) {
	q := func(i int) string { return fmt.Sprintf("q[%d]", i) }
	switch op.Kind {
	case ir.OpH:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.H(%s))", q(op.Qubits[0])), nil
	case ir.OpX:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.X(%s))", q(op.Qubits[0])), nil
	case ir.OpY:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.Y(%s))", q(op.Qubits[0])), nil
	case ir.OpZ:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.Z(%s))", q(op.Qubits[0])), nil
	case ir.OpS:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.S(%s))", q(op.Qubits[0])), nil
	case ir.OpT:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.T(%s))", q(op.Qubits[0])), nil
	case ir.OpSDG:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.S(%s)**-1)", q(op.Qubits[0])), nil
	case ir.OpTDG:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.T(%s)**-1)", q(op.Qubits[0])), nil
	case ir.OpSX:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.X(%s)**0.5)", q(op.Qubits[0])), nil
	case ir.OpRX:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.rx(rads=%g)(%s))", op.Args[0], q(op.Qubits[0])), nil
	case ir.OpRY:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.ry(rads=%g)(%s))", op.Args[0], q(op.Qubits[0])), nil
	case ir.OpRZ:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.rz(rads=%g)(%s))", op.Args[0], q(op.Qubits[0])), nil
	case ir.OpP:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.ZPowGate(exponent=%g/%g)(%s))", op.Args[0], math.Pi, q(op.Qubits[0])), nil
	case ir.OpCNOT:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.CNOT(%s, %s))", q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpCZ:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.CZ(%s, %s))", q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpSWAP:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.SWAP(%s, %s))", q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpISWAP:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.ISWAP(%s, %s))", q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpCRX:
		if err := checkOp(op, 2, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.rx(rads=%g).controlled()(%s, %s))", op.Args[0], q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpCRY:
		if err := checkOp(op, 2, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.ry(rads=%g).controlled()(%s, %s))", op.Args[0], q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpCRZ:
		if err := checkOp(op, 2, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.rz(rads=%g).controlled()(%s, %s))", op.Args[0], q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpCCX:
		if err := checkOp(op, 3, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.CCX(%s, %s, %s))", q(op.Qubits[0]), q(op.Qubits[1]), q(op.Qubits[2])), nil
	case ir.OpCSWAP:
		if err := checkOp(op, 3, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.CSWAP(%s, %s, %s))", q(op.Qubits[0]), q(op.Qubits[1]), q(op.Qubits[2])), nil
	case ir.OpBARRIER:
		// Cirq has no barrier instruction — moments provide equivalent grouping
		return "# barrier (use cirq.Circuit([cirq.Moment(ops)]) for explicit moment separation)", nil
	case ir.OpRESET:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("ops.append(cirq.reset(%s))", q(op.Qubits[0])), nil
	case ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT:
		return "", fmt.Errorf("%s is not exported to Cirq — use openqasm", op.Kind)
	default:
		return "", fmt.Errorf("unsupported gate %q", op.Kind)
	}
}

// ── AWS Braket ────────────────────────────────────────────────────────────────

// toBraket writes Amazon Braket SDK source. Braket reports final qubit
// measurements only, so Quell's classical bits are rebuilt from them, and a
// program that uses a qubit after measuring it is refused.
func toBraket(p *ir.Program) (string, error) {
	n := numQubits(p)
	var ops []ir.Op
	var flatten func([]ir.Op)
	flatten = func(in []ir.Op) {
		for _, op := range in {
			if op.Kind == ir.OpPAR {
				flatten(op.Then)
				continue
			}
			ops = append(ops, op)
		}
	}
	flatten(p.Ops)

	bareOnly, bare := true, false
	for _, op := range ops {
		if op.Kind == ir.OpMEASURE {
			bare = bare || len(op.Qubits) == 0
			bareOnly = bareOnly && len(op.Qubits) == 0
		}
	}
	if !bareOnly {
		ops = explicitMeasures(ops, n)
	}

	var b strings.Builder
	b.WriteString("from braket.circuits import Circuit\n")
	b.WriteString("from braket.devices import LocalSimulator\n\n")
	b.WriteString("circuit = Circuit()\n")
	used, measured := make([]bool, n), make([]bool, n)
	var writes []string
	remap := false
	for _, op := range ops {
		if op.Kind == ir.OpMEASURE {
			if len(op.Qubits) == 0 {
				for q := range measured {
					measured[q] = true
				}
			}
			for i, q := range op.Qubits {
				if q < 0 || q >= n {
					return "", fmt.Errorf("invalid qubit %d", q)
				}
				bit := measuredBit(op, i)
				remap = remap || bit != q
				writes = append(writes, fmt.Sprintf("(%d, %d)", q, bit))
				if !measured[q] {
					fmt.Fprintf(&b, "circuit.measure(%d)\n", q)
				}
				measured[q] = true
			}
			continue
		}
		if op.Kind != ir.OpBARRIER && op.Kind != ir.OpASSERT {
			for _, q := range op.Qubits {
				if q >= 0 && q < n {
					if measured[q] {
						return "", fmt.Errorf("Braket reports final measurements only, so %s on qubit %d after its MEASURE cannot be exported — use openqasm", op.Kind, q)
					}
					used[q] = true
				}
			}
		}
		line, err := opToBraket(op)
		if err != nil {
			return "", err
		}
		b.WriteString(line + "\n")
	}
	if bare && bareOnly {
		for q := range used { // Braket leaves out qubits no instruction names
			if !used[q] {
				fmt.Fprintf(&b, "circuit.i(%d)\n", q)
			}
		}
		b.WriteString("# Braket measures all qubits implicitly when running on a simulator/device\n")
	}
	b.WriteString("\ndevice = LocalSimulator()\n")
	b.WriteString("result = device.run(circuit, shots=1024).result()\n")
	if !remap {
		b.WriteString("print(result.measurement_counts)\n")
		return b.String(), nil
	}
	b.WriteString("\n# (qubit, classical bit) in source order; keys below list c[0] first\n")
	fmt.Fprintf(&b, "writes = [%s]\n", strings.Join(writes, ", "))
	b.WriteString("counts = {}\n")
	b.WriteString("for shot in result.measurements:\n")
	fmt.Fprintf(&b, "    c = [0] * %d\n", max(n, p.ClassicalWidth()))
	b.WriteString("    for qubit, bit in writes:\n")
	b.WriteString("        c[bit] = int(shot[result.measured_qubits.index(qubit)])\n")
	b.WriteString("    key = ''.join(map(str, c))\n")
	b.WriteString("    counts[key] = counts.get(key, 0) + 1\n")
	b.WriteString("print(counts)\n")
	return b.String(), nil
}

// opToBraket writes one gate. toBraket handles MEASURE and PAR.
func opToBraket(op ir.Op) (string, error) {
	q := op.Qubits
	switch op.Kind {
	case ir.OpH:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.h(%d)", q[0]), nil
	case ir.OpX:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.x(%d)", q[0]), nil
	case ir.OpY:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.y(%d)", q[0]), nil
	case ir.OpZ:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.z(%d)", q[0]), nil
	case ir.OpS:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.s(%d)", q[0]), nil
	case ir.OpT:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.t(%d)", q[0]), nil
	case ir.OpSDG:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.si(%d)", q[0]), nil
	case ir.OpTDG:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.ti(%d)", q[0]), nil
	case ir.OpSX:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.v(%d)", q[0]), nil
	case ir.OpRX:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.rx(%d, %g)", q[0], op.Args[0]), nil
	case ir.OpRY:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.ry(%d, %g)", q[0], op.Args[0]), nil
	case ir.OpRZ:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.rz(%d, %g)", q[0], op.Args[0]), nil
	case ir.OpP:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.phaseshift(%d, %g)", q[0], op.Args[0]), nil
	case ir.OpU:
		if err := checkOp(op, 1, 3); err != nil {
			return "", err
		}
		// U(θ,φ,λ) decomposed as Rz(φ)·Ry(θ)·Rz(λ)
		return fmt.Sprintf(
			"circuit.rz(%d, %g); circuit.ry(%d, %g); circuit.rz(%d, %g)",
			q[0], op.Args[2], q[0], op.Args[0], q[0], op.Args[1],
		), nil
	case ir.OpCNOT:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.cnot(%d, %d)", q[0], q[1]), nil
	case ir.OpCZ:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.cz(%d, %d)", q[0], q[1]), nil
	case ir.OpSWAP:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.swap(%d, %d)", q[0], q[1]), nil
	case ir.OpISWAP:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.iswap(%d, %d)", q[0], q[1]), nil
	case ir.OpCRX, ir.OpCRY, ir.OpCRZ:
		if err := checkOp(op, 2, 1); err != nil {
			return "", err
		}
		// The SDK has no controlled-rotation gates. RY and RZ flip sign under
		// a CNOT, and RX is RY conjugated by S.
		half := op.Args[0] / 2
		gate, before, after := "ry", "", ""
		switch op.Kind {
		case ir.OpCRZ:
			gate = "rz"
		case ir.OpCRX:
			before, after = fmt.Sprintf("circuit.s(%d); ", q[1]), fmt.Sprintf("; circuit.si(%d)", q[1])
		}
		return fmt.Sprintf("%scircuit.%s(%d, %g); circuit.cnot(%d, %d); circuit.%s(%d, %g); circuit.cnot(%d, %d)%s",
			before, gate, q[1], half, q[0], q[1], gate, q[1], -half, q[0], q[1], after), nil
	case ir.OpCCX:
		if err := checkOp(op, 3, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.ccnot(%d, %d, %d)", q[0], q[1], q[2]), nil
	case ir.OpCSWAP:
		if err := checkOp(op, 3, 0); err != nil {
			return "", err
		}
		return fmt.Sprintf("circuit.cswap(%d, %d, %d)", q[0], q[1], q[2]), nil
	case ir.OpBARRIER:
		return "# barrier (Braket uses circuit slices; no explicit barrier instruction)", nil
	case ir.OpRESET:
		return "", fmt.Errorf("Braket target does not support RESET; reset cannot be omitted or treated as unitary")
	case ir.OpASSERT:
		return fmt.Sprintf("# ASSERT %s (local sim only)", openQASMCond(op)), nil
	case ir.OpIF, ir.OpWHILE, ir.OpSWITCH:
		return "", fmt.Errorf("%s is not exported to Braket — use openqasm", op.Kind)
	default:
		return "", fmt.Errorf("unsupported gate %q", op.Kind)
	}
}

// ── Q# (Microsoft Quantum Development Kit) ────────────────────────────────────

func toQSharp(p *ir.Program) (string, error) {
	n := numQubits(p)
	w := qsharpWriter{n: n, width: max(n, p.ClassicalWidth())}
	ops := p.Ops
	if !hasKind(ops, ir.OpMEASURE) { // Run() still has to return something
		ops = append(append([]ir.Op(nil), ops...), ir.Op{Kind: ir.OpMEASURE})
	}
	var body strings.Builder
	for _, op := range ops {
		lines, err := w.op(op, "        ")
		if err != nil {
			return "", err
		}
		body.WriteString(lines)
	}
	var b strings.Builder
	b.WriteString("namespace QuellExport {\n")
	b.WriteString("    open Microsoft.Quantum.Intrinsic;\n")
	b.WriteString("    open Microsoft.Quantum.Canon;\n")
	b.WriteString("    open Microsoft.Quantum.Math;\n\n")
	b.WriteString("    // Returns the classical register: element k is c[k].\n")
	b.WriteString("    operation Run() : Result[] {\n")
	fmt.Fprintf(&b, "        use qs = Qubit[%d];\n", n)
	fmt.Fprintf(&b, "        mutable c = [Zero, size = %d];\n", w.width)
	b.WriteString(body.String())
	b.WriteString("        ResetAll(qs);\n")
	b.WriteString("        return c;\n")
	b.WriteString("    }\n")
	b.WriteString("}\n")
	return b.String(), nil
}

// hasKind reports whether kind appears anywhere, branches included.
func hasKind(ops []ir.Op, kind ir.OpKind) bool {
	found := false
	mapOps(ops, func(op ir.Op) ir.Op {
		found = found || op.Kind == kind
		return op
	})
	return found
}

// qsharpWriter keeps Quell's classical register in a mutable Result array, so
// a condition reads the recorded outcome instead of measuring a qubit again.
type qsharpWriter struct{ n, width int }

// registerEquals is the Q# test for int(c) == v, c[0] least significant.
func (w qsharpWriter) registerEquals(v int) string {
	if v < 0 || w.width < 63 && v>>w.width != 0 {
		return "false"
	}
	parts := make([]string, w.width)
	for k := range parts {
		want := "Zero"
		if k < 63 && v>>k&1 == 1 {
			want = "One"
		}
		parts[k] = fmt.Sprintf("c[%d] == %s", k, want)
	}
	return strings.Join(parts, " and ")
}

func (w qsharpWriter) equals(bit, v int) string {
	switch {
	case bit < 0:
		return w.registerEquals(v)
	case v == 0:
		return fmt.Sprintf("c[%d] == Zero", bit)
	case v == 1:
		return fmt.Sprintf("c[%d] == One", bit)
	}
	return "false"
}

func (w qsharpWriter) cond(op ir.Op) string {
	if op.CondRightBit >= 0 {
		return fmt.Sprintf("c[%d] == c[%d]", op.CondCbit, op.CondRightBit)
	}
	return w.equals(op.CondCbit, op.CondEq)
}

func (w qsharpWriter) block(ops []ir.Op, indent string) (string, error) {
	var b strings.Builder
	b.WriteString("{\n")
	for _, op := range ops {
		s, err := w.op(op, indent+"    ")
		if err != nil {
			return "", err
		}
		b.WriteString(s)
	}
	b.WriteString(indent + "}")
	return b.String(), nil
}

func (w qsharpWriter) op(op ir.Op, indent string) (string, error) {
	switch op.Kind {
	case ir.OpMEASURE:
		op = explicitMeasures([]ir.Op{op}, w.n)[0]
		var b strings.Builder
		for i, q := range op.Qubits {
			fmt.Fprintf(&b, "%sset c w/= %d <- M(qs[%d]);\n", indent, measuredBit(op, i), q)
		}
		return b.String(), nil
	case ir.OpIF:
		if op.Body == nil && len(op.Then) == 0 {
			return "", fmt.Errorf("IF missing body")
		}
		then, err := w.block(branchOps(op), indent)
		if err != nil {
			return "", err
		}
		out := fmt.Sprintf("%sif (%s) %s", indent, w.cond(op), then)
		if len(op.Else) > 0 {
			els, err := w.block(op.Else, indent)
			if err != nil {
				return "", err
			}
			out += " else " + els
		}
		return out + "\n", nil
	case ir.OpWHILE:
		if len(op.Then) == 0 {
			return "", fmt.Errorf("WHILE missing body")
		}
		// At most MAX passes, each run only while the test holds.
		body, err := w.block(op.Then, indent+"    ")
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%sfor _ in 1..%d {\n%s    if (%s) %s\n%s}\n", indent, op.MaxIter, indent, w.cond(op), body, indent), nil
	case ir.OpSWITCH:
		if len(op.Cases) == 0 {
			return "", fmt.Errorf("SWITCH missing cases")
		}
		out, kw := indent, "if"
		var fallback []ir.Op
		for _, arm := range op.Cases {
			if arm.Default {
				fallback = arm.Body
				continue
			}
			body, err := w.block(arm.Body, indent)
			if err != nil {
				return "", err
			}
			out += fmt.Sprintf("%s (%s) %s ", kw, w.equals(op.CondCbit, arm.Value), body)
			kw = "elif"
		}
		body, err := w.block(fallback, indent)
		if err != nil {
			return "", err
		}
		if kw == "if" { // only a DEFAULT arm
			return indent + "if (true) " + body + "\n", nil
		}
		return out + "else " + body + "\n", nil
	case ir.OpPAR:
		var b strings.Builder
		b.WriteString(indent + "// PAR (sequentialized in Q# export)\n")
		for _, child := range op.Then {
			s, err := w.op(child, indent)
			if err != nil {
				return "", err
			}
			b.WriteString(s)
		}
		return b.String(), nil
	}
	return opToQSharp(op, indent)
}

// qsharpDouble writes an angle as a Q# Double: 1 alone would be an Int.
func qsharpDouble(v float64) string {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

// opToQSharp writes one gate, reset or comment. qsharpWriter handles the rest.
func opToQSharp(op ir.Op, indent string) (string, error) {
	q := func(i int) string { return fmt.Sprintf("qs[%d]", i) }
	switch op.Kind {
	case ir.OpH:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("H(%s);\n", q(op.Qubits[0])), nil
	case ir.OpX:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("X(%s);\n", q(op.Qubits[0])), nil
	case ir.OpY:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("Y(%s);\n", q(op.Qubits[0])), nil
	case ir.OpZ:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("Z(%s);\n", q(op.Qubits[0])), nil
	case ir.OpS:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("S(%s);\n", q(op.Qubits[0])), nil
	case ir.OpT:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("T(%s);\n", q(op.Qubits[0])), nil
	case ir.OpSDG:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("Adjoint S(%s);\n", q(op.Qubits[0])), nil
	case ir.OpTDG:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("Adjoint T(%s);\n", q(op.Qubits[0])), nil
	case ir.OpSX:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("Rx(PI() / 2.0, %s);\n", q(op.Qubits[0])), nil
	case ir.OpRX:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("Rx(%s, %s);\n", qsharpDouble(op.Args[0]), q(op.Qubits[0])), nil
	case ir.OpRY:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("Ry(%s, %s);\n", qsharpDouble(op.Args[0]), q(op.Qubits[0])), nil
	case ir.OpRZ:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("Rz(%s, %s);\n", qsharpDouble(op.Args[0]), q(op.Qubits[0])), nil
	case ir.OpP:
		if err := checkOp(op, 1, 1); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("R1(%s, %s);\n", qsharpDouble(op.Args[0]), q(op.Qubits[0])), nil
	case ir.OpU:
		if err := checkOp(op, 1, 3); err != nil {
			return "", err
		}
		qi := q(op.Qubits[0])
		return indent + fmt.Sprintf("Rz(%s, %s);\n", qsharpDouble(op.Args[2]), qi) +
			indent + fmt.Sprintf("Ry(%s, %s);\n", qsharpDouble(op.Args[0]), qi) +
			indent + fmt.Sprintf("Rz(%s, %s);\n", qsharpDouble(op.Args[1]), qi), nil
	case ir.OpCNOT:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("CNOT(%s, %s);\n", q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpCZ:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("CZ(%s, %s);\n", q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpSWAP:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("SWAP(%s, %s);\n", q(op.Qubits[0]), q(op.Qubits[1])), nil
	case ir.OpISWAP:
		if err := checkOp(op, 2, 0); err != nil {
			return "", err
		}
		// Exact Clifford expansion; the standard library has no iSWAP.
		x, y := q(op.Qubits[0]), q(op.Qubits[1])
		return indent + strings.Join([]string{
			fmt.Sprintf("S(%s);", x), fmt.Sprintf("S(%s);", y), fmt.Sprintf("H(%s);", x),
			fmt.Sprintf("CNOT(%s, %s);", x, y), fmt.Sprintf("CNOT(%s, %s);", y, x), fmt.Sprintf("H(%s);", y),
		}, "\n"+indent) + "\n", nil
	case ir.OpCCX:
		if err := checkOp(op, 3, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("CCNOT(%s, %s, %s);\n", q(op.Qubits[0]), q(op.Qubits[1]), q(op.Qubits[2])), nil
	case ir.OpCSWAP:
		if err := checkOp(op, 3, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("Controlled SWAP([%s], (%s, %s));\n", q(op.Qubits[0]), q(op.Qubits[1]), q(op.Qubits[2])), nil
	case ir.OpCRX:
		if err := checkOp(op, 2, 1); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("Controlled Rx([%s], (%s, %s));\n", q(op.Qubits[0]), qsharpDouble(op.Args[0]), q(op.Qubits[1])), nil
	case ir.OpCRY:
		if err := checkOp(op, 2, 1); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("Controlled Ry([%s], (%s, %s));\n", q(op.Qubits[0]), qsharpDouble(op.Args[0]), q(op.Qubits[1])), nil
	case ir.OpCRZ:
		if err := checkOp(op, 2, 1); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("Controlled Rz([%s], (%s, %s));\n", q(op.Qubits[0]), qsharpDouble(op.Args[0]), q(op.Qubits[1])), nil
	case ir.OpRESET:
		if err := checkOp(op, 1, 0); err != nil {
			return "", err
		}
		return indent + fmt.Sprintf("Reset(%s);\n", q(op.Qubits[0])), nil
	case ir.OpBARRIER:
		return indent + "// barrier\n", nil
	case ir.OpASSERT:
		return indent + fmt.Sprintf("// ASSERT %s\n", openQASMCond(op)), nil
	default:
		return "", fmt.Errorf("unsupported gate %q for Q#", op.Kind)
	}
}

// guardEach puts an OpenQASM 2 if(...) in front of every statement of a
// body that expands to several statements (swap, measure lists, ...).
func guardEach(cond, body string) []string {
	var out []string
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if i := strings.Index(line, "//"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		for _, st := range strings.Split(line, ";") {
			if st = strings.TrimSpace(st); st != "" {
				out = append(out, fmt.Sprintf("%s %s;", cond, st))
			}
		}
	}
	return out
}

// qiskitMeasureAll is opToQiskit's spelling of "measure every qubit"; the
// circuit writer replaces it with explicit lists ([0, 1], [0, 1]). It never
// uses measure_all(), which would add a second classical register.
const qiskitMeasureAll = "qc.measure(range(qc.num_qubits), range(qc.num_qubits))"
