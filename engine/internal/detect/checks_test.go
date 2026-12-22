package detect_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// checkNamed returns the check with the name, failing the test when it is absent.
func checkNamed(t *testing.T, m *schema.Manifest, name string) schema.Check {
	t.Helper()
	for _, c := range m.Checks {
		if c.Name == name {
			return c
		}
	}
	var names []string
	for _, c := range m.Checks {
		names = append(names, c.Name)
	}
	t.Fatalf("no drafted check named %q; drafted %v", name, names)
	return schema.Check{}
}

// proposedNamed returns what detection said about a check, whether or not the
// draft carries it.
func proposedNamed(t *testing.T, res *detect.Result, name string) detect.ProposedCheck {
	t.Helper()
	for _, p := range res.Checks {
		if p.Name == name {
			return p
		}
	}
	var names []string
	for _, p := range res.Checks {
		names = append(names, p.Name)
	}
	t.Fatalf("detection did not propose a check named %q; proposed %v", name, names)
	return detect.ProposedCheck{}
}

// A pnpm project with test, typecheck and lint scripts and no web framework is
// checks-only: every script is a check, run through the package manager the
// lockfile names, and the draft needs no environment.
func TestChecks_PnpmProjectDraftsItsScriptsAsChecksOnly(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"pnpm-lock.yaml": "lockfileVersion: '9.0'\n",
		"package.json": `{"name":"tools","scripts":{
			"test":"vitest run","typecheck":"tsc --noEmit","lint":"eslint ."}}`,
	}
	res := run(t, "tools", files)

	require.Empty(t, res.Draft.Services, "nothing here is a service")
	require.True(t, res.Draft.ChecksOnly(), "checks and no services is checks-only")
	require.Len(t, res.Draft.Checks, 3)

	test := checkNamed(t, res.Draft, "test")
	require.Equal(t, "pnpm", test.Command)
	require.Equal(t, []string{"test"}, test.Args, "pnpm runs its own test verb, which runs the script")
	require.Empty(t, test.Cwd, "a root package runs in the manifest's own directory")

	lint := checkNamed(t, res.Draft, "lint")
	require.Equal(t, "pnpm", lint.Command)
	require.Equal(t, []string{"run", "lint"}, lint.Args)

	require.Equal(t, "pnpm run typecheck", proposedNamed(t, res, "typecheck").CommandLine())
	require.True(t, proposedNamed(t, res, "test").Drafted)
	requireDraftValidates(t, res.Draft, files)

	// A checks-only draft has no database, so it is not asked whether it has
	// one. Asking would put a default into the summary about a thing it lacks.
	for _, q := range res.Questions {
		require.NotContains(t, q.ID, "database.", "no database question for a checks-only draft")
	}
}

// npm writes a placeholder test script for a project that never set one. It
// fails on purpose, so it is not a check, and a project with only that placeholder
// has no checks at all.
func TestChecks_NpmPlaceholderTestScriptIsNotACheck(t *testing.T) {
	t.Parallel()
	res := run(t, "stub", map[string]string{
		"package.json": `{"name":"stub","scripts":{"test":"echo \"Error: no test specified\" && exit 1"}}`,
	})
	require.Empty(t, res.Checks, "the placeholder is not a test")
	require.Empty(t, res.Draft.Checks)
}

// A Go module in a subdirectory runs go test from that directory, with the
// module's packages as ./... and nothing else. Its name carries the directory.
func TestChecks_GoModuleInASubdirectoryRunsFromItsOwnDirectory(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"tools/api/go.mod":      "module example.test/tools/api\n\ngo 1.24\n",
		"tools/api/api.go":      "package api\n\nfunc Add(a, b int) int { return a + b }\n",
		"tools/api/api_test.go": "package api\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {}\n",
	}
	res := run(t, "mono", files)

	require.True(t, res.Draft.ChecksOnly())
	c := checkNamed(t, res.Draft, "api-go-test")
	require.Equal(t, "go", c.Command)
	require.Equal(t, []string{"test", "./..."}, c.Args)
	require.Equal(t, "tools/api", c.Cwd, "the check runs in the module, not the repository root")
	require.Empty(t, c.Inputs, "a drafted check declares no inputs: caching is something the author opts into")
	require.Contains(t, proposedNamed(t, res, "api-go-test").Reason, "example.test/tools/api")
	requireDraftValidates(t, res.Draft, files)
}

