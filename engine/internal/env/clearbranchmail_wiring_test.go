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
// They are paired with the behavioural tests in clearmail_order_internal_test.go
// and clearmail_prepare_internal_test.go, which run the paths with fakes.

// clearPaths are the functions that call clearMailOnBranch, and so take a
// database branch and clear it. A new path that takes a branch must be added
// here with its clear, or the test below fails.
var clearPaths = []string{
	"prepareDatabases",       // env.go: straight after the database phase, before datastores, platform values and any build
	"bringUpPreviousRelease", // rolling.go: before the migrations, personas, previousSpec and s.runtime.Up
	"rehearsalBranch",        // insights.go: before the migrations are rehearsed
	"VerifyGolden",           // golden.go: before the branch is read
	"publishGolden",          // goldenstore.go: before the dump is taken
	"scratchCopy",            // seedeffect.go: before the copy is read
}

// branchMakers are the functions that call s.dbProv.Branch. Each one must
// reach a clear: either it calls clearMailOnBranch itself, or it is reached
// only through callers that do (see branchCallerChain).
var branchMakers = []string{
	"branchFrom", // env.go: reached only through database(), which prepareDatabases clears after
	"bringUpPreviousRelease",
	"rehearsalBranch",
	"VerifyGolden",
	"publishGolden",
	"scratchCopy",
}

// branchCallerChain is the call chain from a maker that does not clear itself
// up to the function that does. branchFrom is called only by database(), and
// database() is called only by prepareDatabases. The chain is checked below,
// so it cannot drift from the source.
var branchCallerChain = map[string]string{
	"branchFrom": "database",
	"database":   "prepareDatabases",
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
	for _, c := range callsByFunc(files, method, recv) {
		out[c.fn] = append(out[c.fn], c.call.Pos())
	}
	return out
}

// callSite is one call expression and the function it is written in.
type callSite struct {
	fn   string
	call *ast.CallExpr
}

// callsByFunc returns every call to the named selector method, in source order,
// with the function it is in. recv is matched against the last name in the
// selector chain, and "" matches any receiver.
func callsByFunc(files []*ast.File, method, recv string) []callSite {
	var out []callSite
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
				out = append(out, callSite{fn: fn.Name.Name, call: call})
				return true
			})
		}
	}
	return out
}

