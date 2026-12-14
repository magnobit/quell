// Copyright 2026 Magnobit, Inc. All rights reserved.

package parser

import "github.com/magnobit/quell/internal/angleexpr"

// evalConstAngle evaluates a constant angle expression token such as
// PI/2/2, (PI/2)/2 or 0.5*PI+0.1. See angleexpr.Eval.
func evalConstAngle(tok string) (float64, bool) {
	return angleexpr.Eval(tok)
}

// symbolicAngleNames accepts an angle expression that uses at least one
// PARAM name, such as theta/2, -theta or 2*gamma+PI/4, and returns those
// names. Gate names are never treated as parameters.
func symbolicAngleNames(tok string) ([]string, bool) {
	names, ok := angleexpr.Idents(tok)
	if !ok || len(names) == 0 {
		return nil, false
	}
	for _, n := range names {
		if isGateName(n) {
			return nil, false
		}
	}
	return names, true
}

// addArgParams records the PARAM names an ArgNames entry depends on.
func addArgParams(paramSet map[string]bool, an string) {
	if an == "" {
		return
	}
	if names, ok := angleexpr.Idents(an); ok && len(names) > 0 {
		for _, n := range names {
			paramSet[n] = true
		}
		return
	}
	paramSet[an] = true
}
