// Copyright 2026 Magnobit, Inc. All rights reserved.

package engine

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"time"

	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/internal/processio"
)

type gateJSON struct {
	Kind   string `json:"kind"`
	Qubits []int  `json:"qubits"`
}

func cliffordish(ctx context.Context, src string) ([]gateJSON, int, error) {
	c, err := parser.ParseContext(ctx, src)
	if err != nil {
		return nil, 0, err
	}
	p := ir.Lower(c)
	var gates []gateJSON
	for _, op := range p.Ops {
		if op.Kind == ir.OpMEASURE || op.Kind == ir.OpBARRIER {
			continue
		}
		switch op.Kind {
		case ir.OpH, ir.OpX, ir.OpY, ir.OpZ, ir.OpCNOT:
			gates = append(gates, gateJSON{Kind: string(op.Kind), Qubits: append([]int(nil), op.Qubits...)})
		default:
			return nil, 0, fmt.Errorf("engine adapter does not lower %s", op.Kind)
		}
	}
	n := p.NumQubits
	if n < 1 {
		n = 1
	}
	return gates, n, nil
}

func pythonStdin(ctx context.Context, script string, payload []byte) ([]byte, error) {
	py, err := exec.LookPath("python")
	if err != nil {
		py, err = exec.LookPath("python3")
		if err != nil {
			return nil, err
		}
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(child, py, "-I", "-B", "-c", script)
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(payload)
	out, stderr, err := processio.Capture(cmd, cancel)
	if cause := ctx.Err(); cause != nil {
		return nil, cause
	}
	if err != nil {
		out = append(out, stderr...)
	}
	return out, err
}

func lastJSON(out []byte) []byte {
	i := bytes.LastIndex(out, []byte("{"))
	if i < 0 {
		return out
	}
	return out[i:]
}
