package env

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"testing"
)

// TestClearBranchMailWiringInUp is a structural guard for the ordering the
// mail clear depends on. env.go's Up must call clearBranchMail exactly once,
// and that call must come before the call that starts the runtime. Nothing
// here can run a full Up (the Supabase rig needs a live Postgres), so this is
// the only check that the clear cannot drift after the services start. It is
// paired with the behavioural tests in clearbranchmail_internal_test.go.
func TestClearBranchMailWiringInUp(t *testing.T) {
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(filepath.Dir(filename), "env.go"), nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse env.go: %v", err)
	}

	var upDecl *ast.FuncDecl
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Up" || fn.Recv == nil || len(fn.Recv.List) == 0 {
			continue
		}
		if star, ok := fn.Recv.List[0].Type.(*ast.StarExpr); ok {
			if ident, ok := star.X.(*ast.Ident); ok && ident.Name == "Orchestrator" {
				upDecl = fn
			}
		}
	}
	if upDecl == nil {
		t.Fatal("func (o *Orchestrator) Up not found in env.go; a rename must not make this test silently pass")
	}

	var clearCalls []*ast.CallExpr
	var runtimeStart *ast.CallExpr
	ast.Inspect(upDecl.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "clearBranchMail":
			clearCalls = append(clearCalls, call)
		case "Up":
			// s.runtime.Up is the only Up reached through a selector named runtime.
			if inner, ok := sel.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "runtime" {
				runtimeStart = call
			}
		}
		return true
	})

	if len(clearCalls) != 1 {
		t.Fatalf("clearBranchMail called %d times in Up; expected exactly 1", len(clearCalls))
	}
	if runtimeStart == nil {
		t.Fatal("s.runtime.Up call not found in Up; test assumption broken")
	}
	if fset.Position(clearCalls[0].Pos()).Line >= fset.Position(runtimeStart.Pos()).Line {
		t.Errorf("clearBranchMail (line %d) must come before s.runtime.Up (line %d)",
			fset.Position(clearCalls[0].Pos()).Line, fset.Position(runtimeStart.Pos()).Line)
	}
}
