package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antifailure/antifailure/tools/internal/shard"
	"github.com/stretchr/testify/require"
)

// Every case here drives the real `go` toolchain over a real module, because
// the thing under test is what happens when a directory is taken away and a
// suite is run twice. A table of strings would prove the classifier and not
// the gate, and the defect this replaces was in the gate.

// tree writes a community module with the packages named, plus an ee
// directory to take away. Each package is a name and the body of its test.
func tree(t *testing.T, packages map[string]string) string {
	t.Helper()
	root := t.TempDir()

	require.NoError(t, os.MkdirAll(filepath.Join(root, "ee"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "ee", "marker.txt"),
		[]byte("the enterprise edition lives here\n"), 0o644))

	engine := filepath.Join(root, moduleDir)
	require.NoError(t, os.MkdirAll(engine, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(engine, "go.mod"),
		[]byte("module example/engine\n\ngo 1.26.0\n"), 0o644))

	for name, body := range packages {
		dir := filepath.Join(engine, "internal", name)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "pkg.go"),
			[]byte("package "+name+"\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "pkg_test.go"),
			[]byte(body), 0o644))
	}
	return root
}

// passing is a package whose test does nothing and succeeds.
func passing(name string) string {
	return fmt.Sprintf("package %s\n\nimport \"testing\"\n\nfunc TestPasses(t *testing.T) {}\n", name)
}

// alwaysFails is the shape of the nine real failures: a stale generated file,
// a schema drift, an emulator suite. It fails with ee and without it.
func alwaysFails(name string) string {
	return fmt.Sprintf("package %s\n\nimport \"testing\"\n\n"+
		"func TestStaleGeneratedFile(t *testing.T) {\n\tt.Fatal(\"pages.gen.go is stale\")\n}\n", name)
}

// readsEE is the violation the gate exists for: no import, so the compiler
// cannot see it, but the package cannot work without the enterprise tree on
// disk.
func readsEE(name string) string {
	return fmt.Sprintf("package %s\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n"+
		"func TestReadsTheEnterpriseTree(t *testing.T) {\n"+
		"\tif _, err := os.Stat(\"../../../ee/marker.txt\"); err != nil {\n"+
		"\t\tt.Fatalf(\"the enterprise tree is not there: %%v\", err)\n\t}\n}\n", name)
}

// flaky fails the first time it is run and passes every time after, by
// consuming a marker its own package directory carries.
func flaky(name string) string {
	return fmt.Sprintf("package %s\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n"+
		"func TestFlaky(t *testing.T) {\n"+
		"\tif _, err := os.Stat(\"first-run\"); err == nil {\n"+
		"\t\tos.Remove(\"first-run\")\n\t\tt.Fatal(\"failed once and will not fail again\")\n\t}\n}\n", name)
}

func TestACleanTreePassesWithEeTakenAway(t *testing.T) {
	root := tree(t, map[string]string{"clean": passing("clean")})
	rep, err := check(root, shell, shard.ShardSpec{})
	require.NoError(t, err)
	require.True(t, rep.ok(), "a tree that needs nothing from ee must pass: %+v", rep)
	require.Empty(t, rep.unrelated)
	require.Contains(t, rep.render(), "builds and passes with ee taken away")
}

// The exact case that produced this tool. Thirteen pull requests were told
// their edition boundary was broken by a stale generated file.
func TestAPackageThatFailsWithEePresentIsNotAnEditionViolation(t *testing.T) {
	root := tree(t, map[string]string{"stale": alwaysFails("stale")})
	rep, err := check(root, shell, shard.ShardSpec{})
	require.NoError(t, err)
	require.True(t, rep.ok(),
		"a failure that reproduces with ee present is not this gate's finding")
	require.Equal(t, []string{"example/engine/internal/stale"}, rep.unrelated)
	require.Empty(t, rep.dependent, "it must not be named as needing ee")
	require.Contains(t, rep.render(), "the engine job's finding")
}

// The proof it can still say no.
func TestAPackageThatReachesIntoEeIsRefused(t *testing.T) {
	root := tree(t, map[string]string{"reaches": readsEE("reaches")})
	rep, err := check(root, shell, shard.ShardSpec{})
	require.NoError(t, err)
	require.Equal(t, []string{"example/engine/internal/reaches"}, rep.dependent)
	require.False(t, rep.ok(), "a package that needs ee must fail this gate")
	require.Contains(t, rep.render(), "the community\nbuild needs the enterprise edition")
}

