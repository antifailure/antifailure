package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/oracle"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// oracleOutputs is the same for af oracle, which writes no JSON file.
func oracleOutputs(t *testing.T, res oracle.Result, secrets ...string) map[string]string {
	t.Helper()
	return reportOutputs(t, secrets, func(e *Env, comment, asJSON string) {
		writeOracleReport(e, &res, comment)
		require.NoError(t, os.WriteFile(asJSON, []byte("af oracle writes no JSON file"), 0o600))
	})
}

func TestASecretInAnyTextOfAComparisonIsNotWritten(t *testing.T) {
	var res oracle.Result
	texts, inMarkdown, inJSON := noTextShows(t, &res,
		[]string{
			".BaselineRef", ".CandidateRef", ".BaselineEnv", ".CandidateEnv",
			".Findings[].Kind", ".Findings[].SeverityName", ".Findings[].Phase",
		},
		func() map[string]string { return oracleOutputs(t, res) },
		func() (string, []byte, error) {
			body, err := json.Marshal(res)
			return res.Markdown() + res.Text(), body, err
		})
	require.Greater(t, texts, 20)
	require.Greater(t, inMarkdown, 10)
	require.Greater(t, inJSON, 20)
}

// The place the fault was found in af oracle: a value that differs, and a note.
func TestAComparedValuesSecretIsNotWritten(t *testing.T) {
	for _, s := range fakeSecrets() {
		for place, res := range map[string]oracle.Result{
			"value": {Findings: []oracle.Finding{{
				Kind: oracle.KindBodyValue, Severity: oracle.Major, SeverityName: "major", Where: "GET /config",
				Baseline: "the server refused", Candidate: "the server refused " + s.value,
			}}},
			"note": {Notes: []string{"the database was not compared: the server refused " + s.value}},
		} {
			for output, text := range oracleOutputs(t, res) {
				if s.shows(text) {
					t.Errorf("%s in the %s text is in the %s", s.name, place, output)
				}
				if output != "report JSON" && !strings.Contains(text, "the server refused") {
					t.Errorf("the rest of the %s text is missing from the %s", place, output)
				}
			}
		}
	}
}

func TestAPlainPasswordDoesNotChangeWhatAComparisonIsFoundBy(t *testing.T) {
	const app, kind = "orders-store", string(oracle.KindStatusClass)
	res := oracle.Result{
		BaselineRef: "0f1e2d3c4b5a69788796a5b4c3d2e1f001234567", CandidateRef: "1f1e2d3c4b5a69788796a5b4c3d2e1f001234567",
		BaselineEnv: app + "-main-9c1a2b", CandidateEnv: app + "-fix-0d4e5f",
		Findings: []oracle.Finding{{Kind: oracle.KindStatusClass, SeverityName: "critical", Phase: oracle.PhaseTraffic,
			Where: "GET /", Candidate: "wrong password " + app}},
	}
	var got oracle.Result
	require.NoError(t, json.Unmarshal([]byte(oracleOutputs(t, res, app, kind)["terminal, json"]), &got))
	require.Equal(t, "wrong password "+redact.Marker, got.Findings[0].Candidate)
	got.Findings[0].Candidate = res.Findings[0].Candidate
	require.Equal(t, res.Findings, got.Findings)
	require.Equal(t, []string{res.BaselineRef, res.CandidateRef, res.BaselineEnv, res.CandidateEnv},
		[]string{got.BaselineRef, got.CandidateRef, got.BaselineEnv, got.CandidateEnv})
}

// A person's own data is what af oracle is for, so it is printed as it was.
func TestAComparisonWithNoSecretIsNotChanged(t *testing.T) {
	res := oracle.Result{
		BaselineRef: "0f1e2d3c4b5a69788796a5b4c3d2e1f001234567", BaselineHow: "the merge base with origin/main",
		Golden: "af_golden_01JAB3CD4EF5GH6JK7MN8PQ9RS",
		Probes: []oracle.ProbeResult{{Method: "GET", Path: "/users/7?tab=password", Findings: 1}},
		Findings: []oracle.Finding{{Kind: oracle.KindBodyValue, Severity: oracle.Major, SeverityName: "major",
			Where: "GET /users/7", Path: "$.email", Baseline: `"ada@example.com"`, Candidate: `"grace@example.com"`}},
		Notes: []string{"events were not compared"},
	}
	got := oracleOutputs(t, res)
	require.Equal(t, res.Comment(), got["comment"])
	require.Equal(t, res.Markdown(), got["job summary"])
	require.Equal(t, "\n"+res.Text(), got["terminal, text"])
}
