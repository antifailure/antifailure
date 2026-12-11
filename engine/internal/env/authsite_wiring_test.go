package env

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"testing"
)

// TestApplyAuthSiteWiringInUp is a structural guard for the applyAuthSite call
// inside Orchestrator.Up. Mutation testing showed that deleting the inline
// configureAuthSite/recordAuthSiteFailure block left every test green,
// because Up needs Docker and nothing local exercises it. This test parses
// env.go, finds the Up method, and asserts that applyAuthSite is called
// exactly once and that its source position is before the call to
// provisionPersonas.
func TestApplyAuthSiteWiringInUp(t *testing.T) {
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	envGo := filepath.Join(filepath.Dir(filename), "env.go")

	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, envGo, nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse env.go: %v", err)
	}

	var upDecl *ast.FuncDecl
	for _, decl := range f.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok {
			if fn.Name.Name == "Up" && fn.Recv != nil && len(fn.Recv.List) > 0 {
				if starExpr, ok := fn.Recv.List[0].Type.(*ast.StarExpr); ok {
					if ident, ok := starExpr.X.(*ast.Ident); ok && ident.Name == "Orchestrator" {
						upDecl = fn
						break
					}
				}
			}
		}
	}
	if upDecl == nil {
		t.Fatal("func (o *Orchestrator) Up not found in env.go; a rename must not make this test silently pass")
	}

	var applyAuthSiteCall, provisionPersonasCall *ast.CallExpr
	ast.Inspect(upDecl.Body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				if sel.Sel.Name == "applyAuthSite" {
					applyAuthSiteCall = call
				}
				if sel.Sel.Name == "provisionPersonas" {
					provisionPersonasCall = call
				}
			}
		}
		return true
	})

	if applyAuthSiteCall == nil {
		t.Fatal("applyAuthSite call not found in Up; the wiring has been removed or renamed")
	}

	// Ensure it's called exactly once by checking there's no second call.
	// We already captured the first; a second would overwrite but we can
	// re-scan to be sure.
	count := 0
	ast.Inspect(upDecl.Body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "applyAuthSite" {
				count++
			}
		}
		return true
	})
	if count != 1 {
		t.Fatalf("applyAuthSite called %d times in Up; expected exactly 1", count)
	}

	if provisionPersonasCall == nil {
		t.Fatal("provisionPersonas call not found in Up; test assumption broken")
	}

	applyPos := fset.Position(applyAuthSiteCall.Pos())
	provPos := fset.Position(provisionPersonasCall.Pos())
	if applyPos.Line >= provPos.Line {
		t.Errorf("applyAuthSite call (line %d) must be before provisionPersonas call (line %d)", applyPos.Line, provPos.Line)
	}
}
