package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/report"
)

const (
	sentinelDOM  = "SENTINEL_DOM_7f3a"
	sentinelBody = "SENTINEL_BODY_7f3a"
)

// fullExploration builds one explore.Exploration whose evidence carries the
// planted sentinels, so any serialized form that leaks them fails this test.
func fullExploration() explore.Exploration {
	x := explore.Exploration{
		Name:      "settings goal",
		Goal:      "reach the settings page",
		Seed:      "seed-7f3a",
		Persona:   "viewer",
		StartPath: "/settings",
		Viewport:  explore.Viewport{Name: "phone", Width: 390, Height: 844},
		Focus:     "the save button",
		Steps:     []string{"/settings", "/settings/billing"},
		Journey:   []explore.Move{{Kind: "goto", URL: "/settings"}},
		Findings: []explore.Finding{
			{
				Kind:       explore.KindNoEffect,
				URL:        "/settings",
				Control:    "Save",
				Step:       1,
				Confidence: "high",
				Detail:     "nothing changed",
				Fix:        "remove the control",
				MeasuredMs: 0,
			},
		},
		Visited: []string{"/settings", "/settings/billing"},
		Missing: []string{"/admin"},
		Evidence: explore.EvidenceRecord{
			Video:      "video.zip",
			Trace:      "/tmp/trace-7f3a.zip",
			Screenshot: "screenshot.png",
			Console:    []string{"console: page loaded at 1s"},
			Failed:     []string{"failed: 404 on /favicon.ico"},
			DOM:        []string{sentinelDOM},
			Responses:  []string{sentinelBody},
		},
		Observations: []explore.Observation{
			{Route: "/objects/{id}", Method: "GET", Status: 200, VictimContentPresent: false, SetupConfirmed: true},
		},
		Requests:   []explore.Request{{Method: "GET", Path: "/settings"}},
		DurationMs: 420,
	}
	// Outcome is an anonymous struct field, so set its fields one at a time.
	x.Outcome.Verdict = report.VerdictPass
	x.Outcome.Cause = "no failure"
	x.Outcome.Detail = "reached the settings page"
	x.Outcome.Reproduction = []string{"/settings"}
	x.Reached = true
	return x
}

func fullRun(x explore.Exploration) report.Run {
	return report.Run{
		Environment: "preview-7f3a",
		URL:         "https://preview-7f3a.antifailure.dev",
		Branch:      "branch-7f3a",
		Commit:      "commit-7f3a",
		Golden:      "golden-7f3a",
		Declared:    1,
		Workflows: []report.Workflow{
			{Name: "checkout", Verdict: report.VerdictPass, Visited: []string{"/settings"}},
		},
		Checks: []report.Check{
			{Name: "lint", Verdict: report.VerdictPass},
		},
		Exploration: &report.Exploration{
			Declared: []string{"settings goal"},
			Results:  []explore.Exploration{x},
		},
		AccessProbe: &report.Exploration{
			Results: []explore.Exploration{x},
		},
		Findings: []report.Finding{
			{Rule: "rule-7f3a", Level: report.LevelWarn, Title: "a warning"},
		},
		Duration: "42s",
	}
}

// reportFormPaths gives writeReport fresh temp paths for the report file, the
// JSON file and the job summary, and points e.Getenv at the summary path. Each
// call gets its own directory, so parallel subtests share nothing.
func reportFormPaths(t *testing.T, e *Env) (reportPath, jsonPath, summaryPath string) {
	t.Helper()
	dir := t.TempDir()
	reportPath = filepath.Join(dir, "report.md")
	jsonPath = filepath.Join(dir, "report.json")
	summaryPath = filepath.Join(dir, "step-summary.md")
	e.Getenv = func(key string) string {
		if key == "GITHUB_STEP_SUMMARY" {
			return summaryPath
		}
		return ""
	}
	return reportPath, jsonPath, summaryPath
}

