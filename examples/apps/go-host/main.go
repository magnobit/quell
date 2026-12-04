package main

import (
	"context"
	"fmt"
	"log"

	"github.com/magnobit/quell/simulate"
)

func main() {
	p, err := simulate.Prepare("PARAM theta : angle\nRY theta 0\n")
	if err != nil {
		log.Fatal(err)
	}
	b, err := p.Bind(map[string]float64{"theta": 0.0})
	if err != nil {
		log.Fatal(err)
	}
	result, err := b.Execute(context.Background(), simulate.PreparedRunOptions{Options: simulate.Options{Shots: 32, Seed: 17}})
	if err != nil {
		log.Fatal(err)
	}
	if result.Counts["0"] != 32 {
		log.Fatal("unexpected counts")
	}
	fmt.Printf("seed=%d counts=%v\n", result.Seed, result.Counts)
}
