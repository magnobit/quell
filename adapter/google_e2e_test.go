// Copyright 2026 Magnobit, Inc. All rights reserved.

package adapter_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math"
	"math/cmplx"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/magnobit/quell/adapter"
	"github.com/magnobit/quell/internal/config"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/internal/qasmimport"
)

// End to end through the Google adapter: a Quell program, and an OpenQASM 2
// circuit imported the way the platform imports Qiskit/Cirq exports, are
// compiled, placed and routed on a 3x3 grid device spec served by a fake
// Quantum Engine, which simulates the uploaded cirq.google.api.v2.Program
// itself (statevector over PhasedXZ/CZ/measurement) and answers with a
// v2.Result. The counts must be the circuit's own distribution over its
// classical register.
func TestGoogleAdapter_EndToEnd(t *testing.T) {
	cases := []struct {
		name string
		prog func(t *testing.T) *ir.Program
		want map[string]float64
	}{
		{"quell source", func(t *testing.T) *ir.Program {
			// GHZ on 0,1,2 with a long-range CNOT 0->2 undone, plus X on 3.
			c, err := parser.Parse("H 0\nCNOT 0 1\nCNOT 1 2\nCNOT 0 2\nCNOT 0 2\nX 3\nMEASURE\n")
			if err != nil {
				t.Fatal(err)
			}
			return ir.Lower(c)
		}, map[string]float64{"1000": 0.5, "1111": 0.5}},
		{"imported OpenQASM 2", func(t *testing.T) *ir.Program {
			src := `OPENQASM 2.0;
include "qelib1.inc";
qreg q[3];
creg c[3];
x q[0];
ccx q[0], q[1], q[2];
cx q[0], q[2];
measure q[0] -> c[2];
measure q[2] -> c[0];
measure q[1] -> c[1];
`
			conv, err := qasmimport.Convert(src)
			if err != nil {
				t.Fatal(err)
			}
			c, err := parser.Parse(conv.Quell)
			if err != nil {
				t.Fatal(err)
			}
			return ir.Lower(c)
		}, map[string]float64{"101": 1}}, // q0=1 -> c2, q2 = 0^1 = 1 -> c0
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng := newSimEngine(t)
			const shots = 1000
			res, err := adapter.Run("google", &adapter.Job{Program: tc.prog(t), Optimize: true, Config: eng.config(t, shots)})
			if err != nil {
				t.Fatalf("google adapter: %v", err)
			}
			total := 0
			for k, n := range res.Counts {
				total += n
				if tc.want[k] == 0 {
					t.Errorf("unexpected outcome %s (%d) in %v", k, n, res.Counts)
				}
			}
			for k, p := range tc.want {
				if math.Abs(float64(res.Counts[k])/shots-p) > 0.01 {
					t.Errorf("P(%s) = %d/%d, want %.2f (counts %v)", k, res.Counts[k], shots, p, res.Counts)
				}
			}
			if total != shots {
				t.Errorf("%d shots counted, want %d", total, shots)
			}
			if eng.czs == 0 && strings.Contains(tc.name, "quell") {
				t.Error("expected entangling gates in the uploaded program")
			}
		})
	}
}

// simEngine is a fake Quantum Engine that runs what it is sent.
type simEngine struct {
	srv     *httptest.Server
	program json.RawMessage
	shots   int
	czs     int
	coupled map[[2]string]bool
}

