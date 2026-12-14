// Copyright 2026 Magnobit, Inc. All rights reserved.

package cudaq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/internal/processio"
)

// Observe targets. qpp-cpu runs anywhere CUDA-Q is installed; the others need
// an NVIDIA GPU and fail with a clear error when none is present. Nothing here
// falls back to another target or to the pure-Go engines.
var observeTargets = map[string]string{
	"qpp-cpu":     `cudaq.set_target("qpp-cpu")`,
	"nvidia":      `cudaq.set_target("nvidia")`,
	"nvidia-fp64": `cudaq.set_target("nvidia", option="fp64")`,
	"nvidia-mgpu": `cudaq.set_target("nvidia", option="mgpu,fp64")`,
	"tensornet":   `cudaq.set_target("tensornet")`,
}

// ObserveTargets lists the accepted target names.
func ObserveTargets() []string {
	return []string{"qpp-cpu", "nvidia", "nvidia-fp64", "nvidia-mgpu", "tensornet"}
}

func needsGPU(target string) bool { return target != "qpp-cpu" }

// slot is one symbolic angle occurrence in the emitted kernel: its value is
// Scale*params[Param] + Shift. Shiftable is true when the angle enters as
// exp(-i a G/2) with G² = I, so the two-term parameter-shift rule is exact.
type slot struct {
	Param     string
	Scale     float64
	Shift     float64
	Shiftable bool
}

// ObserveKernel is a parameterised CUDA-Q kernel for expectation values.
type ObserveKernel struct {
	Source string // Python: imports, @cudaq.kernel def quell(a: list[float])
	slots  []slot
	params []string
	nq     int
}

// EmitObserve lowers the unitary part of a program to a CUDA-Q kernel whose
// argument a holds one entry per symbolic angle occurrence. Terminal
// measurements are dropped (expectation values are taken on the state before
// them, as Quell's own observe does); any other non-unitary op is an error.
func EmitObserve(p *ir.Program) (*ObserveKernel, error) {
	if p == nil {
		return nil, fmt.Errorf("cudaq: nil program")
	}
	ops := p.Ops
	for len(ops) > 0 && (ops[len(ops)-1].Kind == ir.OpMEASURE || ops[len(ops)-1].Kind == ir.OpBARRIER) {
		ops = ops[:len(ops)-1]
	}
	k := &ObserveKernel{nq: max(1, p.NumQubits), params: append([]string(nil), p.Params...)}
	var b strings.Builder
	var exprErr error
	angle := func(op ir.Op, i int, shiftable bool) string {
		if i < len(op.ArgNames) && op.ArgNames[i] != "" {
			if !ir.IsPlainParam(op.ArgNames[i]) {
				exprErr = fmt.Errorf("cudaq observe: angle expression %q on %s is not affine in one parameter; bind it or rewrite it as scale*param+shift", op.ArgNames[i], op.Kind)
			}
			s := slot{Param: op.ArgNames[i], Scale: 1, Shiftable: shiftable}
			if i < len(op.ArgScale) && op.ArgScale != nil {
				s.Scale = op.ArgScale[i]
			}
			if i < len(op.ArgShift) && op.ArgShift != nil {
				s.Shift = op.ArgShift[i]
			}
			k.slots = append(k.slots, s)
			return fmt.Sprintf("a[%d]", len(k.slots)-1)
		}
		v := 0.0
		if i < len(op.Args) {
			v = op.Args[i]
		}
		return strconv.FormatFloat(v, 'g', 17, 64)
	}
	for _, op := range ops {
		if len(op.Then) > 0 || len(op.Else) > 0 || op.Body != nil || len(op.Cases) > 0 {
			return nil, fmt.Errorf("cudaq observe: %s is not supported; observe needs a unitary circuit", op.Kind)
		}
		q := func(i int) string { return "q[" + strconv.Itoa(op.Qubits[i]) + "]" }
		w := func(format string, args ...any) { fmt.Fprintf(&b, "    "+format+"\n", args...) }
		switch op.Kind {
		case ir.OpBARRIER:
		case ir.OpH, ir.OpX, ir.OpY, ir.OpZ, ir.OpS, ir.OpT:
			w("%s(%s)", strings.ToLower(string(op.Kind)), q(0))
		case ir.OpSDG:
			w("s.adj(%s)", q(0))
		case ir.OpTDG:
			w("t.adj(%s)", q(0))
		case ir.OpSX: // equal to RX(pi/2) up to global phase
			w("rx(%s, %s)", strconv.FormatFloat(math.Pi/2, 'g', 17, 64), q(0))
		case ir.OpRX, ir.OpRY, ir.OpRZ:
			w("%s(%s, %s)", strings.ToLower(string(op.Kind)), angle(op, 0, true), q(0))
		case ir.OpP: // P(l) = e^{il/2} RZ(l): same expectation values, shiftable
			w("rz(%s, %s)", angle(op, 0, true), q(0))
		case ir.OpU: // U(t,f,l) = RZ(f) RY(t) RZ(l) up to global phase
			th, ph, la := angle(op, 0, true), angle(op, 1, true), angle(op, 2, true)
			w("rz(%s, %s)", la, q(0))
			w("ry(%s, %s)", th, q(0))
			w("rz(%s, %s)", ph, q(0))
		case ir.OpCNOT:
			w("x.ctrl(%s, %s)", q(0), q(1))
		case ir.OpCZ:
			w("z.ctrl(%s, %s)", q(0), q(1))
		case ir.OpSWAP:
			w("swap(%s, %s)", q(0), q(1))
		case ir.OpISWAP: // (S x S)(H x I) CX01 CX10 (I x H)
			w("s(%s)", q(0))
			w("s(%s)", q(1))
			w("h(%s)", q(0))
			w("x.ctrl(%s, %s)", q(0), q(1))
			w("x.ctrl(%s, %s)", q(1), q(0))
			w("h(%s)", q(1))
		case ir.OpCRX, ir.OpCRY, ir.OpCRZ: // controlled rotations: no two-term shift rule
			w("%s.ctrl(%s, %s, %s)", strings.ToLower(string(op.Kind[1:])), angle(op, 0, false), q(0), q(1))
		case ir.OpCCX:
			w("x.ctrl(%s, %s, %s)", q(0), q(1), q(2))
		case ir.OpCSWAP:
			w("swap.ctrl(%s, %s, %s)", q(0), q(1), q(2))
		default:
			return nil, fmt.Errorf("cudaq observe: %s is not supported; observe needs a unitary circuit", op.Kind)
		}
	}
	var src strings.Builder
	src.WriteString("@cudaq.kernel\ndef quell(a: list[float]):\n")
	fmt.Fprintf(&src, "    q = cudaq.qvector(%d)\n", k.nq)
	src.WriteString(b.String())
	k.Source = src.String()
	if exprErr != nil {
		return nil, exprErr
	}
	return k, nil
}

