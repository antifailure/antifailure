package pgurl

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func TestCopyScanNeedsAllRows(t *testing.T) {
	p, bind := ownedProvider(t, requirePostgres(t))
	p.seedSQL += `
CREATE TABLE hidden(note text);
INSERT INTO hidden VALUES ('test');
ALTER TABLE hidden ENABLE ROW LEVEL SECURITY;
ALTER TABLE hidden FORCE ROW LEVEL SECURITY;
CREATE TABLE private_rows(note text);
CREATE MATERIALIZED VIEW private_view AS SELECT note FROM private_rows;
CREATE MATERIALIZED VIEW unfilled AS SELECT note FROM private_rows WITH NO DATA;`
	g := refresh(t, p, t.Context())
	b := branchOf(t, p, g.ID, testRole())
	conn := openAs(t, p, b)
	_, err := conn.Exec(t.Context(), "REVOKE SELECT ON private_rows FROM CURRENT_USER; CREATE TEMP TABLE ephemeral(note text); REVOKE SELECT ON ephemeral FROM CURRENT_USER")
	require.NoError(t, err)
	report, err := ScanCopy(t.Context(), conn, verify.Options{})
	require.NoError(t, err)
	require.False(t, report.Clean())
	require.Contains(t, strings.Join(report.Skipped, " "), "public.hidden")
	require.Contains(t, strings.Join(report.Skipped, " "), "public.private_rows")
	_, err = conn.Exec(t.Context(), bind("SET ROLE x15_app"))
	require.NoError(t, err)
	restricted, err := ScanCopy(t.Context(), conn, verify.Options{})
	require.NoError(t, err)
	skipped := strings.Join(restricted.Skipped, " ")
	require.Contains(t, skipped, "public.private_rows.note")
	require.Contains(t, skipped, "public.private_view.note")
	require.NotContains(t, skipped, "unfilled")
	require.NotContains(t, skipped, "ephemeral")
	require.Equal(t, 1, strings.Count(strings.Join(report.Skipped, " "), "public.private_rows.note"))
}

func TestCopyExtensionLimit(t *testing.T) {
	p := loginProvider(t, requirePostgres(t), "CREATE EXTENSION hstore")
	g := refresh(t, p, t.Context())
	b := branchOf(t, p, g.ID, testRole())
	raw, err := p.ConnString(t.Context(), b, provider.ConnDirect)
	require.NoError(t, err)
	run := func(sql string) insights.Rehearsal {
		set := insights.MigrationSet{Tool: insights.ToolSQLDir, Migrations: []insights.Migration{{Version: "1", Name: "1.sql", SQL: sql}}}
		r, err := insights.Rehearse(t.Context(), openAs(t, p, b), openAs(t, p, b), raw, set, &insights.SQLApplier{}, insights.LargeTableRows)
		require.NoError(t, err)
		return r
	}
	r := run("DROP EXTENSION hstore")
	require.False(t, r.Broke(), r.Error)
	require.True(t, r.Declined)
	require.Contains(t, r.Error, "Not checked: this migration changes an extension, and the login of a copy may not do that")
	other := run("CREATE TABLE pg_catalog.test_refused(n int)")
	require.True(t, other.Broke())
}
