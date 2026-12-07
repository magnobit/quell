package engine

import _ "embed"

// cpuScript holds the Python helpers still used by channel tomography
// (instrument.go). Simulation engines are native Go.
//
//go:embed cpu.py
var cpuScript string
