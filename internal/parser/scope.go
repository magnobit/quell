// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser

// scopeKey carries the enclosing program's definitions into nested parses.
type scopeKey struct{}

type scopeDefs struct {
	gates map[string]gateDef
	qfns  map[string]*QuantumFn
	named map[string]int
	regs  map[string]QubitRegister
}
