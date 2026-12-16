package main

import (
	"go/ast"
	goparser "go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// The SLS SDK takes no context: every request through the client must run inside call(ctx, ...),
// which stops waiting when the query is cancelled and turns a panic into an error instead of
// ending the plugin process. Close makes no request.
func TestSLSCallsGoThroughCall(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := goparser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		var stack []ast.Node
		ast.Inspect(file, func(n ast.Node) bool {
			if n == nil {
				stack = stack[:len(stack)-1]
				return true
			}
			stack = append(stack, n)
			ce, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			method, ok := ce.Fun.(*ast.SelectorExpr)
			if !ok || method.Sel.Name == "Close" {
				return true
			}
			if recv, ok := method.X.(*ast.SelectorExpr); ok && recv.Sel.Name == "client" && !insideCall(stack) {
				t.Errorf("%s: client.%s must run inside call(ctx, ...)", fset.Position(ce.Pos()), method.Sel.Name)
			}
			return true
		})
	}
}

// insideCall reports whether the innermost function literal around the node on top of stack is an
// argument of call(...).
func insideCall(stack []ast.Node) bool {
	for i := len(stack) - 1; i > 0; i-- {
		if _, ok := stack[i].(*ast.FuncLit); !ok {
			continue
		}
		ce, ok := stack[i-1].(*ast.CallExpr)
		if !ok {
			return false
		}
		fun := ce.Fun
		if ix, ok := fun.(*ast.IndexExpr); ok { // call[T](...)
			fun = ix.X
		}
		id, ok := fun.(*ast.Ident)
		return ok && id.Name == "call"
	}
	return false
}
