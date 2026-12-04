package parser

import "testing"

func TestMultilineCallSourceRanges(t *testing.T) {
	src := "fn compare(value: int) -> int {\r\n  if len([value,\r\n      value]) > 0 {\r\n    return value\r\n  } else {\r\n    return 0\r\n  }\r\n}\r\nH 0\r\n"
	circuit, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	condition := circuit.Functions[0].Body[0].If.Cond.(*BinaryExpr)
	call := condition.L.(*CallExpr)
	array := call.Args[0].(*ArrayExpr)
	for _, item := range []struct {
		expr Expr
		want ExpressionSourceRange
	}{
		{call, ExpressionSourceRange{2, 4, 3, 8}},
		{array, ExpressionSourceRange{2, 8, 3, 7}},
		{array.Elems[1], ExpressionSourceRange{3, 1, 3, 6}},
	} {
		got, ok := ExprSource(item.expr)
		if !ok || got != item.want {
			t.Fatalf("%T: got %+v, want %+v", item.expr, got, item.want)
		}
	}
}
