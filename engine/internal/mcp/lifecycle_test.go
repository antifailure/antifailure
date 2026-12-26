package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/state"
)

// harness is a server with a controllable experiment behind one tool.
//
// The experiment is a fake, and that is the point: what is under test here is
// the run machinery, which has to behave identically whatever the experiment
// does. Driving it with a real rehearsal would need Docker and a golden and
// would prove less, because a real one cannot be made to block on command.
type harness struct {
	server  *Server
	engine  *Engine
	store   *Store
	release chan struct{}
	started chan struct{}
	logs    *bytes.Buffer
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessAt(t, filepath.Join(t.TempDir(), state.DirName))
}

// newHarnessAt is newHarness over a named state directory, so that a second
// server can be opened over the same one: that is what two af mcp processes
// on one checkout are.
func newHarnessAt(t *testing.T, dir string) *harness {
	t.Helper()
	db, err := state.Open(context.Background(), dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	c := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	h := &harness{
		store:   NewStore(db, c),
		release: make(chan struct{}),
		started: make(chan struct{}, 1),
		logs:    &bytes.Buffer{},
	}
	project := &Project{ID: "test-project", Root: t.TempDir(), Gate: report.Policy{}}
	h.engine = NewEngine(context.Background(), project, h.store, h.logs)

	h.server = NewServer(project.ID, h.store, h.logs)
	h.server.Register(newGetRunTool(project, h.store))
	h.server.Register(newCancelRunTool(project, h.store))
	h.server.Register(&Tool{
		Name: "fake_rehearsal",
		// Declared exactly as a real submitting tool is, project_id required
		// and all, so that what this harness exercises is the shape the server
		// actually serves rather than a laxer one.
		Input: &Schema{
			Type:     "object",
			Required: []string{"project_id"},
			Properties: map[string]*Schema{
				"project_id":      projectIDSchema(),
				"idempotency_key": idempotencyKeySchema(),
			},
		},
		Handler: func(_ context.Context, call *Call, args map[string]any) (any, *Fault) {
			if fault := project.checkAssertion(args); fault != nil {
				return nil, fault
			}
			return h.engine.Submit(call, "fake_rehearsal", args,
				func(ctx context.Context, runID string) (string, *ResultBody, *Fault) {
					h.started <- struct{}{}
					<-h.release
					if h.engine.Cancelled(ctx, runID) {
						return "", nil, faultf(FaultRunNotCancellable, "stopped on request")
					}
					return report.VerdictPass, &ResultBody{
						Summary: "the fake experiment finished",
						// More evidence than one page holds, so the paging is
						// exercised through the protocol rather than only in
						// the unit tests.
						Evidence: manyRefs(45),
					}, nil
				})
		},
	})
	t.Cleanup(func() {
		select {
		case <-h.release:
		default:
			close(h.release)
		}
		h.engine.Wait()
	})
	return h
}

func manyRefs(n int) []Evidence {
	out := make([]Evidence, 0, n)
	for i := range n {
		out = append(out, Evidence{URI: "af://x", Kind: "synthetic", Note: string(rune('a' + i%26))})
	}
	return out
}

// call drives one tool call and returns the structured result.
func (h *harness) call(t *testing.T, name string, args map[string]any) map[string]any {
	t.Helper()
	// project_id is required on every tool, so the harness supplies it unless
	// a test is deliberately testing its absence.
	if _, set := args["project_id"]; !set {
		args["project_id"] = "test-project"
	}
	body, err := json.Marshal(map[string]any{"name": name, "arguments": args})
	require.NoError(t, err)
	frames := initFrame + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":` + string(body) + "}\n"

	out := &bytes.Buffer{}
	require.NoError(t, h.server.Serve(context.Background(), bytes.NewBufferString(frames), out))

	var last map[string]any
	dec := json.NewDecoder(out)
	for dec.More() {
		var m map[string]any
		require.NoError(t, dec.Decode(&m))
		last = m
	}
	require.NotNil(t, last)
	result, ok := last["result"].(map[string]any)
	require.True(t, ok, "no result in %v", last)
	sc, ok := result["structuredContent"].(map[string]any)
	require.True(t, ok, "no structured content in %v", result)
	return sc
}