// The two must not cancel out. An unrelated failure alongside a real one is
// how a loosened gate goes quietly green.
func TestAnUnrelatedFailureDoesNotHideARealViolation(t *testing.T) {
	root := tree(t, map[string]string{
		"stale":   alwaysFails("stale"),
		"reaches": readsEE("reaches"),
		"clean":   passing("clean"),
	})
	rep, err := check(root, shell, shard.ShardSpec{})
	require.NoError(t, err)
	require.False(t, rep.ok(), "the real violation must still refuse the tree")
	require.Equal(t, []string{"example/engine/internal/reaches"}, rep.dependent)
	require.Equal(t, []string{"example/engine/internal/stale"}, rep.unrelated)
}

func TestAFlakeIsReportedAsUndecidedRatherThanAsAViolation(t *testing.T) {
	root := tree(t, map[string]string{"unsteady": flaky("unsteady")})
	require.NoError(t, os.WriteFile(
		filepath.Join(root, moduleDir, "internal", "unsteady", "first-run"), []byte("x"), 0o644))

	rep, err := check(root, shell, shard.ShardSpec{})
	require.NoError(t, err)
	require.Equal(t, []string{"example/engine/internal/unsteady"}, rep.unclear)
	require.Empty(t, rep.dependent, "one failure and one pass is not evidence of a dependency")
	require.False(t, rep.ok(), "an undecided answer is not a pass")
	require.Contains(t, rep.render(), "COULD-NOT-LOOK")
}

