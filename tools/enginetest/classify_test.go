package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/antifailure/antifailure/tools/internal/shard"
)

// testPkg is the import path used for the package under test in unit tests.
const testPkg = "repo/pkg"

// pureSource is a test file that names no external state and reaches nothing
// outside its own directory.
const pureSource = "package p\n\nimport \"testing\"\n\nfunc TestPure(t *testing.T) {}\n"

// fakeGoList answers the one test-binary listing that classify makes and
// refuses every other call, so the unit tests never run go.
func fakeGoList(listing string) invoke {
	return func(dir string, args ...string) (string, error) {
		if len(args) >= 2 && args[0] == "list" && args[1] == "-deps" {
			return listing, nil
		}
		return "", fmt.Errorf("unexpected call in %s: %v", dir, args)
	}
}

// binaryLine is one go list entry for the test binary of pkg.
func binaryLine(pkg, dir string, deps ...string) string {
	return fmt.Sprintf("%s.test|%s|%s\n", pkg, dir, strings.Join(deps, " "))
}

// fixtureRoot returns a fresh repository root with an empty engine directory,
// so that package directories sit at their real depth below it.
func fixtureRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "engine"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

// pkgDir creates the package directory rel (for example "internal/docs") under
// the engine directory of root and returns its path.
func pkgDir(t *testing.T, root, rel string) string {
	t.Helper()
	dir := filepath.Join(root, "engine", rel)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// pureDir is a package at depth 1 whose only file is a pure test.
func pureDir(t *testing.T, root string) string {
	t.Helper()
	dir := pkgDir(t, root, "pkg")
	writeFile(t, filepath.Join(dir, "pure_test.go"), pureSource)
	return dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// externalOne classifies a single package whose test binary has the given
// directory and deps, and reports whether it came out external.
func externalOne(t *testing.T, root, dir string, deps ...string) bool {
	t.Helper()
	external, err := classify(root, fakeGoList(binaryLine(testPkg, dir, deps...)), []string{testPkg})
	if err != nil {
		t.Fatal(err)
	}
	return external[testPkg]
}

func TestEveryMarkerMakesAPackageExternal(t *testing.T) {
	// One case per marker in externalMarkers, each with a sample import that
	// the marker must catch. The control import must never count.
	cases := []struct {
		name string
		dep  string
	}{
		{"docker daemon client", "github.com/antifailure/antifailure/engine/internal/dockerutil"},
		{"postgres driver", "github.com/jackc/pgx/v5"},
		{"postgres driver subpackage", "github.com/jackc/pgx/v5/pgconn"},
		{"database/sql", "database/sql"},
		{"mysql driver", "github.com/go-sql-driver/mysql"},
		{"clickhouse store", "github.com/antifailure/antifailure/engine/internal/datastore/clickhouse"},
		{"clickhouse store subpackage", "github.com/antifailure/antifailure/engine/internal/datastore/clickhouse/schema"},
		{"clickhouse-go client", "github.com/ClickHouse/clickhouse-go/v2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := fixtureRoot(t)
			if !externalOne(t, root, pureDir(t, root), "fmt", tc.dep) {
				t.Fatalf("a test binary importing %s must be external", tc.dep)
			}
		})
	}
	t.Run("control", func(t *testing.T) {
		root := fixtureRoot(t)
		if externalOne(t, root, pureDir(t, root), "fmt", "strings", "database/sqlx-free") {
			t.Fatal("imports that only look like a marker must not make a package external")
		}
	})
}

func TestDirectOSExecImportMakesAPackageExternal(t *testing.T) {
	root := fixtureRoot(t)
	dir := pkgDir(t, root, "pkg")
	writeFile(t, filepath.Join(dir, "run.go"), "package p\n\nimport \"os/exec\"\n\nvar _ = exec.Command\n")
	if !externalOne(t, root, dir, "fmt") {
		t.Fatal("a package whose own source imports os/exec must be external")
	}
}

func TestTransitiveOSExecOnlyKeepsAPackageCached(t *testing.T) {
	// The testing package pulls os/exec into every test binary. Only the
	// package's own source counts, so this one stays cached.
	root := fixtureRoot(t)
	if externalOne(t, root, pureDir(t, root), "fmt", "os/exec") {
		t.Fatal("os/exec reached only through Deps must not make a package external")
	}
}

func TestTestFilesNamingInfrastructureMakeAPackageExternal(t *testing.T) {
	for _, name := range []string{"AF_REQUIRE_DOCKER", "AF_TEST_DATABASE_URL"} {
		t.Run(name, func(t *testing.T) {
			root := fixtureRoot(t)
			dir := pkgDir(t, root, "pkg")
			writeFile(t, filepath.Join(dir, "db_test.go"), fmt.Sprintf("package p\n\nvar _ = %q\n", name))
			if !externalOne(t, root, dir, "fmt") {
				t.Fatalf("a test file naming %s must be external", name)
			}
		})
	}
	t.Run("ordinary AF_ variable stays cached", func(t *testing.T) {
		root := fixtureRoot(t)
		dir := pkgDir(t, root, "pkg")
		writeFile(t, filepath.Join(dir, "shard_test.go"), "package p\n\nvar _ = \"AF_ENGINE_SHARD\"\n")
		if externalOne(t, root, dir, "fmt") {
			t.Fatal("AF_ENGINE_SHARD names no test mode and must not make a package external")
		}
	})
}

func TestUnreadableDirFailsClosedToExternal(t *testing.T) {
	root := fixtureRoot(t)
	missing := filepath.Join(root, "engine", "gone")
	if !externalOne(t, root, missing, "fmt") {
		t.Fatal("a package whose directory cannot be read must be external")
	}
}

func TestPurePackageIsCachedAndPackageWithoutBinaryIsCached(t *testing.T) {
	root := fixtureRoot(t)
	dir := pureDir(t, root)
	inventory := []string{testPkg, "repo/nobinary"}
	external, err := classify(root, fakeGoList(binaryLine(testPkg, dir, "fmt", "strings")), inventory)
	if err != nil {
		t.Fatal(err)
	}
	if external[testPkg] || external["repo/nobinary"] {
		t.Fatalf("pure package and package without a test binary must be cached: %v", external)
	}
}

func TestMalformedListingIsRefused(t *testing.T) {
	_, err := classify(fixtureRoot(t), fakeGoList("not a three field line\n"), []string{testPkg})
	if err == nil {
		t.Fatal("a listing that cannot be parsed must be refused, not classified")
	}
}

// escapeCase writes source into a package at depth 2 (internal/docs) and
// reports whether the package came out external.
func escapeCase(t *testing.T, source string) bool {
	t.Helper()
	root := fixtureRoot(t)
	dir := pkgDir(t, root, "internal/docs")
	writeFile(t, filepath.Join(dir, "docs.go"), source)
	return externalOne(t, root, dir, "fmt")
}

func TestLiteralClimbingOutOfTheEngineTreeIsExternal(t *testing.T) {
	// internal/docs is depth 2, so ../../../docs leaves engine/ for the repo.
	if !escapeCase(t, "package p\n\nvar _ = \"../../../docs\"\n") {
		t.Fatal("a ../ literal that climbs above the engine directory must be external")
	}
}

func TestLiteralStayingInsideTheModuleIsCached(t *testing.T) {
	// ../sibling and ../../x both stay inside engine/ from depth 2.
	if escapeCase(t, "package p\n\nvar _ = \"../sibling\"\nvar _ = \"../../x\"\n") {
		t.Fatal("../ literals that stay inside the engine module must keep the package cached")
	}
}

func TestJoinArgumentsClimbingOutOfTheEngineTreeAreExternal(t *testing.T) {
	src := "package p\n\nimport \"path/filepath\"\n\nvar _ = filepath.Join(\"a\", \"..\", \"..\", \"..\", \"x\")\n"
	if !escapeCase(t, src) {
		t.Fatal("a single line passing more .. arguments than the depth must be external")
	}
	inside := "package p\n\nimport \"path/filepath\"\n\nvar _ = filepath.Join(\"a\", \"..\", \"..\", \"x\")\n"
	if escapeCase(t, inside) {
		t.Fatal("a line with .. arguments that stay inside the module must keep the package cached")
	}
}

func TestRuntimeCallerIsExternal(t *testing.T) {
	src := "package p\n\nimport \"runtime\"\n\nvar _, _, _, _ = runtime.Caller(0)\n"
	if !escapeCase(t, src) {
		t.Fatal("a package that calls runtime.Caller can locate the repository root and must be external")
	}
}

func TestGoWorkLookupIsExternal(t *testing.T) {
	if !escapeCase(t, "package p\n\nvar _ = \"go.work\"\n") {
		t.Fatal("a package that names go.work can locate the repository root and must be external")
	}
}

func TestDirectoryOutsideTheEngineTreeIsExternal(t *testing.T) {
	root := fixtureRoot(t)
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "pure_test.go"), pureSource)
	if !externalOne(t, root, outside, "fmt") {
		t.Fatal("a package directory outside the engine tree must be external")
	}
}

