package assurance

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/magnobit/quell/internal/compiler"
)

func TestStage7AExportCorpus(t *testing.T) {
	raw, err := os.ReadFile("../benchmarks/stage7a/fixtures.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Cases []struct {
			ID, Source, Reject string
			Qubits             int
			Instrument         bool
			Bindings           map[string]float64
		}
	}
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	for _, c := range corpus.Cases {
		t.Run(c.ID, func(t *testing.T) {
			out, err := ExportInterop(context.Background(), c.Source, c.Bindings)
			if c.Reject != "" {
				if err == nil || out.QASM != "" || out.Diagnostic == nil || out.Diagnostic.Category != c.Reject {
					t.Fatalf("expected %s, got %+v (%v)", c.Reject, out, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(out.WireMapping) != c.Qubits || len(out.ClassicalMapping) != c.Qubits || out.ReplayID == "" || out.OutputHash != sourceID(out.QASM) || out.Verification != "not_run" {
				t.Fatalf("invalid export evidence: %+v", out)
			}
			if !strings.Contains(out.QASM, `include "stdgates.inc";`) {
				t.Fatal("missing standard gates")
			}
			if !c.Instrument && out.IRVerification == nil {
				t.Fatal("missing IR verification")
			}
			if c.Instrument && out.IRVerification != nil {
				t.Fatal("dynamic fixture entered unitary verifier")
			}
		})
	}
}

func BenchmarkStage7AOpenQASMExporter(b *testing.B) {
	p, err := bound(context.Background(), "H 0\nCNOT 0 1\n", nil)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, _, err := compiler.CompileProgram(p, compiler.TargetOpenQASM, false); err != nil {
			b.Fatal(err)
		}
	}
}