// A community tree that does not compile without ee is the same violation
// arriving one stage earlier, and it must be classified the same way.
func TestATreeThatOnlyCompilesWithEeIsRefused(t *testing.T) {
	root := tree(t, map[string]string{"clean": passing("clean")})
	writeEEModule(t, root)
	engine := filepath.Join(root, moduleDir)
	require.NoError(t, os.WriteFile(filepath.Join(engine, "go.mod"),
		[]byte("module example/engine\n\ngo 1.26.0\n\nrequire example/ee v0.0.0\n\nreplace example/ee => ../ee\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(engine, "internal", "clean", "uses.go"),
		[]byte("package clean\n\nimport \"example/ee\"\n\nvar _ = ee.Name\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(engine, "go.sum"), nil, 0o644))

	rep, err := check(root, shell, shard.ShardSpec{})
	require.NoError(t, err)
	require.Equal(t, []string{buildPseudoPackage}, rep.dependent)
	require.False(t, rep.ok())
}

// And a tree that was already broken must not be blamed on the boundary.
func TestATreeThatDoesNotCompileEitherWayIsNotAnEditionViolation(t *testing.T) {
	root := tree(t, map[string]string{"broken": passing("broken")})
	require.NoError(t, os.WriteFile(
		filepath.Join(root, moduleDir, "internal", "broken", "pkg.go"),
		[]byte("package broken\n\nthis is not go\n"), 0o644))

	rep, err := check(root, shell, shard.ShardSpec{})
	require.NoError(t, err)
	require.Equal(t, []string{buildPseudoPackage}, rep.unrelated)
	require.Empty(t, rep.dependent)
	require.True(t, rep.ok(), "a tree that never compiled says nothing about ee")
}

// ee must be on disk again whatever happened, because this runs on a
// contributor's checkout as well as on a runner that is thrown away.
func TestEeIsPutBackAfterEveryVerdict(t *testing.T) {
	for name, body := range map[string]string{
		"clean":   passing("clean"),
		"stale":   alwaysFails("stale"),
		"reaches": readsEE("reaches"),
	} {
		root := tree(t, map[string]string{name: body})
		_, err := check(root, shell, shard.ShardSpec{})
		require.NoError(t, err)
		require.DirExists(t, filepath.Join(root, "ee"), "ee was not put back after %s", name)
		require.NoDirExists(t, filepath.Join(root, hidden))
	}
}

func TestARunWithNoEeDirectoryIsAnErrorRatherThanAPass(t *testing.T) {
	root := tree(t, map[string]string{"clean": passing("clean")})
	require.NoError(t, os.RemoveAll(filepath.Join(root, "ee")))
	_, err := check(root, shell, shard.ShardSpec{})
	require.Error(t, err, "nothing was taken away, so nothing was proved")
	require.Contains(t, err.Error(), "nothing was proved")
}

func TestFailedPackagesReadsTheSummaryLineAndNotTheFailingTest(t *testing.T) {
	out := strings.Join([]string{
		"--- FAIL: TestSomething (0.00s)",
		"FAIL",
		"FAIL\tgithub.com/a/b/internal/docs\t0.008s",
		"ok  \tgithub.com/a/b/internal/fine\t0.100s",
		"FAIL\tgithub.com/a/b/internal/cli [build failed]",
		"FAIL\tgithub.com/a/b/internal/cli [build failed]",
		"FAIL\tgithub.com/a/b/internal/db [setup failed]",
	}, "\n")
	require.Equal(t, []string{
		"github.com/a/b/internal/cli",
		"github.com/a/b/internal/db",
		"github.com/a/b/internal/docs",
	}, failedPackages(out),
		"a package that could not build or set up fails on this line and on no other")
}

// On a CI machine with an empty module cache, go prints progress lines into the
// same output as the package list. Those lines must not become package names.
func TestPackageList(t *testing.T) {
	const a = "example/engine/internal/a"
	const b = "example/engine/internal/b"
	downloads := "go: downloading github.com/x/y v1.2.3\n" +
		a + "\n" +
		"go: downloading github.com/x/z v0.1.0\n" +
		b + "\n" +
		"go: downloading github.com/x/w v2.0.0\n"
	cases := []struct {
		name string
		out  string
		want []string
	}{
		{name: "plain list of two packages", out: a + "\n" + b + "\n", want: []string{a, b}},
		{name: "download lines before and between packages are dropped", out: downloads, want: []string{a, b}},
		{name: "empty input gives an empty result", out: "", want: nil},
		{name: "finding module line is dropped", out: "go: finding module for package x\n" + a + "\n", want: []string{a}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, packageList(tc.out))
		})
	}
}

func TestASuiteThatFailsWithoutNamingAPackageIsUndecided(t *testing.T) {
	rep, err := check(tree(t, map[string]string{"clean": passing("clean")}),
		func(dir string, args ...string) (string, bool) {
			if args[1] == "build" {
				return "", true
			}
			return "signal: killed\n", false
		}, shard.ShardSpec{})
	require.NoError(t, err)
	require.False(t, rep.ok(), "a suite that died is not a pass and is not a catch")
	require.Contains(t, rep.render(), "COULD-NOT-LOOK")
}

// The reaper on #394: COULD-NOT-LOOK named a package and printed nothing else,
// so the only way to learn which test had failed was to reproduce a flake. The
// verdict has to carry what the failing run said, and only what that package
// said: a neighbour's failure printed under this name would send somebody to
// the wrong test.
func TestACouldNotLookVerdictCarriesWhatTheFailingRunPrinted(t *testing.T) {
	root := tree(t, map[string]string{
		"unsteady": flaky("unsteady"),
		"stale":    alwaysFails("stale"),
	})
	require.NoError(t, os.WriteFile(
		filepath.Join(root, moduleDir, "internal", "unsteady", "first-run"), []byte("x"), 0o644))

	rep, err := check(root, shell, shard.ShardSpec{})
	require.NoError(t, err)
	require.Equal(t, []string{"example/engine/internal/unsteady"}, rep.unclear)

	got := rep.evidence["example/engine/internal/unsteady"]
	require.Contains(t, got, "failed once and will not fail again",
		"the verdict did not carry the failing test's own message")
	require.NotContains(t, got, "pages.gen.go is stale",
		"another package's failure was printed as this one's")
	require.Contains(t, rep.render(), "      pkg_test.go:",
		"the failing run's output was not printed under the package")
	require.Contains(t, rep.render(), "failed once and will not fail again")
}

// readsEECounting is readsEE numbering its attempts, so a report can be held to
// printing the reproduction rather than the first run. Without ee it fails on
// attempt 1, passes with ee on attempt 2, and fails again on attempt 3.
func readsEECounting(name string) string {
	return fmt.Sprintf("package %s\n\nimport (\n\t\"os\"\n\t\"strconv\"\n\t\"testing\"\n)\n\n"+
		"func TestReadsTheEnterpriseTree(t *testing.T) {\n"+
		"\tb, _ := os.ReadFile(\"attempts\")\n"+
		"\tn, _ := strconv.Atoi(string(b))\n"+
		"\tn++\n"+
		"\t_ = os.WriteFile(\"attempts\", []byte(strconv.Itoa(n)), 0o644)\n"+
		"\tif _, err := os.Stat(\"../../../ee/marker.txt\"); err != nil {\n"+
		"\t\tt.Fatalf(\"attempt %%d: the enterprise tree is not there: %%v\", n, err)\n\t}\n}\n", name)
}

// The other red verdict needs the same, and its evidence is the reproduction,
// which ran the package alone, so nothing else on the run can have caused what
// it printed.
func TestADependentVerdictCarriesWhatItsReproductionPrinted(t *testing.T) {
	rep, err := check(tree(t, map[string]string{"reaches": readsEECounting("reaches")}), shell, shard.ShardSpec{})
	require.NoError(t, err)
	require.Equal(t, []string{"example/engine/internal/reaches"}, rep.dependent)
	require.Contains(t, rep.evidence["example/engine/internal/reaches"], "attempt 3:",
		"the reproduction's output was not the evidence")
	require.Contains(t, rep.render(), "attempt 3: the enterprise tree is not there",
		"the dependent verdict did not say what failed")
}

// A suite that died naming nothing is the case where the output is the only
// clue there is.
func TestASuiteThatDiesWithoutNamingAPackagePrintsWhatItSaid(t *testing.T) {
	rep, err := check(tree(t, map[string]string{"clean": passing("clean")}),
		func(dir string, args ...string) (string, bool) {
			if args[1] == "build" {
				return "", true
			}
			return "panic: test timed out after 15m0s\nsignal: killed\n", false
		}, shard.ShardSpec{})
	require.NoError(t, err)
	require.Contains(t, rep.render(), "panic: test timed out after 15m0s",
		"the dead suite's output was not printed")
}

// A green run prints no evidence section at all, so the section only ever
// means something failed.
func TestAPassingTreePrintsNoEvidence(t *testing.T) {
	rep, err := check(tree(t, map[string]string{"clean": passing("clean")}), shell, shard.ShardSpec{})
	require.NoError(t, err)
	require.True(t, rep.ok())
	require.NotContains(t, rep.render(), "what go printed",
		"a passing run printed an evidence section")
}

func TestPackageOutputTakesOnlyThatPackagesBlock(t *testing.T) {
	out := strings.Join([]string{
		"--- FAIL: TestA (0.00s)",
		"    a_test.go:9: a is broken",
		"FAIL",
		"FAIL\tgithub.com/x/internal/a\t0.010s",
		"?   \tgithub.com/x/internal/empty\t[no test files]",
		"--- FAIL: TestB (0.00s)",
		"    b_test.go:4: b is broken",
		"FAIL",
		"FAIL\tgithub.com/x/internal/b\t0.020s",
		"ok  \tgithub.com/x/internal/c\t0.030s",
	}, "\n")

	b := packageOutput(out, "github.com/x/internal/b")
	require.Contains(t, b, "b is broken")
	require.Contains(t, b, "FAIL\tgithub.com/x/internal/b")
	require.NotContains(t, b, "a is broken", "the block before it leaked in")
	require.NotContains(t, b, "internal/c", "the block after it leaked in")
	require.NotContains(t, b, "internal/empty", "a package with no test files leaked in")
	require.Contains(t, packageOutput(out, "github.com/x/internal/a"), "a is broken")
	require.Empty(t, packageOutput(out, "github.com/x/internal/missing"))
}

// A goroutine dump must not bury the verdict, and a shortened block must say
// that it was shortened.
func TestLongEvidenceIsCutAndSaysHowMuch(t *testing.T) {
	lines := make([]string, maxEvidenceLines+50)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i+1)
	}
	rep := report{
		unclear:  []string{"example/p"},
		evidence: map[string]string{"example/p": strings.Join(lines, "\n")},
	}
	got := rep.render()
	require.Contains(t, got, fmt.Sprintf("line %d\n", maxEvidenceLines))
	require.NotContains(t, got, fmt.Sprintf("line %d\n", maxEvidenceLines+1), "the cap was not applied")
	require.Contains(t, got, "(50 further lines not shown)")
}