// realModule runs the real go list against the engine module. It skips with
// a named reason when go cannot list the module, and fails otherwise.
func realModule(t *testing.T) (root string, inventory []string) {
	t.Helper()
	root = filepath.Join("..", "..")
	listed, err := realCall(filepath.Join(root, "engine"), "list", "./...")
	if err != nil {
		t.Skipf("real-module classification skipped: go list ./... failed in the engine module: %v", err)
	}
	return root, strings.Fields(listed)
}

func TestRealModuleAnchorsAreExternalAndCachedExists(t *testing.T) {
	root, inventory := realModule(t)
	external, err := classify(root, realCall, inventory)
	if err != nil {
		t.Fatal(err)
	}
	// Each anchor is a package the rule must classify as external: it touches
	// Docker, a SQL server, a child process, or files outside the engine module.
	anchors := []string{
		"engine/internal/db/docker",
		"engine/internal/masking",
		"engine/internal/env",
		"engine/internal/insights",
		"engine/conformance",
		"engine/pkg/airgap",
		"engine/internal/docs",
		"engine/internal/proxyimage",
		"engine/internal/manifest",
		"engine/internal/policy",
	}
	for _, a := range anchors {
		pkg := "github.com/antifailure/antifailure/" + a
		if !external[pkg] {
			t.Errorf("anchor %s must be external", pkg)
		}
	}
	// Each cached anchor proves the rule is not simply everything external.
	cachedAnchors := []string{
		"engine/internal/clock",
		"engine/internal/textwrap",
		"engine/pkg/schema",
	}
	for _, a := range cachedAnchors {
		pkg := "github.com/antifailure/antifailure/" + a
		if external[pkg] {
			t.Errorf("anchor %s must be cached", pkg)
		}
	}
	t.Logf("real module: %d external packages, %d cached packages", len(external), len(inventory)-len(external))
}

