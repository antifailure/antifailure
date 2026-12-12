package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// variablesFixture is a Supabase application with a handful of names in each
// class the Variables table explains, fifteen vendor credentials that are left
// unset (so the table has to collapse them), and three names whose purpose
// nothing says (so they are counted in a sentence, not rows).
func variablesFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	example := "NEXT_PUBLIC_SUPABASE_URL=\nSUPABASE_SECRET_KEY=\nSTRIPE_SECRET_KEY=\n" +
		"TOKEN_SEAL_KEY=\nADMIN_EMAIL=\nRESEND_API_KEY=\n"
	for i := 1; i <= 15; i++ {
		example += fmt.Sprintf("AZURE_TOKEN_%02d=\n", i)
	}
	for i := 1; i <= 3; i++ {
		example += fmt.Sprintf("EXTRA_SETTING_%d=\n", i)
	}
	for name, content := range map[string]string{
		"package.json": `{"name":"shop","scripts":{"start":"next start"},
			"dependencies":{"next":"15.0.0","stripe":"17.0.0","@supabase/supabase-js":"2.0.0"}}`,
		"pnpm-lock.yaml":       "lockfileVersion: '9.0'\n",
		"supabase/config.toml": "project_id = \"shop\"\n",
		"app/page.tsx":         "export default function Page() { return null }",
		"lib/seal.ts":          "export const seal = process.env.TOKEN_SEAL_KEY;\n",
		".env.example":         example,
	} {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
	return dir
}

// variableRows returns the rows of the Variables table whose WHAT column says
// the given words, matched on the row's leading NAME field.
func variableRows(stdout, what string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(stdout, "\n") {
		trimmed := strings.TrimSpace(line)
		name, rest, ok := strings.Cut(trimmed, " ")
		// A row starts with a variable name. The sentence after the table also
		// says "left unset", and it starts with a count, not a name.
		if !ok || !isVariableName(name) || !strings.Contains(rest, what) {
			continue
		}
		out[name] = trimmed
	}
	return out
}

// isVariableName reports whether a word could be an environment variable name.
func isVariableName(word string) bool {
	if word == "" || word[0] < 'A' || word[0] > 'Z' {
		return false
	}
	return strings.ToUpper(word) == word
}

// The summary names each variable with what the draft did and why, in plain
// words, and collapses the unset rows past twelve to a count.
func TestInitVariables_TheSummaryExplainsEachDecisionAndCollapsesTheUnsetRows(t *testing.T) {
	got := runCLI(t, variablesFixture(t), nil, "init", "--non-interactive")
	require.Equal(t, 0, got.code, got.stderr)

	require.Contains(t, got.stdout, "Variables")
	for name, what := range map[string]string{
		"NEXT_PUBLIC_SUPABASE_URL": "supplied by the environment",
		"TOKEN_SEAL_KEY":           "random secret, made for you",
		"STRIPE_SECRET_KEY":        "test mode key",
		"ADMIN_EMAIL":              "set by af init",
	} {
		require.Contains(t, variableRows(got.stdout, what), name,
			"the Variables row for %s does not say %q", name, what)
	}

	unsetRows := variableRows(got.stdout, "left unset")
	require.Len(t, unsetRows, 12, "the table shows the first twelve unset rows and no more")
	require.Contains(t, unsetRows, "AZURE_TOKEN_12", "the first twelve unset names in order are shown")
	require.NotContains(t, unsetRows, "AZURE_TOKEN_13", "the thirteenth unset name is counted, not shown")
	require.Equal(t, 1, strings.Count(got.stdout, "and 4 more"),
		"the rows left out are counted once, with the way to see them")
	// The note wraps to the terminal width, so the sentence is compared with its
	// whitespace collapsed.
	flat := strings.Join(strings.Fields(got.stdout), " ")
	require.Equal(t, 1, strings.Count(flat, "3 other variables the code reads were left unset because nothing says what they are."),
		"the names nothing explains are counted once, after the table")
	require.NotContains(t, got.stdout, "EXTRA_SETTING_1 ", "a name whose purpose is unknown is not a row")
}

// The JSON report carries every decision, and the summary's count of hidden
// unset rows is the number the report has beyond the twelve shown.
func TestInitVariables_TheReportCarriesEveryDecision(t *testing.T) {
	got := runCLI(t, variablesFixture(t), nil, "init", "--non-interactive", "--output", "json")
	require.Equal(t, 0, got.code, got.stderr)
	var report struct {
		Env []struct {
			Name  string `json:"name"`
			Class string `json:"class"`
			Why   string `json:"why"`
		} `json:"env"`
	}
	require.NoError(t, json.Unmarshal([]byte(got.stdout), &report))

	classes := map[string]string{}
	unset := 0
	for _, d := range report.Env {
		classes[d.Name] = d.Class
		require.NotEmpty(t, d.Why, "%s has no reason in the report", d.Name)
		if d.Class == "unset" {
			unset++
		}
	}
	require.Equal(t, "value", classes["ADMIN_EMAIL"])
	require.Equal(t, "sandbox", classes["STRIPE_SECRET_KEY"])
	require.Equal(t, "generated", classes["TOKEN_SEAL_KEY"])
	require.Equal(t, "provided", classes["NEXT_PUBLIC_SUPABASE_URL"])
	require.Equal(t, "unset", classes["RESEND_API_KEY"])
	require.Equal(t, "unknown", classes["EXTRA_SETTING_1"])
	require.GreaterOrEqual(t, unset, 15, "every vendor credential is in the report, not only the twelve shown")
}
