package compile

import (
	"reflect"
	"strings"
	"testing"
)

func TestExplicitRoutingPreservesClassicalDestinations(t *testing.T) {
	const src = "H 0\nCNOT 0 3\nSWAP 1 3\nCNOT 3 0\nMEASURE\n"
	for _, method := range []string{"shortest", "lookahead", "sabre"} {
		opts := CompileOptions{Device: "linear-5", Routing: method, RoutingSeed: 31}
		got, err := CompileWithOptions(src, OpenQASM, opts)
		if err != nil {
			t.Fatal(method, err)
		}
		again, err := CompileWithOptions(src, OpenQASM, opts)
		if err != nil {
			t.Fatal(err)
		}
		first, second := *got.Routing, *again.Routing
		first.DurationNS, second.DurationNS = 0, 0
		if got.Code != again.Code || !reflect.DeepEqual(first, second) {
			t.Fatal("routing is not reproducible", method, err)
		}
		if got.Routing.Swaps < 1 || len(got.Routing.FinalLayout) != 4 || !strings.Contains(got.Code, "c[0]") {
			t.Fatalf("%s: %+v %s", method, got.Routing, got.Code)
		}
		if strings.Contains(strings.ToLower(got.Code), "swap ") {
			t.Fatal("SWAP escaped native lowering")
		}
	}
}

func TestExplicitRoutingRejectsUnsupportedCircuit(t *testing.T) {
	for _, src := range []string{"H 0\nRESET 0\n", "CCX 0 1 2\n", "H 0\nCNOT 0 5\n"} {
		if _, err := CompileWithOptions(src, OpenQASM, CompileOptions{Device: "linear-5", Routing: "sabre"}); err == nil {
			t.Fatalf("accepted %q", src)
		}
	}
}