// callsIn returns the calls to method (on recv) written inside function fn.
func callsIn(files []*ast.File, fn, method, recv string) []*ast.CallExpr {
	var out []*ast.CallExpr
	for _, c := range callsByFunc(files, method, recv) {
		if c.fn == fn {
			out = append(out, c.call)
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

// clearedOnTheWay reports whether name clears, or reaches a clear through the
// caller chain. It stops after a few hops, so a cycle in the table cannot hang.
func clearedOnTheWay(name string, clears map[string][]token.Pos) bool {
	for hops := 0; hops < 4; hops++ {
		if _, ok := clears[name]; ok {
			return true
		}
		next, ok := branchCallerChain[name]
		if !ok {
			return false
		}
		name = next
	}
	return false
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
// known makers, and each one reaches a clear. Datastore branches (datastores.go)
// use a different provider and are excluded by receiver.
func TestClearMailWiring_EveryBranchMakerIsKnownAndClears(t *testing.T) {
	fset, files := parsePackage(t)
	// Branch is reached through one choke point, guardedBranch, which decides
	// whether a found branch may be reset before it calls the provider. No
	// other function may call s.dbProv.Branch. The makers are branchFrom, which
	// calls that choke point, and the callers of scratchBranch, which calls it
	// for a copy that one command makes and removes.
	if got := sortedKeys(funcsCalling(fset, files, "Branch", "dbProv")); !sameSet(got, []string{"guardedBranch"}) {
		t.Fatalf("s.dbProv.Branch is called from %v; it must be called only by guardedBranch", got)
	}
	if got := sortedKeys(funcsCalling(fset, files, "guardedBranch", "")); !sameSet(got, []string{"branchFrom", "scratchBranch"}) {
		t.Fatalf("guardedBranch is called from %v; it must be called only by branchFrom and scratchBranch", got)
	}
	makers := funcsCalling(fset, files, "scratchBranch", "")
	makers["branchFrom"] = nil
	if !sameSet(sortedKeys(makers), branchMakers) {
		t.Fatalf("a branch is made by %v; the known makers are %v", sortedKeys(makers), branchMakers)
	}
	clears := funcsCalling(fset, files, "clearMailOnBranch", "")
	for _, m := range branchMakers {
		if !clearedOnTheWay(m, clears) {
			t.Errorf("%s makes a database branch and neither clears its mail provider nor is called only by a function that does", m)
		}
	}
}

// The caller chain the table above relies on is the real one. branchFrom is
// called only by database(), and database() only by prepareDatabases, so the
// clear that follows database() covers branchFrom too.
func TestClearMailWiring_BranchFromIsReachedOnlyThroughTheClearingChain(t *testing.T) {
	fset, files := parsePackage(t)
	if got := sortedKeys(funcsCalling(fset, files, "branchFrom", "")); !sameSet(got, []string{"database"}) {
		t.Fatalf("branchFrom is called from %v; it must be called only by database", got)
	}
	if got := sortedKeys(funcsCalling(fset, files, "database", "")); !sameSet(got, []string{"prepareDatabases"}) {
		t.Fatalf("database is called from %v; it must be called only by prepareDatabases", got)
	}
}

// prepareDatabases clears between its database phase and its datastores phase.
// The phases are rec.Run calls named by their first argument, and the clear must
// start after the database phase's call has ended and end before the datastores
// phase's call starts. Positions are the whole call, not its first token, so a
// clear placed inside either phase's closure fails here.
func TestClearMailWiring_PrepareDatabasesClearsAfterDatabaseAndBeforeDatastores(t *testing.T) {
	_, files := parsePackage(t)
	runs := callsIn(files, "prepareDatabases", "Run", "rec")
	later := callsIn(files, "prepareStores", "Run", "rec")
	stores := callsIn(files, "prepareDatabases", "prepareStores", "")
	if len(runs) != 1 || len(later) != 2 || len(stores) != 2 {
		t.Fatalf("prepareDatabases must run one phase and call prepareStores with its two once with and once without a database, found %d, %d and %d",
			len(runs), len(later), len(stores))
	}
	phase := func(c *ast.CallExpr) string {
		lit, ok := c.Args[0].(*ast.BasicLit)
		if !ok {
			return ""
		}
		return strings.Trim(lit.Value, `"`)
	}
	if phase(runs[0]) != "database" || phase(later[0]) != "datastores" || phase(later[1]) != "platform-env" {
		t.Fatalf("prepareDatabases phases are %q, %q, %q; expected database, datastores, platform-env",
			phase(runs[0]), phase(later[0]), phase(later[1]))
	}

	clears := callsIn(files, "prepareDatabases", "clearMailOnBranch", "")
	if len(clears) != 1 {
		t.Fatalf("prepareDatabases must call clearMailOnBranch exactly once, found %d", len(clears))
	}
	clearCall := clears[0]
	if clearCall.Pos() < runs[0].End() {
		t.Error("prepareDatabases: clearMailOnBranch starts before the database phase has finished")
	}
	if clearCall.End() > stores[1].Pos() {
		t.Error("prepareDatabases: clearMailOnBranch must finish before the datastores phase starts")
	}
}

// In prepare, the database side (which holds the clear) is called before the
// serial build, so the serial path's build starts only after the clear.
func TestClearMailWiring_PrepareRunsTheClearBeforeTheSerialBuild(t *testing.T) {
	_, files := parsePackage(t)
	dbs := callsIn(files, "prepare", "prepareDatabases", "")
	builds := callsIn(files, "prepare", "prepareBuild", "")
	if len(dbs) != 1 || len(builds) != 1 {
		t.Fatalf("prepare must call prepareDatabases and prepareBuild once each, found %d and %d", len(dbs), len(builds))
	}
	if dbs[0].End() > builds[0].Pos() {
		t.Error("prepare: prepareDatabases (and so the clear) must finish before prepareBuild starts")
	}
}

// Up does not clear any more: the clear moved into prepareDatabases. Up's only
// job for a refused clear is to remove the environment, once prepare has
// returned, and it must start nothing before prepare returns.
func TestClearMailWiring_UpRemovesOnARefusalAndClearsNothingItself(t *testing.T) {
	fset, files := parsePackage(t)
	clears := funcsCalling(fset, files, "clearMailOnBranch", "")
	if _, ok := clears["up"]; ok {
		t.Fatal("Up calls clearMailOnBranch itself; the clear belongs in prepareDatabases")
	}

	prepares := callsIn(files, "up", "prepare", "")
	removals := callsIn(files, "up", "removeAfterMailRefusal", "")
	starts := callsIn(files, "up", "Up", "runtime")
	if len(prepares) != 1 {
		t.Fatalf("Up must call prepare exactly once, found %d", len(prepares))
	}
	if len(removals) != 1 {
		t.Fatalf("Up must call removeAfterMailRefusal exactly once for a refused clear, found %d", len(removals))
	}
	if len(starts) != 1 {
		t.Fatalf("Up must call s.runtime.Up exactly once, found %d", len(starts))
	}
	if removals[0].Pos() < prepares[0].End() {
		t.Error("Up: removeAfterMailRefusal must come after prepare has returned")
	}
	if starts[0].Pos() < prepares[0].End() {
		t.Error("Up: s.runtime.Up must come after prepare has returned")
	}
}

// The previous release path clears before every step that touches the branch:
// the migrations, the personas, previousSpec (which holds the platform rebuild
// and the spec) and the runtime start. It builds nothing before the clear that
// takes the branch's values; the one build before the branch exists is in the
// caller, with no platform.
func TestClearMailWiring_PreviousReleaseClearPrecedesEveryStart(t *testing.T) {
	fset, files := parsePackage(t)
	clears := funcsCalling(fset, files, "clearMailOnBranch", "")
	if len(clears["bringUpPreviousRelease"]) != 1 {
		t.Fatalf("bringUpPreviousRelease must call clearMailOnBranch exactly once, found %d", len(clears["bringUpPreviousRelease"]))
	}
	clearPos := clears["bringUpPreviousRelease"][0]

	later := map[string][]*ast.CallExpr{
		"applyPending":      callsIn(files, "bringUpPreviousRelease", "applyPending", ""),
		"provisionPersonas": callsIn(files, "bringUpPreviousRelease", "provisionPersonas", ""),
		"previousSpec":      callsIn(files, "bringUpPreviousRelease", "previousSpec", ""),
		"runtime.Up":        callsIn(files, "bringUpPreviousRelease", "Up", "runtime"),
	}
	for name, calls := range later {
		if len(calls) != 1 {
			t.Fatalf("bringUpPreviousRelease must call %s exactly once, found %d", name, len(calls))
		}
		if clearPos >= calls[0].Pos() {
			t.Errorf("bringUpPreviousRelease: clearMailOnBranch (line %d) must come before %s (line %d)",
				fset.Position(clearPos).Line, name, fset.Position(calls[0].Pos()).Line)
		}
	}

	// previousSpec is where the platform rebuild lives: it calls platformEnvFor
	// and then buildPreviousRelease with the platform values. Its caller being
	// after the clear is what keeps that rebuild after the clear.
	if len(callsIn(files, "previousSpec", "buildPreviousRelease", "")) == 0 {
		t.Fatal("previousSpec no longer calls buildPreviousRelease; the platform rebuild check needs a new home")
	}
}
