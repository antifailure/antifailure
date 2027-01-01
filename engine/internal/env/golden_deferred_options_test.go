package env

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
)

// Every function in golden.go that builds an executor must plan with the same
// deferred-keys option the executor is given, and every function that plans must
// plan with it. This is a source check: a plan that is read with one option and
// run with the other is the divergence it guards against.
func TestDeferredKeyOptionsMatchAcrossGoldenCallSites(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "golden.go", nil, 0)
	require.NoError(t, err)

	var executorFuncs []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		name := fn.Name.Name
		planner, plans := false, false
		executor, executorSeen := false, false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			switch sel.Sel.Name {
			case "WithDeferredKeys":
				planner = true
			case "Probing":
				plans = true
			case "NewExecutor":
				executorSeen = true
				executor = allowsDeferredKeys(call)
			}
			return true
		})
		if executorSeen {
			executorFuncs = append(executorFuncs, name)
			require.Equal(t, planner, executor,
				"%s: the planner option (WithDeferredKeys=%v) and the executor option (AllowDeferredKeys=%v) must match",
				name, planner, executor)
		}
		if plans {
			require.True(t, planner, "%s plans a database without WithDeferredKeys, so its plan would refuse what the executor can run", name)
		}
	}
	sort.Strings(executorFuncs)
	require.Equal(t, []string{"applyUnmasked", "maskDatabase"}, executorFuncs,
		"a new executor in golden.go must be added here, with the planner option matching it")
}

// allowsDeferredKeys reports whether the ExecutorOptions literal passed to
// NewExecutor sets AllowDeferredKeys to true.
func allowsDeferredKeys(call *ast.CallExpr) bool {
	for _, arg := range call.Args {
		lit, ok := arg.(*ast.CompositeLit)
		if !ok {
			continue
		}
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok || key.Name != "AllowDeferredKeys" {
				continue
			}
			id, ok := kv.Value.(*ast.Ident)
			return ok && id.Name == "true"
		}
	}
	return false
}
