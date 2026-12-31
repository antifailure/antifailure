package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
)

type fakeInspector struct {
	started, release  chan struct{}
	twin              *env.InterfaceTwin
	twinErr           error
	panics, cancelled bool
	inPlace           int
}

func newInspector(twin *env.InterfaceTwin, err error) *fakeInspector {
	return &fakeInspector{started: make(chan struct{}), release: make(chan struct{}), twin: twin, twinErr: err}
}

func (f *fakeInspector) InterfaceTwin(ctx context.Context, _ env.InterfaceTwinOptions) (*env.InterfaceTwin, error) {
	close(f.started)
	if f.panics {
		panic("the daemon went away")
	}
	select {
	case <-f.release:
		return f.twin, f.twinErr
	case <-ctx.Done():
		f.cancelled = true
		return nil, ctx.Err()
	}
}

func (f *fakeInspector) InspectInterface(context.Context, env.TestOptions) (*uiinspect.Report, []report.Finding, error) {
	f.inPlace++
	return &uiinspect.Report{Verdict: "pass"}, []report.Finding{{Rule: "in.place"}}, nil
}

func withRedactor() *Env {
	e := testEnv()
	e.Redactor = redact.New()
	return e
}

func beginInterface(f *fakeInspector) *earlyInterface {
	return startInterface(context.Background(), f, env.InterfaceTwinOptions{Golden: "g"}, runNow)
}

func TestEarlyInterface_RunsBesideAndHandsOverEverythingItFound(t *testing.T) {
	f := newInspector(&env.InterfaceTwin{
		Report: &uiinspect.Report{Verdict: "fail"}, Findings: []report.Finding{{Rule: "ui.server_error"}},
		Decisions: []local.Decision{{Host: "tracker.example"}},
	}, nil)
	early := beginInterface(f)
	select {
	case <-f.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the inspection did not start until something asked for it")
	}
	close(f.release)

	got := early.result(context.Background(), f, "runner.js")
	require.Zero(t, f.inPlace, "it was inspected once, not twice")
	require.Equal(t, "ui.server_error", got.findings[0].Rule)
	require.Equal(t, "tracker.example", got.decisions[0].Host,
		"a call only an unusual form makes is in this environment's log and nowhere else")

	var run report.Run
	got.apply(withRedactor(), &run, nil)
	require.True(t, run.InterfaceInspected)
}

// An environment that did not come up has inspected nothing, and nothing found
// must never be what it reports.
func TestEarlyInterface_FallsBackToTheCandidateWhenItHadNoEnvironment(t *testing.T) {
	for name, f := range map[string]*fakeInspector{
		"did not come up": newInspector(&env.InterfaceTwin{}, errors.New("no port was free")),
		"panicked":        {started: make(chan struct{}), release: make(chan struct{}), panics: true},
	} {
		early := beginInterface(f)
		close(f.release)
		got := early.result(context.Background(), f, "runner.js")
		require.Equal(t, 1, f.inPlace, name)
		require.Equal(t, "in.place", got.findings[0].Rule, name)
		require.Contains(t, got.notes[0], "could not have an app copy of their own", name)
	}
}

func TestEarlyInterface_ASmallMachineInspectsInPlace(t *testing.T) {
	f := newInspector(nil, nil)
	var none *earlyInterface
	none.wait()
	none.stop()
	require.Equal(t, "in.place", none.result(context.Background(), f, "runner.js").findings[0].Rule)
}

func TestEarlyInterface_NothingToInspectIsNotInspectedAgain(t *testing.T) {
	f := newInspector(nil, nil)
	early := beginInterface(f)
	close(f.release)
	got := early.result(context.Background(), f, "runner.js")
	require.Zero(t, f.inPlace)
	require.Nil(t, got.report)
}

