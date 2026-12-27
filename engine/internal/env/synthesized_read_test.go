package env

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// fakeLog stands in for the egress log. It records every limit it was asked
// for, and with a limit it answers the way the real read does: the newest
// entries only. A read with -1 gets the whole log.
type fakeLog struct {
	decisions []local.Decision
	err       error
	limits    []int
}

func (f *fakeLog) read(_ context.Context, limit int) ([]local.Decision, error) {
	f.limits = append(f.limits, limit)
	if f.err != nil {
		return nil, f.err
	}
	if limit < 0 || limit >= len(f.decisions) {
		return f.decisions, nil
	}
	return f.decisions[len(f.decisions)-limit:], nil
}

func orchestratorWithLog(m *schema.Manifest, log *fakeLog) *Orchestrator {
	return &Orchestrator{
		opts:          Options{Manifest: m, Redactor: redact.New()},
		readDecisions: log.read,
	}
}

const (
	winFrom = "2026-09-01T09:00:00Z"
	winTo   = "2026-09-01T09:01:00Z"
	inWin   = "2026-09-01T09:00:30Z"
	after   = "2026-09-01T09:05:00Z"
)

// ordinary builds n decisions the application made for ordinary requests,
// all at the given time.
func ordinary(n int, at string) []local.Decision {
	out := make([]local.Decision, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, decision("example.com", at, false))
	}
	return out
}

func passingReport(names ...string) *TestReport {
	r := &TestReport{}
	for _, name := range names {
		r.Results = append(r.Results, result(name, "pass", winFrom, winTo))
		r.Passed++
	}
	return r
}

// The headline case of the fix. A synthesized response early in a workflow's
// window, followed by thousands of ordinary requests from load time: the old
// tail of 2000 would never see it. The whole log is read, so the workflow is
// downgraded, and the read was asked for everything.
func TestMarkSynthesized_AnEarlyInventedResponseSurvivesThousandsOfLaterOnes(t *testing.T) {
	t.Parallel()
	log := &fakeLog{}
	log.decisions = append(log.decisions, decision("api.stripe.com", inWin, true))
	log.decisions = append(log.decisions, ordinary(5000, after)...)
	o := orchestratorWithLog(&schema.Manifest{Egress: &schema.Egress{}}, log)

	report := passingReport("charge")
	o.markSynthesized(context.Background(), report, false)

	require.Equal(t, []int{-1}, log.limits, "the complete stream is read, not a tail")
	require.Equal(t, "unverified", report.Results[0].Outcome.Verdict)
	require.Equal(t, "synthesized-response", report.Results[0].Outcome.Cause)
	require.Equal(t, 0, report.Passed)
	require.Equal(t, 1, report.Unverified)
}

// The other half: a workflow whose window holds no invented response keeps its
// pass, however much traffic from load time sits in the log after it.
func TestMarkSynthesized_AWindowWithNoInventedResponseKeepsItsPass(t *testing.T) {
	t.Parallel()
	log := &fakeLog{decisions: ordinary(5000, after)}
	log.decisions = append(log.decisions, decision("api.stripe.com", after, true))
	o := orchestratorWithLog(&schema.Manifest{Egress: &schema.Egress{}}, log)

	report := passingReport("browse")
	o.markSynthesized(context.Background(), report, false)

	require.Equal(t, "pass", report.Results[0].Outcome.Verdict)
	require.Equal(t, 1, report.Passed)
	// The invented response is outside every window, so it is a stray note and
	// nothing else: the pass is not touched by it.
	require.Len(t, report.Notes, 1)
	require.Contains(t, report.Notes[0], "outside any workflow's run")
}

// A failing workflow is never downgraded. A defect the application showed with
// an invented answer is still a defect.
func TestMarkSynthesized_FailingWorkflowsAreNeverDowngraded(t *testing.T) {
	t.Parallel()
	log := &fakeLog{decisions: []local.Decision{decision("api.stripe.com", inWin, true)}}
	o := orchestratorWithLog(&schema.Manifest{Egress: &schema.Egress{}}, log)

	report := &TestReport{Failed: 1}
	report.Results = append(report.Results, result("refund", "fail", winFrom, winTo))
	o.markSynthesized(context.Background(), report, false)

	require.Equal(t, "fail", report.Results[0].Outcome.Verdict)
	require.Equal(t, 1, report.Failed)
	require.Equal(t, 0, report.Unverified)
}

// A read that fails with egress declared cannot show that nothing was invented,
// so every pass becomes unverified with the unchecked cause, and the run says
// why.
func TestMarkSynthesized_AReadErrorWithEgressDeclaredFailsClosed(t *testing.T) {
	t.Parallel()
	log := &fakeLog{err: errors.New("the docker daemon went away")}
	o := orchestratorWithLog(&schema.Manifest{Egress: &schema.Egress{}}, log)

	report := passingReport("one", "two")
	report.Results = append(report.Results, result("broken", "blocked", winFrom, winTo))
	o.markSynthesized(context.Background(), report, false)

	for _, r := range report.Results[:2] {
		require.Equal(t, "unverified", r.Outcome.Verdict)
		require.Equal(t, "synthesized-response-unchecked", r.Outcome.Cause)
		require.Contains(t, r.Outcome.Detail, "could not be read")
		require.Nil(t, r.Outcome.Reproduction)
	}
	require.Equal(t, "blocked", report.Results[2].Outcome.Verdict, "a non-pass is left alone")
	require.Equal(t, 0, report.Passed)
	require.Equal(t, 2, report.Unverified)
	require.Len(t, report.Notes, 1)
	require.Contains(t, report.Notes[0], "the docker daemon went away")
}

