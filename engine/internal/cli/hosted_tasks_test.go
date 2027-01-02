package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/workload"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func dispatchTasks(t *testing.T, f *fakeCopy, selection string) *workload.Result {
	t.Helper()
	e := checkEnv(t, &bytes.Buffer{})
	plan, err := workload.Parse(workload.Request{Kind: "agents", Select: selection, Concurrency: "3"})
	require.NoError(t, err)
	opts := workload.Options{Plan: plan, Root: e.WorkDir, Clock: e.Clock, Runner: &fixtureRunner{}, BringUp: func(context.Context) (bool, string, error) { f.did("prepare"); return false, "", nil }}
	hostedTasks(&opts, e, f, f.m, "")
	res, err := workload.Execute(t.Context(), opts)
	require.NoError(t, err)
	return res
}

func TestHostedTasksUseTheAppPlanAndReportAFailedCheck(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.m.Checks = []schema.Check{{Name: "ledger", Command: "private-command"}}
	f.checkSays = "private-output"
	res := dispatchTasks(t, f, "scope:app")
	require.Equal(t, "fail", res.Verdict, res.Detail)
	require.Equal(t, "app", res.Check.Scope)
	require.True(t, f.didIt("migrations"))
	require.True(t, f.didIt("workflows"))
	require.True(t, f.didIt("check ledger"))
	require.Equal(t, 3, f.seenTest.Concurrency)
	require.Equal(t, defaultAttempts, f.seenTest.Attempts)
	require.Contains(t, res.Reproduce.Command, "--scope app")
	require.Contains(t, res.Reproduce.Command, "--concurrency 3")
	require.Equal(t, 3, res.Check.Concurrency)
	require.Equal(t, defaultAttempts, res.Check.Attempts)
	require.NotEmpty(t, res.Check.Decisions)
	require.Equal(t, "fail", res.Thresholds[len(res.Thresholds)-1].Value)
	payload := hostedPayload(res, "id", "browser_workflow")
	require.NotContains(t, payload, "native")
	require.Contains(t, payload["detail"], res.Check.Decisions[0].Action)
	body, err := json.Marshal(res)
	require.NoError(t, err)
	require.NotContains(t, string(body), "private-")
}

func TestHostedTasksScope(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.m.Checks = []schema.Check{{Name: "pay-ledger"}, {Name: "profile"}}
	res := dispatchTasks(t, f, "scope:feature:pay")
	require.NotNil(t, res.Check, res.Detail)
	require.Equal(t, "feature:pay", res.Check.Scope)
	require.Equal(t, []string{"pay", "pay-ledger"}, f.seenOnly)
	require.Equal(t, "pay", f.seenTest.Feature)
	require.True(t, f.didIt("check pay-ledger"))
	require.False(t, f.didIt("check profile"))
	require.Contains(t, res.Reproduce.Command, "--scope feature:pay")
	f.calls = nil
	res = dispatchTasks(t, f, "scope:feature:missing")
	require.Equal(t, "blocked", res.Verdict)
	require.Empty(t, f.calls)
	f.calls = nil
	res = dispatchTasks(t, f, "pay")
	require.Equal(t, []string{"pay"}, f.seenOnly)
	require.Contains(t, res.Reproduce.Command, "--only pay")
	require.False(t, f.didIt("check pay-ledger"))
}

func TestHostedTasksChecksOnly(t *testing.T) {
	f := newFakeCopy("worker/main.go")
	f.m = &schema.Manifest{Checks: []schema.Check{{Name: "build"}}}
	res := dispatchTasks(t, f, "scope:change")
	require.Equal(t, []string{"check build"}, f.calls)
	require.Equal(t, "pass", res.Verdict, res.Detail)
	require.Equal(t, "change", res.Check.Scope)
	require.Zero(t, *res.Measured.Workflows)
	f.checkSays = "failed"
	res = dispatchTasks(t, f, "scope:change")
	var output bytes.Buffer
	renderWorkload(checkEnv(t, &output), res)
	require.Contains(t, output.String(), "Command checks: 0 passed, 1 failed")
	require.NotContains(t, output.String(), "0 failed")
}

func TestHostedTasksBoundDecisionEvidence(t *testing.T) {
	r := report.Run{RequiredBlocked: 1, Workflows: []report.Workflow{{Verdict: "pass"}}}
	for range 1000 {
		r.Decisions = append(r.Decisions, report.Decision{Action: "verify", Why: strings.Repeat("x", 100)})
	}
	s := taskSummary(r)
	require.Equal(t, "blocked", s.Verdict)
	require.Positive(t, s.Omitted)
	require.Equal(t, len(r.Decisions), s.Omitted+len(s.Decisions))
	require.Less(t, len(s.Detail), 2000)
}