func TestEarlyInterface_StopEndsItAndWaitWaitsForIt(t *testing.T) {
	f := newInspector(nil, nil)
	early := beginInterface(f)
	waited := make(chan struct{})
	go func() { early.wait(); close(waited) }()
	select {
	case <-waited:
		t.Fatal("wait returned while the environment was up, so load would be measured beside it")
	case <-time.After(50 * time.Millisecond):
	}
	stopped := make(chan struct{})
	go func() { early.stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("stop never cancelled the inspection")
	}
	require.True(t, f.cancelled)
	<-waited
}

func TestEarlyInterface_SaysWhatItLeftBehindAndWhatItCouldNotRead(t *testing.T) {
	f := newInspector(&env.InterfaceTwin{
		Leftover: []env.Leftover{{Line: "container x: no answer"}}, Finish: "af down --branch 'f (interface)'", Err: errors.New("the runner exited 1"), DecisionsErr: errors.New("no log"),
	}, nil)
	early := beginInterface(f)
	close(f.release)
	got := early.result(context.Background(), f, "runner.js")
	require.EqualError(t, got.unread, "no log")

	var run report.Run
	got.apply(withRedactor(), &run, nil)
	require.False(t, run.InterfaceInspected)
	require.Len(t, run.Notes, 2)
	require.Contains(t, run.Notes[0], "af down --branch 'f (interface)'")
	require.Contains(t, run.Notes[1], "the interface was not inspected: the runner exited 1")

	e := withRedactor()
	e.Redactor.Register("hunter2-the-provider-token")
	addLeftover(e, &run, append(got.leftover, env.Leftover{Line: "volume v: 401 for hunter2-the-provider-token"}))
	require.NotContains(t, run.Cleanup.Pending[1], "hunter2")
	require.NotNil(t, cleanupFinding(run.Cleanup, report.Policy{Cleanup: report.LevelWarn}),
		"an environment left behind is one, whichever it was")
}

// Read any later, what the run itself leaves in the checkout is taken for the
// change.
func TestTheChangeIsReadBeforeTheEnvironmentComesUp(t *testing.T) {
	f := newFakeCopy("app/main.go")
	_, err := afCI(t, t.Context(), f)
	require.NoError(t, err)
	require.Equal(t, []string{"committed, after 0 steps"}, f.changeRead)
	require.True(t, f.didIt("up"))

	f = newFakeCopy("app/main.go")
	_, _, err = afTest(t, t.Context(), f, CheckOptions{})
	require.NoError(t, err)
	require.Equal(t, []string{"on disk, after 0 steps"}, f.changeRead)
}