// No sidecar and no egress declared: there was never outbound traffic to
// attribute, and the read's absence error is the expected answer. Nothing
// changes.
func TestMarkSynthesized_AbsentSidecarWithNoEgressChangesNothing(t *testing.T) {
	t.Parallel()
	log := &fakeLog{err: errors.New("egress sidecar is absent, so its decisions cannot be verified")}
	o := orchestratorWithLog(&schema.Manifest{}, log)

	report := passingReport("plain")
	o.markSynthesized(context.Background(), report, false)

	require.Equal(t, "pass", report.Results[0].Outcome.Verdict)
	require.Equal(t, 1, report.Passed)
	require.Empty(t, report.Notes)
}

// The same absent sidecar with egress declared is not an empty log. The run
// cannot show what the environment reached, so the passes are unverified.
func TestMarkSynthesized_AbsentSidecarWithEgressDeclaredFailsClosed(t *testing.T) {
	t.Parallel()
	log := &fakeLog{err: errors.New("egress sidecar is absent, so its decisions cannot be verified")}
	o := orchestratorWithLog(&schema.Manifest{Egress: &schema.Egress{}}, log)

	report := passingReport("plain")
	o.markSynthesized(context.Background(), report, false)

	require.Equal(t, "unverified", report.Results[0].Outcome.Verdict)
	require.Equal(t, "synthesized-response-unchecked", report.Results[0].Outcome.Cause)
}

// Any other read failure with no egress declared also fails closed. Only the
// sidecar-absent case is the one that changes nothing.
func TestMarkSynthesized_AnotherReadErrorWithNoEgressStillFailsClosed(t *testing.T) {
	t.Parallel()
	log := &fakeLog{err: errors.New("permission denied on the socket")}
	o := orchestratorWithLog(&schema.Manifest{}, log)

	report := passingReport("plain")
	o.markSynthesized(context.Background(), report, false)

	require.Equal(t, "unverified", report.Results[0].Outcome.Verdict)
}

// A read that returns nothing at all while the sidecar exists is a log nobody
// could read, not an empty one. The proxy never returns nil for a log it read,
// so nil here means the read did not happen.
func TestMarkSynthesized_ANilLogWithEgressDeclaredFailsClosed(t *testing.T) {
	t.Parallel()
	log := &fakeLog{decisions: nil}
	o := orchestratorWithLog(&schema.Manifest{Egress: &schema.Egress{}}, log)

	report := passingReport("plain")
	o.markSynthesized(context.Background(), report, false)

	require.Equal(t, "unverified", report.Results[0].Outcome.Verdict)
	require.Contains(t, report.Notes[0], "the gateway returned no log of its decisions")
}

// An empty log that was read is a real answer: the application made no outbound
// call, so nothing was invented and the pass stands.
func TestMarkSynthesized_AnEmptyReadLogKeepsThePass(t *testing.T) {
	t.Parallel()
	log := &fakeLog{decisions: []local.Decision{}}
	o := orchestratorWithLog(&schema.Manifest{Egress: &schema.Egress{}}, log)

	report := passingReport("quiet")
	o.markSynthesized(context.Background(), report, false)

	require.Equal(t, "pass", report.Results[0].Outcome.Verdict)
	require.Empty(t, report.Notes)
}

// Load ran during the agents: the report says so, because an invented response
// in a window may have come from the load. The note is added even when the log
// reads cleanly.
func TestMarkSynthesized_LoadOverlapAddsTheNote(t *testing.T) {
	t.Parallel()
	log := &fakeLog{decisions: ordinary(3, after)}
	o := orchestratorWithLog(&schema.Manifest{Egress: &schema.Egress{}}, log)

	report := passingReport("plain")
	o.markSynthesized(context.Background(), report, true)

	require.Equal(t, "pass", report.Results[0].Outcome.Verdict)
	require.Equal(t, []string{loadOverlapNote}, report.Notes)
	require.Contains(t, loadOverlapNote, "errs toward unverified")
}

// Without the overlap flag, no note about load is added.
func TestMarkSynthesized_NoOverlapNoNote(t *testing.T) {
	t.Parallel()
	log := &fakeLog{decisions: ordinary(3, after)}
	o := orchestratorWithLog(&schema.Manifest{Egress: &schema.Egress{}}, log)

	report := passingReport("plain")
	o.markSynthesized(context.Background(), report, false)
	for _, n := range report.Notes {
		require.False(t, strings.Contains(n, "load ran at the same time"), fmt.Sprint(n))
	}
}