func TestLifecycle_SubmitPollFinish(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	ack := h.call(t, "fake_rehearsal", map[string]any{})
	runID, _ := ack["run_id"].(string)
	require.NotEmpty(t, runID)
	require.Equal(t, "rehearsal_submitted", ack["kind"])
	require.Equal(t, float64(pollAfterMs), ack["poll_after_ms"])

	<-h.started

	// While it runs the verdict must read INCONCLUSIVE, not blank. A caller
	// comparing against PASS by inequality has to get the right answer at
	// every moment, including before there is an answer.
	mid := h.call(t, "get_rehearsal_run", map[string]any{"run_id": runID})
	require.Equal(t, string(StatusRunning), mid["status"])
	require.Equal(t, string(VerdictInconclusive), mid["verdict"])
	require.Contains(t, mid["summary"], "not yet known")

	close(h.release)
	h.engine.Wait()

	done := h.call(t, "get_rehearsal_run", map[string]any{"run_id": runID})
	require.Equal(t, string(StatusFinished), done["status"])
	require.Equal(t, string(VerdictPass), done["verdict"])
	require.Equal(t, report.VerdictPass, done["native_verdict"])

	// The evidence is paged, and the page says how much there is.
	ev := done["evidence"].(map[string]any)
	require.Equal(t, float64(45), ev["total"])
	require.Equal(t, float64(maxEvidencePerPage), ev["shown"])
	require.True(t, ev["truncated"].(bool))
	cursor, _ := ev["next_cursor"].(string)
	require.NotEmpty(t, cursor)

	next := h.call(t, "get_rehearsal_run",
		map[string]any{"run_id": runID, "evidence_cursor": cursor})
	nextEv := next["evidence"].(map[string]any)
	require.Equal(t, float64(45), nextEv["total"], "the total does not change as pages advance")
	require.NotEqual(t, cursor, nextEv["next_cursor"])
}

func TestLifecycle_CancelStopsTheRunAndReportsInconclusive(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	ack := h.call(t, "fake_rehearsal", map[string]any{})
	runID := ack["run_id"].(string)
	<-h.started

	got := h.call(t, "cancel_rehearsal_run", map[string]any{"run_id": runID})
	require.Equal(t, "cancellation_requested", got["kind"])

	close(h.release)
	h.engine.Wait()

	done := h.call(t, "get_rehearsal_run", map[string]any{"run_id": runID})
	require.Equal(t, string(VerdictInconclusive), done["verdict"],
		"an experiment that did not finish says nothing about the change")
	require.Contains(t, []any{string(StatusCancelled), string(StatusFailed)}, done["status"])

	// Cancelling a run that already stopped is a mistake worth reporting.
	again := h.call(t, "cancel_rehearsal_run", map[string]any{"run_id": runID})
	require.Equal(t, string(FaultRunNotCancellable), again["code"])
}

func TestLifecycle_IdempotencyThroughTheProtocol(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	first := h.call(t, "fake_rehearsal", map[string]any{"idempotency_key": "k"})
	<-h.started

	second := h.call(t, "fake_rehearsal", map[string]any{"idempotency_key": "k"})
	require.Equal(t, first["run_id"], second["run_id"])
	require.Equal(t, true, second["existing_run"])

	close(h.release)
	h.engine.Wait()
}

func TestLifecycle_AFailedRunCarriesItsCodeAndNotItsCause(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx := context.Background()

	run, _, fault := h.store.Submit(ctx, "tester", "test-project", "fake_rehearsal", "", nil)
	require.Nil(t, fault)
	require.NoError(t, h.store.Fail(ctx, run.ID, &Fault{
		Code:    FaultSafetyUnavailable,
		Detail:  "The sandbox could not be established.",
		wrapped: errSecretHostDetail,
	}))

	got := h.call(t, "get_rehearsal_run", map[string]any{"run_id": run.ID})
	require.Equal(t, string(VerdictInconclusive), got["verdict"])
	errDoc := got["error"].(map[string]any)
	require.Equal(t, string(FaultSafetyUnavailable), errDoc["code"])

	// The wrapped cause names the host and must not reach the caller. It is
	// written to the server log instead, where an operator will see it.
	body, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(body), "/var/secret/host/path")
}

// errSecretHostDetail stands in for an engine error that names the machine.
var errSecretHostDetail = &Fault{Code: FaultInternal, Detail: "/var/secret/host/path"}

