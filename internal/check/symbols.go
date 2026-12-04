package check

import (
	"context"
	"maps"

	"github.com/magnobit/quell/internal/parser"
)

// HostSymbolSpan identifies a token in the compiler's expanded source.
// Column is the parser's one-based byte column in its trimmed source line.
type HostSymbolSpan struct {
	Name         string
	Line, Column int
}

// HostSymbolBinding records a declaration or a resolved lexical reference.
type HostSymbolBinding struct {
	Occurrence, Declaration HostSymbolSpan
	IsDeclaration           bool
}

// HostSymbolBindings uses checked host ASTs and the compiler's function
// signatures. The index follows source-ordered locals and child block scopes.
func HostSymbolBindings(ctx context.Context, circuit *parser.Circuit) ([]HostSymbolBinding, error) {
	if circuit == nil {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := Fail(circuit); err != nil {
		return nil, err
	}
	index := hostSymbolIndex{functions: map[string]HostSymbolSpan{}}
	for _, fn := range circuit.Functions {
		index.functions[fn.Name] = index.declare(fn.Name, fn.Line, fn.Col)
	}
	globals := map[string]HostSymbolSpan{}
	for _, declaration := range circuit.Host {
		index.local(declaration, globals)
	}
	for _, fn := range circuit.Functions {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		scope := map[string]HostSymbolSpan{}
		for name, declaration := range globals {
			if declaration.Line < fn.Line {
				scope[name] = declaration
			}
		}
		for _, param := range fn.Params {
			scope[param.Name] = index.declare(param.Name, fn.Line, param.Col)
		}
		index.bodyOpeningLine = fn.BodyOpeningLine
		index.bodyOpeningColumn = fn.BodyOpeningColumn
		index.statements(fn.Body, scope)
		index.bodyOpeningLine = 0
	}
	return index.bindings, ctx.Err()
}

type hostSymbolIndex struct {
	bodyOpeningLine   int
	bodyOpeningColumn int
	functions         map[string]HostSymbolSpan
	bindings          []HostSymbolBinding
}

func (index *hostSymbolIndex) span(name string, line, column int) HostSymbolSpan {
	if line > 0 && line == index.bodyOpeningLine {
		column += index.bodyOpeningColumn - 1
	}
	return HostSymbolSpan{Name: name, Line: line, Column: column}
}

func (index *hostSymbolIndex) declare(name string, line, column int) HostSymbolSpan {
	span := index.span(name, line, column)
	index.bindings = append(index.bindings, HostSymbolBinding{span, span, true})
	return span
}

func (index *hostSymbolIndex) reference(name string, line, column int, scope map[string]HostSymbolSpan) {
	if declaration, ok := scope[name]; ok {
		index.bindings = append(index.bindings, HostSymbolBinding{index.span(name, line, column), declaration, false})
	}
}

func (index *hostSymbolIndex) local(decl parser.HostDecl, scope map[string]HostSymbolSpan) {
	index.expr(decl.Index, decl.Line, scope)
	index.expr(decl.Expr, decl.Line, scope)
	if decl.Kind == "assign" {
		index.reference(decl.Name, decl.Line, decl.Col, scope)
	} else {
		scope[decl.Name] = index.declare(decl.Name, decl.Line, decl.Col)
	}
}

func (index *hostSymbolIndex) statements(stmts []parser.FnStmt, scope map[string]HostSymbolSpan) {
	for _, stmt := range stmts {
		switch stmt.Kind {
		case "let", "var", "assign":
			index.local(stmt.Decl, scope)
		case "if":
			index.expr(stmt.If.Cond, stmt.If.Line, scope)
			index.statements(stmt.If.Then, maps.Clone(scope))
			index.statements(stmt.If.Else, maps.Clone(scope))
		case "for", "while":
			loop := stmt.Loop
			index.expr(loop.Cond, loop.Line, scope)
			index.expr(loop.From, loop.Line, scope)
			index.expr(loop.To, loop.Line, scope)
			inner := maps.Clone(scope)
			if loop.Kind == "for" {
				// The for index is the first identifier after the keyword.
				inner[loop.Name] = index.declare(loop.Name, loop.Line, loop.NameColumn)
			}
			index.statements(loop.Body, inner)
		default:
			index.expr(stmt.Expr, stmt.Line, scope)
		}
	}
}

func (index *hostSymbolIndex) expr(expr parser.Expr, line int, scope map[string]HostSymbolSpan) {
	switch node := expr.(type) {
	case *parser.IdentExpr:
		index.reference(node.Name, node.NameLine, node.NameColumn, scope)
	case *parser.CallExpr:
		index.reference(node.Name, node.NameLine, node.NameColumn, index.functions)
		for _, arg := range node.Args {
			index.expr(arg, line, scope)
		}
	case *parser.ArrayExpr:
		for _, item := range node.Elems {
			index.expr(item, line, scope)
		}
	case *parser.IndexExpr:
		index.expr(node.X, line, scope)
		index.expr(node.Index, line, scope)
	case *parser.UnaryExpr:
		index.expr(node.X, line, scope)
	case *parser.BinaryExpr:
		index.expr(node.L, line, scope)
		index.expr(node.R, line, scope)
	case *parser.ConvertExpr:
		index.expr(node.X, line, scope)
	case *parser.IfExpr:
		index.expr(node.Cond, node.Line, scope)
		for _, block := range []*parser.BlockExpr{node.Then, node.Else} {
			inner := maps.Clone(scope)
			for _, decl := range block.Lets {
				index.local(decl, inner)
			}
			index.expr(block.Result, block.ResultLine, inner)
		}
	}
}
