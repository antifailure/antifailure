package insights_test

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

func readTestdata(t *testing.T, file string) string {
	t.Helper()
	text, err := os.ReadFile("testdata/" + file)
	require.NoError(t, err)
	return string(text)
}

// Whoever looked for a wrong answer wrote these down, each with the tables that it needs.
func TestLint_TheCasesOnARealSchema(t *testing.T) {
	db, done := requireDatabase(t, "lintcases")
	defer done()
	ctx := context.Background()
	_, err := db.conn.Exec(ctx, "DROP SCHEMA public CASCADE; CREATE SCHEMA public; "+readTestdata(t, "lint_base.sql"))
	require.NoError(t, err)
	text := readTestdata(t, "lint_cases.txt")
	heads := regexp.MustCompile(`(?m)^=== (\S+) \| (risk|ok|quiet) \| [^|\n]* \|(.*)\n`).FindAllStringSubmatchIndex(text, -1)
	require.Greater(t, len(heads), 50)
	for i, at := range heads {
		end := len(text)
		if i+1 < len(heads) {
			end = heads[i+1][0]
		}
		name, kind, want := text[at[2]:at[3]], text[at[4]:at[5]], strings.Fields(text[at[6]:at[7]])
		before, sql, two := strings.Cut(text[at[1]:end], "---- this\n")
		if !two {
			before, sql = "", before
		}
		tx, err := db.conn.Begin(ctx)
		require.NoError(t, err)
		_, err = tx.Exec(ctx, before)
		require.NoError(t, err, name)
		schema, err := insights.CaptureSchema(ctx, db.conn)
		require.NoError(t, err, name)
		require.NoError(t, tx.Rollback(ctx))
		got := []string{}
		for _, l := range insights.Lint(insights.Split("1.sql", sql), schema, 1000) {
			got = append(got, string(l.Rule))
		}
		slices.Sort(got)
		require.Equal(t, want, slices.Compact(got), name)
		if kind != "ok" {
			require.Equal(t, kind == "risk", len(got) > 0, name)
		}
	}
}