// SpinOperator writes a CUDA-Q spin operator expression for an observable.
func SpinOperator(o parser.ObservableDecl) (string, error) {
	if len(o.Terms) == 0 {
		return "", fmt.Errorf("cudaq observe: observable %s has no terms", o.Name)
	}
	var terms []string
	for _, t := range o.Terms {
		f := []string{strconv.FormatFloat(t.Coeff, 'g', 17, 64)}
		for _, p := range t.Ops {
			switch p.Axis {
			case "X", "Y", "Z", "I":
				f = append(f, fmt.Sprintf("cudaq.spin.%s(%d)", strings.ToLower(p.Axis), p.Qubit))
			default:
				return "", fmt.Errorf("cudaq observe: unknown Pauli %q", p.Axis)
			}
		}
		if len(t.Ops) == 0 {
			f = append(f, "cudaq.spin.i(0)")
		}
		terms = append(terms, "("+strings.Join(f, " * ")+")")
	}
	return strings.Join(terms, " + "), nil
}

// rows turns parameter sets into kernel argument vectors.
func (k *ObserveKernel) rows(batch []map[string]float64) ([][]float64, error) {
	out := make([][]float64, len(batch))
	for i, params := range batch {
		row := make([]float64, len(k.slots))
		for j, s := range k.slots {
			v, ok := params[s.Param]
			if !ok {
				return nil, fmt.Errorf("cudaq observe: entry %d does not bind %s", i, s.Param)
			}
			row[j] = s.Scale*v + s.Shift
		}
		out[i] = row
	}
	return out, nil
}

// ObserveResult is returned only after CUDA-Q evaluated every row on Target.
type ObserveResult struct {
	Target    string                 `json:"target"`
	Version   string                 `json:"version"`
	Device    any                    `json:"device,omitempty"`
	Values    [][]float64            `json:"values"`
	Gradients [][]map[string]float64 `json:"gradients,omitempty"`
}