// A Go module with no test files is not proposed. go test over it reports "no
// test files" and passes, and a check that proves nothing would read as coverage.
func TestChecks_GoModuleWithoutTestFilesIsNotProposed(t *testing.T) {
	t.Parallel()
	res := run(t, "lib", map[string]string{
		"go.mod": "module example.test/lib\n\ngo 1.24\n",
		"lib.go": "package lib\n",
	})
	require.Empty(t, res.Checks)
	require.Empty(t, res.Draft.Checks)
}

// Test files under testdata are fixtures for other code, not this module's tests.
func TestChecks_TestdataTestsDoNotCountAsTests(t *testing.T) {
	t.Parallel()
	res := run(t, "lib", map[string]string{
		"go.mod":                   "module example.test/lib\n\ngo 1.24\n",
		"lib.go":                   "package lib\n",
		"testdata/fixture_test.go": "package fixture\n",
	})
	require.Empty(t, res.Checks)
}

// A Python project that declares pytest in its configuration is high confidence,
// and one that only lists it as a dependency is medium. Both run pytest in the
// project directory, with no arguments.
func TestChecks_PytestConfiguredOrDeclaredIsProposed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		files      map[string]string
		confidence string
		evidence   string
	}{
		{
			name: "configured in pyproject",
			files: map[string]string{
				"pyproject.toml": "[project]\nname = \"worker\"\n\n[tool.pytest.ini_options]\ntestpaths = [\"tests\"]\n",
			},
			confidence: "high",
			evidence:   "pyproject.toml",
		},
		{
			name: "declared as a dependency",
			files: map[string]string{
				"pyproject.toml": "[project]\nname = \"worker\"\ndependencies = [\"pytest>=8\"]\n",
			},
			confidence: "medium",
			evidence:   "pyproject.toml",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := run(t, "worker", tc.files)
			require.True(t, res.Draft.ChecksOnly())
			c := checkNamed(t, res.Draft, "pytest")
			require.Equal(t, "pytest", c.Command)
			require.Empty(t, c.Args)
			require.Empty(t, c.Cwd)
			p := proposedNamed(t, res, "pytest")
			require.Equal(t, tc.confidence, p.Confidence)
			require.Equal(t, tc.evidence, p.Evidence)
			requireDraftValidates(t, res.Draft, tc.files)
		})
	}
}

// pytest-cov is a different package, so it must not be taken for pytest.
func TestChecks_APluginNamedLikePytestIsNotPytest(t *testing.T) {
	t.Parallel()
	res := run(t, "worker", map[string]string{
		"requirements.txt": "pytest-cov==5.0\nrequests==2.32\n",
	})
	require.Empty(t, res.Checks)
}

// A Cargo crate is checked by cargo test. A crate that is a member of a workspace
// is not, because the workspace root's cargo test already runs it.
func TestChecks_CargoCrateRunsCargoTestButMembersDoNot(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"Cargo.toml":          "[workspace]\nmembers = [\"crates/a\"]\n",
		"crates/a/Cargo.toml": "[package]\nname = \"a\"\nversion = \"0.1.0\"\n",
		"crates/a/src/lib.rs": "pub fn one() -> u8 { 1 }\n",
	}
	res := run(t, "ws", files)
	require.Len(t, res.Checks, 1, "only the workspace root is a check; its member is run by it")
	c := checkNamed(t, res.Draft, "cargo-test")
	require.Equal(t, "cargo", c.Command)
	require.Equal(t, []string{"test"}, c.Args)
	requireDraftValidates(t, res.Draft, files)
}

