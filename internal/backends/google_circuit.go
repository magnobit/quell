// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/cmplx"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Quantum Engine runs a cirq.google.api.v2.Program protobuf (packed in an
// Any), not OpenQASM. googleProgram builds one in the form cirq-google 1.x's
// CIRCUIT_SERIALIZER writes (gate set "v2_5"): a constants table holding
// every qubit, operation and moment once, and a circuit listing the moments
// by their constant index. The circuit is lowered to hardwareBasis, then to
// gates every current Google processor's gateset accepts (willow, weber,
// rainbow): PhasedXZ for single-qubit gates, fused per qubit between
// two-qubit gates, CZ for entangling gates, and one terminal measurement.
// payload_crosscheck.py deserializes the result with cirq-google and checks
// it against Qiskit with cirq.Simulator.

const googleMeasureKey = "c"

// googleProgram returns the Program as its proto3 JSON form (the "@type" is
// added by the caller), the measurement map onto proto qubit ids (Qubit
// indexes ids), the classical width, and ids.
//
// With dev set (the processor's DeviceSpecification) the circuit is placed
// and routed onto it: layout, when given, fixes where circuit qubit i
// starts, otherwise placement is automatic. With only a layout, routing
// stays inside the layout's qubits, coupled where they are grid neighbours.
// With neither, qubits keep LineQubit ids ("0", "1", ...) and nothing is
// routed: simulators accept that program, hardware does not.
func googleProgram(qasm3 string, dev *googleDevice, layout []string) (map[string]any, []ionqMeasure, int, []string, error) {
	dynamic, err := measuresMidCircuit(qasm3)
	if err != nil {
		return nil, nil, 0, nil, err
	}
	var nq int
	var gates []ionqGate
	if dynamic {
		nq, gates, err = flatDynamic(qasm3, "Google")
	} else {
		nq, gates, _, err = flatCircuit(qasm3, 0, "Google")
	}
	if err != nil {
		return nil, nil, 0, nil, err
	}
	meas, width, err := measureMap(qasm3)
	if err != nil {
		return nil, nil, 0, nil, err
	}
	if dynamic {
		meas = nil // the measure entries in gates carry them, in order
	}
	for _, m := range meas {
		nq = max(nq, m.Qubit+1)
	}
	var ids []string
	if dev == nil && layout == nil {
		ids = make([]string, nq)
		for q := range ids {
			ids[q] = strconv.Itoa(q)
		}
	} else {
		var initial []int
		if dev == nil {
			if dev, err = gridDevice(layout); err != nil {
				return nil, nil, 0, nil, err
			}
			initial = make([]int, len(layout))
			for i := range initial {
				initial[i] = i
			}
		} else if layout != nil {
			initial = make([]int, len(layout))
			taken := map[int]bool{}
			for i, raw := range layout {
				m := googleGridIDRe.FindStringSubmatch(strings.TrimSpace(raw))
				if m == nil {
					return nil, nil, 0, nil, fmt.Errorf("Google qubit %q is not a GridQubit id like 4_5", raw)
				}
				r, _ := strconv.Atoi(m[1])
				c, _ := strconv.Atoi(m[2])
				id := fmt.Sprintf("%d_%d", r, c)
				if initial[i] = dev.index(id); initial[i] < 0 {
					return nil, nil, 0, nil, fmt.Errorf("Google qubit %s is not on the processor", id)
				}
				if taken[initial[i]] {
					return nil, nil, 0, nil, fmt.Errorf("Google qubit layout uses %s twice", id)
				}
				taken[initial[i]] = true
			}
		}
		if gates, meas, err = googleRoute(dev, nq, gates, meas, initial); err != nil {
			return nil, nil, 0, nil, err
		}
		ids, nq = dev.ids, len(dev.ids)
	}

	var dynMeas []ionqMeasure
	b := &googleBuilder{ids: ids, qubitConst: map[int]int{}, pending: make([]*mat2, nq), layer: make([]int, nq)}
	for _, g := range gates {
		switch g.Gate {
		case "cnot":
			b.cnot(*g.Control, *g.Target)
		case "swap":
			a, c := g.Targets[0], g.Targets[1]
			b.cnot(a, c)
			b.cnot(c, a)
			b.cnot(a, c)
		case "measure":
			// Mid-circuit measurement: one key per measure statement, read
			// back in program order so a later write to a bit wins.
			q := *g.Target
			b.flush(q)
			b.add(b.layer[q]+1, []int{q}, map[string]any{"measurementgate": map[string]any{
				"key": map[string]any{"argValue": map[string]any{"stringValue": fmt.Sprintf("m%d", len(dynMeas))}},
			}})
			dynMeas = append(dynMeas, ionqMeasure{Qubit: q, Cbit: *g.Cbit})
		case "reset":
			q := *g.Target
			b.pending[q] = nil // gates right before a reset cannot be seen
			b.add(b.layer[q]+1, []int{q}, map[string]any{"resetgate": map[string]any{
				"arguments": map[string]any{"dimension": map[string]any{"argValue": map[string]any{"floatValue": 2.0}}},
			}})
		default:
			m, err := googleGateMatrix(g)
			if err != nil {
				return nil, nil, 0, nil, err
			}
			b.apply(*g.Target, m)
		}
	}
	for q := range b.pending {
		b.flush(q)
	}
	if dev != nil { // routing guarantees this; refuse rather than send a bad job
		for _, cz := range b.czs {
			if !dev.coupled(cz[0], cz[1]) {
				return nil, nil, 0, nil, fmt.Errorf("internal error: CZ between uncoupled qubits %s and %s", ids[cz[0]], ids[cz[1]])
			}
		}
	}

	// A static circuit gets one measurement gate, its qubits in classical-bit
	// order, in a final moment of its own; a dynamic one already measured
	// in place. Results are read back by qubit id, not position.
	last := 0
	for _, l := range b.layer {
		last = max(last, l)
	}
	if dynamic {
		meas = dynMeas
	} else {
		ordered := append([]ionqMeasure(nil), meas...)
		sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Cbit < ordered[j].Cbit })
		mq := make([]int, len(ordered))
		for i, m := range ordered {
			mq[i] = m.Qubit
		}
		b.add(last+1, mq, map[string]any{"measurementgate": map[string]any{
			"key": map[string]any{"argValue": map[string]any{"stringValue": googleMeasureKey}},
		}})
	}

	// Moments go into the constants table after their operations, in order,
	// as cirq's serializer writes them.
	var momentIdx []int
	for l := 1; l <= last+1; l++ {
		ops := b.moments[l]
		if len(ops) == 0 {
			continue
		}
		b.constants = append(b.constants, map[string]any{"momentValue": map[string]any{"operationIndices": ops}})
		momentIdx = append(momentIdx, len(b.constants)-1)
	}
	program := map[string]any{
		"language": map[string]any{"gateSet": "v2_5", "argFunctionLanguage": "exp"},
		"circuit": map[string]any{
			"schedulingStrategy": "MOMENT_BY_MOMENT",
			"momentIndices":      momentIdx,
		},
		"constants": b.constants,
	}
	return program, meas, width, ids, nil
}

