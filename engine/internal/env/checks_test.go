package env

import (
	"context"
	"os/exec"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// checksFixture is a manifest with three checks in a known order, one of which
// names a service, so the selection tests can see what --only keeps.
func checksFixture() *schema.Manifest {
	return &schema.Manifest{
		Name: "shop",
		Workflows: []schema.Workflow{
			{Name: "checkout"},
		},
		Checks: []schema.Check{
			{Name: "unit", Command: "go", Args: []string{"test", "./..."}},
			{Name: "lint", Command: "golangci-lint", Service: "web"},
			{Name: "types", Command: "tsc"},
		},
	}
}

// Empty selects every check in declared order. Naming checks selects those, still
// in declared order whatever order --only lists them in.
func TestSelectChecks_FollowsOnly(t *testing.T) {
	m := checksFixture()
	names := func(specs []check.Spec) []string {
		var out []string
		for _, s := range specs {
			out = append(out, s.Name)
		}
		return out
	}
	require.Equal(t, []string{"unit", "lint", "types"}, names(selectChecks(m.Checks, nil)))
	require.Equal(t, []string{"unit", "types"}, names(selectChecks(m.Checks, []string{"types", "unit"})),
		"the selection keeps declared order, not the order it was named in")
}

// --only names workflows and checks in one list. Naming only a workflow must run
// no check at all, or a request for one browser flow would run the whole suite.
func TestSelectChecks_AWorkflowNameSelectsNoCheck(t *testing.T) {
	require.Empty(t, selectChecks(checksFixture().Checks, []string{"checkout"}))
}

// The orchestrator's --no-cache setting reaches the runner that runs the checks.
// Without MarkNoCache the runner's flag is off, so the default is the cached one.
func TestMarkNoCache_ReachesTheRunner(t *testing.T) {
	o, err := New(Options{Root: t.TempDir(), Manifest: checksFixture()})
	require.NoError(t, err)
	require.False(t, o.checkRunner().NoCache, "a run without the flag is not asked to skip the cache")
	o.MarkNoCache()
	require.True(t, o.checkRunner().NoCache, "--no-cache must arrive at the runner")
}

// A checks-only project runs its checks on the host with no environment: no
// Docker, no Up, no database. The verdicts come straight from the exit statuses.
func TestRunChecks_HostChecksNeedNoEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture commands are POSIX utilities")
	}
	for _, bin := range []string{"true", "false"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s is not on PATH: %v", bin, err)
		}
	}
	m := &schema.Manifest{Name: "worker", Checks: []schema.Check{
		{Name: "passes", Command: "true"},
		{Name: "fails", Command: "false"},
	}}
	o, err := New(Options{Root: t.TempDir(), Manifest: m})
	require.NoError(t, err)

	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 2)
	require.Equal(t, check.VerdictPass, results[0].Verdict)
	require.Equal(t, check.VerdictFail, results[1].Verdict)
	require.Equal(t, 1, results[1].ExitCode)
}

// A service check with no environment is blocked, whatever is or is not running
// on the machine. It is never a pass, because nothing ran.
func TestRunChecks_AServiceCheckWithNoEnvironmentIsBlocked(t *testing.T) {
	m := &schema.Manifest{Name: "shop",
		Services: []schema.Service{{Name: "web", Kind: schema.ServiceWeb, Port: 3000}},
		Checks:   []schema.Check{{Name: "unit", Command: "go", Service: "web"}},
	}
	o, err := New(Options{Root: t.TempDir(), Manifest: m})
	require.NoError(t, err)
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictBlocked, results[0].Verdict)
	require.NotEmpty(t, results[0].Detail)
}

// The JSON shape keeps the cache fields and drops the ones that are empty, so a
// result that was not cached does not claim it was.
func TestCheckResultsOf_CarriesTheFieldsTheReportReads(t *testing.T) {
	got := CheckResultsOf([]check.Result{
		{Name: "unit", Verdict: check.VerdictPass, Command: "go test ./...", ExitCode: 0},
		{Name: "lint", Verdict: check.VerdictFail, Detail: "exited 1, expected 0", Service: "web", ExitCode: 1, ImageDigest: "sha256:abc"},
	})
	require.Len(t, got, 2)
	require.Equal(t, "pass", got[0].Verdict)
	require.Empty(t, got[0].CachedAt, "a result that was not cached carries no cache time")
	require.False(t, got[0].Cached)
	require.Equal(t, "web", got[1].Service)
	require.Equal(t, "sha256:abc", got[1].ImageDigest)
}

