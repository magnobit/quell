// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"encoding/base64"
	"strings"
	"testing"
)

const dynamicQASM = `OPENQASM 3.0;
include "stdgates.inc";
qubit[2] q;
bit[2] c;
h q[0];
c[0] = measure q[0];
reset q[0];
cx q[1], q[0];
c[0] = measure q[1];
c[1] = measure q[0];
`

func TestMeasuresMidCircuit(t *testing.T) {
	cases := map[string]bool{
		"OPENQASM 3.0;\nqubit[2] q;\nbit[2] c;\nh q[0];\nc = measure q;\n":                               false,
		"OPENQASM 3.0;\nqubit[1] q;\nbit[1] c;\nc[0] = measure q[0];\nx q[0];\n":                         true,
		"OPENQASM 3.0;\nqubit[1] q;\nbit[2] c;\nc[0] = measure q[0];\nc[1] = measure q[0];\n":            true,
		"OPENQASM 3.0;\nqubit[2] q;\nbit[1] c;\nc[0] = measure q[0];\nc[0] = measure q[1];\n":            true,
		"OPENQASM 3.0;\nqubit[1] q;\nreset q[0];\n":                                                      true,
		"OPENQASM 2.0;\nqreg q[2];\ncreg c[2];\nmeasure q[0] -> c[0];\nh q;\n":                           true,
		"OPENQASM 2.0;\nqreg q[2];\ncreg c[2];\nmeasure q[0] -> c[0];\nh q[1];\nmeasure q[1] -> c[1];\n": false,
	}
	for src, want := range cases {
		got, err := measuresMidCircuit(src)
		if err != nil || got != want {
			t.Errorf("measuresMidCircuit = %v, %v; want %v for\n%s", got, err, want, src)
		}
	}
}

// Braket keys results by each qubit's final measurement, so a dynamic
// circuit is refused rather than given wrong counts.
func TestBraketRefusesDynamicCircuits(t *testing.T) {
	if _, err := toBraketQASM(dynamicQASM); err == nil || !strings.Contains(err.Error(), "mid-circuit") {
		t.Fatalf("err = %v, want a mid-circuit refusal", err)
	}
	if _, err := toBraketQASM(googleBellQASM); err != nil {
		t.Fatalf("a static circuit must still translate: %v", err)
	}
}

func TestGoogleProgram_Dynamic(t *testing.T) {
	prog, meas, width, ids, err := googleProgram(dynamicQASM, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if width != 2 || len(meas) != 3 || len(ids) != 2 {
		t.Fatalf("width=%d meas=%v ids=%v", width, meas, ids)
	}
	want := []ionqMeasure{{Qubit: 0, Cbit: 0}, {Qubit: 1, Cbit: 0}, {Qubit: 0, Cbit: 1}}
	for i := range want {
		if meas[i] != want[i] {
			t.Errorf("meas = %v, want %v (program order, one key each)", meas, want)
		}
	}
	keys, resets := []string{}, 0
	for _, c := range prog["constants"].([]map[string]any) {
		op, ok := c["operationValue"].(map[string]any)
		if !ok {
			continue
		}
		if m, ok := op["measurementgate"].(map[string]any); ok {
			keys = append(keys, m["key"].(map[string]any)["argValue"].(map[string]any)["stringValue"].(string))
		}
		if op["resetgate"] != nil {
			resets++
		}
	}
	if strings.Join(keys, ",") != "m0,m1,m2" || resets != 1 {
		t.Errorf("keys=%v resets=%d", keys, resets)
	}
}

// Dynamic results: key mi is meas[i], applied in order so c[0] ends up
// holding the later measurement (key m1), not the first.
func TestGoogleCounts_DynamicKeys(t *testing.T) {
	bits := func(b byte) string { return base64.StdEncoding.EncodeToString([]byte{b}) }
	// 2 repetitions. m0 (q0 -> c0) = 1,1; m1 (q1 -> c0) = 0,1; m2 (q0 -> c1) = 1,0.
	raw := `{"sweepResults": [{"repetitions": 2, "parameterizedResults": [{"measurementResults": [
	  {"key": "m2", "qubitMeasurementResults": [{"qubit": {"id": "0"}, "results": "` + bits(0b01) + `"}]},
	  {"key": "m0", "qubitMeasurementResults": [{"qubit": {"id": "0"}, "results": "` + bits(0b11) + `"}]},
	  {"key": "m1", "qubitMeasurementResults": [{"qubit": {"id": "1"}, "results": "` + bits(0b10) + `"}]}]}]}]}`
	meas := []ionqMeasure{{Qubit: 0, Cbit: 0}, {Qubit: 1, Cbit: 0}, {Qubit: 0, Cbit: 1}}
	got, err := googleCounts([]byte(raw), []string{"0", "1"}, meas, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	// rep 0: c0 = m1 = 0, c1 = m2 = 1 -> "10"; rep 1: c0 = 1, c1 = 0 -> "01".
	if got["10"] != 1 || got["01"] != 1 || len(got) != 2 {
		t.Errorf("counts = %v, want {10:1, 01:1}", got)
	}
	missing := strings.Replace(raw, `"key": "m1"`, `"key": "m7"`, 1)
	if _, err := googleCounts([]byte(missing), []string{"0", "1"}, meas, 2, 2); err == nil {
		t.Error("a missing measurement key should be refused")
	}
}

// IBM routing keeps mid-circuit measurement and reset in place, on the
// physical qubit that holds their qubit at that point.
func TestIBMRouteQASM_Dynamic(t *testing.T) {
	line := ibmTarget{NumQubits: 3, Basis: defaultIBMTarget.Basis, Coupling: map[[2]int]bool{{0, 1}: true, {1, 2}: true}}
	src := "OPENQASM 3.0;\ninclude \"stdgates.inc\";\nqubit[3] q;\nbit[2] c;\nh q[0];\nc[0] = measure q[0];\nreset q[0];\ncx q[0], q[2];\nc[1] = measure q[2];\nc[0] = measure q[0];\n"
	got, err := toIBMISARouted(src, line)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(got, "measure") != 3 || strings.Count(got, "reset") != 1 || !strings.Contains(got, "creg c[2];") {
		t.Errorf("routed dynamic ISA:\n%s", got)
	}
	if strings.Index(got, "reset") > strings.LastIndex(got, "cz") {
		t.Errorf("the reset must stay before the routed CNOT:\n%s", got)
	}
}

func TestFlatCircuit_ControlFlowNamed(t *testing.T) {
	src := "OPENQASM 3.0;\nqubit[1] q;\nbit[1] c;\nc[0] = measure q[0];\nif (c[0] == 1) x q[0];\n"
	if _, _, err := flatDynamic(src, "Google"); err == nil || !strings.Contains(err.Error(), "control flow (if)") {
		t.Errorf("err = %v, want a control-flow refusal", err)
	}
}