func writeEEModule(t *testing.T, root string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(root, "ee", "go.mod"),
		[]byte("module example/ee\n\ngo 1.26.0\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "ee", "ee.go"),
		[]byte("package ee\n\n// Name is what the community build must not need.\nconst Name = \"enterprise\"\n"), 0o644))
}

func TestATreeLeftAsideByAnInterruptedRunIsPutBack(t *testing.T) {
	root := tree(t, map[string]string{"clean": passing("clean")})
	require.NoError(t, os.Rename(filepath.Join(root, "ee"), filepath.Join(root, hidden)))

	rep, err := check(root, shell, shard.ShardSpec{})
	require.NoError(t, err, "a tree left aside by a killed run must be recovered, not reported as missing")
	require.True(t, rep.ok())
	require.DirExists(t, filepath.Join(root, "ee"))
	require.NoDirExists(t, filepath.Join(root, hidden))
}

func TestTwoTreesAreARefusalRatherThanAGuess(t *testing.T) {
	root := tree(t, map[string]string{"clean": passing("clean")})
	require.NoError(t, os.MkdirAll(filepath.Join(root, hidden), 0o755))

	_, err := check(root, shell, shard.ShardSpec{})
	require.Error(t, err, "which of the two is the real ee is not something this may guess")
	require.Contains(t, err.Error(), "cannot tell which tree is the real one")
}

