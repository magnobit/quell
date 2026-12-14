// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"fmt"
	"strconv"
	"strings"
)

// ibmRouteQASM places and routes a circuit on an IBM backend's coupling map
// with the same router the Google translation uses (googleRoute), so a
// circuit whose two-qubit gates join uncoupled qubits can still run: IBM
// Runtime primitives only accept ISA circuits and do no routing themselves.
// It returns OpenQASM 3 on the backend's physical qubits (qubit[N] q) with
// one classical register c covering the circuit's classical bits in
// declaration order, ready for toIBMISA. Mid-circuit measurement and reset
// are routed too: they stay in place, on whichever physical qubit holds
// their qubit at that point.
func ibmRouteQASM(src string, t ibmTarget) (string, error) {
	if len(t.Coupling) == 0 {
		return "", fmt.Errorf("the backend publishes no coupling map to route on")
	}
	dynamic, err := measuresMidCircuit(src)
	if err != nil {
		return "", err
	}
	var nq int
	var gates []ionqGate
	var meas []ionqMeasure
	if dynamic {
		nq, gates, err = flatDynamic(src, "IBM routing")
	} else {
		nq, gates, _, err = flatCircuit(src, 0, "IBM routing")
		if err == nil {
			meas, _, err = measureMap(src)
		}
	}
	if err != nil {
		return "", err
	}
	_, width, err := measureMap(src)
	if err != nil {
		return "", err
	}
	if declared := declaredClbits(src); declared > 0 {
		width = declared // keep the key width the unrouted ISA would give
	}
	for _, m := range meas {
		nq = max(nq, m.Qubit+1)
	}
	n := t.NumQubits
	var pairs [][2]string
	for e := range t.Coupling {
		n = max(n, e[0]+1, e[1]+1)
		pairs = append(pairs, [2]string{strconv.Itoa(e[0]), strconv.Itoa(e[1])})
	}
	ids := make([]string, n)
	for i := range ids {
		ids[i] = strconv.Itoa(i)
	}
	dev, err := newGoogleDevice(ids, pairs)
	if err != nil {
		return "", err
	}
	routed, rmeas, err := googleRoute(dev, nq, gates, meas, nil)
	if err != nil {
		return "", err
	}
	names := map[string]string{"si": "sdg", "ti": "tdg", "v": "sx", "vi": "sxdg"}
	out := []string{"OPENQASM 3.0;", `include "stdgates.inc";`, fmt.Sprintf("qubit[%d] q;", n), fmt.Sprintf("bit[%d] c;", width)}
	for _, g := range routed {
		switch {
		case g.Gate == "measure":
			out = append(out, fmt.Sprintf("c[%d] = measure q[%d];", *g.Cbit, *g.Target))
		case g.Gate == "reset":
			out = append(out, fmt.Sprintf("reset q[%d];", *g.Target))
		case g.Gate == "cnot":
			out = append(out, fmt.Sprintf("cx q[%d], q[%d];", *g.Control, *g.Target))
		case g.Rotation != nil:
			out = append(out, fmt.Sprintf("%s(%s) q[%d];", g.Gate, formatAngle(*g.Rotation), *g.Target))
		default:
			name := g.Gate
			if alt, ok := names[name]; ok {
				name = alt
			}
			out = append(out, fmt.Sprintf("%s q[%d];", name, *g.Target))
		}
	}
	for _, m := range rmeas {
		out = append(out, fmt.Sprintf("c[%d] = measure q[%d];", m.Cbit, m.Qubit))
	}
	return strings.Join(out, "\n") + "\n", nil
}

// toIBMISARouted is toIBMISA, falling back to routing when the circuit as
// written uses uncoupled qubits. A circuit that already fits the coupling
// map is sent exactly as before.
func toIBMISARouted(src string, t ibmTarget) (string, error) {
	isa, err := toIBMISA(src, t)
	if err == nil || !strings.Contains(err.Error(), "not coupled") {
		return isa, err
	}
	routed, rerr := ibmRouteQASM(src, t)
	if rerr != nil {
		return "", fmt.Errorf("%v; routing it failed too: %w", err, rerr)
	}
	return toIBMISA(routed, t)
}

// declaredClbits is the number of classical bits the program declares.
func declaredClbits(src string) int {
	n := 0
	for _, raw := range strings.Split(src, "\n") {
		line := strings.TrimSpace(raw)
		if m := qasmDeclRe.FindStringSubmatch(line); m != nil && m[1] == "bit" {
			k := 1
			if m[3] != "" {
				k, _ = strconv.Atoi(m[3])
			}
			n += k
		} else if m := qasmRegRe.FindStringSubmatch(line); m != nil && m[1] == "creg" {
			k, _ := strconv.Atoi(m[3])
			n += k
		}
	}
	return n
}