var googleDynKeyRe = regexp.MustCompile(`^m\d+$`)

var googleGridIDRe = regexp.MustCompile(`^(?:q\()?(-?\d+)\s*[_,]\s*(-?\d+)\)?$`)

func abs(x int) int { // integer |x|
	if x < 0 {
		return -x
	}
	return x
}

type mat2 [2][2]complex128

func (a mat2) mul(b mat2) mat2 { // a·b
	var r mat2
	for i := 0; i < 2; i++ {
		for j := 0; j < 2; j++ {
			r[i][j] = a[i][0]*b[0][j] + a[i][1]*b[1][j]
		}
	}
	return r
}

var hadamard = mat2{{1 / math.Sqrt2, 1 / math.Sqrt2}, {1 / math.Sqrt2, -1 / math.Sqrt2}}

// googleGateMatrix is the unitary of one single-qubit QIS gate.
func googleGateMatrix(g ionqGate) (mat2, error) {
	ph := func(a float64) complex128 { return cmplx.Exp(complex(0, a)) }
	if g.Target == nil {
		return mat2{}, fmt.Errorf("gate %q has no Google translation", g.Gate)
	}
	switch g.Gate {
	case "h":
		return hadamard, nil
	case "x":
		return mat2{{0, 1}, {1, 0}}, nil
	case "y":
		return mat2{{0, -1i}, {1i, 0}}, nil
	case "z":
		return mat2{{1, 0}, {0, -1}}, nil
	case "s":
		return mat2{{1, 0}, {0, 1i}}, nil
	case "si":
		return mat2{{1, 0}, {0, -1i}}, nil
	case "t":
		return mat2{{1, 0}, {0, ph(math.Pi / 4)}}, nil
	case "ti":
		return mat2{{1, 0}, {0, ph(-math.Pi / 4)}}, nil
	case "v":
		return mat2{{(1 + 1i) / 2, (1 - 1i) / 2}, {(1 - 1i) / 2, (1 + 1i) / 2}}, nil
	case "vi":
		return mat2{{(1 - 1i) / 2, (1 + 1i) / 2}, {(1 + 1i) / 2, (1 - 1i) / 2}}, nil
	case "rx", "ry", "rz":
		if g.Rotation == nil {
			return mat2{}, fmt.Errorf("%s has no angle", g.Gate)
		}
		c, s := complex(math.Cos(*g.Rotation/2), 0), complex(math.Sin(*g.Rotation/2), 0)
		switch g.Gate {
		case "rx":
			return mat2{{c, -1i * s}, {-1i * s, c}}, nil
		case "ry":
			return mat2{{c, -s}, {s, c}}, nil
		}
		return mat2{{ph(-*g.Rotation / 2), 0}, {0, ph(*g.Rotation / 2)}}, nil
	}
	return mat2{}, fmt.Errorf("gate %q has no Google translation", g.Gate)
}