// Shard tests

func TestShardUnshardedRunUsesScopePattern(t *testing.T) {
	// Unsharded run should use testScope pattern, not explicit package list
	var testArgs [][]string
	root := tree(t, map[string]string{
		"pkg1": passing("pkg1"),
		"pkg2": passing("pkg2"),
	})
	_, err := check(root, func(dir string, args ...string) (string, bool) {
		testArgs = append(testArgs, args)
		if args[1] == "build" {
			return "", true
		}
		if args[1] == "test" && len(args) > 2 && args[2] == testScope {
			return "ok  \texample/engine/internal/pkg1\t0.001s\nok  \texample/engine/internal/pkg2\t0.001s\n", true
		}
		return "", false
	}, shard.ShardSpec{})
	require.NoError(t, err)
	// Check that testScope was used
	found := false
	for _, args := range testArgs {
		if len(args) >= 3 && args[1] == "test" && args[2] == testScope {
			found = true
			break
		}
	}
	require.True(t, found, "unsharded run should use testScope pattern")
}

func TestShardShardedRunIssuesRightGoTestArgs(t *testing.T) {
	var testArgs [][]string
	root := tree(t, map[string]string{
		"pkg1": passing("pkg1"),
		"pkg2": passing("pkg2"),
		"pkg3": passing("pkg3"),
	})
	spec := shard.ShardSpec{Spec: shard.Spec{Index: 1, Total: 2}, Ok: true}
	_, err := check(root, func(dir string, args ...string) (string, bool) {
		testArgs = append(testArgs, args)
		if args[1] == "build" {
			return "", true
		}
		if args[1] == "list" {
			return "example/engine/internal/pkg1\nexample/engine/internal/pkg2\nexample/engine/internal/pkg3\n", true
		}
		if args[1] == "test" {
			// Should be explicit package list, not testScope
			return "ok  \texample/engine/internal/pkg1\t0.001s\nok  \texample/engine/internal/pkg2\t0.001s\n", true
		}
		return "", false
	}, spec)
	require.NoError(t, err)
	// Check that explicit packages were used, not testScope
	foundExplicit := false
	foundScope := false
	for _, args := range testArgs {
		if len(args) >= 3 && args[1] == "test" {
			if args[2] == testScope {
				foundScope = true
			} else if strings.HasPrefix(args[2], "example/engine/internal/") {
				foundExplicit = true
			}
		}
	}
	require.True(t, foundExplicit, "sharded run should use explicit package list")
	require.False(t, foundScope, "sharded run should not use testScope pattern")
}