// Two packages with a test script in different directories must not share a
// name, because --only selects by name. A directory prefixes the name, and two
// directories with the same base name get a numeric suffix.
func TestChecks_NamesAreUniqueAcrossDirectories(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"packages/api/package.json": `{"name":"api","scripts":{"test":"jest"}}`,
		"packages/web/package.json": `{"name":"web","scripts":{"test":"jest"}}`,
		"legacy/api/package.json":   `{"name":"legacy-api","scripts":{"test":"jest"}}`,
	}
	res := run(t, "mono", files)
	require.Len(t, res.Draft.Checks, 3)
	// Names follow the sorted walk, so legacy/api is the first api directory.
	require.Equal(t, "legacy/api", checkNamed(t, res.Draft, "api-test").Cwd)
	require.Equal(t, "packages/api", checkNamed(t, res.Draft, "api-test-2").Cwd,
		"the second api directory keeps its own check under a suffix, rather than replacing the first")
	require.Equal(t, "packages/web", checkNamed(t, res.Draft, "web-test").Cwd)
	requireDraftValidates(t, res.Draft, files)
}

// A test script under testdata is a fixture for other code, and is not a check
// for this repository.
func TestChecks_TestdataPackagesAreSkipped(t *testing.T) {
	t.Parallel()
	res := run(t, "app", map[string]string{
		"package.json":                 `{"name":"app","scripts":{}}`,
		"testdata/sample/package.json": `{"name":"sample","scripts":{"test":"jest"}}`,
	})
	require.Empty(t, res.Checks)
}

// A draft takes at most MaxDraftedChecks checks, and every check past the bound
// is still reported with the reason it was left out.
func TestChecks_TheDraftIsBoundedAndSaysWhatWasLeftOut(t *testing.T) {
	t.Parallel()
	files := map[string]string{}
	for _, d := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		files["pkg/"+d+"/package.json"] = `{"name":"` + d + `","scripts":{"test":"jest"}}`
	}
	res := run(t, "mono", files)
	require.Len(t, res.Draft.Checks, detect.MaxDraftedChecks)
	require.Len(t, res.Checks, 7, "every check is reported, drafted or not")

	var left []detect.ProposedCheck
	for _, p := range res.Checks {
		if !p.Drafted {
			left = append(left, p)
		}
	}
	require.Len(t, left, 1)
	require.Contains(t, left[0].Note, "at most 6 checks")
}

// A web project's own tests are drafted beside its workflows. They used to be
// found and left out, so a wrong total that no page shows went unseen.
func TestChecks_AWebProjectRunsItsOwnTestsBesideItsWorkflows(t *testing.T) {
	t.Parallel()
	const pkg = `{"name":"shop","scripts":{"start":"next start","test":"jest"},"dependencies":{"next":"15.0.0"}}`
	const pkgWithoutTest = `{"name":"shop","scripts":{"start":"next start"},"dependencies":{"next":"15.0.0"}}`

	with := run(t, "shop", map[string]string{"package.json": pkg})
	without := run(t, "shop", map[string]string{"package.json": pkgWithoutTest})

	c := checkNamed(t, with.Draft, "test")
	require.Equal(t, "npm", c.Command)
	require.Equal(t, []string{"test"}, c.Args)
	require.True(t, proposedNamed(t, with, "test").Drafted)
	require.False(t, with.Draft.ChecksOnly(), "the web service still needs its environment")

	// The checks are the only thing the test script adds.
	require.Empty(t, without.Draft.Checks)
	with.Draft.Checks = nil
	a, err := yaml.Marshal(with.Draft)
	require.NoError(t, err)
	b, err := yaml.Marshal(without.Draft)
	require.NoError(t, err)
	require.Equal(t, string(b), string(a))
}

// Nothing installs a Python project's packages on a CI machine, so pytest
// beside a web service is reported with that reason and not drafted.
func TestChecks_PytestBesideAWebServiceIsReportedOnly(t *testing.T) {
	t.Parallel()
	res := run(t, "shop", map[string]string{
		"package.json": `{"name":"shop","scripts":{"start":"next start"},"dependencies":{"next":"15.0.0"}}`,
		"pytest.ini":   "[pytest]\n",
	})
	require.Empty(t, res.Draft.Checks)
	p := proposedNamed(t, res, "pytest")
	require.False(t, p.Drafted)
	require.Contains(t, p.Note, "Python packages")
}

// A repository with nothing runnable reports nothing and drafts nothing.
func TestChecks_NothingToCheckProposesNothing(t *testing.T) {
	t.Parallel()
	res := run(t, "docs", map[string]string{"README.md": "# notes\n"})
	require.Empty(t, res.Checks)
	require.Empty(t, res.Draft.Checks)
	require.Empty(t, res.Draft.Services)
}
