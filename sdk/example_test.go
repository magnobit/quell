// Copyright 2026 Magnobit, Inc. All rights reserved.

package sdk_test

import (
	"context"
	"fmt"

	"github.com/magnobit/quell/sdk"
)

func Example() {
	p, err := sdk.NewCircuit(2).H(0).CNOT(0, 1).MeasureAll().Program()
	if err != nil {
		panic(err)
	}
	res, err := p.Sample(context.Background(), sdk.RunOptions{Shots: 1000, Seed: 42})
	if err != nil {
		panic(err)
	}
	fmt.Println(len(res.Counts), res.Counts["00"]+res.Counts["11"])
	// Output: 2 1000
}

func ExampleProgram_Minimize() {
	p, err := sdk.Parse(`PARAM theta
observable z = Z(0)
RY theta 0
MEASURE
`)
	if err != nil {
		panic(err)
	}
	res, err := p.Minimize(context.Background(), "z", map[string]float64{"theta": 0.5}, sdk.MinimizeOptions{Optimizer: "lbfgs"})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%.6f\n", res.Value)
	// Output: -1.000000
}
