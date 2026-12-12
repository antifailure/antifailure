package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// TestCoverageDraftYAMLInjection covers item 2: a route pattern and a note that
// carry a YAML list item and a newline cannot add a workflow to the drafts. The
// drafts file parses to exactly the drafted workflows.
func TestCoverageDraftYAMLInjection(t *testing.T) {
	routes := []coverage.RouteStatus{{
		Route: coverage.Route{
			Kind:    coverage.KindPage,
			Method:  "GET",
			Pattern: "/x\n  workflows:\n  - name: evil",
			Source:  "app/x/page.tsx",
		},
		Status: coverage.StatusUntouched,
	}}
	result := coverage.DraftWorkflows(routes, nil, nil, "", 0)
	require.NotEmpty(t, result.Drafts)
	result.Notes = append(result.Notes, "a note\n  workflows:\n  - name: evil-note")

	content, err := renderDrafts(result, "/p/.antifailure/coverage-drafts.yaml\n- name: evil-path")
	require.NoError(t, err)

	var got []schema.Workflow
	require.NoError(t, yaml.Unmarshal(content, &got), "the drafts file must parse:\n%s", content)
	require.Len(t, got, len(result.Drafts))
	for i, w := range got {
		require.Equal(t, result.Drafts[i].Workflow.Name, w.Name)
		require.Equal(t, result.Drafts[i].Workflow.StartPath, w.StartPath, "the pattern must round-trip as one value")
		require.False(t, strings.HasPrefix(w.Name, "evil"), "a workflow was injected: %q", w.Name)
	}
	// The file must decode to a list of one mapping per draft, and no mapping may
	// carry a key the workflow does not have. An injected "workflows:" key or list
	// item would show up here as an extra key or an extra entry.
	var raw []map[string]any
	require.NoError(t, yaml.Unmarshal(content, &raw))
	require.Len(t, raw, len(result.Drafts))
	for _, m := range raw {
		_, injected := m["workflows"]
		require.False(t, injected, "an injected workflows key reached the drafts")
	}
	require.NotContains(t, string(content), "\n- name: evil-path")
	require.NotContains(t, string(content), "\n- name: evil-note")
}

// TestCoverageVisitsStoreOnlyPathAndParamNames covers item 3: an observed address
// with a host, a minted segment, a query value and a fragment is stored as its
// path and query parameter names, and nothing else reaches coverage.json.
func TestCoverageVisitsStoreOnlyPathAndParamNames(t *testing.T) {
	visits := observedVisits("workflow:x", []string{
		"https://evil.example/a/9f8e7d6c5b4a39281706f5e4d3c2b1a0?token=SECRET#frag",
	}, nil)
	require.Len(t, visits, 1)
	require.Equal(t, "/a/:token?token=", visits[0].Path)

	root := t.TempDir()
	require.NoError(t, saveCoverage(root, storedCoverage{Visits: visits}))
	data, err := os.ReadFile(filepath.Join(root, coverageDir, coverageFileName))
	require.NoError(t, err)
	for _, bad := range []string{"SECRET", "evil.example", "frag", "9f8e7d6c5b4a39281706f5e4d3c2b1a0"} {
		require.NotContains(t, string(data), bad)
	}
	require.Contains(t, string(data), "/a/:token?token=")
}