// Without a manifest one is drafted before the change is read. A file written
// by that would make an unchanged pull request look like a change.
func TestDraftingAManifestWritesNothingIntoTheCheckout(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"shop","scripts":{"start":"next start","test":"node --test"},"dependencies":{"next":"15.0.0"}}`), 0o600))
	list := func() []string {
		var out []string
		require.NoError(t, filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error { out = append(out, p); return err }))
		return out
	}
	before := list()
	e := &Env{Clock: clock.New(), WorkDir: root}
	_, err := draftManifest(context.Background(), e, root)
	require.NoError(t, err)
	require.Equal(t, before, list())
}

// One web service that could not be opened must not hide what was found in the other,
// or that a third was left out.
func TestAnInspectionOfSeveralAppsSaysWhatItDidNotOpen(t *testing.T) {
	var run report.Run
	interfaceResult{
		err: errors.New("api: no address"),
		report: &uiinspect.Report{Verdict: "pass", NotOpened: []string{"The pages of admin were not opened: the change does not reach it."},
			Also: []*uiinspect.Report{{Service: "shop", Verdict: "blocked", Detail: "It has no page."}}},
	}.apply(withRedactor(), &run, nil)
	require.Contains(t, run.Notes, "part of the interface was not inspected: api: no address")
	require.True(t, strings.HasPrefix(run.Notes[1], "Interface: 0 screens"), run.Notes[1])
	require.Contains(t, run.Notes, "Interface of shop: It has no page.", "a note of its own")
	require.Contains(t, run.Notes, "The pages of admin were not opened: the change does not reach it.")
	require.True(t, run.InterfaceInspected)

	run = report.Run{}
	interfaceResult{err: errors.New("no")}.apply(withRedactor(), &run, nil)
	require.Equal(t, []string{"the interface was not inspected: no"}, run.Notes)
	require.False(t, run.InterfaceInspected)
}

// A page that never stops loading says nothing of how it looks with longer text. The report
// names it, and the answer stays, because longer text only gives advice.
func TestAPageStillLoadingIsNamedAndTheAnswerStays(t *testing.T) {
	rep := &uiinspect.Report{Verdict: "pass", Missing: []string{
		"Still loading after 30 seconds, so not measured: /masking with longer text.",
		"Still loading after 30 seconds, so not measured: /masking in the dark.",
		"Did not check a list on /orders.",
	}, Also: []*uiinspect.Report{{Service: "shop", Verdict: "pass", Missing: []string{"Still loading after 30 seconds, so not measured: /my_cart with larger text."}}}}
	run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "buy", Verdict: "pass"}}}
	interfaceResult{report: rep}.apply(withRedactor(), &run, nil)
	require.Empty(t, run.Unfinished)
	body := run.Markdown()
	require.Contains(t, body, "### Antifailure: Ready to merge")
	require.Contains(t, body, "- Interface: still loading after 30 seconds, so not measured: /masking with longer text, /masking in the dark.\n")
	require.Contains(t, body, "- Interface of shop: still loading after 30 seconds, so not measured: /my\\_cart with larger text.\n")
	require.NotContains(t, body, "Did not check a list")
}

// The change touches a page of the second web service alone, and nobody could look at
// it. The first one was rightly left out, and that must not read as a finished run.
func TestAPageNobodyOpenedIsNeverReadyToMerge(t *testing.T) {
	const ready = "### Antifailure: Ready to merge"
	body := func(rep *uiinspect.Report, err error, unevaluated report.Level) string {
		policy := report.Configure(nil)
		policy.Unevaluated = unevaluated
		if rep != nil {
			rep.Service, rep.NotOpened = "site", []string{"The pages of shop were not opened: " + uiinspect.NotReached + "."}
		}
		run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "buy", Verdict: "pass"}}}
		found := interfaceResult{report: rep, findings: uiinspect.Findings(rep, nil, policy), err: err}.apply(withRedactor(), &run, nil)
		run.Findings = append(run.Findings, found...)
		return run.Markdown()
	}
	// The setting that hides a check without a result cannot make the run ready either.
	for _, level := range []report.Level{report.LevelFail, report.LevelWarn, report.LevelIgnore} {
		require.Contains(t, body(&uiinspect.Report{Verdict: "pass"}, nil, level), ready, "it was looked at")
		for name, c := range map[string]struct {
			rep *uiinspect.Report
			err error
		}{
			"it has no address":      {nil, errors.New("site: site has no address, so it could not be opened")},
			"it did not answer":      {&uiinspect.Report{Verdict: "blocked", Detail: "The inspection stopped: net::ERR_CONNECTION_REFUSED"}, nil},
			"it answered with data":  {&uiinspect.Report{Verdict: "skipped", Detail: "/ answers with application/json rather than a page, so there is no interface to inspect."}, nil},
			"the time ran out":       {&uiinspect.Report{Verdict: "pass", Missing: []string{"The time ran out before 12 of 40 checks."}}, nil},
			"a check did not finish": {&uiinspect.Report{Verdict: "pass", Missing: []string{"Did not finish /pricing on phone."}}, nil},
		} {
			require.NotContains(t, body(c.rep, c.err, level), ready, "%s, %s", name, level)
		}
	}
}

func TestWhatTheBrowsersSayIsInTheNotesOnce(t *testing.T) {
	require.Equal(t, []string{"other", "no exec"}, browserNotes([]string{"no exec", "other", "old runner"}, []string{"no exec"}, []string{"old runner"}))
}