func TestHostedTasksCommand(t *testing.T) {
	e := checkEnv(t, &bytes.Buffer{})
	require.NoError(t, os.WriteFile(filepath.Join(e.WorkDir, "antifailure.yaml"), []byte("version: 1\nname: hosted\nchecks:\n  - name: profile-save\n    command: echo\n    args: [hello]\n"), 0600))
	path := filepath.Join(e.WorkDir, "result.json")
	var log bytes.Buffer
	code := Execute(t.Context(), []string{"workload", "run", "--kind", "agents", "--select", "scope:feature:profile", "--result", path}, Options{
		WorkDir: e.WorkDir, Stdout: &log, Stderr: &log, Stdin: strings.NewReader(""), Getenv: func(string) string { return "" },
	})
	require.Zero(t, code, log.String())
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	var result workload.Result
	require.NoError(t, json.Unmarshal(body, &result))
	require.NotNil(t, result.Check)
	require.Equal(t, "feature:profile", result.Check.Scope)
	require.Len(t, result.Thresholds, 1)
	require.Equal(t, "profile-save", result.Thresholds[0].Name)
	require.Equal(t, "pass", result.Verdict)
}

func TestHostedTasksDefaultToChange(t *testing.T) {
	f := newFakeCopy("app/main.go")
	res := dispatchTasks(t, f, "")
	require.Equal(t, "change", res.Check.Scope)
	require.Contains(t, res.Reproduce.Command, "--scope change")
	f = newFakeCopy()
	res = dispatchTasks(t, f, "")
	require.Equal(t, "app", res.Check.Scope)
	require.Contains(t, res.Detail, "no changed files")
	require.Contains(t, res.Reproduce.Command, "--scope app")
	require.Contains(t, res.Reproduce.Argv, "app")
	require.True(t, f.didIt("migrations"))
	f = newFakeCopy()
	f.changeErr = errors.New("private-branch")
	res = dispatchTasks(t, f, "")
	require.Equal(t, "app", res.Check.Scope)
	require.Contains(t, res.Detail, "could not be read")
	require.NotContains(t, res.Detail, "private-branch")
}

func TestHostedTasksLeaveClaimedWorkloadsAlone(t *testing.T) {
	plan, err := workload.Parse(workload.Request{Kind: "agents"})
	require.NoError(t, err)
	plan.RunID = "claimed-saved-run"
	opts := workload.Options{Plan: plan}
	hostedTasks(&opts, nil, nil, nil, "")
	require.Nil(t, opts.Check)
	require.Empty(t, plan.Scope)
}

func TestHostedScopesHaveSeparateAlerts(t *testing.T) {
	require.Equal(t, taskScopeLabel("named tasks", []string{"lint", "build"}), taskScopeLabel("named tasks", []string{"build", "lint", "build"}))
	named := taskScopeLabel("named tasks", []string{"build"})
	require.NotEqual(t, taskScopeLabel("app", nil), named)
	require.NotEqual(t, taskScopeLabel("named tasks", []string{"lint"}), named)
	require.NotEqual(t, taskScopeLabel("feature:pay", nil), taskScopeLabel("feature:profile", nil))
}

func TestHostedTaskComparison(t *testing.T) {
	s := taskSummary(report.Run{Checks: []report.Check{
		{Name: "ledger", Verdict: "fail", Command: "private command", Detail: "private log"},
		{Name: "theme", Verdict: "pass", Cached: true, CachedSHA: "private commit"},
		{Name: "fresh", Verdict: "pass"},
		{Name: "unknown", Verdict: "blocked", Detail: "private reason"},
	}, Invariants: []report.Invariant{{Name: "balance", Rows: [][]string{{"private record"}}}}})
	b, err := json.Marshal(s.History)
	require.NoError(t, err)
	require.NotContains(t, string(b), "private")
	sources := map[string]string{}
	results := map[string]string{}
	for _, c := range s.History.Checks {
		results[c.Name] = c.Result
		sources[c.Name] = c.Reason
	}
	require.Equal(t, map[string]string{"fresh": "Ran this time", "theme": "Reused a saved result", "ledger": "Ran this time", "unknown": "", "balance": ""}, sources)
	require.Equal(t, map[string]string{"fresh": "pass", "ledger": "fail", "theme": "pass", "unknown": "none", "balance": "fail"}, results)
	require.False(t, s.History.Complete)
	require.Contains(t, s.History.Reason, "selected checks")
	require.Contains(t, repeatTasks("app", nil), "create one")
	require.Contains(t, repeatTasks("app", nil), "Whole app")
	require.Contains(t, repeatTasks("change", nil), "This change")
	require.Contains(t, repeatTasks("feature:profile", nil), "One feature and enter profile")
	require.Contains(t, repeatTasks("named tasks", []string{"ledger", "theme"}), "ledger, theme")
}

func TestHostedTasksNamedService(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.m.Database = nil
	f.m.Checks = []schema.Check{{Name: "ledger", Service: "web", Command: "verify"}}
	res := dispatchTasks(t, f, "ledger")
	require.Equal(t, "pass", res.Verdict, res.Detail)
	require.True(t, f.didIt("up"), "%v", f.calls)
	require.True(t, f.didIt("check ledger"))
	require.False(t, f.didIt("workflows"))
}