func TestLifecycle_ProjectIDIsRequiredOnEveryTool(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	// The failure this guards against is an agent with several of these
	// servers configured, one per repository, routing a call to the wrong one.
	// Optional would answer it against the wrong checkout and hand back a
	// confident verdict about code nobody asked about.
	for _, tool := range []string{"get_rehearsal_run", "cancel_rehearsal_run", "fake_rehearsal"} {
		// Built by hand rather than through h.call, because that helper fills
		// project_id in when it is missing and this test needs it genuinely
		// absent.
		args := map[string]any{}
		if tool != "fake_rehearsal" {
			args["run_id"] = "run_00000000000000000000000000000000"
		}

		body, err := json.Marshal(map[string]any{"name": tool, "arguments": args})
		require.NoError(t, err)
		frames := initFrame + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":` + string(body) + "}\n"
		out := &bytes.Buffer{}
		require.NoError(t, h.server.Serve(context.Background(), bytes.NewBufferString(frames), out))

		var last map[string]any
		dec := json.NewDecoder(out)
		for dec.More() {
			var m map[string]any
			require.NoError(t, dec.Decode(&m))
			last = m
		}
		sc := last["result"].(map[string]any)["structuredContent"].(map[string]any)
		require.Equal(t, string(FaultInvalidArgument), sc["code"],
			"%s must refuse a call that does not name the project", tool)
		require.Equal(t, "project_id", sc["field"], "tool %s", tool)
	}
}

