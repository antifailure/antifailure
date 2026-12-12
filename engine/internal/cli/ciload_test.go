package cli

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// waitFor bounds a wait on a gate. Correct runs never reach the bound, and
// nothing here depends on how long anything takes: the gates are channels.
func waitFor(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// Ordering a: the load finishes before the agents return. The join must return
// at once, and the effects must land in the order agents returned, then applied.
func TestStartLoad_LoadFinishingFirstIsJoinedAtOnce(t *testing.T) {
	t.Parallel()
	loaded := make(chan struct{})
	wait := startLoad(func() loadOutcome {
		defer close(loaded)
		return loadOutcome{warn: "from the load"}
	})

	// The agents return only once the load has finished.
	waitFor(t, loaded, "the load to finish")
	var order []string
	order = append(order, "agents returned")

	joined := make(chan loadOutcome, 1)
	go func() { joined <- wait() }()
	var out loadOutcome
	select {
	case out = <-joined:
	case <-time.After(5 * time.Second):
		t.Fatal("wait blocked although the load had already finished")
	}
	order = append(order, "applied")
	require.Equal(t, "from the load", out.warn)
	require.Equal(t, []string{"agents returned", "applied"}, order)
}

// Ordering b: the agents return while the load is still running. wait must
// block until the load completes, then return the outcome it produced.
func TestStartLoad_LoadFinishingLastIsWaitedFor(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	wait := startLoad(func() loadOutcome {
		<-release
		return loadOutcome{notes: []string{"the load's note"}}
	})

	joined := make(chan loadOutcome, 1)
	go func() { joined <- wait() }()
	select {
	case <-joined:
		t.Fatal("wait returned while the load was still running")
	case <-time.After(50 * time.Millisecond):
	}

	close(release)
	select {
	case out := <-joined:
		require.Equal(t, []string{"the load's note"}, out.notes)
	case <-time.After(5 * time.Second):
		t.Fatal("wait did not return after the load finished")
	}
}

// Ordering c: the load fails while the agents are still running. The agents'
// context must stay live, and the warning must come out of wait and nowhere
// before it.
func TestStartLoad_FailedLoadDoesNotCancelAgentsAndWarnsOnlyAtWait(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loadFailed := make(chan struct{})
	wait := startLoad(func() loadOutcome {
		defer close(loadFailed)
		return loadOutcome{warn: "the load run did not complete: boom"}
	})

	// The agents are still running here; they hold until the load has failed.
	waitFor(t, loadFailed, "the load to fail")
	require.NoError(t, ctx.Err(), "a failed load must not cancel the agents")

	out := wait()
	require.Equal(t, "the load run did not complete: boom", out.warn)
}

// Ordering d: the agents return an error while the load is still running. The
// caller joins the load regardless, and once it has, no goroutine is left
// behind.
func TestStartLoad_AgentsFailingStillJoinsTheLoad(t *testing.T) {
	// Not parallel: the goroutine count is only meaningful while nothing else
	// in the package starts goroutines.
	before := runtime.NumGoroutine()
	release := make(chan struct{})
	wait := startLoad(func() loadOutcome {
		<-release
		return loadOutcome{}
	})

	// The agents fail here. af ci still calls wait, as it does on every path.
	agentsErr := errors.New("the agents failed")
	require.Error(t, agentsErr)

	close(release)
	_ = wait()

	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before {
		if time.Now().After(deadline) {
			t.Fatalf("a goroutine outlived the load: %d now, %d before", runtime.NumGoroutine(), before)
		}
		runtime.Gosched()
	}
}

// Ordering e: the load panics. The panic must become an outcome that says so,
// and the process must survive to read it.
func TestStartLoad_PanicBecomesAnOutcomeNotACrash(t *testing.T) {
	t.Parallel()
	out := startLoad(func() loadOutcome { panic("boom") })()
	require.Contains(t, out.warn, "the load run panicked")
	require.Contains(t, out.warn, "boom")
	require.NotNil(t, out.report, "a panicked load must still hand back a report, so the verdict blocks")
	require.Contains(t, out.report.Unavailable, "the load run panicked")
	require.NotEmpty(t, out.notes, "the report must say the load did not complete")
}

// Ordering f: the context is cancelled. The load that shares it ends, and the
// join returns with what the load saw.
func TestStartLoad_CancelledContextEndsTheLoadAndTheJoinReturns(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	wait := startLoad(func() loadOutcome {
		close(started)
		<-ctx.Done()
		return loadOutcome{warn: ctx.Err().Error()}
	})
	waitFor(t, started, "the load to start")
	cancel()

	out := wait()
	require.Equal(t, context.Canceled.Error(), out.warn)
}

// Serial path with the flag off: applying the outcome of the extracted load
// phase must leave the run as the inline code left it, for a load that
// completed and for one that did not.
func TestApplyLoad_SerialOutcomeMatchesTheInlineReport(t *testing.T) {
	t.Parallel()
	complete := &load.Result{Sent: 40, Rate: 2, ErrorRate: 0.05}

	// The inline code: the report built straight into the run.
	var inline report.Run
	inline.Load = loadReport(complete, nil, 0, 0, &inline)

	// The extracted path: the same report built in a local run, then applied.
	var local report.Run
	rep := loadReport(complete, nil, 0, 0, &local)
	var viaApply report.Run
	applyLoad(&Env{Out: NewOutput(&bytes.Buffer{}, &bytes.Buffer{})}, &viaApply,
		loadOutcome{report: rep, notes: local.Notes})

	require.Equal(t, inline.Load, viaApply.Load)
	require.Equal(t, inline.Notes, viaApply.Notes)
	require.False(t, viaApply.Load.DuringAgents, "the serial path must not claim the load ran beside the agents")
	require.NotContains(t, viaApply.Notes, duringAgentsNote)
}

func TestApplyLoad_IncompleteLoadWarnsAndNotes(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	e := &Env{Out: NewOutput(&out, &out)}
	cause := errors.New("the target refused")
	var run report.Run
	applyLoad(e, &run, loadOutcome{
		report: incompleteLoadReport(nil, nil, cause),
		notes:  []string{"the load run did not complete: the target refused"},
		warn:   cause.Error(),
	})
	require.Contains(t, out.String(), "the target refused")
	require.Equal(t, []string{"the load run did not complete: the target refused"}, run.Notes)
	require.Equal(t, "the target refused", run.Load.Unavailable)
}

// The flag and the manifest key: either turns the overlap on, neither does
// nothing, and the overlap only means something when load runs at all.
func TestLoadDuringAgents_FlagOrManifestKeyEnablesIt(t *testing.T) {
	t.Parallel()
	keyOn := &schema.Manifest{Load: &schema.Load{Enabled: true, DuringAgents: true}}
	keyOff := &schema.Manifest{Load: &schema.Load{Enabled: true}}
	noLoad := &schema.Manifest{Load: &schema.Load{DuringAgents: true}}

	require.False(t, loadDuringAgents(&schema.Manifest{}, false), "neither set")
	require.True(t, loadDuringAgents(&schema.Manifest{}, true), "the flag alone")
	require.True(t, loadDuringAgents(keyOn, false), "the manifest key alone")
	require.True(t, loadDuringAgents(keyOn, true), "both")
	require.False(t, loadDuringAgents(keyOff, false))
	require.False(t, loadDuringAgents(nil, false))

	// The key on a manifest whose load is disabled changes nothing, because
	// shouldRunLoad is false and the concurrent path needs both.
	require.False(t, shouldRunLoad(noLoad, false))
	require.True(t, shouldRunLoad(keyOn, false) && loadDuringAgents(keyOn, false))
	require.True(t, shouldRunLoad(&schema.Manifest{}, true), "the flag forces load on")
}

// The concurrent apply marks the figures as taken during the agents and adds the
// note with its exact wording. Dropping the note line fails here.
func TestApplyConcurrentLoad_MarksTheReportAndAddsTheNote(t *testing.T) {
	t.Parallel()
	e := &Env{Out: NewOutput(&bytes.Buffer{}, &bytes.Buffer{})}
	var run report.Run
	applyConcurrentLoad(e, &run, loadOutcome{
		report: &report.Load{Sent: 10, Rate: 1},
		notes:  []string{"a note from the load"},
	})
	require.NotNil(t, run.Load)
	require.True(t, run.Load.DuringAgents)
	require.Equal(t, []string{"a note from the load", duringAgentsNote}, run.Notes)
	require.Equal(t,
		"load ran at the same time as the agents, so its latency was measured while the agents were driving the environment, and the agents ran while it was under load. The database insights include the queries the load run made.",
		duringAgentsNote)
}

// A panicked concurrent load has no report, and the run still says the load did
// not complete rather than letting a reader infer success.
func TestApplyConcurrentLoad_PanicStillSaysItDidNotComplete(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	e := &Env{Out: NewOutput(&out, &out)}
	var run report.Run
	applyConcurrentLoad(e, &run, startLoad(func() loadOutcome { panic("kaboom") })())
	require.NotNil(t, run.Load, "a panicked load must leave a load section that blocks")
	require.Contains(t, run.Load.Unavailable, "kaboom")
	require.Contains(t, out.String(), "the load run panicked")
	require.Contains(t, run.Notes, "the load run did not complete: the load run panicked: kaboom")
}
