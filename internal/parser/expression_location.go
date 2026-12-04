package parser

// ExpressionSourceRange uses one-based byte columns and an exclusive end.
// Locations are in the expanded unit before mapping imports to physical files.
type ExpressionSourceRange struct {
	Line, Column       int
	EndLine, EndColumn int
}

type expressionLocation struct {
	source ExpressionSourceRange
}

// ExprSource returns the range recorded by the expression parser.
func ExprSource(expr Expr) (ExpressionSourceRange, bool) {
	if node, ok := expr.(*IfExpr); ok && node != nil {
		return ExpressionSourceRange{node.Line, node.Col, node.EndLine, node.EndCol}, true
	}
	location, _ := exprLocation(expr)
	if location == nil || location.source.Line == 0 {
		return ExpressionSourceRange{}, false
	}
	return location.source, true
}

func exprLocation(expr Expr) (*expressionLocation, []Expr) {
	switch node := expr.(type) {
	case *LiteralExpr:
		return &node.location, nil
	case *IdentExpr:
		return &node.location, nil
	case *UnaryExpr:
		return &node.location, []Expr{node.X}
	case *BinaryExpr:
		return &node.location, []Expr{node.L, node.R}
	case *ConvertExpr:
		return &node.location, []Expr{node.X}
	case *CallExpr:
		return &node.location, node.Args
	case *ArrayExpr:
		return &node.location, node.Elems
	case *IndexExpr:
		return &node.location, []Expr{node.X, node.Index}
	default:
		return nil, nil
	}
}

func (p *exprParser) recordLocations(expr Expr) {
	location, children := exprLocation(expr)
	if location == nil {
		return
	}
	col, end := expr.Span()
	startPos := p.source(col)
	endPos := p.source(max(col, end-1))
	location.source = ExpressionSourceRange{startPos.line, startPos.column, endPos.line, endPos.column + 1}
	for _, child := range children {
		p.recordLocations(child)
	}
}
