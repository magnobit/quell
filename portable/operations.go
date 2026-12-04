// Copyright 2026 Magnobit, Inc. All rights reserved.

package portable

import (
	"fmt"
	"slices"
	"strings"

	"github.com/magnobit/quell/device"
	"github.com/magnobit/quell/internal/engine"
	"github.com/magnobit/quell/internal/ir"
)

var fullCPU = []ir.OpKind{
	ir.OpH, ir.OpX, ir.OpY, ir.OpZ, ir.OpS, ir.OpT, ir.OpSDG, ir.OpTDG,
	ir.OpSX, ir.OpRX, ir.OpRY, ir.OpRZ, ir.OpP, ir.OpU, ir.OpCNOT, ir.OpCZ,
	ir.OpSWAP, ir.OpISWAP, ir.OpCRX, ir.OpCRY, ir.OpCRZ, ir.OpCCX, ir.OpCSWAP,
	ir.OpBARRIER, ir.OpMEASURE, ir.OpPAR, ir.OpRESET, ir.OpIF,
}

func checkOperation(c *Compatibility, adapter *EngineContract, profile *device.Profile, op ir.Op, path string, terminal bool, classical ...bool) {
	if profile != nil && !profile.Dynamic {
		switch op.Kind {
		case ir.OpRESET, ir.OpIF, ir.OpWHILE, ir.OpSWITCH, ir.OpASSERT:
			c.add(Unsupported, "device_dynamic_unsupported", path, fmt.Sprintf("profile %s is static; encountered %s", profile.ID, op.Kind))
		case ir.OpMEASURE:
			if !terminal {
				c.add(Unsupported, "device_mid_measurement", path, fmt.Sprintf("profile %s requires terminal measurement", profile.ID))
			}
		}
	}
	if adapter != nil && !acceptsGate(adapter.Name, op.Kind) {
		c.add(Unsupported, "engine_operation_unsupported", path, fmt.Sprintf("%s portable adapter cannot execute %s", adapter.Name, op.Kind))
	}
	local := adapter != nil && (adapter.Name == engine.LocalStatevector || adapter.Name == engine.DensityMatrix)
	nested := strings.Contains(path, ".")
	if op.Kind == ir.OpMEASURE && !(len(classical) > 0 && classical[0] && adapter != nil && adapter.Name == engine.LocalStatevector && !nested) && (!local || nested || terminal) && (!terminal || len(op.Qubits) != 0 || len(op.MeasTargets) != 0) {
		c.add(Unsupported, "measurement_semantics_unsupported", path, "portable sampling requires terminal full-register readout; mid-circuit measurement is limited to top-level local CPU operations")
	}
	if nested && (op.Kind == ir.OpIF || op.Kind == ir.OpRESET || op.Kind == ir.OpPAR) {
		c.add(Unsupported, "nested_dynamic_unsupported", path, "portable nested bodies support gates, with reset and feed-forward restricted to the top level")
	}
	for i, child := range op.Then {
		checkOperation(c, adapter, profile, child, fmt.Sprintf("%s.then[%d]", path, i), false)
	}
	for i, child := range op.Else {
		checkOperation(c, adapter, profile, child, fmt.Sprintf("%s.else[%d]", path, i), false)
	}
	if op.Body != nil {
		checkOperation(c, adapter, profile, *op.Body, path+".body", false)
	}
	for i, arm := range op.Cases {
		for j, child := range arm.Body {
			checkOperation(c, adapter, profile, child, fmt.Sprintf("%s.cases[%d].ops[%d]", path, i, j), false)
		}
	}
}

func acceptsGate(name string, kind ir.OpKind) bool {
	switch name {
	case engine.DensityMatrix:
		return slices.Contains(fullCPU, kind) && kind != ir.OpPAR
	case engine.TensorNetwork:
		switch kind {
		case ir.OpH, ir.OpX, ir.OpY, ir.OpZ, ir.OpS, ir.OpSDG, ir.OpT, ir.OpTDG, ir.OpRX, ir.OpRY, ir.OpRZ, ir.OpCNOT, ir.OpCZ, ir.OpSWAP, ir.OpCRX, ir.OpCRY, ir.OpCRZ, ir.OpMEASURE, ir.OpBARRIER:
			return true
		default:
			return false
		}
	case engine.LocalStatevector:
		return slices.Contains(fullCPU, kind)
	case engine.Stabilizer:
		switch kind {
		case ir.OpS, ir.OpSDG, ir.OpCZ:
			return true
		}
	case engine.CUDAQ, engine.CUDAQGPU, engine.CuQuantum:
		switch kind {
		case ir.OpRX, ir.OpRY, ir.OpRZ:
			return true
		}
	}
	switch kind {
	case ir.OpH, ir.OpX, ir.OpY, ir.OpZ, ir.OpCNOT, ir.OpMEASURE, ir.OpBARRIER:
		return true
	default:
		return false
	}
}
