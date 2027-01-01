package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

type fakeHistory struct {
	answer        *report.Comparison
	err           error
	asked, record []report.History
	asking        error
	began         int
	hides         *redact.Redactor
	pin           string
}

// Hide is what the orchestrator does, which knows a short value the redactor refuses.
func (f *fakeHistory) Hide(text string) string {
	if f.hides != nil {
		text = f.hides.Blob(text)
	}
	if f.pin != "" {
		text = strings.ReplaceAll(text, f.pin, redact.Marker)
	}
	return text
}

func (f *fakeHistory) ReportChecksStarted(context.Context, string, string) env.CheckRun {
	f.began++
	return env.CheckRun{}
}

func (f *fakeHistory) CompareChecks(ctx context.Context, _ env.CheckRun, h report.History) (*report.Comparison, error) {
	f.asked, f.asking = append(f.asked, h), ctx.Err()
	return f.answer, f.err
}

func (f *fakeHistory) ReportChecks(_ context.Context, _ env.CheckRun, h report.History) error {
	f.record = append(f.record, h)
	return f.err
}

func recorded(ctx context.Context, o *fakeHistory) (report.Run, string) {
	var out bytes.Buffer
	e := &Env{Out: &Output{Out: &out, Err: &out, Format: FormatText, Width: 100}, Redactor: redact.New()}
	run := report.Run{Workflows: []report.Workflow{{Name: "pay", Verdict: "fail"}}}
	recordHistory(ctx, e, o, env.CheckRun{}, ctx.Err(), &run, nil, &schema.Manifest{}, report.Configure(nil))
	return run, out.String()
}

func TestRecordHistory_WhatIsNewIsInTheReportAndTheRunIsRecorded(t *testing.T) {
	o := &fakeHistory{answer: &report.Comparison{
		Base: &report.ComparisonBase{Branch: "main"}, Relations: map[string]string{"workflow|pay": "new"}}}
	run, _ := recorded(context.Background(), o)
	require.Contains(t, run.Markdown(), "New: `main` does not have it.")
	require.Len(t, o.record, 1)
	require.True(t, o.record[0].Complete)
	require.Equal(t, o.asked, o.record, "the question and the record are the same run")
}

func TestRecordHistory_AControlPlaneThatDoesNotAnswerChangesNoVerdict(t *testing.T) {
	quiet, _ := recorded(context.Background(), &fakeHistory{})
	loud, said := recorded(context.Background(), &fakeHistory{err: errors.New("no route")})
	require.Equal(t, quiet.Markdown(), loud.Markdown())
	require.Equal(t, quiet.Verdict(), loud.Verdict())
	require.Contains(t, said, "does not say what is new")
	require.Contains(t, said, "not in the history")
}

func TestRecordHistory_ARunThatWasCutShortIsRecordedAsOne(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	late, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	for ctx, reason := range map[context.Context]string{cancelled: "the run was cancelled", late: "the run ran out of time"} {
		o := &fakeHistory{}
		recorded(ctx, o)
		require.Len(t, o.record, 1)
		require.False(t, o.record[0].Complete)
		require.Equal(t, reason, o.record[0].Reason)
		require.NoError(t, o.asking, "the question has its own time, or a cancelled run is never recorded")
	}
}

func TestRecordHistory_TheLimitsAndTheRedactorReachTheRecord(t *testing.T) {
	var out bytes.Buffer
	red := redact.New()
	require.True(t, red.Register("hunter2-hunter2"))
	e := &Env{Out: &Output{Out: &out, Err: &out, Format: FormatText, Width: 100}, Redactor: red}
	o := &fakeHistory{hides: red, pin: "8k2q"}
	run := report.Run{
		Findings:  []report.Finding{{Rule: "server_error", Level: "fail", Title: "The page said 8k2q.", Where: "/pay/8k2q"}},
		Load:      &report.Load{Sent: 5, Routes: []report.LoadRoute{{Route: "GET /a", Sent: 5, Compared: true}}},
		Workflows: []report.Workflow{{Name: "pay", Verdict: "blocked", Detail: strings.Repeat("x", 272) + "hunter2-hunter2"}},
	}
	m := &schema.Manifest{Load: &schema.Load{Thresholds: &schema.LoadThresholds{P95Increase: 0.25, ErrorRate: 0.01}}}
	recordHistory(context.Background(), e, o, env.CheckRun{}, nil, &run, nil, m, report.Configure(nil))
	require.Contains(t, o.record[0].Looked, "load:errors0.01")
	require.Contains(t, o.record[0].Looked, "load:p95+0.25:GET /a")
	// The secret lies across the place where the text is cut.
	require.NotContains(t, o.record[0].Checks[0].Reason, "hunter")
	kept, err := json.Marshal(o.record[0].Checks)
	require.NoError(t, err)
	require.Contains(t, string(kept), "The page said", "the finding itself stays")
	require.NotContains(t, string(kept), "8k2q")
	require.NotContains(t, run.Markdown(), "8k2q")
}