func TestShardUnionOverAllShardsEqualsListing(t *testing.T) {
	for _, N := range []int{2, 3, 4} {
		t.Run(fmt.Sprintf("N=%d", N), func(t *testing.T) {
			var allPackages []string
			for i := 1; i <= N; i++ {
				spec := shard.ShardSpec{Spec: shard.Spec{Index: i, Total: N}, Ok: true}
				var testArgs [][]string
				root := tree(t, map[string]string{
					"pkg1": passing("pkg1"),
					"pkg2": passing("pkg2"),
					"pkg3": passing("pkg3"),
					"pkg4": passing("pkg4"),
				})
				_, err := check(root, func(dir string, args ...string) (string, bool) {
					testArgs = append(testArgs, args)
					if args[1] == "build" {
						return "", true
					}
					if args[1] == "list" {
						return "example/engine/internal/pkg1\nexample/engine/internal/pkg2\nexample/engine/internal/pkg3\nexample/engine/internal/pkg4\n", true
					}
					if args[1] == "test" {
						return "ok  \texample/engine/internal/pkg1\t0.001s\nok  \texample/engine/internal/pkg2\t0.001s\nok  \texample/engine/internal/pkg3\t0.001s\nok  \texample/engine/internal/pkg4\t0.001s\n", true
					}
					return "", false
				}, spec)
				require.NoError(t, err)
				// Extract packages from test commands
				for _, args := range testArgs {
					if args[1] == "test" {
						for _, arg := range args[2:] {
							if strings.HasPrefix(arg, "example/engine/internal/") {
								allPackages = append(allPackages, arg)
							}
						}
					}
				}
			}
			expected := []string{
				"example/engine/internal/pkg1",
				"example/engine/internal/pkg2",
				"example/engine/internal/pkg3",
				"example/engine/internal/pkg4",
			}
			// Sort and deduplicate
			seen := map[string]bool{}
			var unique []string
			for _, p := range allPackages {
				if !seen[p] {
					seen[p] = true
					unique = append(unique, p)
				}
			}
			sortStrings(unique)
			sortStrings(expected)
			require.Equal(t, expected, unique, "union over all shards should equal listing")
		})
	}
}

func TestShardEmptySliceErrors(t *testing.T) {
	// N=3 with only 2 packages -> 3 bins for 2 packages -> one empty bin
	spec := shard.ShardSpec{Spec: shard.Spec{Index: 3, Total: 3}, Ok: true}
	root := tree(t, map[string]string{
		"pkg1": passing("pkg1"),
		"pkg2": passing("pkg2"),
	})
	_, err := check(root, func(dir string, args ...string) (string, bool) {
		if args[1] == "build" {
			return "", true
		}
		if args[1] == "list" {
			return "example/engine/internal/pkg1\nexample/engine/internal/pkg2\n", true
		}
		return "", false
	}, spec)
	require.Error(t, err)
	require.Contains(t, err.Error(), "zero packages")
}

func TestShardBadSpecErrors(t *testing.T) {
	spec := shard.ShardSpec{Spec: shard.Spec{Index: 5, Total: 4}, Ok: true}
	root := tree(t, map[string]string{"pkg1": passing("pkg1")})
	_, err := check(root, func(dir string, args ...string) (string, bool) {
		if args[1] == "build" {
			return "", true
		}
		if args[1] == "list" {
			return "example/engine/internal/pkg1\n", true
		}
		return "", false
	}, spec)
	require.Error(t, err)
	require.Contains(t, err.Error(), "index 5 out of range")
}

func TestShardVerifyModePasses(t *testing.T) {
	dir := t.TempDir()
	N := 3
	// Create report files for all shards
	universe := []string{
		"example/engine/internal/pkg1",
		"example/engine/internal/pkg2",
		"example/engine/internal/pkg3",
	}
	parts := shard.Partition(universe, shard.Weight, N)
	for i := 1; i <= N; i++ {
		reportPath := filepath.Join(dir, fmt.Sprintf("shard-%d.txt", i))
		if err := shard.WriteReport(reportPath, shard.Spec{Index: i, Total: N}, parts[i-1]); err != nil {
			t.Fatal(err)
		}
	}
	spec := shard.ShardSpec{Spec: shard.Spec{Index: 1, Total: N}, Ok: true, VerifyDir: dir}
	root := tree(t, map[string]string{
		"pkg1": passing("pkg1"),
		"pkg2": passing("pkg2"),
		"pkg3": passing("pkg3"),
	})
	_, err := check(root, func(dir string, args ...string) (string, bool) {
		if args[1] == "build" {
			return "", true
		}
		if args[1] == "list" {
			return "example/engine/internal/pkg1\nexample/engine/internal/pkg2\nexample/engine/internal/pkg3\n", true
		}
		return "", false
	}, spec)
	require.NoError(t, err)
}

