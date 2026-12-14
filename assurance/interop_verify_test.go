package assurance

import (
	"context"
	"math"
	"os/exec"
	"strings"
	"testing"
)

func TestInteropVerificationOnCPU(t *testing.T) {
	if err := exec.Command("python", "-I", "-c", "import qiskit_qasm3_import; from qiskit.quantum_info import DensityMatrix").Run(); err != nil {
		t.Skip("Qiskit OpenQASM importer required for live instrument acceptance")
	}
	ctx := context.Background()

	t.Run("actual export covers reset and both conditional branches", func(t *testing.T) {
		source := "H 0\nMEASURE 0 -> c[1]\nIF c[1] == 1 {\nRESET 0\nX 1\n}\nELSE {\nY 1\n}\n"
		report, err := VerifyInterop(ctx, source, nil, nil, 0)
		if err != nil || report.Status != Tested || report.BasisInputs != 16 ||
			report.Stage != "quell_openqasm_export" || report.QiskitVersion == "" || report.ImporterVersion == "" ||
			report.Counterexample != nil || report.MaximumError == nil || *report.MaximumError > report.Tolerance {
			t.Fatalf("actual export comparison: %+v, %v", report, err)
		}
	})

	t.Run("dropped reset preserves counts but changes conditional state", func(t *testing.T) {
		source := "H 0\nCNOT 0 1\nRESET 0\nMEASURE 1 -> c[0]\n"
		export, err := ExportInterop(ctx, source, nil)
		if err != nil {
			t.Fatal(err)
		}
		candidate := strings.Replace(export.QASM, "reset q[0];\n", "", 1)
		if candidate == export.QASM {
			t.Fatal("expected actual OpenQASM export to contain reset")
		}
		report, err := VerifyInterop(ctx, source, nil, &candidate, 0)
		w := report.Counterexample
		if err != nil || report.Status != Failed || report.Stage != "supplied_openqasm" ||
			report.ZeroInputTV == nil || *report.ZeroInputTV > 1e-12 || w == nil {
			t.Fatalf("dropped reset comparison: %+v, %v", report, err)
		}
		if strings.Join(w.InputHighToLow, "") != "00" || w.Classical != "01" ||
			w.Row != 2 || w.Column != 2 || math.Abs(w.Reference[0]-0.5) > 1e-12 || w.Candidate != [2]float64{} {
			t.Fatalf("unexpected counterexample: %+v", w)
		}
	})

	t.Run("reject unknown includes and unbounded declarations", func(t *testing.T) {
		for _, candidate := range []string{
			"OPENQASM 3; include \"other.inc\"; qubit[1] q; bit[1] c; x q[0];",
			"OPENQASM 3; include \"stdgates.inc\"; qubit[99999999] q; bit[1] c; x q[0];",
		} {
			report, err := VerifyInterop(ctx, "X 0\nRESET 0\n", nil, &candidate, 0)
			if err != nil || report.Status != NotEstablished || report.Detail == "" || report.MaximumError != nil {
				t.Fatalf("candidate should be explicitly rejected: %+v, %v", report, err)
			}
		}
	})
}

func TestInteropVerificationRejectsExcessBranchBudget(t *testing.T) {
	source := strings.Repeat("H 0\nMEASURE 0 -> c[0]\n", 9)
	report, err := VerifyInterop(context.Background(), source, nil, nil, 0)
	if err != nil || report.Status != NotEstablished || !strings.Contains(report.Detail, "eight measurements") {
		t.Fatalf("branch budget accepted: %+v, %v", report, err)
	}
}
