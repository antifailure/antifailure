package env

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const watchPage = "https://app.example.test/runs?run=r-1&file=f-1"

func sentKinds(cp *fakeControlPlane) []string {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	var out []string
	for _, u := range cp.uploads {
		out = append(out, u.workflow+" "+u.kind)
	}
	return out
}

// result is a workflow of this verdict whose files have these sizes.
func (r *evidenceRun) result(t *testing.T, name, file, verdict string, at *float64, video, trace int) WorkflowResult {
	t.Helper()
	w := evidenceResult(name, writeEvidence(t, r.dir, file+".webm", video), writeEvidence(t, r.dir, file+".trace.zip", trace),
		writeEvidence(t, r.dir, file+".png", 100))
	w.Outcome.Verdict, w.Evidence.FailedAt = verdict, at
	return w
}

func TestAFailedWorkflowIsSentFirstAndLinkedAtItsSecond(t *testing.T) {
	noWaiting(t)
	cp := newFakeControlPlane(t)
	cp.watch = watchPage
	run := newEvidenceRun(t, cp.srv.URL, nil)
	at := 12.34
	run.report.Results = []WorkflowResult{run.result(t, "Good", "good", "pass", nil, 900, 9000), run.result(t, "Bad", "bad", "fail", &at, 901, 9001)}
	run.upload(t)
	require.Equal(t, []string{"Bad video", "Bad screenshot", "Good video", "Good screenshot", "Bad trace", "Good trace"}, sentKinds(cp))
	require.Equal(t, "https://app.example.test/runs?at=12.3&file=f-1&run=r-1", run.report.Results[1].Watch)
	require.Equal(t, "https://app.example.test/runs?file=f-1&run=r-1", run.report.Results[0].Watch, "no second is known, so none is named")
}

// A workflow run as two people keeps one video. The link belongs to the person
// whose video it is, and the one who failed is kept.
func TestTheLinkIsOnTheResultWhoseVideoWasStored(t *testing.T) {
	noWaiting(t)
	cp := newFakeControlPlane(t)
	cp.watch = watchPage
	run := newEvidenceRun(t, cp.srv.URL, nil)
	run.report.Results = []WorkflowResult{run.result(t, "Pay", "calm", "pass", nil, 900, 900), run.result(t, "Pay", "hurried", "fail", nil, 901, 900)}
	run.upload(t)
	require.Empty(t, run.report.Results[0].Watch)
	require.NotEmpty(t, run.report.Results[1].Watch)
	cp.mu.Lock()
	defer cp.mu.Unlock()
	require.Len(t, cp.uploads[0].body, 901)
}

func TestNoLinkWithoutAStoredFileAndTheVerdictStays(t *testing.T) {
	for name, script := range map[string][]func(http.ResponseWriter){
		"storage is off":  {refuse(http.StatusForbidden, "uploads_disabled", 0)},
		"this one failed": {refuse(http.StatusUnsupportedMediaType, "bad_type", 0)},
		"no room":         {refuse(http.StatusInsufficientStorage, "quota", 0)},
	} {
		t.Run(name, func(t *testing.T) {
			noWaiting(t)
			cp := newFakeControlPlane(t)
			cp.watch, cp.script = watchPage, script
			run := newEvidenceRun(t, cp.srv.URL, nil)
			run.report.Results = []WorkflowResult{run.result(t, "Bad", "bad", "fail", nil, 900, 900)}
			run.upload(t)
			require.Empty(t, run.report.Results[0].Watch)
			require.Equal(t, "fail", run.report.Results[0].Outcome.Verdict)
		})
	}
	t.Run("an older control plane names no page", func(t *testing.T) {
		noWaiting(t)
		cp := newFakeControlPlane(t)
		run := newEvidenceRun(t, cp.srv.URL, nil)
		run.report.Results = []WorkflowResult{run.result(t, "Bad", "bad", "fail", nil, 900, 900)}
		run.upload(t)
		require.Empty(t, run.report.Results[0].Watch)
	})
}

func TestWhenThereIsNoRoomSmallerFilesAreStillSent(t *testing.T) {
	noWaiting(t)
	cp := newFakeControlPlane(t)
	cp.watch = watchPage
	cp.script = []func(http.ResponseWriter){refuse(http.StatusInsufficientStorage, "quota", 0)}
	run := newEvidenceRun(t, cp.srv.URL, nil)
	run.report.Results = []WorkflowResult{run.result(t, "Long", "long", "fail", nil, 5000, 9000), run.result(t, "Short", "short", "fail", nil, 300, 9000)}
	notes := strings.Join(run.upload(t), "\n")
	require.Equal(t, []string{"Long video", "Short video", "Long screenshot", "Short screenshot"}, sentKinds(cp))
	require.Empty(t, run.report.Results[0].Watch)
	require.NotEmpty(t, run.report.Results[1].Watch)
	require.Contains(t, notes, "3 stayed on this machine")
	// The report knows this sentence by its first words, as one that says nothing
	// about the change. Another wording would keep the run from being ready to merge.
	require.Equal(t, 1, strings.Count("\n"+notes, "\nthe remaining recordings were not uploaded: "), notes)
}

func TestAForkSendsNothing(t *testing.T) {
	event := func(head string) map[string]string {
		p := filepath.Join(t.TempDir(), "event.json")
		require.NoError(t, os.WriteFile(p, []byte(`{"action":"labeled","number":1,"pull_request":{"number":1,"head":{"sha":"a","repo":{"full_name":"`+head+`"}},"base":{"repo":{"full_name":"acme/shop"}}},"repository":{"full_name":"acme/shop"}}`), 0o600))
		return map[string]string{"GITHUB_EVENT_NAME": "pull_request", "GITHUB_EVENT_PATH": p}
	}
	noWaiting(t)
	for head, want := range map[string]int{"stranger/shop": 0, "acme/shop": 3} {
		cp := newFakeControlPlane(t)
		cp.watch = watchPage
		run := newEvidenceRun(t, cp.srv.URL, event(head))
		notes := run.upload(t)
		require.Len(t, sentKinds(cp), want, head)
		require.Equal(t, want == 0, run.report.Results[0].Watch == "", head)
		require.Equal(t, want == 0, strings.Contains(strings.Join(notes, " "), "comes from a fork"), head)
	}
}

// Nothing is sent when the event cannot be read, and the report does not call
// the pull request a fork for it.
func TestAnEventNobodyCanReadSendsNothing(t *testing.T) {
	noWaiting(t)
	cp := newFakeControlPlane(t)
	run := newEvidenceRun(t, cp.srv.URL, map[string]string{"GITHUB_EVENT_NAME": "pull_request", "GITHUB_EVENT_PATH": ""})
	notes := run.upload(t)
	require.Empty(t, sentKinds(cp))
	require.Len(t, notes, 1)
	require.True(t, strings.HasPrefix(notes[0], "the run's recordings stayed on this machine"), notes[0])
	require.NotContains(t, notes[0], "comes from a fork")
}

func TestAPageThatIsNotOneGivesNoLink(t *testing.T) {
	for _, page := range []string{"", "/runs?run=1", "javascript:alert(1)", "http://app.example.test/runs", "https://a:b@app.example.test/runs",
		"https://app.example.test/runs) [x](https://evil.test", "https://app.example.test/<img>"} {
		require.Empty(t, watchLink(page, nil), page)
	}
	zero := 0.0
	require.Equal(t, "http://localhost:3100/runs?at=0.0&run=1", watchLink("http://localhost:3100/runs?run=1#x", &zero))
}
