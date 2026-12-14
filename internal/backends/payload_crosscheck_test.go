// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/config"
	"github.com/magnobit/quell/internal/qasmimport"
)

// TestPayloadCrosscheckExport writes the exact program each provider would be
// sent for every circuit in $QUELL_PAYLOAD_DIR/in/*.qasm, following the
// platform's path: OpenQASM import -> Quell -> optimized OpenQASM 3 emit ->
// provider translation. testdata/payload_crosscheck.py generates the circuits
// with Qiskit, runs this test, and evaluates each payload with simulators
// that share no code with Quell (Qiskit, Braket's local simulator, cirq), so a
// translation that changes the circuit's distribution fails there. Skipped
// unless QUELL_PAYLOAD_DIR is set.
func TestPayloadCrosscheckExport(t *testing.T) {
	dir := os.Getenv("QUELL_PAYLOAD_DIR")
	if dir == "" {
		t.Skip("set QUELL_PAYLOAD_DIR (see testdata/payload_crosscheck.py)")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "in", "*.qasm"))
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatalf("no circuits in %s/in", dir)
	}
	type payload struct {
		Body  any    `json:"body,omitempty"`
		Error string `json:"error,omitempty"`
	}
	var ibmHex ibmTarget
	if f := os.Getenv("QUELL_IBM_COUPLING"); f != "" {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var edges [][2]int
		if err := json.Unmarshal(raw, &edges); err != nil {
			t.Fatal(err)
		}
		ibmHex = ibmTarget{Basis: defaultIBMTarget.Basis, Coupling: map[[2]int]bool{}}
		for _, e := range edges {
			ibmHex.Coupling[e] = true
			ibmHex.NumQubits = max(ibmHex.NumQubits, e[0]+1, e[1]+1)
		}
	}
	var googleDev *googleDevice
	if f := os.Getenv("QUELL_GOOGLE_DEVICE_SPEC"); f != "" {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if googleDev, err = parseGoogleDeviceSpec(raw); err != nil {
			t.Fatal(err)
		}
	}
	out := map[string]map[string]payload{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(filepath.Base(f), ".qasm")
		entry := map[string]payload{}
		out[name] = entry
		conv, err := qasmimport.Convert(string(raw))
		if err != nil {
			entry["import"] = payload{Error: err.Error()}
			continue
		}
		res, err := compile.CompileWithWarnings(conv.Quell, compile.OpenQASM, true)
		if err != nil {
			entry["import"] = payload{Error: "compile: " + err.Error()}
			continue
		}
		qasm3 := res.Code
		braket, err := toBraketQASM(qasm3)
		if err != nil {
			entry["braket"] = payload{Error: err.Error()}
		} else {
			entry["braket"] = payload{Body: braket}
		}
		set := func(key string, body any, err error) {
			if err != nil {
				entry[key] = payload{Error: err.Error()}
			} else {
				entry[key] = payload{Body: body}
			}
		}
		isa, err := toIBMISA(qasm3, defaultIBMTarget)
		set("ibm", isa, err)
		if ibmHex.Coupling != nil { // routed onto a heavy-hex coupling map from payload_crosscheck.py
			isa, err := toIBMISARouted(qasm3, ibmHex)
			set("ibm_heavyhex", isa, err)
		}
		nq, gates, meas, err := toIonQQIS(qasm3, 0)
		set("ionq", map[string]any{"qubits": nq, "circuit": gates, "measure": meas}, err)
		_, quil, _, err := rigettiProgram(qasm3, &config.RigettiConfig{})
		set("rigetti", quil, err)
		body, _, err := azureJobInput("quantinuum.qpu.h1-1", qasm3, map[string]string{})
		set("quantinuum", string(body), err)
		// Routed onto the processor spec payload_crosscheck.py hands over
		// (willow_pink, from cirq-google), so the routing is checked too.
		prog, gmeas, gwidth, gids, err := googleProgram(qasm3, googleDev, nil)
		var gm []map[string]any
		for _, m := range gmeas {
			key := googleMeasureKey
			if dyn, _ := measuresMidCircuit(qasm3); dyn {
				key = fmt.Sprintf("m%d", len(gm))
			}
			gm = append(gm, map[string]any{"qubit": gids[m.Qubit], "cbit": m.Cbit, "key": key})
		}
		set("google", map[string]any{"program": prog, "measure": gm, "width": gwidth}, err)
	}
	b, _ := json.MarshalIndent(out, "", " ")
	if err := os.WriteFile(filepath.Join(dir, "payloads.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}