// guardEscapes re-checks the escape rule from the text of each source file,
// without the classifier's parser. It flags a quoted literal that starts with
// ../ and climbs above the engine directory, a line with more ".." literals
// than the package depth, and the text runtime.Caller, "go.work" or "go.mod".
func guardEscapes(engineDir, dir string) string {
	rel, err := filepath.Rel(engineDir, dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "it sits outside the engine tree"
	}
	depth := 0
	if rel != "." {
		depth = len(strings.Split(rel, string(filepath.Separator)))
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return "its source files cannot be listed"
	}
	literal := regexp.MustCompile(`"([^"\n]*)"`)
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			return "source file " + file + " cannot be read"
		}
		text := string(content)
		if strings.Contains(text, "runtime.Caller") || strings.Contains(text, `"go.work"`) || strings.Contains(text, `"go.mod"`) {
			return filepath.Base(file) + " asks for the repository root"
		}
		for _, line := range strings.Split(text, "\n") {
			dots := 0
			for _, m := range literal.FindAllStringSubmatch(line, -1) {
				v := m[1]
				if v == ".." {
					dots++
				}
				if v == ".." || strings.HasPrefix(v, "../") {
					up := 0
					for _, seg := range strings.Split(v, "/") {
						if seg != ".." {
							break
						}
						up++
					}
					if up > depth {
						return filepath.Base(file) + " climbs out of the engine tree"
					}
				}
			}
			if dots > depth {
				return filepath.Base(file) + " passes more .. literals than its depth on one line"
			}
		}
	}
	return ""
}

// guardProblem independently re-checks one cached package. It does not call
// markerMatches, externalEnvName, importsOSExec or reachesOutsideModule: it
// uses raw substrings, import-line patterns and its own escape scan, so a
// mistake in the classifier's matching cannot pass this check by sharing it.
func guardProblem(engineDir string, bin testBinary) string {
	if _, err := os.Stat(bin.dir); err != nil {
		return "its directory cannot be read"
	}
	for _, dep := range bin.deps {
		if dep == "database/sql" || dep == "github.com/antifailure/antifailure/engine/internal/dockerutil" ||
			strings.HasPrefix(dep, "github.com/jackc/pgx") || dep == "github.com/go-sql-driver/mysql" ||
			strings.HasPrefix(dep, "github.com/antifailure/antifailure/engine/internal/datastore/clickhouse") ||
			strings.Contains(dep, "clickhouse-go") {
			return "imports " + dep
		}
	}
	if reason := guardEscapes(engineDir, bin.dir); reason != "" {
		return reason
	}
	files, err := filepath.Glob(filepath.Join(bin.dir, "*.go"))
	if err != nil {
		return "its source files cannot be listed"
	}
	pattern := regexp.MustCompile(`AF_\w*(TEST|REQUIRE)\w*`)
	// A line that is only an import of os/exec, optionally aliased and optionally
	// inside an import block. Mentions in strings and comments do not match.
	importOSExec := regexp.MustCompile(`(?m)^\s*(?:import\s+)?(?:[._A-Za-z]\w*\s+)?"os/exec"\s*$`)
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			return "source file " + file + " cannot be read"
		}
		if importOSExec.Match(content) {
			return "source file " + filepath.Base(file) + " imports os/exec"
		}
		if strings.HasSuffix(file, "_test.go") {
			if name := pattern.Find(content); name != nil {
				return "test file " + filepath.Base(file) + " names " + string(name)
			}
		}
	}
	return ""
}

