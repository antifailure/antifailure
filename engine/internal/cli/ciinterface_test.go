package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
		require.Contains(t, got.notes[0], "could not have an environment of its own", name)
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
		Leftover: []string{"container x: no answer"}, Finish: "af down --branch 'f (interface)'", Err: errors.New("the runner exited 1"), DecisionsErr: errors.New("no log"),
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
	addLeftover(e, &run, append(got.leftover, "volume v: 401 for hunter2-the-provider-token"))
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

func TestWhatTheBrowsersSayIsInTheNotesOnce(t *testing.T) {
	require.Equal(t, []string{"other", "no exec"}, browserNotes([]string{"no exec", "other", "old runner"}, []string{"no exec"}, []string{"old runner"}))
}
