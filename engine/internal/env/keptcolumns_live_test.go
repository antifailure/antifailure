package env

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// refreshKept refreshes a copy of ddl with these lines as the masking rules.
func refreshKept(t *testing.T, ddl string, rules ...string) (string, verify.Report, error) {
	t.Helper()
	url := maskEventsDatabase(t, ddl)
	o := maskEventsOrchestrator(t)
	o.opts.Manifest = &schema.Manifest{Database: &schema.Database{MaskingRules: "masking.yaml"}}
	require.NoError(t, os.WriteFile(o.MaskingRulesPath(), []byte("rules:\n"+strings.Join(rules, "\n")+"\n"), 0o600))
	set, _, err := o.rules()
	require.NoError(t, err)
	var said strings.Builder
	o.progress = func(line string) { said.WriteString(line + "\n") }
	s := maskPolicySession(t, o)
	_, _, err = o.maskDatabase(t.Context(), s, url, maskEventsKey(t), set, "h", nil)
	require.NoError(t, err)
	report, _, err := o.verifyDatabase(t.Context(), s, url, "h", "p")
	return said.String(), report, err
}

// linesIn are the rules that the refusals say to put first.
func linesIn(t *testing.T, report verify.Report) (lines []string) {
	t.Helper()
	for _, f := range report.Findings {
		_, line, found := strings.Cut(f.String(), "add this as the first rule in your masking rules: ")
		require.True(t, found, f)
		lines = append(lines, line)
	}
	return lines
}

// A broad rule keeps names of people, and the copy is refused. The line in the refusal
// says that these are no customers, and the next refresh passes.
func TestKeptColumns_TheLineInTheRefusalKeepsThisColumn(t *testing.T) {
	const ddl = `
CREATE SCHEMA "Shop";
CREATE TABLE "Shop"."Track" (id int PRIMARY KEY, "Composer" text, notes text);
CREATE TABLE people (id int PRIMARY KEY, composer text);
INSERT INTO people SELECT i, 'k' || i FROM generate_series(1, 90) i;
INSERT INTO "Shop"."Track" SELECT i, (ARRAY['Maria','Peter','Anna'])[1 + i % 3] || ' Quennel', 'we asked Maria Quennel about take ' || i FROM generate_series(1, 90) i;`
	const broad = `- {column: "*o*", transform: preserve, why: "a shortcut"}`
	said, report, err := refreshKept(t, ddl, broad)
	require.Error(t, err)
	require.Len(t, report.Findings, 1, "free text is named and not refused")
	require.Contains(t, said, "Shop.Track.notes is kept as it is. 90 values look like text with names of people in it (all 90 values read)")
	require.Contains(t, said, report.Findings[0].String(), "every way to refresh says it, and not only the one command")
	require.NotContains(t, said, "Quennel")

	said, report, err = refreshKept(t, ddl, append(linesIn(t, report), broad)...)
	require.NoError(t, err)
	require.Empty(t, report.Findings)
	require.Contains(t, said, "Shop.Track.Composer is kept as it is by a line in your rules. 90 values look like names of people")
}

// The rule in the refusal wins against each kind of broad rule that also names the column.
func TestKeptColumns_TheLineWinsAgainstABroadRule(t *testing.T) {
	const names = " SELECT i, (ARRAY['Maria','Peter','Anna'])[1 + i % 3] || ' Quennel' FROM generate_series(1, 90) i;"
	const crm = "CREATE TABLE crm_contacts (id int PRIMARY KEY, full_name text); INSERT INTO crm_contacts" + names
	for name, tc := range map[string]struct {
		ddl, broad string
		refused    int
	}{
		"many tables": {crm, `- {table: "crm_*", column: full_name, transform: preserve, why: "a shortcut"}`, 1},
		"two schemas": {"CREATE SCHEMA shop; CREATE SCHEMA staff; CREATE TABLE shop.people (id int PRIMARY KEY, name text); CREATE TABLE staff.people (id int PRIMARY KEY, name text);" +
			"INSERT INTO shop.people" + names + "INSERT INTO staff.people" + names, `- {table: people, column: name, transform: preserve, why: "a shortcut"}`, 2},
		"with a type": {crm, `- {table: "crm_*", column: full_name, type: text, transform: preserve, why: "a shortcut"}`, 1},
	} {
		t.Run(name, func(t *testing.T) {
			_, report, err := refreshKept(t, tc.ddl, tc.broad)
			require.Error(t, err)
			require.Len(t, report.Findings, tc.refused)
			_, report, err = refreshKept(t, tc.ddl, append(linesIn(t, report), tc.broad)...)
			require.NoError(t, err)
			require.Len(t, report.Kept, tc.refused)
			for _, k := range report.Kept {
				require.True(t, k.Decided, k)
			}
		})
	}
}
