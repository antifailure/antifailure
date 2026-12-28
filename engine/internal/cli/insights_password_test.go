package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
)

// Supply the wire rows, including a statement without a queryid below
// the display limit. Every output must start with the real statistics read.
func TestStatementPasswords(t *testing.T) {
	ctx := t.Context()
	const role = "ALTER ROLE test_role PASSWORD "
	const login = "SELECT id FROM users WHERE password = $1"
	const link = "SELECT dblink_connect('host=db password=test_secret')"
	conn := fakes.PgRows(t, func(sql string) [][]fakes.AnswerSpec {
		switch {
		case strings.Contains(sql, "FROM pg_stat_statements") && strings.Contains(sql, "GROUP BY query"):
			return [][]fakes.AnswerSpec{{
				{Type: pgtype.TextOID, Value: link}, {Type: pgtype.Int8OID, Value: "40"},
				{Type: pgtype.Float8OID, Value: "70"}, {Type: pgtype.Int8OID, Value: "11"},
			}}
		case strings.Contains(sql, "FROM pg_stat_statements"):
			row := func(id, text, total string) []fakes.AnswerSpec {
				return []fakes.AnswerSpec{
					{Type: pgtype.Int8OID, Value: id}, {Type: pgtype.TextOID, Value: text},
					{Type: pgtype.Int8OID, Value: "1"}, {Type: pgtype.Float8OID, Value: total},
					{Type: pgtype.Float8OID, Value: total}, {Type: pgtype.Int8OID, Value: "1"},
				}
			}
			return [][]fakes.AnswerSpec{
				row("11", role+"'SCRAM-SHA-256$4096:test_secret$"+strings.Repeat("z", 200)+"' LOGIN", "95"),
				row("12", login, "80"), row("13", link, "70"),
				row("0", "CREATE USER test_tail PASSWORD 'tail_secret", "5"),
			}
		case strings.Contains(sql, "server_version_num"):
			return [][]fakes.AnswerSpec{{{Type: pgtype.Int4OID, Value: "170000"}}}
		}
		return nil
	})
	full, err := insights.Run(ctx, insights.Options{
		Branch: conn, Limit: 3, Config: insights.Config{Enabled: true, PlanDiff: true, QueryRegression: true},
		Baseline: &insights.Baseline{Reach: insights.ReachAll},
	})
	require.NoError(t, err)
	require.Len(t, full.Stats.Queries, 3)
	require.Empty(t, full.Stats.Missing)

	check := func(t *testing.T, body string) {
		t.Helper()
		require.NotContains(t, body, "_secret")
		require.NotContains(t, body, "SCRAM-SHA")
		require.Contains(t, body, role+"'[redacted]' LOGIN")
	}
	for _, format := range []Format{FormatText, FormatJSON} {
		t.Run(string(format), func(t *testing.T) {
			e, out := jsonEnv()
			e.Out.Format = format
			require.NoError(t, showInsights(e, full, false, true))
			check(t, out.String())
			require.Contains(t, out.String(), login)
			require.Contains(t, out.String(), "SELECT dblink_connect('[redacted]')")
		})
	}
	t.Run("saved baseline", func(t *testing.T) {
		data, err := json.MarshalIndent(insights.BaselineOf(full), "", "  ")
		require.NoError(t, err)
		check(t, string(data))
		require.Contains(t, string(data), "CREATE USER test_tail PASSWORD '[redacted]'")
		require.Len(t, full.Plans, 1)
		require.Equal(t, login, full.Plans[0].Statement)
	})
	t.Run("CI report", func(t *testing.T) {
		e, out := jsonEnv()
		e.Getenv = func(string) string { return "" }
		dir := t.TempDir()
		path, md := filepath.Join(dir, "report.json"), filepath.Join(dir, "report.md")
		findings, _ := migrationFindings(full, report.Configure(nil))
		writeReport(e, report.Run{Insights: summariseInsights(full.Stats), Findings: findings}, md, path)
		body, err := os.ReadFile(path)
		require.NoError(t, err)
		check(t, string(body))
		check(t, out.String())
		comment, err := os.ReadFile(md)
		require.NoError(t, err)
		require.NotContains(t, string(comment), "secret")
		require.Contains(t, string(comment), report.AsText(role+"'[redacted]' LOGIN"))
	})
	t.Run("query counts", func(t *testing.T) {
		counts, err := insights.ReadCounts(ctx, conn, time.Now())
		require.NoError(t, err)
		work, err := counts.Since(insights.Counts{})
		require.NoError(t, err)
		require.Len(t, work.Statements, 1)
		for key, q := range work.Statements {
			require.NotContains(t, key, "test_secret")
			require.Equal(t, "SELECT dblink_connect('[redacted]')", q.Text)
		}
	})
}