// A manifest with checks and no workflows runs no browser and needs no URL.
// Test returns before it asks the environment for anything, so it works on a
// machine with no Docker at all. With nothing to ask of the data, the report is
// empty and holds no error.
func TestTest_ChecksOnlyReturnsWithoutAnEnvironment(t *testing.T) {
	m := &schema.Manifest{Name: "worker", Checks: []schema.Check{{Name: "unit", Command: "go"}}}
	o, err := New(Options{Root: t.TempDir(), Manifest: m})
	require.NoError(t, err)

	rep, err := o.Test(context.Background(), TestOptions{})
	require.NoError(t, err, "a checks-only manifest must not be refused for having no workflows or no URL")
	require.NotNil(t, rep)
	require.Empty(t, rep.Results)
	require.Empty(t, rep.Invariants)
}

// Invariants can be declared without workflows. They are asked of the data after
// the run, and when they cannot be asked each one reports as blocked with the
// reason, the same as a run that had workflows.
func TestTest_InvariantsOnlyReportsThemAsBlockedWhenTheDataCannotBeAsked(t *testing.T) {
	// Without this the test found the database of any other project called shop
	// on the same machine, asked it, and had nothing to report.
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:1")
	m := &schema.Manifest{Name: "shop",
		Invariants: []schema.Invariant{{Name: "no-orphans", SQL: "SELECT 1 WHERE false"}},
	}
	o, err := New(Options{Root: t.TempDir(), Manifest: m})
	require.NoError(t, err)

	rep, err := o.Test(context.Background(), TestOptions{})
	require.NoError(t, err, "an invariant that cannot be asked is blocked, not a refusal of the run")
	require.Len(t, rep.Invariants, 1)
	require.Equal(t, "no-orphans", rep.Invariants[0].Name)
	require.NotEmpty(t, rep.Invariants[0].Error, "the reason an invariant could not be asked is kept")
}

// The report's counts and the rule that a checks-only run is verified by its
// checks. Blocked checks are not verdicts and do not verify anything.
func TestTestReport_ChecksCountAndVerify(t *testing.T) {
	pass := CheckResult{Name: "unit", Verdict: "pass"}
	fail := CheckResult{Name: "lint", Verdict: "fail"}
	blocked := CheckResult{Name: "types", Verdict: "blocked"}

	rep := TestReport{Checks: []CheckResult{pass, fail, blocked}}
	require.Equal(t, 1, rep.ChecksFailed())
	require.Equal(t, 1, rep.ChecksBlocked())
	require.False(t, rep.AnyFailed(), "a failing check is counted by the policy, not by AnyFailed")
	require.False(t, rep.NothingVerified(), "a passing or failing check verified the change")

	onlyBlocked := TestReport{Checks: []CheckResult{blocked}}
	require.True(t, onlyBlocked.NothingVerified(), "a blocked check is not a verdict")
	require.Equal(t, 0, onlyBlocked.ChecksFailed())

	withWorkflows := TestReport{Results: []WorkflowResult{{Workflow: "checkout"}}, Checks: []CheckResult{pass}}
	require.True(t, withWorkflows.NothingVerified(), "a check does not stand in for workflows the manifest declares")
}

func TestCheckResultsOf_AbsentWorkerStatus(t *testing.T) {
	got := CheckResultsOf([]check.Result{
		{Name: "missing", Verdict: check.VerdictBlocked, DirectOutbox: true, ExitCode: -1},
		{Name: "ran", Verdict: check.VerdictPass, DirectOutbox: true, ExitCode: 0},
	})
	require.Equal(t, -1, got[0].ExitCode)
	require.Zero(t, got[1].ExitCode)
}

// The cache note travels with the result into the JSON report, and an empty note
// is left out of it.
func TestCheckResultsOf_CarriesTheCacheNote(t *testing.T) {
	got := CheckResultsOf([]check.Result{
		{Name: "unit", Verdict: check.VerdictPass, CacheNote: "ignored"},
		{Name: "lint", Verdict: check.VerdictPass},
	})
	require.Equal(t, "ignored", got[0].CacheNote)
	require.Empty(t, got[1].CacheNote)
}

func TestPgurlAgentCheckRequiresLogin(t *testing.T) {
	o := orchestrator(t, &schema.Database{Provider: schema.DBPgURL}, map[string]string{})
	o.opts.Manifest.Checks = []schema.Check{{Name: "permissions", Service: "web", Command: "true"}}
	results, err := o.RunChecks(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictBlocked, results[0].Verdict)
	require.Contains(t, results[0].Detail, "cannot verify the pgurl login")
}
