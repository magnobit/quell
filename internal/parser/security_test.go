package parser

import (
	"strings"
	"testing"
)

func TestRH2ParserResourceBounds(t *testing.T) {
	for _, source := range []string{"H 1000000000000\n", strings.Repeat("H 0\n", 65537), strings.Repeat("IF c[0]==0 {\n", 66) + "H 0\n" + strings.Repeat("}\n", 66), "FOR a IN 0..64 {\nFOR b IN 0..64 {\nFOR c IN 0..64 {\nH 0\n}\n}\n}\n"} {
		if _, e := Parse(source); e == nil {
			t.Fatal("unbounded source accepted")
		}
	}
	if _, e := Parse("FOR a IN 0..2 {\nH a\n}\nMEASURE\n"); e != nil {
		t.Fatal(e)
	}
}
