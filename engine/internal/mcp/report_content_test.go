package mcp

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/explore"
)

const (
	mcpSentinelDOM  = "SENTINEL_DOM_7f3a"
	mcpSentinelBody = "SENTINEL_BODY_7f3a"
)

// mcpExploration builds one explore.Exploration whose evidence carries the
// planted sentinels, so any MCP result that leaks them fails this test.
func mcpExploration() explore.Exploration {
	return explore.Exploration{
		Name:      "settings goal",
		Goal:      "reach the settings page",
		Seed:      "seed-7f3a",
		Persona:   "viewer",
		StartPath: "/settings",
		Viewport:  explore.Viewport{Name: "phone", Width: 390, Height: 844},
		Reached:   true,
		Visited:   []string{"/settings", "/settings/billing"},
		Findings: []explore.Finding{
			{Kind: explore.KindNoEffect, URL: "/settings", Control: "Save", Step: 1, Confidence: "high", Detail: "nothing changed"},
		},
		Evidence: explore.EvidenceRecord{
			Trace:     "/tmp/trace-7f3a.zip",
			Console:   []string{"console: page loaded at 1s"},
			DOM:       []string{mcpSentinelDOM},
			Responses: []string{mcpSentinelBody},
		},
		Requests:   []explore.Request{{Method: "GET", Path: "/settings"}},
		DurationMs: 420,
	}
}

// TestMCPResult_NoPageContent proves that the MCP exploration result never
// leaks page content: describeExploration and explorationEvidence must not
// serialize the JSON keys "dom" or "responses" or the planted sentinels,
// while the in-memory report really does carry them (the control).
func TestMCPResult_NoPageContent(t *testing.T) {
	t.Parallel()

	x := mcpExploration()
	// Control: the sentinels must be present in memory, or this test would
	// pass vacuously for the wrong reason.
	require.Contains(t, x.Evidence.DOM, mcpSentinelDOM, "DOM must carry the sentinel in memory")
	require.Contains(t, x.Evidence.Responses, mcpSentinelBody, "Responses must carry the sentinel in memory")

	rep := &explore.Report{Explorations: []explore.Exploration{x}}

	for _, tc := range []struct {
		name    string
		marshal func(t *testing.T) []byte
	}{
		{
			name: "describe exploration",
			marshal: func(t *testing.T) []byte {
				b, err := json.Marshal(describeExploration(rep, nil))
				require.NoError(t, err)
				return b
			},
		},
		{
			name: "exploration evidence",
			marshal: func(t *testing.T) []byte {
				b, err := json.Marshal(explorationEvidence(rep))
				require.NoError(t, err)
				return b
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := string(tc.marshal(t))
			require.NotEmpty(t, out, "form %s must produce output", tc.name)
			require.NotContains(t, out, `"dom"`, "the dom key must never be serialized")
			require.NotContains(t, out, `"responses"`, "the responses key must never be serialized")
			require.NotContains(t, out, mcpSentinelDOM, "the DOM sentinel must never be serialized")
			require.NotContains(t, out, mcpSentinelBody, "the body sentinel must never be serialized")
		})
	}
}
