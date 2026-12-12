package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// listFormat prints each listed package as ImportPath|Dir|Deps, with the pipe
// separating the three fields.
const listFormat = "{{.ImportPath}}|{{.Dir}}|{{join .Deps \" \"}}"

// externalMarkers are imports that let a test binary reach state outside its
// own process: a Docker daemon, a SQL server, a ClickHouse server or a child
// process. The Go test cache only sees the test binary's own inputs, so a
// package that links one of these can report a stale pass while the daemon or
// database behind it has changed. An entry ending in * matches by prefix, and
// an entry wrapped in * on both sides matches anywhere in the import path.
var externalMarkers = []string{
	// The Docker daemon client that the storage tests drive.
	"github.com/antifailure/antifailure/engine/internal/dockerutil",
	// The Postgres driver and its subpackages, which talk to a live server.
	"github.com/jackc/pgx*",
	// Generic SQL access, which always needs a server behind it.
	"database/sql",
	// The MySQL driver, which talks to a live server.
	"github.com/go-sql-driver/mysql",
	// The ClickHouse store and everything under it.
	"github.com/antifailure/antifailure/engine/internal/datastore/clickhouse*",
	// Any ClickHouse client library, whatever its major version.
	"*clickhouse-go*",
}

// os/exec is deliberately not a Deps marker. The testing package links it
// through internal/fuzz, so every test binary would carry it and every package
// with tests would be external. Only a package whose own source imports it is
// treated as running child processes; see importsOSExec.

// externalEnvName matches the environment variables that switch a test into
// a mode that needs real infrastructure, such as AF_REQUIRE_DOCKER or
// AF_TEST_DATABASE_URL. A test file that names one of them touches external
// state whatever its imports look like.
var externalEnvName = regexp.MustCompile(`AF_[A-Z_]*(TEST|REQUIRE)[A-Z_]*`)

// testBinary is one package's test binary as go list reports it. Its deps are
// the transitive imports of the package and of its tests, and its dir is the
// package directory, where the _test.go files live.
type testBinary struct {
	dir  string
	deps []string
}

// parseTestBinaries reads the output of go list -deps -test with listFormat
// and returns the test binary of each package, keyed by the package path. A
// package with no test binary is absent. A malformed line is an error, so a
// listing that cannot be read never classifies a package as cached.
func parseTestBinaries(listed string) (map[string]testBinary, error) {
	bins := map[string]testBinary{}
	for _, line := range strings.Split(listed, "\n") {
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, "|", 3)
		if len(fields) != 3 {
			return nil, fmt.Errorf("unexpected go list line %q", line)
		}
		importPath := fields[0]
		if !strings.HasSuffix(importPath, ".test") {
			continue
		}
		pkg := strings.TrimSuffix(importPath, ".test")
		if _, dup := bins[pkg]; dup {
			return nil, fmt.Errorf("two test binaries listed for %s", pkg)
		}
		bins[pkg] = testBinary{dir: fields[1], deps: strings.Fields(fields[2])}
	}
	return bins, nil
}

// markerMatches reports whether one import path is the marker m, under the
// matching rules described on externalMarkers.
func markerMatches(m, dep string) bool {
	if len(m) >= 2 && strings.HasPrefix(m, "*") && strings.HasSuffix(m, "*") {
		return strings.Contains(dep, m[1:len(m)-1])
	}
	if strings.HasSuffix(m, "*") {
		return strings.HasPrefix(dep, strings.TrimSuffix(m, "*"))
	}
	return dep == m
}

// linksExternalMarker returns the first import in deps that is a marker, or
// false when none is.
func linksExternalMarker(deps []string) (string, bool) {
	for _, dep := range deps {
		for _, m := range externalMarkers {
			if markerMatches(m, dep) {
				return dep, true
			}
		}
	}
	return "", false
}

// namesExternalEnv reports whether any _test.go file directly in dir names an
// AF_ variable that requires external infrastructure. An unreadable directory
// or file counts as naming one: the classifier fails closed, so a package it
// cannot read is never run from the cache.
func namesExternalEnv(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return true
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		content, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return true
		}
		if externalEnvName.Match(content) {
			return true
		}
	}
	return false
}

// importsOSExec reports whether any .go file directly in dir imports os/exec.
// It parses only the import clauses, so a mention in a comment or a string
// does not count. An unreadable directory or file counts as importing it, so
// the classifier fails closed.
func importsOSExec(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return true
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, entry.Name()), nil, parser.ImportsOnly)
		if err != nil {
			return true
		}
		for _, imp := range file.Imports {
			if imp.Path.Value == `"os/exec"` {
				return true
			}
		}
	}
	return false
}

