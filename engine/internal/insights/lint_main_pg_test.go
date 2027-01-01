package insights_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

// In doubt these rules answer as the older ones did, which looked for words anywhere in a
// statement. So every finding of theirs is still there, or lint_main_answers.txt says why not.
func TestLint_NoFindingGoesWithoutAReason(t *testing.T) {
	db, done := requireDatabase(t, "lintmain")
	defer done()
	ctx := context.Background()
	_, err := db.conn.Exec(ctx, "DROP SCHEMA public CASCADE; CREATE SCHEMA public; "+readTestdata(t, "lint_base.sql"))
	require.NoError(t, err)

	type key struct{ name, statement string }
	before, reasons := map[key][]string{}, map[key]string{}
	_, answers, _ := strings.Cut(readTestdata(t, "lint_main_answers.txt"), "\n\n=== ")
	for _, line := range strings.Split(strings.TrimSpace(answers), "\n")[2:] {
		f := strings.SplitN(line+" ", " | ", 4)
		if len(f) == 3 {
			f = append(strings.SplitN(strings.TrimSuffix(strings.TrimSpace(line), " |"), " | ", 3), "")
		}
		k := key{f[0], f[1]}
		before[k], reasons[k] = strings.Fields(f[2]), strings.TrimSpace(f[3])
	}
	require.Greater(t, len(before), 250)

	left, measured := 0, 0
	for _, file := range []string{"lint_cases.txt", "lint_main.txt"} {
		text := readTestdata(t, file)
		heads := regexp.MustCompile(`(?m)^=== ([^|\n]*)(\|.*)?\n`).FindAllStringSubmatchIndex(text, -1)
		for i, at := range heads {
			end := len(text)
			if i+1 < len(heads) {
				end = heads[i+1][0]
			}
			name := strings.TrimSpace(text[at[2]:at[3]])
			setup, sql, two := strings.Cut(text[at[1]:end], "---- this\n")
			if !two {
				setup, sql = "", setup
			}
			tx, err := db.conn.Begin(ctx)
			require.NoError(t, err)
			if strings.Contains(name, "EMPTY") {
				setup = "DROP SCHEMA public, app, archive CASCADE; CREATE SCHEMA public; CREATE SCHEMA app; " + setup
			}
			_, err = tx.Exec(ctx, setup)
			require.NoError(t, err, name)
			schema, err := insights.CaptureSchema(ctx, db.conn)
			require.NoError(t, err, name)
			var stmts []insights.Statement
			for n, part := range strings.Split(sql, "---- file\n") {
				stmts = append(stmts, insights.Split(fmt.Sprintf("%d.sql", n+1), part)...)
			}
			now := map[string][]string{}
			var add func(insights.LintFinding)
			add = func(l insights.LintFinding) {
				at := fmt.Sprintf("%s#%d", l.Migration, l.Index)
				now[at] = append(now[at], string(l.Rule))
				for _, later := range l.Later {
					add(later)
				}
			}
			for _, l := range insights.Lint(stmts, schema, 1000) {
				add(l)
			}
			ran := 0
			for n, st := range stmts {
				k := key{name, fmt.Sprintf("%s#%d", st.Migration, st.Index)}
				var gone []string
				for _, rule := range before[k] {
					if !slices.Contains(now[k.statement], rule) {
						gone = append(gone, rule)
					}
				}
				if reasons[k] == "" {
					assert.Empty(t, gone, "%s %s went without a reason: %s", name, k.statement, st.SQL)
					continue
				}
				left++
				require.NotEmpty(t, gone, "%s %s has a reason that it does not need", name, k.statement)
				if !strings.HasSuffix(reasons[k], "the rows and the indexes stay as they are") {
					continue
				}
				measured++
				for ; ran < n; ran++ {
					_, err := tx.Exec(ctx, stmts[ran].SQL)
					require.NoError(t, err, stmts[ran].SQL)
				}
				was := files(t, tx)
				_, err := tx.Exec(ctx, st.SQL)
				require.NoError(t, err, st.SQL)
				require.Equal(t, was, files(t, tx), "it wrote a table or an index again: %s", st.SQL)
				ran++
			}
			require.NoError(t, tx.Rollback(ctx))
		}
	}
	t.Logf("%d statements had a finding, %d of them lost one for a reason, and %d were measured here", len(before), left, measured)
	for _, reason := range reasons {
		if reason != "" {
			left--
		}
	}
	require.Zero(t, left, "a reason stands beside a statement that is not there")
}