func TestEveryCachedPackageIsSafeToCache(t *testing.T) {
	root, inventory := realModule(t)
	external, err := classify(root, realCall, inventory)
	if err != nil {
		t.Fatal(err)
	}
	engineDir, err := filepath.Abs(filepath.Join(root, "engine"))
	if err != nil {
		t.Fatal(err)
	}
	listed, err := realCall(filepath.Join(root, "engine"), "list", "-deps", "-test", "-f", listFormat, "./...")
	if err != nil {
		t.Skipf("real-module guard skipped: go list -deps -test failed: %v", err)
	}
	bins, err := parseTestBinaries(listed)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, pkg := range inventory {
		if external[pkg] {
			continue
		}
		bin, ok := bins[pkg]
		if !ok {
			continue
		}
		checked++
		if problem := guardProblem(engineDir, bin); problem != "" {
			t.Errorf("cached package %s is unsafe to cache: %s", pkg, problem)
		}
	}
	if checked == 0 {
		t.Fatal("the guard checked no cached packages, so it proved nothing")
	}
}

// TestRunBuildsExactArgumentsPerClass drives run with a fake go that lists one
// external package and one cached package, and checks every test invocation.
// External packages must keep -count=1; cached packages must never carry it.
func TestRunBuildsExactArgumentsPerClass(t *testing.T) {
	root := fixtureRoot(t)
	extDir := pkgDir(t, root, "ext")
	writeFile(t, filepath.Join(extDir, "db_test.go"), "package p\n\nvar _ = \"AF_REQUIRE_DOCKER\"\n")
	cachedDir := pkgDir(t, root, "cached")
	writeFile(t, filepath.Join(cachedDir, "pure_test.go"), pureSource)
	listing := binaryLine("repo/ext", extDir, "fmt") + binaryLine("repo/cached", cachedDir, "fmt")
	inventory := "repo/ext\nrepo/cached\n" + storage + "\n"

	var tests [][]string
	fake := func(dir string, args ...string) (string, error) {
		if args[0] == "list" && args[1] == "./..." {
			return inventory, nil
		}
		if args[0] == "list" {
			return listing, nil
		}
		tests = append(tests, args)
		return "", nil
	}

	t.Run("unsharded", func(t *testing.T) {
		tests = nil
		if err := run(root, fake, shard.ShardSpec{}); err != nil {
			t.Fatal(err)
		}
		want := [][]string{
			{"test", "repo/ext", "-race", "-count=1", "-timeout=30m"},
			{"test", "repo/cached", "-race", "-timeout=30m"},
			{"test", storage, "-race", "-count=1", "-timeout=30m"},
		}
		if !reflect.DeepEqual(tests, want) {
			t.Fatalf("commands = %#v, want %#v", tests, want)
		}
		assertCountFlagMatchesClass(t, tests, map[string]bool{"repo/ext": true, storage: true})
	})

	t.Run("sharded", func(t *testing.T) {
		tests = nil
		spec := shard.ShardSpec{Spec: shard.Spec{Index: 1, Total: 2}, Ok: true}
		if err := run(root, fake, spec); err != nil {
			t.Fatal(err)
		}
		want := [][]string{
			{"test", "repo/ext", "-race", "-count=1", "-timeout=30m"},
			{"test", "repo/cached", "-race", "-timeout=30m"},
		}
		if !reflect.DeepEqual(tests, want) {
			t.Fatalf("shard commands = %#v, want %#v", tests, want)
		}
		assertCountFlagMatchesClass(t, tests, map[string]bool{"repo/ext": true})
	})
}

// assertCountFlagMatchesClass checks each invocation: it carries -count=1 if
// and only if every package it names is external.
func assertCountFlagMatchesClass(t *testing.T, invocations [][]string, external map[string]bool) {
	t.Helper()
	for _, inv := range invocations {
		hasCount := false
		var pkgs []string
		for _, a := range inv[1:] {
			switch {
			case a == "-count=1":
				hasCount = true
			case strings.HasPrefix(a, "-"):
			default:
				pkgs = append(pkgs, a)
			}
		}
		for _, p := range pkgs {
			if external[p] && !hasCount {
				t.Errorf("external package %s ran without -count=1: %v", p, inv)
			}
			if !external[p] && hasCount {
				t.Errorf("cached package %s ran with -count=1: %v", p, inv)
			}
		}
	}
}