// reachesOutsideModule reports whether the source in dir can read files that
// lie outside the engine module. Go's test cache rechecks only the files under
// the module root, so a test that reads ../../../docs can keep a stale result
// after that file changes. A package counts as reaching outside when:
//  1. a string literal starts with ../ and climbs above the engine directory,
//  2. one source line passes more ".." literals than the package depth,
//  3. the source calls runtime.Caller, or names go.work or go.mod, which would
//     let it find the repository root.
//
// A directory outside the engine tree, an unreadable directory and a file that
// does not parse all count as reaching outside, so the classifier fails closed.
func reachesOutsideModule(engineDir, dir string) bool {
	rel, err := filepath.Rel(engineDir, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return true
	}
	depth := 0
	if rel != "." {
		depth = len(strings.Split(rel, string(filepath.Separator)))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return true
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, entry.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			return true
		}
		dotsPerLine := map[int]int{}
		escapes := false
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.BasicLit:
				if node.Kind != token.STRING {
					return true
				}
				value, err := strconv.Unquote(node.Value)
				if err != nil {
					escapes = true
					return false
				}
				if value == ".." {
					dotsPerLine[fset.Position(node.Pos()).Line]++
				}
				if (value == ".." || strings.HasPrefix(value, "../")) && leadingDotDots(value) > depth {
					escapes = true
				}
				if value == "go.work" || value == "go.mod" {
					escapes = true
				}
			case *ast.SelectorExpr:
				if x, ok := node.X.(*ast.Ident); ok && x.Name == "runtime" && node.Sel.Name == "Caller" {
					escapes = true
				}
			}
			return !escapes
		})
		if escapes {
			return true
		}
		for _, n := range dotsPerLine {
			if n > depth {
				return true
			}
		}
	}
	return false
}

// leadingDotDots counts the ".." segments at the start of a slash path.
func leadingDotDots(p string) int {
	n := 0
	for _, seg := range strings.Split(p, "/") {
		if seg != ".." {
			break
		}
		n++
	}
	return n
}

// classify returns the set of inventory packages whose tests touch external
// state. It makes one read-only go list call in the engine directory. Every
// package not in the returned set is cached: it may reuse Go's test cache.
// The storage package is always in the set. A package with no test binary is
// cached, because there is nothing to run.
func classify(root string, call invoke, inventory []string) (map[string]bool, error) {
	dir := filepath.Join(root, "engine")
	listed, err := call(dir, "list", "-deps", "-test", "-f", listFormat, "./...")
	if err != nil {
		return nil, fmt.Errorf("listing test binaries: %w", err)
	}
	bins, err := parseTestBinaries(listed)
	if err != nil {
		return nil, err
	}
	engineDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolving engine directory: %w", err)
	}
	external := map[string]bool{storage: true}
	for _, pkg := range inventory {
		bin, ok := bins[pkg]
		if !ok {
			continue
		}
		if _, hit := linksExternalMarker(bin.deps); hit || namesExternalEnv(bin.dir) || importsOSExec(bin.dir) || reachesOutsideModule(engineDir, bin.dir) {
			external[pkg] = true
		}
	}
	return external, nil
}

// splitByClass divides pkgs into the external and cached classes, each sorted
// so the invocations built from them are the same on every run.
func splitByClass(pkgs []string, external map[string]bool) (ext, cached []string) {
	for _, pkg := range pkgs {
		if external[pkg] {
			ext = append(ext, pkg)
		} else {
			cached = append(cached, pkg)
		}
	}
	sort.Strings(ext)
	sort.Strings(cached)
	return ext, cached
}

// externalArgs is the invocation for packages that touch external state. It
// keeps -count=1 so Go never serves their results from the cache.
func externalArgs(pkgs []string) []string {
	return append(append([]string{"test"}, pkgs...), "-race", "-count=1", "-timeout=30m")
}

// cachedArgs is the invocation for packages that only touch their own
// process. It omits -count=1 so Go may reuse a result when nothing has changed.
func cachedArgs(pkgs []string) []string {
	return append(append([]string{"test"}, pkgs...), "-race", "-timeout=30m")
}

// printClassLine reports how many packages this run executes in each class.
func printClassLine(external, cached int) {
	fmt.Printf("enginetest: %d external packages (no cache), %d cached-class packages (Go test cache allowed)\n", external, cached)
}
