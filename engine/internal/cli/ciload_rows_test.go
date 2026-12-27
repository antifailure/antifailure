package cli

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// One test per row of the table in outcomeFromLoad. Each row ends the load
// without a complete result, and each must leave run.Load set with a cause, so
// the verdict blocks instead of passing on an absent section.

// timeInPast is a deadline that has already passed, so a context made with it
// is done before anything starts.
func timeInPast() time.Time { return time.Now().Add(-time.Second) }

func quietEnv(buf *bytes.Buffer) *Env {
	return &Env{Out: NewOutput(buf, buf)}
}

// Row a: the load function panics. startLoad turns it into an incomplete
// report, and applying it leaves a load section that names the panic.
func TestLoadRowA_PanicLeavesAnIncompleteLoad(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	var run report.Run
	applyConcurrentLoad(quietEnv(&buf), &run, startLoad(func() loadOutcome { panic("boom") })())
	require.NotNil(t, run.Load)
	require.Contains(t, run.Load.Unavailable, "the load run panicked: boom")
	require.Contains(t, run.Notes, "the load run did not complete: the load run panicked: boom")
}

// Row b: o.Load returns an error. The partial figures it returned are kept, and
// the cause is the error.
func TestLoadRowB_ErrorKeepsThePartialFiguresAndTheCause(t *testing.T) {
	t.Parallel()
	partial := &load.Result{Sent: 12, Rate: 2}
	out := outcomeFromLoad(context.Background(), partial, nil, errors.New("the target refused"), 0, 0)
	require.NotNil(t, out.report)
	require.Equal(t, 12, out.report.Sent)
	require.Equal(t, "the target refused", out.report.Unavailable)
	require.Equal(t, "the target refused", out.warn)
}

// Row c: the context is cancelled or its deadline passes before the load ends.
// The load may return no error with what it had; the run is still incomplete.
func TestLoadRowC_CancelledContextIsIncompleteEvenWithoutAnError(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := outcomeFromLoad(ctx, &load.Result{Sent: 3, Rate: 1}, nil, nil, 0, 0)
	require.NotNil(t, out.report)
	require.Equal(t, context.Canceled.Error(), out.report.Unavailable)
	require.Contains(t, out.notes, "the load run did not complete: context canceled")
}

// Row c, the other half: a deadline that passes is the same as a cancel.
func TestLoadRowC_ExpiredDeadlineIsIncomplete(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithDeadline(context.Background(), timeInPast())
	defer cancel()
	out := outcomeFromLoad(ctx, &load.Result{Sent: 3, Rate: 1}, nil, nil, 0, 0)
	require.NotNil(t, out.report)
	require.Equal(t, context.DeadlineExceeded.Error(), out.report.Unavailable)
}

// Row d: the load returns no result and no error. It is incomplete with the
// fixed text, rather than a nil report.
func TestLoadRowD_NilResultIsIncompleteWithTheFixedText(t *testing.T) {
	t.Parallel()
	out := outcomeFromLoad(context.Background(), nil, nil, nil, 0, 0)
	require.NotNil(t, out.report)
	require.Equal(t, noResultCause, out.report.Unavailable)
}

// Row d, applied: an outcome that arrives with no report at all is filled in
// from its warning, or from the fixed text when it has none. The run never
// ends with a nil load section.
func TestLoadRowD_AnOutcomeWithoutAReportIsFilledInWhenApplied(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer

	var bare report.Run
	applyLoad(quietEnv(&buf), &bare, loadOutcome{})
	require.NotNil(t, bare.Load)
	require.Equal(t, noResultCause, bare.Load.Unavailable)

	var warned report.Run
	applyLoad(quietEnv(&buf), &warned, loadOutcome{warn: "the generator stopped"})
	require.NotNil(t, warned.Load)
	require.Equal(t, "the generator stopped", warned.Load.Unavailable)

	var concurrent report.Run
	applyConcurrentLoad(quietEnv(&buf), &concurrent, loadOutcome{})
	require.NotNil(t, concurrent.Load)
	require.True(t, concurrent.Load.DuringAgents)
	require.Equal(t, noResultCause, concurrent.Load.Unavailable)
}

// Row e: nothing joins the load before the report is written, because the
// agents return early or panic. The join in the deferred call still applies the
// outcome, and a second join applies nothing.
func TestLoadRowE_AStartedLoadIsJoinedOnAnEarlyExit(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := quietEnv(&buf)
	var run report.Run

	func() {
		var pending pendingLoad
		defer pending.join(e, &run)
		pending.start(func() loadOutcome {
			return loadOutcome{notes: []string{"a note from the load"}, report: &report.Load{Sent: 4}}
		})
		// The agents return here, before any explicit join.
	}()
	require.NotNil(t, run.Load, "the deferred join must apply the load on an early return")
	require.Equal(t, 4, run.Load.Sent)
	require.True(t, run.Load.DuringAgents)
	require.Equal(t, []string{"a note from the load", duringAgentsNote}, run.Notes)
}

// Row e, panic: the agents panic while the load is running. The panic still
// unwinds through the deferred join, which applies the load, and the panic
// goes on to the caller.
func TestLoadRowE_AStartedLoadIsJoinedOnAPanic(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := quietEnv(&buf)
	var run report.Run

	require.PanicsWithValue(t, "the agents panicked", func() {
		var pending pendingLoad
		defer pending.join(e, &run)
		pending.start(func() loadOutcome { return loadOutcome{report: &report.Load{Sent: 9}} })
		panic("the agents panicked")
	})
	require.NotNil(t, run.Load)
	require.Equal(t, 9, run.Load.Sent)

	// Joining again is a no-op: the outcome was applied once.
	pending := pendingLoad{}
	pending.join(e, &run)
	require.Equal(t, 9, run.Load.Sent)
}

// Row f: load was never started. The zero value joins nothing, so the run's
// load section stays nil: load was not asked for.
func TestLoadRowF_NoLoadStartedLeavesTheSectionNil(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	var run report.Run
	var pending pendingLoad
	pending.join(quietEnv(&buf), &run)
	require.Nil(t, run.Load)
	require.Empty(t, run.Notes)
	require.Empty(t, buf.String())
}

// Row g, the sanity check on the other side: a load that completes with a
// result and no error keeps its figures and gets no cause.
func TestLoadRowG_CompletedLoadKeepsItsFigures(t *testing.T) {
	t.Parallel()
	out := outcomeFromLoad(context.Background(), &load.Result{Sent: 40, Rate: 2}, nil, nil, 0, 0)
	require.NotNil(t, out.report)
	require.Equal(t, 40, out.report.Sent)
	require.Empty(t, out.report.Unavailable)
}

// The invariants are not asked while load is being sent, and they are asked
// again as soon as it has finished, which can be long before it is joined.
func TestPendingLoad_SaysWhetherLoadIsBeingSentRightNow(t *testing.T) {
	t.Parallel()
	var pending pendingLoad
	require.False(t, pending.sending.Load())
	finish := make(chan struct{})
	pending.start(func() loadOutcome { <-finish; return loadOutcome{} })
	require.True(t, pending.sending.Load())
	close(finish)
	require.Eventually(t, func() bool { return !pending.sending.Load() }, 5*time.Second, time.Millisecond)
	pending.wait()
}
