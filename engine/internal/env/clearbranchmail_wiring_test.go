package env

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// The mail clear is only a guarantee if every path that hands a branch to
// services or commands makes the clear first. These checks read the package's
// own source, because nothing here can run every path without a live provider.
// They are paired with the behavioural tests in clearbranchmail_internal_test.go
// and clearmail_order_internal_test.go, which run the paths with fakes.

// clearPaths are the functions that call clearMailOnBranch, and so take a
// database branch and clear it. A new path that takes a branch must be added
// here with its clear, or the test below fails.
var clearPaths = []string{
	"Up",                     // env.go: after prepare, before s.runtime.Up
	"bringUpPreviousRelease", // rolling.go: before the migrations, personas and s.runtime.Up
	"rehearsalBranch",        // insights.go: before the migrations are rehearsed
	"VerifyGolden",           // golden.go: before the branch is read
	"publishGolden",          // goldenstore.go: before the dump is taken
}

// branchMakers are the functions that call s.dbProv.Branch. Each one is either
// a clear path, or branchFrom, which only database() reaches and which Up
// clears right after prepare. The list must match the source exactly.
var branchMakers = []string{
	"branchFrom", // env.go: reached only through Up's prepare, which clears
	"bringUpPreviousRelease",
	"rehearsalBranch",
	"VerifyGolden",
	"publishGolden",
}

// parsePackage parses every non-test Go file in this package.
func parsePackage(t *testing.T) (*token.FileSet, []*ast.File) {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	dir := filepath.Dir(filename)
	matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, m := range matches {
		if strings.HasSuffix(m, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, m, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", m, err)
		}
		files = append(files, f)
	}
	return fset, files
}

// funcsCalling returns, for each function that calls one of the named selector
// methods on a receiver written as recv, the first call position per function.
func funcsCalling(fset *token.FileSet, files []*ast.File, method, recv string) map[string][]token.Pos {
	out := map[string][]token.Pos{}
	for _, f := range files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != method {
					return true
				}
				if recv != "" && exprName(sel.X) != recv {
					return true
				}
				out[fn.Name.Name] = append(out[fn.Name.Name], call.Pos())
				return true
			})
		}
	}
	return out
}

// exprName is the last name in a selector chain, so s.dbProv gives dbProv and
// h.prov gives prov.
func exprName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.Ident:
		return x.Name
	}
	return ""
}

func sortedKeys(m map[string][]token.Pos) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sameSet(a, b []string) bool {
	x := append([]string(nil), a...)
	y := append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	return strings.Join(x, ",") == strings.Join(y, ",")
}

// Every path that clears is on the list, and every list entry clears. A new
// clear, or a path that loses its clear, fails here.
func TestClearMailWiring_EveryClearPathIsListed(t *testing.T) {
	fset, files := parsePackage(t)
	clears := funcsCalling(fset, files, "clearMailOnBranch", "")
	if !sameSet(sortedKeys(clears), clearPaths) {
		t.Fatalf("clearMailOnBranch is called from %v; the clear paths are %v", sortedKeys(clears), clearPaths)
	}
}

// Every function that hands a branch to the database provider is one of the
// known makers. Datastore branches (datastores.go) use a different provider
// and are not the database provider's branch, so they are excluded by receiver.
func TestClearMailWiring_EveryBranchMakerIsKnown(t *testing.T) {
	fset, files := parsePackage(t)
	makers := funcsCalling(fset, files, "Branch", "dbProv")
	if !sameSet(sortedKeys(makers), branchMakers) {
		t.Fatalf("s.dbProv.Branch is called from %v; the known makers are %v", sortedKeys(makers), branchMakers)
	}
	// Every maker other than branchFrom must also clear, so a maker cannot
	// quietly hand out a branch no clear has seen.
	clears := funcsCalling(fset, files, "clearMailOnBranch", "")
	for _, m := range branchMakers {
		if m == "branchFrom" {
			continue
		}
		if _, ok := clears[m]; !ok {
			t.Errorf("%s makes a database branch and does not clear its mail provider", m)
		}
	}
}

// The clear comes before the call that starts services, and in the previous
// release path also before the migrations and the personas.
func TestClearMailWiring_ClearPrecedesEveryStart(t *testing.T) {
	fset, files := parsePackage(t)
	clears := funcsCalling(fset, files, "clearMailOnBranch", "")
	starts := funcsCalling(fset, files, "Up", "runtime")
	personas := funcsCalling(fset, files, "provisionPersonas", "")

	for _, name := range []string{"Up", "bringUpPreviousRelease"} {
		c, ok := clears[name]
		if !ok || len(c) != 1 {
			t.Fatalf("%s must call clearMailOnBranch exactly once, found %d", name, len(c))
		}
		s, ok := starts[name]
		if !ok || len(s) != 1 {
			t.Fatalf("%s must call s.runtime.Up exactly once, found %d", name, len(s))
		}
		if fset.Position(c[0]).Line >= fset.Position(s[0]).Line {
			t.Errorf("%s: clearMailOnBranch (line %d) must come before s.runtime.Up (line %d)",
				name, fset.Position(c[0]).Line, fset.Position(s[0]).Line)
		}
	}

	// The previous release path migrates and creates its personas before its
	// services, so both come after the clear there too.
	c := clears["bringUpPreviousRelease"][0]
	migrations := funcsCalling(fset, files, "applyPending", "")["bringUpPreviousRelease"]
	if len(migrations) != 1 {
		t.Fatalf("bringUpPreviousRelease must call applyPending exactly once, found %d", len(migrations))
	}
	for _, later := range append(append([]token.Pos(nil), migrations...), personas["bringUpPreviousRelease"]...) {
		if fset.Position(c).Line >= fset.Position(later).Line {
			t.Errorf("bringUpPreviousRelease: clearMailOnBranch (line %d) must come before line %d",
				fset.Position(c).Line, fset.Position(later).Line)
		}
	}
}