// ObserveBatch evaluates every observable for every parameter set on a CUDA-Q
// target, in one CUDA-Q process. With gradient set it also returns exact
// parameter-shift gradients, computed from extra shifted rows in the same run;
// that requires every symbolic angle to be a plain rotation (RX, RY, RZ, P, U).
func ObserveBatch(ctx context.Context, p *ir.Program, obs []parser.ObservableDecl, batch []map[string]float64, target string, gradient bool) (ObserveResult, error) {
	var res ObserveResult
	setTarget, ok := observeTargets[target]
	if !ok {
		return res, fmt.Errorf("cudaq observe: unknown target %q (one of %s)", target, strings.Join(ObserveTargets(), ", "))
	}
	if len(obs) == 0 || len(batch) == 0 || len(batch) > 100000 {
		return res, fmt.Errorf("cudaq observe: needs observables and 1..100000 parameter sets")
	}
	k, err := EmitObserve(p)
	if err != nil {
		return res, err
	}
	limit := 24
	if needsGPU(target) {
		limit = 30
	}
	if k.nq > limit {
		return res, fmt.Errorf("cudaq observe: %s supports at most %d qubits here", target, limit)
	}
	rows, err := k.rows(batch)
	if err != nil {
		return res, err
	}
	// Gradient rows: for each entry and slot, a(+pi/2) and a(-pi/2).
	base := len(rows)
	if gradient {
		for _, s := range k.slots {
			if !s.Shiftable {
				return res, fmt.Errorf("cudaq observe: parameter %s drives a controlled rotation; parameter-shift gradients need RX, RY, RZ, P or U", s.Param)
			}
		}
		if base*(1+2*len(k.slots)) > 400000 {
			return res, fmt.Errorf("cudaq observe: gradient batch too large")
		}
		for i := 0; i < base; i++ {
			for j := range k.slots {
				for _, d := range []float64{math.Pi / 2, -math.Pi / 2} {
					r := append([]float64(nil), rows[i]...)
					r[j] += d
					rows = append(rows, r)
				}
			}
		}
	}
	var spins []string
	for _, o := range obs {
		s, err := SpinOperator(o)
		if err != nil {
			return res, err
		}
		spins = append(spins, s)
	}
	dir, err := os.MkdirTemp("", "quell-cudaq-observe-")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(dir)
	in, _ := json.Marshal(rows)
	if err := os.WriteFile(filepath.Join(dir, "rows.json"), in, 0600); err != nil {
		return res, err
	}
	gpuCheck := ""
	identity := "None"
	if needsGPU(target) {
		gpuCheck = "if cudaq.num_available_gpus() < 1:\n    raise RuntimeError(\"No NVIDIA GPU detected\")\n"
		identity = "quell_gpu_identity()"
	}
	script := fmt.Sprintf(`import cudaq, json, sys
%s%s
%s
%s
ops = [%s]
rows = json.load(open(sys.argv[1]))
vals = [[cudaq.observe(quell, h, r).expectation() for h in ops] for r in rows]
print(json.dumps({"target": cudaq.get_target().name, "version": cudaq.__version__, "device": %s, "values": vals}))
`, gpuCheck, setTarget, gpuIdentityScript, k.Source, strings.Join(spins, ", "), identity)
	path := filepath.Join(dir, "observe.py")
	if err := os.WriteFile(path, []byte(script), 0600); err != nil {
		return res, err
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		if py, err = exec.LookPath("python"); err != nil {
			return res, fmt.Errorf("cudaq observe: Python is unavailable")
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cctx, py, "-I", "-B", path, filepath.Join(dir, "rows.json"))
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	out, stderr, err := processio.Capture(cmd, cancel)
	if errors.Is(err, processio.ErrOutputLimit) {
		return res, err
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if i := strings.LastIndex(msg, "\n"); i >= 0 {
			msg = msg[i+1:]
		}
		return res, fmt.Errorf("cudaq observe on %s: %s", target, msg)
	}
	var raw ObserveResult
	if err := json.Unmarshal(out, &raw); err != nil {
		return res, fmt.Errorf("cudaq observe: invalid response: %w", err)
	}
	if len(raw.Values) != len(rows) {
		return res, fmt.Errorf("cudaq observe: expected %d rows, got %d", len(rows), len(raw.Values))
	}
	for _, v := range raw.Values {
		if len(v) != len(obs) {
			return res, fmt.Errorf("cudaq observe: wrong number of observables in a row")
		}
	}
	res = ObserveResult{Target: raw.Target, Version: raw.Version, Device: raw.Device, Values: raw.Values[:base]}
	if gradient {
		res.Gradients = make([][]map[string]float64, base)
		next := base
		for i := 0; i < base; i++ {
			g := make([]map[string]float64, len(obs))
			for o := range obs {
				g[o] = map[string]float64{}
				for _, name := range k.params {
					g[o][name] = 0
				}
			}
			for _, s := range k.slots {
				plus, minus := raw.Values[next], raw.Values[next+1]
				next += 2
				for o := range obs {
					g[o][s.Param] += s.Scale * (plus[o] - minus[o]) / 2
				}
			}
			res.Gradients[i] = g
		}
	}
	return res, nil
}