// googleBuilder schedules operations into moments as early as each qubit
// allows and writes the constants table as it goes.
type googleBuilder struct {
	ids        []string
	constants  []map[string]any
	qubitConst map[int]int
	pending    []*mat2 // single-qubit unitary not yet emitted, per qubit
	layer      []int   // last moment (1-based) each qubit is busy in
	moments    map[int][]int
	czs        [][2]int
}

func (b *googleBuilder) qubit(q int) int {
	if i, ok := b.qubitConst[q]; ok {
		return i
	}
	b.constants = append(b.constants, map[string]any{"qubit": map[string]any{"id": b.ids[q]}})
	b.qubitConst[q] = len(b.constants) - 1
	return b.qubitConst[q]
}

func (b *googleBuilder) add(moment int, qs []int, gate map[string]any) {
	idx := make([]int, len(qs))
	for i, q := range qs {
		idx[i] = b.qubit(q)
	}
	op := map[string]any{"qubitConstantIndex": idx}
	for k, v := range gate {
		op[k] = v
	}
	b.constants = append(b.constants, map[string]any{"operationValue": op})
	if b.moments == nil {
		b.moments = map[int][]int{}
	}
	b.moments[moment] = append(b.moments[moment], len(b.constants)-1)
	for _, q := range qs {
		b.layer[q] = moment
	}
}

func (b *googleBuilder) apply(q int, m mat2) {
	if b.pending[q] == nil {
		b.pending[q] = &m
		return
	}
	r := m.mul(*b.pending[q])
	b.pending[q] = &r
}