// TestReportContent_NoPageContentInAnyForm proves that page content never
// leaves the process: no serialized form of a fully populated report.Run may
// contain the JSON keys "dom" or "responses" or the planted sentinel strings,
// while the in-memory struct really does carry them (the control) and the safe
// fields (the trace path, a console line) do survive serialization.
func TestReportContent_NoPageContentInAnyForm(t *testing.T) {
	t.Parallel()

	x := fullExploration()
	// Control: the sentinels must be present in memory, or this test would
	// pass vacuously for the wrong reason.
	require.Contains(t, x.Evidence.DOM, sentinelDOM, "DOM must carry the sentinel in memory")
	require.Contains(t, x.Evidence.Responses, sentinelBody, "Responses must carry the sentinel in memory")
	require.NotEmpty(t, x.Evidence.Trace)
	require.NotEmpty(t, x.Evidence.Console)

	run := fullRun(x)
	exploreJSON := ExploreJSON{
		Headline:     "headline-7f3a",
		Explorations: []explore.Exploration{x},
		Findings:     x.Findings,
		Blocked:      0,
	}

	for _, tc := range []struct {
		name string
		// runForm serializes one form into bytes. The env writes to buf in JSON
		// mode for the forms that go through e.Out.JSON.
		runForm func(t *testing.T, e *Env, buf *bytes.Buffer) []byte
		// wantSafe asserts the trace path and a console line survive.
		// Coverage does not carry evidence, so it is false there.
		wantSafe bool
	}{
		{
			name: "json marshal run",
			runForm: func(t *testing.T, e *Env, buf *bytes.Buffer) []byte {
				b, err := json.Marshal(run)
				require.NoError(t, err)
				return b
			},
			wantSafe: true,
		},
		{
			name: "json indent run",
			runForm: func(t *testing.T, e *Env, buf *bytes.Buffer) []byte {
				b, err := json.MarshalIndent(run, "", "  ")
				require.NoError(t, err)
				return b
			},
			wantSafe: true,
		},
		{
			name: "cli stdout json run",
			runForm: func(t *testing.T, e *Env, buf *bytes.Buffer) []byte {
				require.NoError(t, e.Out.JSON(run))
				return buf.Bytes()
			},
			wantSafe: true,
		},
		{
			name: "explore command json",
			runForm: func(t *testing.T, e *Env, buf *bytes.Buffer) []byte {
				require.NoError(t, e.Out.JSON(exploreJSON))
				return buf.Bytes()
			},
			wantSafe: true,
		},
		{
			name: "coverage store report",
			runForm: func(t *testing.T, e *Env, buf *bytes.Buffer) []byte {
				visits := coverageVisits(nil, &run, nil)
				inv := coverage.Inventory{
					Routes: []coverage.Route{
						{Kind: "page", Method: "GET", Pattern: "/settings", Source: "manifest:web", Framework: "manifest"},
					},
				}
				rep := coverage.Compute(inv, visits, coverage.Options{})
				b, err := json.MarshalIndent(rep, "", "  ")
				require.NoError(t, err)
				return b
			},
			wantSafe: false,
		},
		{
			name: "json round trip exploration",
			runForm: func(t *testing.T, e *Env, buf *bytes.Buffer) []byte {
				raw, err := json.Marshal(x)
				require.NoError(t, err)
				var copy explore.Exploration
				require.NoError(t, json.Unmarshal(raw, &copy))
				require.Empty(t, copy.Evidence.DOM, "DOM must not survive a round trip")
				require.Empty(t, copy.Evidence.Responses, "Responses must not survive a round trip")
				b, err := json.Marshal(copy)
				require.NoError(t, err)
				return b
			},
			wantSafe: true,
		},
		{
			name: "report markdown file",
			runForm: func(t *testing.T, e *Env, buf *bytes.Buffer) []byte {
				reportPath, jsonPath, _ := reportFormPaths(t, e)
				writeReport(e, run, reportPath, jsonPath)
				b, err := os.ReadFile(reportPath)
				require.NoError(t, err)
				return b
			},
			wantSafe: false,
		},
		{
			name: "report json file",
			runForm: func(t *testing.T, e *Env, buf *bytes.Buffer) []byte {
				reportPath, jsonPath, _ := reportFormPaths(t, e)
				writeReport(e, run, reportPath, jsonPath)
				b, err := os.ReadFile(jsonPath)
				require.NoError(t, err)
				return b
			},
			wantSafe: true,
		},
		{
			name: "github step summary file",
			runForm: func(t *testing.T, e *Env, buf *bytes.Buffer) []byte {
				reportPath, jsonPath, summaryPath := reportFormPaths(t, e)
				writeReport(e, run, reportPath, jsonPath)
				b, err := os.ReadFile(summaryPath)
				require.NoError(t, err)
				return b
			},
			wantSafe: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			e := &Env{Out: NewOutput(&buf, &buf), Getenv: func(string) string { return "" }}
			e.Out.Format = FormatJSON
			out := string(tc.runForm(t, e, &buf))
			require.NotEmpty(t, out, "form %s must produce output", tc.name)
			require.NotContains(t, out, `"dom"`, "the dom key must never be serialized")
			require.NotContains(t, out, `"responses"`, "the responses key must never be serialized")
			require.NotContains(t, out, sentinelDOM, "the DOM sentinel must never be serialized")
			require.NotContains(t, out, sentinelBody, "the body sentinel must never be serialized")
			if tc.wantSafe {
				require.Contains(t, out, x.Evidence.Trace, "the trace path must survive serialization")
				require.Contains(t, out, x.Evidence.Console[0], "a console line must survive serialization")
			}
		})
	}
}