func TestShardVerifyModeFailsMissingShard(t *testing.T) {
	dir := t.TempDir()
	N := 3
	// Only create 2 of 3 report files
	universe := []string{
		"example/engine/internal/pkg1",
		"example/engine/internal/pkg2",
		"example/engine/internal/pkg3",
	}
	parts := shard.Partition(universe, shard.Weight, N)
	for i := 1; i < N; i++ {
		reportPath := filepath.Join(dir, fmt.Sprintf("shard-%d.txt", i))
		if err := shard.WriteReport(reportPath, shard.Spec{Index: i, Total: N}, parts[i-1]); err != nil {
			t.Fatal(err)
		}
	}
	spec := shard.ShardSpec{Spec: shard.Spec{Index: 1, Total: N}, Ok: true, VerifyDir: dir}
	root := tree(t, map[string]string{
		"pkg1": passing("pkg1"),
		"pkg2": passing("pkg2"),
		"pkg3": passing("pkg3"),
	})
	_, err := check(root, func(dir string, args ...string) (string, bool) {
		if args[1] == "build" {
			return "", true
		}
		if args[1] == "list" {
			return "example/engine/internal/pkg1\nexample/engine/internal/pkg2\nexample/engine/internal/pkg3\n", true
		}
		return "", false
	}, spec)
	require.Error(t, err)
	require.Contains(t, err.Error(), "expected 3 shards, found 2")
}

// AF_SHARD_REPORT is a directory; the report file is <dir>/shard-1.txt and it
// must be written before any test command runs.
func TestShardReportWrittenBeforeTest(t *testing.T) {
	reportDir := t.TempDir()
	spec := shard.ShardSpec{Spec: shard.Spec{Index: 1, Total: 2}, Ok: true, ReportDir: reportDir}
	var reportWritten bool
	root := tree(t, map[string]string{
		"pkg1": passing("pkg1"),
		"pkg2": passing("pkg2"),
	})
	_, err := check(root, func(dir string, args ...string) (string, bool) {
		if args[1] == "build" {
			return "", true
		}
		if args[1] == "list" {
			return "example/engine/internal/pkg1\nexample/engine/internal/pkg2\n", true
		}
		if args[1] == "test" {
			// Check if report exists before test runs
			reportPath := filepath.Join(reportDir, "shard-1.txt")
			if _, err := os.Stat(reportPath); err == nil {
				reportWritten = true
			}
			return "ok  \texample/engine/internal/pkg1\t0.001s\nok  \texample/engine/internal/pkg2\t0.001s\n", true
		}
		return "", false
	}, spec)
	require.NoError(t, err)
	require.True(t, reportWritten, "report file should be written before test command runs")
}

func TestVerifyInventoryCompleteReportsPass(t *testing.T) {
	dir := t.TempDir()
	N := 3
	universe := []string{
		"example/engine/internal/pkg1",
		"example/engine/internal/pkg2",
		"example/engine/internal/pkg3",
	}
	parts := shard.Partition(universe, shard.Weight, N)
	for i := 1; i <= N; i++ {
		if err := shard.WriteReport(filepath.Join(dir, fmt.Sprintf("shard-%d.txt", i)), shard.Spec{Index: i, Total: N}, parts[i-1]); err != nil {
			t.Fatal(err)
		}
	}
	root := tree(t, map[string]string{
		"pkg1": passing("pkg1"),
		"pkg2": passing("pkg2"),
		"pkg3": passing("pkg3"),
	})
	err := verifyInventory(root, func(dir string, args ...string) (string, bool) {
		if args[1] == "list" {
			return "example/engine/internal/pkg1\nexample/engine/internal/pkg2\nexample/engine/internal/pkg3\n", true
		}
		return "", false
	}, dir)
	if err != nil {
		t.Fatalf("verify inventory should pass: %v", err)
	}
}

func TestVerifyInventoryMissingShardFails(t *testing.T) {
	dir := t.TempDir()
	N := 3
	universe := []string{
		"example/engine/internal/pkg1",
		"example/engine/internal/pkg2",
		"example/engine/internal/pkg3",
	}
	parts := shard.Partition(universe, shard.Weight, N)
	for i := 1; i < N; i++ {
		if err := shard.WriteReport(filepath.Join(dir, fmt.Sprintf("shard-%d.txt", i)), shard.Spec{Index: i, Total: N}, parts[i-1]); err != nil {
			t.Fatal(err)
		}
	}
	root := tree(t, map[string]string{
		"pkg1": passing("pkg1"),
		"pkg2": passing("pkg2"),
		"pkg3": passing("pkg3"),
	})
	err := verifyInventory(root, func(dir string, args ...string) (string, bool) {
		if args[1] == "list" {
			return "example/engine/internal/pkg1\nexample/engine/internal/pkg2\nexample/engine/internal/pkg3\n", true
		}
		return "", false
	}, dir)
	if err == nil || !strings.Contains(err.Error(), "expected 3 shards, found 2") {
		t.Fatalf("verify inventory should fail for missing shard: %v", err)
	}
}