// cnot(c, t) = H_t · CZ · H_t.
func (b *googleBuilder) cnot(c, t int) {
	b.apply(t, hadamard)
	b.flush(c)
	b.flush(t)
	b.add(max(b.layer[c], b.layer[t])+1, []int{c, t}, map[string]any{"czpowgate": map[string]any{
		"exponent": map[string]any{"floatValue": 1.0},
	}})
	b.czs = append(b.czs, [2]int{c, t})
	b.apply(t, hadamard)
}

func (b *googleBuilder) flush(q int) {
	u := b.pending[q]
	b.pending[q] = nil
	if u == nil {
		return
	}
	x, z, a, ok := phasedXZ(*u)
	if !ok {
		return // identity up to a global phase
	}
	f := func(v float64) map[string]any { return map[string]any{"floatValue": v} }
	b.add(b.layer[q]+1, []int{q}, map[string]any{"phasedxzgate": map[string]any{
		"xExponent": f(x), "zExponent": f(z), "axisPhaseExponent": f(a),
	}})
}

// phasedXZ writes a single-qubit unitary as cirq's PhasedXZGate, which is
// Z^z · Z^a · X^x · Z^-a, up to a global phase. With U = Rz(φ1)·Rx(θ)·Rz(φ2):
// a = -φ2/π, x = θ/π, z = (φ1+φ2)/π. ok is false for the identity.
func phasedXZ(u mat2) (x, z, a float64, ok bool) {
	const eps = 1e-12
	c, s := cmplx.Abs(u[0][0]), cmplx.Abs(u[1][0])
	theta := 2 * math.Atan2(s, c)
	var sum, diff float64
	if c > eps { // when c = 0 only φ1-φ2 is defined; take φ1+φ2 = 0
		sum = cmplx.Phase(u[1][1]) - cmplx.Phase(u[0][0])
	}
	if s > eps {
		diff = cmplx.Phase(u[1][0]) - cmplx.Phase(u[0][1])
	}
	phi1, phi2 := (sum+diff)/2, (sum-diff)/2
	x = wrapExp(theta / math.Pi)
	z = wrapExp((phi1 + phi2) / math.Pi)
	if math.Abs(x) < 1e-10 { // Z^z alone; a cancels
		if math.Abs(z) < 1e-10 {
			return 0, 0, 0, false
		}
		return 0, z, 0, true
	}
	a = wrapExp(-phi2 / math.Pi)
	// The phases are only known mod 2π, so halving them can land on
	// φ1+π, φ2+π, which is Rz(φ1)·Rx(-θ)·Rz(φ2): check, and flip x if so.
	if !sameUpToPhase(u, phasedXZMatrix(x, z, a)) {
		x = -x
	}
	return x, z, a, true
}

// phasedXZMatrix is cirq's PhasedXZGate unitary, Z^z · Z^a · X^x · Z^-a,
// with Z^t = diag(1, e^{iπt}) and X^t = e^{iπt/2}·Rx(πt).
func phasedXZMatrix(x, z, a float64) mat2 {
	zp := func(t float64) mat2 { return mat2{{1, 0}, {0, cmplx.Exp(complex(0, math.Pi*t))}} }
	g := cmplx.Exp(complex(0, math.Pi*x/2))
	c, s := complex(math.Cos(math.Pi*x/2), 0), complex(math.Sin(math.Pi*x/2), 0)
	xp := mat2{{g * c, -1i * g * s}, {-1i * g * s, g * c}}
	return zp(z).mul(zp(a)).mul(xp).mul(zp(-a))
}

// sameUpToPhase reports whether two unitaries differ only by a global phase.
func sameUpToPhase(u, v mat2) bool {
	var tr complex128 // tr(u† v)
	for i := 0; i < 2; i++ {
		for j := 0; j < 2; j++ {
			tr += cmplx.Conj(u[j][i]) * v[j][i]
		}
	}
	return math.Abs(cmplx.Abs(tr)-2) < 1e-9
}

