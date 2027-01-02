package env

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/testutil/workflowmodel"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// These send the engine's own JSON to the real runner. A test written against a
// TypeScript object could not see the fault: the type says expect is a list, and
// only the JSON of a nil slice made it null.

func openingServer(t *testing.T) *httptest.Server {
	t.Helper()
	pages := map[string]struct {
		status int
		text   string
	}{
		"/fine":    {200, "<h1>Orders</h1><p>Ada Lovelace</p>"},
		"/login":   {200, "<form><button>Sign in</button></form>"},
		"/crashed": {500, "<h1>This page could not load</h1>"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := pages[r.URL.Path]
		if !ok {
			p.status = 404
		}
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(p.status)
		_, _ = w.Write([]byte("<html><body>" + p.text + "</body></html>"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func openingJob(t *testing.T, o *Orchestrator, base string) jobDocument {
	t.Helper()
	return jobDocument{
		BaseURL: base, Artifacts: filepath.Join(t.TempDir(), "artifacts"),
		Workflows: o.workflowDocs(nil),
		Personas:  []personaDoc{{Name: "visitor", Email: "visitor@example.test", Login: "none"}},
		WorkDir:   o.opts.Root, Attempts: 1, Headless: true,
	}
}

func byWorkflow(t *testing.T, out []byte) map[string]WorkflowResult {
	t.Helper()
	var rep TestReport
	require.NoError(t, json.Unmarshal(out, &rep), string(out))
	got := map[string]WorkflowResult{}
	for _, r := range rep.Results {
		got[r.Workflow] = r
	}
	return got
}

func TestAWorkflowWithNoExpectIsSentAsAnEmptyList(t *testing.T) {
	o := orchestratorFor(t, t.TempDir(), &schema.Manifest{Name: "app", Workflows: []schema.Workflow{
		{Name: "bare", Description: "Open the page."},
		{Name: "said", Description: "Open the page.", Expect: []string{"Orders"}, Budget: &schema.Budget{Steps: 7}},
	}})
	body, err := json.Marshal(jobDocument{Workflows: o.workflowDocs(nil)})
	require.NoError(t, err)
	require.Contains(t, string(body), `"expect":[]`)
	require.NotContains(t, string(body), `"expect":null`)
	require.Contains(t, string(body), `"expect":["Orders"]`)
	require.Contains(t, string(body), `"maxSteps":7`, "the rest of the document is unchanged")
}

func noExpectManifest() *schema.Manifest {
	return &schema.Manifest{Name: "app", Workflows: []schema.Workflow{
		{Name: "crashed", Description: "Open the page.", StartPath: "/crashed"},
		{Name: "fine", Description: "Open the page.", StartPath: "/fine"},
	}}
}

func requireNormalAnswers(t *testing.T, got map[string]WorkflowResult) {
	t.Helper()
	require.Len(t, got, 2)
	crashed := got["crashed"].Outcome
	require.Equal(t, "fail", crashed.Verdict, crashed.Detail)
	require.Contains(t, crashed.Detail, "HTTP 500")
	steps := strings.Join(crashed.Reproduction, "\n")
	require.Contains(t, steps, "/crashed", "the steps say what was opened")
	require.Contains(t, steps, "Got: ")

	// Nothing says what a pass is, so it is not one.
	require.NotEqual(t, "pass", got["fine"].Outcome.Verdict, got["fine"].Outcome.Detail)
	require.NotContains(t, got["fine"].Outcome.Detail, "Cannot read properties")
}

func TestAWorkflowWithNoExpectGetsANormalAnswerFromTheRealRunner(t *testing.T) {
	runner := requireRunner(t)
	workflowmodel.Use(t)
	o := orchestratorFor(t, t.TempDir(), noExpectManifest())
	out, err := o.invokeRunner(context.Background(), runner, openingJob(t, o, openingServer(t).URL))
	require.NoError(t, err)
	requireNormalAnswers(t, byWorkflow(t, out))
}

func TestOpeningTheStartPageLeavesTheFormAlone(t *testing.T) {
	runner := requireRunner(t)
	workflowmodel.Use(t)
	o := orchestratorFor(t, t.TempDir(), &schema.Manifest{Name: "app", Workflows: []schema.Workflow{
		{Name: "home", Description: "Open the start page.", StartPath: "/login"},
	}})
	out, err := o.invokeRunner(t.Context(), runner, openingJob(t, o, openingServer(t).URL))
	require.NoError(t, err)
	r := byWorkflow(t, out)["home"]
	require.Equal(t, "unverified", r.Outcome.Verdict)
	require.Contains(t, r.Visited, "/login")
	require.NotContains(t, strings.Join(r.Steps, "\n"), "Press ")
}