// The orders a run and its end can come in, through the check that af ci makes.
func TestRunChangeCheck_TellsTheHistoryOnceThatItBeganAndHowItEnded(t *testing.T) {
	const secret = "hunter2-hunter2"
	for name, c := range map[string]struct {
		arrange func(*fakeCopy, context.CancelFunc)
		reason  string
	}{
		"to its end":                      {func(*fakeCopy, context.CancelFunc) {}, ""},
		"no copy":                         {func(f *fakeCopy, _ context.CancelFunc) { f.upErr = errors.New("no") }, "the app copy did not start"},
		"stopped in the workflows":        {func(f *fakeCopy, stop context.CancelFunc) { f.during = stop }, "the run was cancelled"},
		"stopped while it is cleaning up": {func(f *fakeCopy, stop context.CancelFunc) { f.stopping = stop }, ""},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		f, o := newFakeCopy("app/main.go"), &fakeHistory{answer: &report.Comparison{
			Base: &report.ComparisonBase{Branch: "main"}, Relations: map[string]string{"workflow|pay": "new"}}}
		f.results[1].Outcome.Verdict, f.results[1].Outcome.Detail = "fail", "says "+secret
		c.arrange(f, cancel)
		e := checkEnv(t, &bytes.Buffer{})
		require.True(t, e.Redactor.Register(secret))
		written := ""
		runChangeCheck(ctx, e, f, f.m, checkOptions{command: "af ci", plan: everything(f.m, false), history: o,
			throwaway: true, fresh: true, oneAtATime: true, attempts: defaultAttempts,
			report: func(r report.Run) { written = r.Markdown() }})
		cancel()
		require.Equal(t, 1, o.began, name)
		require.Len(t, o.record, 1, name)
		require.Equal(t, c.reason, o.record[0].Reason, name)
		require.Equal(t, c.reason == "", o.record[0].Complete, name)
		if c.reason != "" {
			continue
		}
		require.Contains(t, written, "New: `main` does not have it.", "asked before the report is written")
		require.Len(t, o.record[0].Checks, 2, name)
		require.NotContains(t, fmt.Sprint(o.record[0]), secret)
	}
}

func TestBaseBranch_IsWhereThePullRequestGoesInEachSystem(t *testing.T) {
	for _, name := range []string{"GITHUB_BASE_REF", "CI_MERGE_REQUEST_TARGET_BRANCH_NAME", "BUILDKITE_PULL_REQUEST_BASE_BRANCH"} {
		e := &Env{Getenv: func(k string) string {
			if k == name {
				return "release"
			}
			return ""
		}}
		require.Equal(t, "release", baseBranch(e), name)
	}
	require.Empty(t, baseBranch(&Env{Getenv: func(string) string { return "" }}))
	for name, vars := range map[string]map[string]string{
		"Bitbucket": {"BITBUCKET_BUILD_NUMBER": "1", "BITBUCKET_PR_ID": "7", "BITBUCKET_PR_DESTINATION_BRANCH": "release"},
		"Azure":     {"TF_BUILD": "True", "SYSTEM_PULLREQUEST_TARGETBRANCH": "refs/heads/release"},
		"Jenkins":   {"JENKINS_URL": "https://ci.example.test/", "CHANGE_ID": "7", "CHANGE_TARGET": "release"},
	} {
		require.Equal(t, "release", baseBranch(&Env{Getenv: getenvFrom(vars)}), name)
	}
	require.Empty(t, baseBranch(&Env{Getenv: getenvFrom(map[string]string{
		"GITLAB_CI": "true", "CI_COMMIT_BRANCH": "fix", "CI_DEFAULT_BRANCH": "main",
	})}), "a branch pipeline names no target, and the control plane knows the default branch")
}

func TestVerificationOf_NamesTheOpenAndTheUnreadColumns(t *testing.T) {
	v, _ := verificationOf(verify.Report{
		Findings: []verify.Finding{{Schema: "public", Table: "users", Column: "email"}},
		Skipped:  []string{"public.users.photo: 3 of 4 sampled values are binary: no text"},
	})
	require.Equal(t, []string{"public.users.email"}, v.Open)
	require.Equal(t, []string{"public.users.photo"}, v.Unread)
}

func TestLoadReport_SaysWhichRoutesHadABaseline(t *testing.T) {
	var run report.Run
	l := loadReport(&load.Result{Sent: 2, ErrorRate: 0.5, Routes: []load.RouteResult{
		{Route: "GET /a", Sent: 1, HasBaseline: true, P95Increase: 3}, {Route: "GET /new", Sent: 1}}}, nil, 0.2, 0.01, &run)
	require.True(t, l.Routes[0].Compared)
	require.False(t, l.Routes[1].Compared)
	// history.go tells the two kinds of limit apart by this word.
	require.Equal(t, []string{"error rate", "GET /a"}, l.Regressed)
}

func TestCleanupOf_NamesWhatIsLeftByItsKind(t *testing.T) {
	e := &Env{Redactor: redact.New()}
	cl := cleanupOf(cleanerFor(e), &env.Teardown{Removed: 2, Pending: []provider.PendingResource{{Kind: "database", ID: "af-1", Reason: "in use"}}}, nil)
	require.Equal(t, []string{"database af-1: in use"}, cl.Pending)
	run := report.Run{Cleanup: cl}
	addLeftover(e, &run, []env.Leftover{{Line: "volume v: no answer"}})
	require.Equal(t, []string{"database", "interface environment"}, cl.Kinds)
	require.Equal(t, "timed out", cleanupOf(cleanerFor(e), nil, errors.New("timed out")).Error)
}