// wrapExp brings an exponent of a Pauli power into (-1, 1].
func wrapExp(e float64) float64 {
	e = math.Mod(e, 2)
	if e <= -1 {
		e += 2
	} else if e > 1 {
		e -= 2
	}
	return e
}

// googleCounts turns a cirq.google.api.v2.Result into counts keyed by the
// classical register (bit 0 rightmost). Measurement records are matched to
// circuit qubits by proto qubit id, so the order the processor reports them
// in does not matter. results packs one bit per repetition, little-endian:
// repetition i is bit i%8 of byte i/8. A dynamic circuit's results come
// as keys m0, m1, ... (meas[i] is key mi), applied in that order so the
// last write to a classical bit wins, as on the hardware.
func googleCounts(raw []byte, ids []string, meas []ionqMeasure, width, shots int) (map[string]int, error) {
	var res struct {
		SweepResults []struct {
			Repetitions          int `json:"repetitions"`
			ParameterizedResults []struct {
				MeasurementResults []struct {
					Key                     string `json:"key"`
					Instances               int    `json:"instances"`
					QubitMeasurementResults []struct {
						Qubit struct {
							ID string `json:"id"`
						} `json:"qubit"`
						Results string `json:"results"`
					} `json:"qubitMeasurementResults"`
				} `json:"measurementResults"`
			} `json:"parameterizedResults"`
		} `json:"sweepResults"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("unrecognised Google result: %w", err)
	}
	if len(res.SweepResults) != 1 || len(res.SweepResults[0].ParameterizedResults) != 1 {
		return nil, fmt.Errorf("expected one sweep with one parameterized result, got %d sweeps", len(res.SweepResults))
	}
	reps := res.SweepResults[0].Repetitions
	if reps <= 0 {
		reps = shots
	}
	byKey := map[string]map[string][]byte{}
	for _, mr := range res.SweepResults[0].ParameterizedResults[0].MeasurementResults {
		if mr.Key != googleMeasureKey && !googleDynKeyRe.MatchString(mr.Key) {
			return nil, fmt.Errorf("unexpected measurement key %q", mr.Key)
		}
		if byKey[mr.Key] == nil {
			byKey[mr.Key] = map[string][]byte{}
		}
		if mr.Instances > 1 {
			return nil, fmt.Errorf("measurement key %q was recorded %d times per repetition", mr.Key, mr.Instances)
		}
		for _, qr := range mr.QubitMeasurementResults {
			data, err := base64.StdEncoding.DecodeString(qr.Results)
			if err != nil {
				return nil, fmt.Errorf("qubit %s results: %w", qr.Qubit.ID, err)
			}
			if len(data)*8 < reps {
				return nil, fmt.Errorf("qubit %s has %d bits of results for %d repetitions", qr.Qubit.ID, len(data)*8, reps)
			}
			byKey[mr.Key][qr.Qubit.ID] = data
		}
	}
	counts := map[string]int{}
	if _, static := byKey[googleMeasureKey]; !static && len(byKey) > 0 {
		for shot := 0; shot < reps; shot++ {
			bits := []byte(strings.Repeat("0", width))
			for i, m := range meas {
				key := fmt.Sprintf("m%d", i)
				data, ok := byKey[key][ids[m.Qubit]]
				if !ok {
					return nil, fmt.Errorf("measurement %s of qubit %s is missing from the result", key, ids[m.Qubit])
				}
				bits[width-1-m.Cbit] = '0' + data[shot/8]>>(shot%8)&1
			}
			counts[string(bits)]++
		}
		return counts, nil
	}
	byID := byKey[googleMeasureKey]
	for shot := 0; shot < reps; shot++ {
		key, err := classicalKey(func(q int) (bool, bool) {
			if q >= len(ids) {
				return false, false
			}
			data, ok := byID[ids[q]]
			if !ok {
				return false, false
			}
			return data[shot/8]>>(shot%8)&1 == 1, true
		}, meas, width)
		if err != nil {
			return nil, err
		}
		counts[key]++
	}
	return counts, nil
}
