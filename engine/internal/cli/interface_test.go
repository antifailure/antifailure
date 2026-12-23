package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
)

// inspectWith runs the real runner over a page that takes this long to answer,
// and reads what it says the way the engine does.
func inspectWith(t *testing.T, runner string, answersIn time.Duration, budgetMs int) *uiinspect.Report {
	t.Helper()
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(answersIn)
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<!doctype html><html lang="en"><head><title>Notes</title><meta name="description" content="Notes"><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif;color:#111"><main><h1>Notes</h1><p>Everything is up to date.</p></main></body></html>`)
	}))
	defer app.Close()
	job, err := json.Marshal(map[string]any{
		"base_url": app.URL, "artifacts": t.TempDir(), "workflows": []any{}, "personas": []any{}, "headless": true,
		"ui": map[string]any{"seed": "ui", "maxMs": budgetMs, "users": 1, "stepsPerUser": 1, "maxWalks": 2},
	})
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), "node", "--experimental-strip-types", runner)
	cmd.Stdin = bytes.NewReader(job)
	var said bytes.Buffer
	cmd.Stderr = &said
	// The exit status is the runner's own. The document is what is read.
	out, _ := cmd.Output()
	var result struct {
		UI json.RawMessage `json:"ui"`
	}
	require.NoError(t, json.Unmarshal(out, &result), said.String())
	rep, err := uiinspect.Decode(result.UI)
	require.NoError(t, err)
	require.NotNil(t, rep, said.String())
	return rep
}

// An application nobody can wait for is stopped, and every way of asking has to
// answer that it was not judged: the runner, the finding, af test and af ci.
func TestAnInterfaceTooSlowToJudgeIsNotAPass(t *testing.T) {
	runner, ok := saysNoRunner(t)
	if !ok {
		return
	}
	judged := func(rep *uiinspect.Report) (*env.TestReport, report.Run) {
		findings := uiinspect.Findings(rep, nil, report.Configure(nil))
		return &env.TestReport{UI: rep, UIFindings: findings}, report.Run{InterfaceInspected: rep.Inspected(), Findings: findings}
	}

	slow := inspectWith(t, runner, 1500*time.Millisecond, 3_000)
	require.Equal(t, "blocked", slow.Verdict, slow.Detail)
	require.NotEmpty(t, slow.Unfinished)
	require.Contains(t, slow.Detail, "too slow to be judged")
	test, run := judged(slow)
	require.Equal(t, aferrors.ExitInterruptedClean, exitCodeOfSilent(t, testVerdict(test, nil, false)))
	require.Equal(t, report.VerdictFail, run.Verdict())
	require.Equal(t, aferrors.ExitInterruptedClean, exitCodeOfSilent(t, ciExit(run)))
	require.Contains(t, run.Comment(), "The interface was not inspected to the end")

	// The control: the same page, answering at once.
	quick := inspectWith(t, runner, 0, 60_000)
	require.Equal(t, "pass", quick.Verdict, "%s %+v", quick.Detail, quick.Findings)
	require.Empty(t, quick.Unfinished)
	test, run = judged(quick)
	require.NoError(t, testVerdict(test, nil, false))
	require.NoError(t, ciExit(run))
}

// What the time did not reach is said in a note short enough to be read whole
// in the comment, and a run that was stopped early was not an inspection.
func TestWhatWasNotReachedIsSaidWhereItIsRead(t *testing.T) {
	const left = "The time left over did not reach 112 of 112 further checks or 137 controls on other pages."
	var run report.Run
	interfaceResult{report: &uiinspect.Report{Verdict: "fail", LeftOut: left}}.apply(withRedactor(), &run, nil)
	require.True(t, run.InterfaceInspected)
	require.Contains(t, run.Comment(), left)

	run = report.Run{}
	interfaceResult{report: &uiinspect.Report{Verdict: "fail", Unfinished: []string{"using /b"}}}.apply(withRedactor(), &run, nil)
	require.False(t, run.InterfaceInspected)
	require.Len(t, run.Notes, 1)
}

// The two halves are in two languages, so the real one of each is asked.
func TestTheRunnerHashesAHostTheWayTheEngineDoes(t *testing.T) {
	runner, ok := saysNoRunner(t)
	if !ok {
		return
	}
	said := filepath.Join(filepath.Dir(runner), "ui", "said.ts")
	out, err := exec.CommandContext(t.Context(), "node", "--experimental-strip-types", "--input-type=module", "-e",
		`import { pathToFileURL } from 'node:url'; const { hostHashes } = await import(pathToFileURL(process.argv[1]).href); process.stdout.write(hostHashes('no answer from API.github.com for ada@acme.test', 'k').join())`, said).Output()
	require.NoError(t, err)
	require.Equal(t, uiinspect.HostHash("k", "api.github.com"), string(out))
}