func TestVerifyInventoryPackageInNoReportFails(t *testing.T) {
	dir := t.TempDir()
	if err := shard.WriteReport(filepath.Join(dir, "shard-1.txt"), shard.Spec{Index: 1, Total: 2}, []string{"example/engine/internal/pkg1"}); err != nil {
		t.Fatal(err)
	}
	if err := shard.WriteReport(filepath.Join(dir, "shard-2.txt"), shard.Spec{Index: 2, Total: 2}, []string{"example/engine/internal/pkg2"}); err != nil {
		t.Fatal(err)
	}
	root := tree(t, map[string]string{
		"pkg1": passing("pkg1"),
		"pkg2": passing("pkg2"),
		"pkg3": passing("pkg3"),
	})
	err := verifyInventory(root, func(dir string, args ...string) (string, bool) {
		if args[1] == "list" {
			return "example/engine/internal/pkg1\nexample/engine/internal/pkg2\nexample/engine/internal/pkg3\n", true
		}
		return "", false
	}, dir)
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("verify inventory should fail for package in no report: %v", err)
	}
}

func TestVerifyInventoryPackageInTwoReportsFails(t *testing.T) {
	dir := t.TempDir()
	if err := shard.WriteReport(filepath.Join(dir, "shard-1.txt"), shard.Spec{Index: 1, Total: 2}, []string{"example/engine/internal/pkg1", "example/engine/internal/pkg2"}); err != nil {
		t.Fatal(err)
	}
	if err := shard.WriteReport(filepath.Join(dir, "shard-2.txt"), shard.Spec{Index: 2, Total: 2}, []string{"example/engine/internal/pkg1", "example/engine/internal/pkg3"}); err != nil {
		t.Fatal(err)
	}
	root := tree(t, map[string]string{
		"pkg1": passing("pkg1"),
		"pkg2": passing("pkg2"),
		"pkg3": passing("pkg3"),
	})
	err := verifyInventory(root, func(dir string, args ...string) (string, bool) {
		if args[1] == "list" {
			return "example/engine/internal/pkg1\nexample/engine/internal/pkg2\nexample/engine/internal/pkg3\n", true
		}
		return "", false
	}, dir)
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("verify inventory should fail for package in two reports: %v", err)
	}
}

func TestVerifyInventoryUnknownPackageFails(t *testing.T) {
	dir := t.TempDir()
	if err := shard.WriteReport(filepath.Join(dir, "shard-1.txt"), shard.Spec{Index: 1, Total: 2}, []string{"example/engine/internal/pkg1", "example/engine/internal/pkg2", "example/engine/internal/not-in-inventory"}); err != nil {
		t.Fatal(err)
	}
	if err := shard.WriteReport(filepath.Join(dir, "shard-2.txt"), shard.Spec{Index: 2, Total: 2}, []string{"example/engine/internal/pkg3"}); err != nil {
		t.Fatal(err)
	}
	root := tree(t, map[string]string{
		"pkg1": passing("pkg1"),
		"pkg2": passing("pkg2"),
		"pkg3": passing("pkg3"),
	})
	err := verifyInventory(root, func(dir string, args ...string) (string, bool) {
		if args[1] == "list" {
			return "example/engine/internal/pkg1\nexample/engine/internal/pkg2\nexample/engine/internal/pkg3\n", true
		}
		return "", false
	}, dir)
	if err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("verify inventory should fail for unknown package: %v", err)
	}
}

func sortStrings(s []string) {
	for i := 0; i < len(s); i++ {
		for j := i + 1; j < len(s); j++ {
			if s[i] > s[j] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
}

// A `go list` that fails must stop the check with its output in the error. The
// "go: " lines are dropped only when the list succeeded, so a failure that
// prints nothing but "go: cannot find module" can never turn into a shorter
// package list that every shard then happily covers.
func TestVerifyInventoryAFailingListIsAnErrorNotAShorterList(t *testing.T) {
	err := verifyInventory(t.TempDir(), func(dir string, args ...string) (string, bool) {
		return "go: cannot find module providing package example/engine/internal/pkg1\n", false
	}, t.TempDir())
	require.Error(t, err)
	require.Contains(t, err.Error(), "listing internal packages")
	require.Contains(t, err.Error(), "cannot find module")
}
