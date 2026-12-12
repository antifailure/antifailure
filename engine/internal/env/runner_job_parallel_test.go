package env

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The contract fixture the runner reads too: engine/internal/env/testdata/
// runner_job_parallel.golden.json, two independent workflows that share a
// persona, one dependent workflow, and a concurrency of two. The runner's
// contract test loads the same file and asserts it keeps both fields, so a
// rename on either side fails a test on that side.
//
// Compared as JSON rather than as bytes, so the fixture can be indented for a
// reviewer and the order of keys is not part of the contract.
func TestRunnerJobParallelGoldenMatchesTheWireDocument(t *testing.T) {
	t.Parallel()
	job := runnerJob{
		BaseURL:   "http://127.0.0.1:46000",
		Artifacts: "/work/artifacts",
		WorkDir:   "/work",
		Workflows: []workflowDoc{
			{Name: "sign up", Description: "A new visitor signs up.", Persona: "visitor",
				Expect: []string{"Welcome"}, Independent: true},
			{Name: "browse catalog", Description: "A visitor browses the catalog.", Persona: "visitor",
				Expect: []string{"Catalog"}, Independent: true},
			{Name: "checkout", Description: "A signed in customer checks out.", Persona: "customer",
				Expect: []string{"Order placed"}},
		},
		Personas: []personaDoc{
			{Name: "visitor", Email: "visitor@example.test", Login: "none"},
			{Name: "customer", Email: "customer@example.test", Login: "none"},
		},
		Attempts:    2,
		Concurrency: 2,
		Headless:    true,
	}
	got, err := json.Marshal(documentFor(job, ""))
	require.NoError(t, err)

	golden, err := os.ReadFile(filepath.Join("testdata", "runner_job_parallel.golden.json"))
	require.NoError(t, err, "the golden fixture has to be readable beside its test")
	require.JSONEq(t, string(golden), string(got))
}

// The manifest's independent flag reaches the workflow document, and a workflow
// that does not set it sends nothing, so an absent key keeps meaning dependent.
func TestWorkflowDocsCarryIndependentFromTheManifest(t *testing.T) {
	t.Parallel()
	o := &Orchestrator{opts: Options{Manifest: &schema.Manifest{
		Workflows: []schema.Workflow{
			{Name: "sign up", Independent: true},
			{Name: "checkout"},
		},
	}}}
	docs := o.workflowDocs(nil)
	require.Len(t, docs, 2)
	require.True(t, docs[0].Independent, "sign up is marked independent in the manifest")
	require.False(t, docs[1].Independent, "checkout is not marked, so it runs in order")

	raw, err := json.Marshal(docs[1])
	require.NoError(t, err)
	require.NotContains(t, string(raw), "independent",
		"a dependent workflow omits the key rather than sending false")
}