// files are the files on disk of every table and index. One that is written again gets another.
func files(t *testing.T, tx pgx.Tx) string {
	t.Helper()
	var all string
	require.NoError(t, tx.QueryRow(context.Background(), `SELECT string_agg(oid::regclass || ' ' || pg_relation_filenode(oid), ', ' ORDER BY oid::regclass::text)
		FROM pg_class WHERE relkind IN ('r', 'i') AND relnamespace::regnamespace::text !~ '^(pg_|information)'`).Scan(&all))
	return all
}

// The way that is suggested for a table with partitions works, and builds no index under the lock.
func TestLint_AKeyForATableWithPartitions(t *testing.T) {
	db, done := requireDatabase(t, "lintkey")
	defer done()
	ctx := context.Background()
	run := func(sql string) error { _, err := db.conn.Exec(ctx, sql); return err }
	require.NoError(t, run("DROP SCHEMA public CASCADE; CREATE SCHEMA public; "+readTestdata(t, "lint_base.sql")+
		"; INSERT INTO events SELECT i, date '2023-12-30' + i % 9, 'x' FROM generate_series(1, 5000) i"))
	schema, err := insights.CaptureSchema(ctx, db.conn)
	require.NoError(t, err)
	const add = "ALTER TABLE events ADD PRIMARY KEY (id, at)"
	found := insights.Lint(insights.Split("1.sql", "SET lock_timeout = '3s'; "+add), schema, 1000)
	require.Len(t, found, 1)
	require.Contains(t, found[0].Fix, "On each partition, build the index")

	require.Error(t, run("CREATE UNIQUE INDEX CONCURRENTLY k ON events (id, at)"), "so the way for other tables is no way here")
	for _, part := range []string{"events_2024", "events_rest"} {
		require.NoError(t, run("CREATE UNIQUE INDEX CONCURRENTLY "+part+"_key ON "+part+" (id, at)"))
		require.NoError(t, run("ALTER TABLE "+part+" ADD CONSTRAINT "+part+"_key PRIMARY KEY USING INDEX "+part+"_key"))
	}
	tx, err := db.conn.Begin(ctx)
	require.NoError(t, err)
	was := files(t, tx)
	_, err = tx.Exec(ctx, add)
	require.NoError(t, err)
	require.Equal(t, was, files(t, tx), "it takes over what the partitions have")
	require.NoError(t, tx.Commit(ctx))
}