func newSimEngine(t *testing.T) *simEngine {
	e := &simEngine{coupled: map[[2]string]bool{}}
	var qubits []string
	var targets []string
	for r := 0; r < 3; r++ {
		for c := 0; c < 3; c++ {
			qubits = append(qubits, fmt.Sprintf(`"%d_%d"`, r, c))
			for _, n := range [][2]int{{r, c + 1}, {r + 1, c}} {
				if n[0] < 3 && n[1] < 3 {
					a, b := fmt.Sprintf("%d_%d", r, c), fmt.Sprintf("%d_%d", n[0], n[1])
					e.coupled[[2]string{a, b}], e.coupled[[2]string{b, a}] = true, true
					targets = append(targets, fmt.Sprintf(`{"ids": ["%s", "%s"]}`, a, b))
				}
			}
		}
	}
	spec := `{"@type": "type.googleapis.com/cirq.google.api.v2.DeviceSpecification", "validQubits": [` + strings.Join(qubits, ",") +
		`], "validTargets": [{"name": "2_qubit_targets", "targetOrdering": "SYMMETRIC", "targets": [` + strings.Join(targets, ",") +
		`]}], "validGates": [{"cz": {}}, {"phasedXz": {}}, {"meas": {}}]}`
	var progName, jobName string
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/token", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"access_token": "t"}`)) })
	mux.HandleFunc("/projects/p/processors/willow_pink", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"name": "projects/p/processors/willow_pink", "deviceSpec": ` + spec + `}`))
	})
	mux.HandleFunc("/projects/p/programs", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string          `json:"name"`
			Code json.RawMessage `json:"code"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		progName, e.program = body.Name, body.Code
		json.NewEncoder(w).Encode(map[string]string{"name": progName})
	})
	mux.HandleFunc("/projects/p/programs/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		switch {
		case r.Method == "POST" && path == progName+"/jobs":
			var job struct {
				Name       string `json:"name"`
				RunContext struct {
					ParameterSweeps []struct {
						Repetitions int `json:"repetitions"`
					} `json:"parameterSweeps"`
				} `json:"runContext"`
			}
			json.NewDecoder(r.Body).Decode(&job)
			jobName = job.Name
			if len(job.RunContext.ParameterSweeps) == 1 {
				e.shots = job.RunContext.ParameterSweeps[0].Repetitions
			}
			json.NewEncoder(w).Encode(map[string]string{"name": jobName})
		case path == jobName:
			w.Write([]byte(`{"executionStatus": {"state": "SUCCESS"}}`))
		case path == jobName+"/result":
			res, err := e.run()
			if err != nil {
				t.Errorf("fake engine: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Write([]byte(`{"result": ` + res + `}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	e.srv = httptest.NewServer(mux)
	t.Cleanup(e.srv.Close)
	return e
}

func (e *simEngine) config(t *testing.T, shots int) *config.GCPConfig {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	sa, _ := json.Marshal(map[string]string{
		"type": "service_account", "client_email": "e2e@p.iam.gserviceaccount.com",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), "token_uri": e.srv.URL + "/oauth/token",
	})
	return &config.GCPConfig{Project: "p", Processor: "willow_pink", KeyFile: string(sa), BaseURL: e.srv.URL, Shots: shots}
}

// run simulates the uploaded program exactly and spreads the shots over the
// outcomes in proportion to their probabilities.
func (e *simEngine) run() (string, error) {
	var prog struct {
		Type     string `json:"@type"`
		Language struct {
			GateSet string `json:"gateSet"`
		} `json:"language"`
		Circuit struct {
			MomentIndices []int `json:"momentIndices"`
		} `json:"circuit"`
		Constants []struct {
			Qubit *struct {
				ID string `json:"id"`
			} `json:"qubit"`
			OperationValue *struct {
				Qubits []int `json:"qubitConstantIndex"`
				PhXZ   *struct {
					X, Z, A struct {
						F float64 `json:"floatValue"`
					}
				} `json:"phasedxzgate"`
				CZ *struct {
					Exponent struct {
						F float64 `json:"floatValue"`
					} `json:"exponent"`
				} `json:"czpowgate"`
				Meas *struct {
					Key struct {
						ArgValue struct {
							StringValue string `json:"stringValue"`
						} `json:"argValue"`
					} `json:"key"`
				} `json:"measurementgate"`
			} `json:"operationValue"`
			MomentValue *struct {
				Ops []int `json:"operationIndices"`
			} `json:"momentValue"`
		} `json:"constants"`
	}
	// Go's JSON field matching is case-insensitive; map the exponent names.
	raw := strings.NewReplacer(`"xExponent"`, `"X"`, `"zExponent"`, `"Z"`, `"axisPhaseExponent"`, `"A"`).Replace(string(e.program))
	if err := json.Unmarshal([]byte(raw), &prog); err != nil {
		return "", err
	}
	if prog.Type != "type.googleapis.com/cirq.google.api.v2.Program" || prog.Language.GateSet != "v2_5" {
		return "", fmt.Errorf("not a v2_5 Program: %s %s", prog.Type, prog.Language.GateSet)
	}
	slot := map[int]int{} // qubit constant index -> statevector bit
	var ids []string
	for i, c := range prog.Constants {
		if c.Qubit != nil {
			slot[i] = len(ids)
			ids = append(ids, c.Qubit.ID)
		}
	}
	n := len(ids)
	psi := make([]complex128, 1<<n)
	psi[0] = 1
	var measured []int
	for _, mi := range prog.Circuit.MomentIndices {
		mv := prog.Constants[mi].MomentValue
		if mv == nil {
			return "", fmt.Errorf("moment index %d is not a moment", mi)
		}
		for _, oi := range mv.Ops {
			op := prog.Constants[oi].OperationValue
			switch {
			case op.PhXZ != nil:
				x, z, a := op.PhXZ.X.F, op.PhXZ.Z.F, op.PhXZ.A.F
				applyOne(psi, slot[op.Qubits[0]], phxz(x, z, a))
			case op.CZ != nil:
				if op.CZ.Exponent.F != 1 || len(op.Qubits) != 2 {
					return "", fmt.Errorf("unsupported CZ %+v", op.CZ)
				}
				a, b := ids[slot[op.Qubits[0]]], ids[slot[op.Qubits[1]]]
				if !e.coupled[[2]string{a, b}] {
					return "", fmt.Errorf("CZ on uncoupled qubits %s %s", a, b)
				}
				e.czs++
				ba, bb := slot[op.Qubits[0]], slot[op.Qubits[1]]
				for s := range psi {
					if s>>ba&1 == 1 && s>>bb&1 == 1 {
						psi[s] = -psi[s]
					}
				}
			case op.Meas != nil:
				if op.Meas.Key.ArgValue.StringValue != "c" || measured != nil {
					return "", fmt.Errorf("unexpected measurement")
				}
				for _, q := range op.Qubits {
					measured = append(measured, slot[q])
				}
			default:
				return "", fmt.Errorf("unsupported operation")
			}
		}
	}
	// Deterministic sampling: outcome s gets round(p*shots) repetitions.
	type outcome struct {
		s int
		k int
	}
	var outs []outcome
	given := 0
	for s, amp := range psi {
		k := int(math.Round(real(amp*cmplx.Conj(amp)) * float64(e.shots)))
		if k > 0 {
			outs = append(outs, outcome{s, k})
			given += k
		}
	}
	sort.Slice(outs, func(i, j int) bool { return outs[i].k > outs[j].k })
	if given != e.shots && len(outs) > 0 {
		outs[0].k += e.shots - given
	}
	bits := make([][]byte, len(measured))
	for i := range bits {
		bits[i] = make([]byte, (e.shots+7)/8)
	}
	rep := 0
	for _, o := range outs {
		for j := 0; j < o.k; j++ {
			for i, b := range measured {
				if o.s>>b&1 == 1 {
					bits[i][rep/8] |= 1 << (rep % 8)
				}
			}
			rep++
		}
	}
	var recs []string
	for i, b := range measured {
		recs = append(recs, fmt.Sprintf(`{"qubit": {"id": "%s"}, "results": "%s"}`, ids[b], base64.StdEncoding.EncodeToString(bits[i])))
	}
	return fmt.Sprintf(`{"@type": "type.googleapis.com/cirq.google.api.v2.Result", "sweepResults": [{"repetitions": %d, "parameterizedResults": [{"measurementResults": [{"key": "c", "qubitMeasurementResults": [%s]}]}]}]}`,
		e.shots, strings.Join(recs, ",")), nil
}

// phxz is cirq's PhasedXZGate: Z^z · Z^a · X^x · Z^-a.
func phxz(x, z, a float64) [2][2]complex128 {
	zp := func(t float64) [2][2]complex128 {
		return [2][2]complex128{{1, 0}, {0, cmplx.Exp(complex(0, math.Pi*t))}}
	}
	g := cmplx.Exp(complex(0, math.Pi*x/2))
	c, s := complex(math.Cos(math.Pi*x/2), 0), complex(math.Sin(math.Pi*x/2), 0)
	xp := [2][2]complex128{{g * c, -1i * g * s}, {-1i * g * s, g * c}}
	mul := func(p, q [2][2]complex128) [2][2]complex128 {
		var r [2][2]complex128
		for i := 0; i < 2; i++ {
			for j := 0; j < 2; j++ {
				r[i][j] = p[i][0]*q[0][j] + p[i][1]*q[1][j]
			}
		}
		return r
	}
	return mul(mul(mul(zp(z), zp(a)), xp), zp(-a))
}

func applyOne(psi []complex128, bit int, m [2][2]complex128) {
	for s := range psi {
		if s>>bit&1 == 0 {
			t := s | 1<<bit
			a0, a1 := psi[s], psi[t]
			psi[s], psi[t] = m[0][0]*a0+m[0][1]*a1, m[1][0]*a0+m[1][1]*a1
		}
	}
}