func TestLifecycle_TheServerNamesItselfSoTheValueCanBeLearned(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// Requiring a field an agent has no way to learn would just be a wall.
	// The identity appears in the handshake instructions and on every tool
	// description, because a client rendering a tool picker may never show
	// the instructions block.
	out := &bytes.Buffer{}
	require.NoError(t, h.server.Serve(context.Background(),
		bytes.NewBufferString(initFrame+"\n"+
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`+"\n"), out))

	dec := json.NewDecoder(out)
	var init, list map[string]any
	require.NoError(t, dec.Decode(&init))
	require.NoError(t, dec.Decode(&list))

	instructions := init["result"].(map[string]any)["instructions"].(string)
	require.Contains(t, instructions, "test-project")

	for _, raw := range list["result"].(map[string]any)["tools"].([]any) {
		tool := raw.(map[string]any)
		require.Contains(t, tool["description"], "test-project",
			"tool %v must name the project it serves", tool["name"])
	}
}

func TestProject_CheckAssertionRefusesAnAbsentProjectDirectly(t *testing.T) {
	t.Parallel()
	// The schema's Required list refuses an absent project_id before a
	// handler ever runs, so this branch is a backstop rather than the primary
	// control. It is tested directly because the server path cannot reach it,
	// and it is kept because the failure it guards against is a tool author
	// declaring the property and forgetting to require it, which would lose
	// the protection silently.
	p := &Project{ID: "test-project"}

	fault := p.checkAssertion(map[string]any{})
	require.NotNil(t, fault, "an absent project_id must be refused")
	require.Equal(t, FaultInvalidArgument, fault.Code)
	require.Equal(t, "project_id", fault.Field)
	require.Contains(t, fault.Detail, "test-project", "the refusal names the value to use")

	fault = p.checkAssertion(map[string]any{"project_id": "some-other-repo"})
	require.NotNil(t, fault)
	require.Equal(t, FaultProjectMismatch, fault.Code)

	require.Nil(t, p.checkAssertion(map[string]any{"project_id": "test-project"}))
}

func TestLifecycle_ARunBeingStoppedSaysSoWhileItTearsDown(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	ack := h.call(t, "fake_rehearsal", map[string]any{})
	runID := ack["run_id"].(string)
	<-h.started

	before := h.call(t, "get_rehearsal_run", map[string]any{"run_id": runID})
	_, present := before["cancel_requested"]
	require.False(t, present, "a run nobody asked to stop does not mention stopping")
	require.NotContains(t, before["summary"], "stop was requested")

	h.call(t, "cancel_rehearsal_run", map[string]any{"run_id": runID})

	// The experiment has not yet noticed the flag, which is the minutes long
	// window a real teardown spends. A caller polling now has to be able to
	// tell that its cancel arrived, or it cancels again in a loop.
	mid := h.call(t, "get_rehearsal_run", map[string]any{"run_id": runID})
	require.Equal(t, string(StatusRunning), mid["status"])
	require.Equal(t, true, mid["cancel_requested"])
	require.Equal(t, string(VerdictInconclusive), mid["verdict"])
	require.Contains(t, mid["summary"], "A stop was requested")
	require.Contains(t, mid["summary"], "keep polling rather than cancelling again")

	close(h.release)
	h.engine.Wait()

	done := h.call(t, "get_rehearsal_run", map[string]any{"run_id": runID})
	require.Equal(t, string(StatusCancelled), done["status"])
	require.NotContains(t, done["summary"], "stop was requested",
		"a settled run reads as what it settled as")
}

func TestLifecycle_TheCancelReasonGoesToTheServerLogOnlyAndBounded(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	ack := h.call(t, "fake_rehearsal", map[string]any{})
	runID := ack["run_id"].(string)
	<-h.started

	// A reason a caller wrote: a forged second log line, a credential pasted
	// by mistake and enough padding to run past the log bound.
	reason := "the branch moved on\naf mcp: forged line " + theToken + " " +
		strings.Repeat("padding ", 40)
	require.Less(t, len(reason), 500, "within the schema, so the handler runs")

	got := h.call(t, "cancel_rehearsal_run",
		map[string]any{"run_id": runID, "reason": reason})
	require.Equal(t, "cancellation_requested", got["kind"])
	mid := h.call(t, "get_rehearsal_run", map[string]any{"run_id": runID})

	close(h.release)
	h.engine.Wait()
	done := h.call(t, "get_rehearsal_run", map[string]any{"run_id": runID})

	// Never returned: a result is read by a model, and the reason is the
	// operator's.
	for _, result := range []map[string]any{got, mid, done} {
		raw, err := json.Marshal(result)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "the branch moved on")
	}

	var lines []string
	for _, line := range strings.Split(h.logs.String(), "\n") {
		if strings.Contains(line, "stop requested") {
			lines = append(lines, line)
		}
	}
	require.Len(t, lines, 1, "logged once, on one line: %q", h.logs.String())
	line := lines[0]
	require.True(t, strings.HasPrefix(line, "af mcp: "+runID+": stop requested: the branch moved on"), line)
	require.Contains(t, line, "forged line", "the newline is flattened into the same line")
	require.NotContains(t, line, theToken, "a pasted credential is scrubbed")
	require.True(t, strings.HasSuffix(line, "[truncated]"), "the clip is marked: %q", line)
	require.Less(t, len(line), 300)
	require.NotContains(t, h.logs.String(), "\naf mcp: forged line")
}

// The reason is scrubbed in exactly the one-line form it is written in.
func TestLifecycle_TheCancelReasonIsScrubbedAfterItIsMadeOneLine(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	ack := h.call(t, "fake_rehearsal", map[string]any{})
	runID := ack["run_id"].(string)
	<-h.started

	split := theToken[:13] + "\ufffd" + theToken[13:]
	h.call(t, "cancel_rehearsal_run",
		map[string]any{"run_id": runID, "reason": "pasted by mistake: " + split})
	close(h.release)
	h.engine.Wait()

	logs := h.logs.String()
	require.Contains(t, logs, "stop requested: pasted by mistake:", logs)
	require.NotContains(t, logs, theToken, "the credential is scrubbed from the line as written")
	require.NotContains(t, logs, theToken[:13], logs)
}

// A run can finish before it notices the stop and keep its verdict, so the
// acknowledgement does not promise a status the run may never reach.
func TestLifecycle_TheCancelAcknowledgementSaysARunCanFinishFirst(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	ack := h.call(t, "fake_rehearsal", map[string]any{})
	runID := ack["run_id"].(string)
	<-h.started
	got := h.call(t, "cancel_rehearsal_run", map[string]any{"run_id": runID})
	close(h.release)
	h.engine.Wait()

	note, _ := got["note"].(string)
	require.Contains(t, note, "no longer queued or running")
	require.Contains(t, note, "finished or failed if it got there first")
	require.NotContains(t, note, "until the status is cancelled")
}

func TestLifecycle_ACancelWithNoReasonLogsNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	ack := h.call(t, "fake_rehearsal", map[string]any{})
	runID := ack["run_id"].(string)
	<-h.started
	h.call(t, "cancel_rehearsal_run", map[string]any{"run_id": runID})
	close(h.release)
	h.engine.Wait()
	require.NotContains(t, h.logs.String(), "stop requested")
}

func TestView_AQueuedRunWithAStopRequestedSaysSo(t *testing.T) {
	t.Parallel()
	got, fault := view(Run{
		ID: "run_0123456789abcdef0123456789abcdef", Tool: "fake_rehearsal",
		Status: StatusQueued, Phase: phaseAccepted, CancelRequested: true,
	}, "")
	require.Nil(t, fault)
	require.True(t, got.CancelRequested)
	require.Contains(t, got.Summary, "A stop was requested")
	require.Contains(t, got.Summary, "was accepted")
	require.Equal(t, VerdictInconclusive, got.Verdict)
}

func TestView_ARunBeingStoppedThatReportedNoPhaseSaysSoPlainly(t *testing.T) {
	t.Parallel()
	got, fault := view(Run{
		ID: "run_0123456789abcdef0123456789abcdef", Tool: "fake_rehearsal",
		Status: StatusRunning, CancelRequested: true,
	}, "")
	require.Nil(t, fault)
	require.Contains(t, got.Summary, "A stop was requested")
	require.Contains(t, got.Summary, "it has not reported a phase yet")
	require.NotContains(t, got.Summary, "was in an unreported phase")
}
