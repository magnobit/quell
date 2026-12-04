package parser

import "fmt"

type parseLimitKey struct{}
type parseWork struct{ instructions int }
type parseLimitFrame struct {
	depth int
	work  *parseWork
}

// A fresh budget belongs to one parse and its recursive expansions, not a
// shared global or an externally reusable context. Copies are charged too.
func chargeParseWork(work *parseWork) error {
	work.instructions++
	if work.instructions > 65536 {
		return fmt.Errorf("parser expansion resource limit exceeded (65536 instructions)")
	}
	return nil
}