// Postgres reads every row again when a CHECK names the column, although it writes none. The way
// that is suggested reads none under the lock, and is no finding itself.
func TestLint_ANewTypeUnderACheckReadsEveryRow(t *testing.T) {
	db, done := requireDatabase(t, "lintcheck")
	defer done()
	ctx := context.Background()
	_, err := db.conn.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public; CREATE EXTENSION IF NOT EXISTS citext;
		CREATE TABLE o (v varchar(5), f numeric(10,2), z timestamp(3), a text, later numeric(10,2), free numeric(10,2));
		INSERT INTO o SELECT 'x', 1, now(), 'x', 1, 1 FROM generate_series(1, 2000);
		ALTER TABLE o ADD CONSTRAINT c_v CHECK (v <> 'q'), ADD CONSTRAINT c_f CHECK (f >= 0), ADD CONSTRAINT c_z CHECK (z > '2000-01-01'), ADD CONSTRAINT c_a CHECK (a <> 'q');
		ALTER TABLE o ADD CONSTRAINT c_later CHECK (later >= 0) NOT VALID`)
	require.NoError(t, err)
	schema, err := insights.CaptureSchema(ctx, db.conn)
	require.NoError(t, err)
	reads := func(sql string) (n int) {
		_, err := db.conn.Exec(ctx, "SELECT pg_stat_force_next_flush()")
		require.NoError(t, err)
		tx, err := db.conn.Begin(ctx)
		require.NoError(t, err)
		_, err = tx.Exec(ctx, sql)
		require.NoError(t, err, sql)
		require.NoError(t, tx.QueryRow(ctx, "SELECT pg_stat_get_xact_tuples_returned('o'::regclass)").Scan(&n))
		require.NoError(t, tx.Rollback(ctx))
		return n
	}
	for column, to := range map[string]string{"v": "varchar(9)", "f": "numeric(12,2)", "z": "timestamp(6)", "a": "citext"} {
		change := "ALTER TABLE o ALTER COLUMN " + column + " TYPE " + to
		require.Equal(t, 2000, reads(change), change)
		found := insights.Lint(insights.Split("1.sql", "SET lock_timeout = '3s'; "+change), schema, 1000)
		require.Equal(t, []insights.Rule{insights.RuleAlterColumnType}, rulesIn(found), change)
		require.Contains(t, found[0].Detail, "for the CHECK c_"+column)
		require.Contains(t, found[0].Fix, "Drop the CHECK, change the type, and add the CHECK again with NOT VALID.")

		way := "ALTER TABLE o DROP CONSTRAINT c_" + column + "; " + change + "; ALTER TABLE o ADD CONSTRAINT c_" + column + " CHECK (" + column + " IS NOT NULL) NOT VALID"
		require.Zero(t, reads(way), way)
		require.Empty(t, insights.Lint(insights.Split("1.sql", "SET lock_timeout = '3s'; "+way), schema, 1000), way)
	}
	for _, column := range []string{"later", "free"} {
		change := "ALTER TABLE o ALTER COLUMN " + column + " TYPE numeric(12,2)"
		require.Zero(t, reads(change), change)
		require.Empty(t, insights.Lint(insights.Split("1.sql", "SET lock_timeout = '3s'; "+change), schema, 1000), change)
	}
	pending := append(insights.Split("1.sql", "SET lock_timeout = '3s'; ALTER TABLE o ADD CONSTRAINT p CHECK (free > 0) NOT VALID"),
		insights.Split("2.sql", "SET lock_timeout = '3s'; ALTER TABLE o ALTER COLUMN free TYPE numeric(12,2)")...)
	require.Equal(t, []insights.Rule{insights.RuleAlterColumnType}, rulesIn(insights.Lint(pending, schema, 1000)), "a CHECK of an earlier file")
}

// A type change builds an index again that the database got a moment before, and a CHECK that was
// validated a moment before makes it read every row. The rules know both only from the statements.
func TestLint_WhatAnEarlierFileAddsIsBuiltAgain(t *testing.T) {
	db, done := requireDatabase(t, "lintearlier")
	defer done()
	ctx := context.Background()
	_, err := db.conn.Exec(ctx, "DROP SCHEMA public CASCADE; CREATE SCHEMA public; CREATE EXTENSION IF NOT EXISTS citext; "+readTestdata(t, "lint_base.sql")+
		"; INSERT INTO docs (id, fee) SELECT i, 1 FROM generate_series(1, 2000) i; ALTER TABLE docs ADD CONSTRAINT fee_ok CHECK (fee >= 0) NOT VALID")
	require.NoError(t, err)
	schema, err := insights.CaptureSchema(ctx, db.conn)
	require.NoError(t, err)
	for _, tc := range []struct{ before, change, index string }{
		{"CREATE INDEX n ON orders (note)", "ALTER TABLE orders ALTER COLUMN note TYPE citext", "n"},
		{"ALTER TABLE customers ADD CONSTRAINT n UNIQUE (email)", `ALTER TABLE customers ALTER COLUMN email TYPE text COLLATE "C"`, "n"},
		{"CREATE INDEX n ON docs (id) WHERE fee > 100", "ALTER TABLE docs ALTER COLUMN fee TYPE numeric(12,2)", "n"},
		{"CREATE INDEX n ON orders (lower(note))", "ALTER TABLE orders ALTER COLUMN note TYPE varchar(200)", "n"},
		{"ALTER TABLE docs VALIDATE CONSTRAINT fee_ok", "ALTER TABLE docs ALTER COLUMN fee TYPE numeric(12,2)", ""},
	} {
		tx, err := db.conn.Begin(ctx)
		require.NoError(t, err)
		_, err = tx.Exec(ctx, tc.before)
		require.NoError(t, err, tc.before)
		var was, is, readBefore, readAfter int64
		const file, read = "SELECT pg_relation_filenode('n'::regclass)::int8", "SELECT pg_stat_get_xact_tuples_returned('docs'::regclass)"
		if tc.index != "" {
			require.NoError(t, tx.QueryRow(ctx, file).Scan(&was))
		}
		require.NoError(t, tx.QueryRow(ctx, read).Scan(&readBefore))
		_, err = tx.Exec(ctx, tc.change)
		require.NoError(t, err, tc.change)
		require.NoError(t, tx.QueryRow(ctx, read).Scan(&readAfter))
		if tc.index != "" {
			require.NoError(t, tx.QueryRow(ctx, file).Scan(&is))
			require.NotEqual(t, was, is, "Postgres kept the index: %s; %s", tc.before, tc.change)
		} else {
			require.EqualValues(t, 2000, readAfter-readBefore, tc.change)
		}
		require.NoError(t, tx.Rollback(ctx))

		found := insights.Lint(append(insights.Split("1.sql", "SET lock_timeout = '3s'; "+tc.before), insights.Split("2.sql", tc.change)...), schema, 1000)
		require.NotEmpty(t, found, tc.before)
		last := found[len(found)-1]
		require.Equal(t, "2.sql", last.Migration, tc.before)
		require.Equal(t, insights.RuleAlterColumnType, last.Rule, tc.before)
		require.Contains(t, last.Detail, "The rows stay as they are", tc.before)
	}
}

// A USING that only names the column writes nothing, however much stands in front of the name.
func TestLint_AColumnWithItsSchemaInFrontIsStillTheColumn(t *testing.T) {
	db, done := requireDatabase(t, "lintusing")
	defer done()
	ctx := context.Background()
	_, err := db.conn.Exec(ctx, "DROP SCHEMA public CASCADE; CREATE SCHEMA public; "+readTestdata(t, "lint_base.sql"))
	require.NoError(t, err)
	schema, err := insights.CaptureSchema(ctx, db.conn)
	require.NoError(t, err)
	for using, writes := range map[string]bool{
		"orders.note": false, `"public"."orders"."note"`: false, "public.orders.note::text": false, "upper(public.orders.note)": true,
	} {
		sql := "ALTER TABLE orders ALTER COLUMN note TYPE text USING " + using
		var was, is int64
		const file = "SELECT pg_relation_filenode('orders'::regclass)::int8"
		tx, err := db.conn.Begin(ctx)
		require.NoError(t, err)
		require.NoError(t, tx.QueryRow(ctx, file).Scan(&was))
		_, err = tx.Exec(ctx, sql)
		require.NoError(t, err, sql)
		require.NoError(t, tx.QueryRow(ctx, file).Scan(&is))
		require.NoError(t, tx.Rollback(ctx))
		require.Equal(t, writes, was != is, "on Postgres: %s", sql)

		said := insights.Lint(insights.Split("1.sql", "SET lock_timeout = '3s'; "+sql), schema, 1000)
		require.Equal(t, writes, len(said) > 0, sql)
	}
}
