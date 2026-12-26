package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The comparison of external calls holds what the change asked for against what the
// base asked for. The base never has its interface inspected. An inspection fills in
// every form and can open a second application, so whatever it asks for would be laid
// at the change's door if the change's log were read after it.
//
// In af ci that rests on the order of three calls, and on the workflows being told to
// leave the inspection for later. This reads the order from the source, in whichever
// file the command lies, because a run of it needs three environments.
func TestExternalCallsAreComparedBeforeTheInterfaceIsInspected(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	found := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), e.Name(), nil, 0)
		require.NoError(t, err)
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			compared := callsNamed(fn, "securityFindings")
			if len(compared) == 0 {
				continue
			}
			found++
			require.Len(t, compared, 1, "%s compares more than once, so this test has to say which one counts", fn.Name.Name)
			inspected := callsNamed(fn, "result")
			require.Len(t, inspected, 1, "%s does not take the inspection itself any more: hold the order where it does", fn.Name.Name)
			read := callsNamed(fn, "decisions")
			require.NotEmpty(t, read)
			require.Less(t, read[0].Pos(), compared[0].Pos(), "the log is read before it is compared")
			require.Less(t, compared[0].End(), inspected[0].Pos(), "the comparison comes before the inspection")

			require.True(t, leavesInspection(fn), "the workflows must leave the inspection for later")
		}
	}
	require.Equal(t, 1, found, "one place compares the external calls of a run")

	base, err := parser.ParseFile(token.NewFileSet(), "../env/security_baseline.go", nil, 0)
	require.NoError(t, err)
	require.Empty(t, callsNamed(base, "InspectInterface"), "the base is not inspected")
	require.True(t, leavesInspection(base), "and its workflows do not do it either")
}

// leavesInspection reports that every run of the workflows in here leaves the
// inspection out.
func leavesInspection(in ast.Node) bool {
	calls, later := callsNamed(in, "Test"), 0
	for _, call := range calls {
		ast.Inspect(call, func(n ast.Node) bool {
			if kv, ok := n.(*ast.KeyValueExpr); ok {
				key, _ := kv.Key.(*ast.Ident)
				value, _ := kv.Value.(*ast.Ident)
				if key != nil && value != nil && key.Name == "InterfaceLater" && value.Name == "true" {
					later++
				}
			}
			return true
		})
	}
	return later > 0 && later == len(calls)
}

func callsNamed(in ast.Node, name string) []*ast.CallExpr {
	var out []*ast.CallExpr
	ast.Inspect(in, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch f := call.Fun.(type) {
		case *ast.Ident:
			if f.Name == name {
				out = append(out, call)
			}
		case *ast.SelectorExpr:
			if f.Sel.Name == name {
				out = append(out, call)
			}
		}
		return true
	})
	return out
}
