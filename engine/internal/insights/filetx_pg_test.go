package insights_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

func hasIndex(t *testing.T, db testDB, name string) bool {
	t.Helper()
	var ok bool
	require.NoError(t, db.conn.QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass($1) AND indisvalid)`, name).Scan(&ok))
	return ok
}

// The safe way to add an index failed this check, and the way that blocks every
// write passed it.
func TestRehearse_AnIndexBuiltConcurrentlyApplies(t *testing.T) {
	for name, file := range map[string]string{
		"alone":  "CREATE INDEX CONCURRENTLY x_idx ON orders (status);",
		"unique": "-- why\nCREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS x_idx ON orders (id);",
		"mixed": "SET lock_timeout = '5s'; ALTER TABLE orders ADD COLUMN x text;" +
			"CREATE INDEX CONCURRENTLY x_idx ON orders (x); ALTER TABLE orders ADD COLUMN y text;",
		"after an ABORT": "BEGIN; ABORT; CREATE INDEX CONCURRENTLY x_idx ON orders (status);",
		"after its own commit": "BEGIN; ALTER TABLE orders ADD COLUMN x text; COMMIT;" +
			"CREATE INDEX CONCURRENTLY x_idx ON orders (x);",
	} {
		t.Run(name, func(t *testing.T) {
			db, done := requireDatabase(t, "concurrently")
			defer done()
			r := rehearse(t, db, map[string]string{"0001_index.sql": file})
			require.False(t, r.Failed, r.Error)
			require.True(t, hasIndex(t, db, "x_idx"))
		})
	}
}

// The other direction. Each of these fails in production as well, so letting it
// through would hide a deploy that stops.
func TestRehearse_AnIndexBuiltConcurrentlyStillFailsWhereTheToolFails(t *testing.T) {
	t.Run("inside the file's own transaction", func(t *testing.T) {
		db, done := requireDatabase(t, "concurrentlyown")
		defer done()
		r := rehearse(t, db, map[string]string{
			"0001_index.sql": "BEGIN; CREATE INDEX CONCURRENTLY x_idx ON orders (status); COMMIT;"})
		require.True(t, r.Failed)
		require.Contains(t, r.Error, "cannot run inside a transaction block")
	})
	t.Run("in Drizzle, which has one transaction for everything", func(t *testing.T) {
		db, done := requireDatabase(t, "concurrentlydrizzle")
		defer done()
		r, err := insights.Rehearse(context.Background(), db.conn, db.watch, db.url,
			insights.MigrationSet{Tool: insights.ToolDrizzle, Migrations: []insights.Migration{{
				Version: "0000_a", Name: "0000_a.sql", When: 1, SQL: "CREATE INDEX CONCURRENTLY x_idx ON orders (status)"}}},
			&insights.SQLApplier{}, insights.LargeTableRows)
		require.NoError(t, err)
		require.True(t, r.Failed)
		require.Contains(t, r.Error, "cannot run inside a transaction block")
	})
}

// A file without such a statement keeps its one transaction: what ran before the
// failing statement is gone.
func TestRehearse_AnOrdinaryFileStillRollsBackAsOne(t *testing.T) {
	db, done := requireDatabase(t, "rollsback")
	defer done()
	r := rehearse(t, db, map[string]string{"0001_a.sql": "ALTER TABLE orders ADD COLUMN x text; " +
		"COMMENT ON TABLE orders IS 'CREATE INDEX CONCURRENTLY'; ALTER TABLE nothing_here ADD COLUMN y text;"})
	require.True(t, r.Failed)
	var n int
	require.NoError(t, db.conn.QueryRow(context.Background(),
		`SELECT count(*) FROM information_schema.columns WHERE table_name = 'orders' AND column_name = 'x'`).Scan(&n))
	require.Zero(t, n)
}

// Postgres decides which statements need to be alone. Each is sent inside a
// transaction, and the two lists have to agree with what the server says.
func TestRunsAlone_AgreesWithPostgres(t *testing.T) {
	db, done := requireDatabase(t, "alone")
	defer done()
	ctx := context.Background()
	_, err := db.conn.Exec(ctx, `CREATE INDEX "x CONCURRENTLY" ON orders (status);
CREATE TABLE parts (n int) PARTITION BY RANGE (n); CREATE TABLE p1 PARTITION OF parts FOR VALUES FROM (0) TO (9)`)
	require.NoError(t, err)
	for _, sql := range []string{
		"CREATE INDEX CONCURRENTLY z ON orders (status)", "create  unique index\nconcurrently z ON orders (id)",
		"DROP INDEX CONCURRENTLY z", "REINDEX INDEX CONCURRENTLY orders_pkey", "REINDEX (VERBOSE, CONCURRENTLY) TABLE orders",
		"REINDEX(CONCURRENTLY) TABLE orders", "REINDEX TABLE orders", `REINDEX INDEX "x CONCURRENTLY"`,
		"VACUUM orders", "VACUUM", "VACUUM(ANALYZE) orders", "ALTER SYSTEM SET work_mem = '5MB'",
		"CREATE DATABASE af_never", "DROP DATABASE af_never", "DROP TABLESPACE af_never",
		"ALTER TABLE parts DETACH PARTITION p1 CONCURRENTLY", "ALTER TABLE parts DETACH PARTITION p1",
		"CREATE INDEX z ON orders (status)", "ANALYZE orders", "ALTER TABLE orders ADD COLUMN concurrently_seen text",
	} {
		tx, err := db.conn.Begin(ctx)
		require.NoError(t, err)
		_, err = tx.Exec(ctx, sql)
		_ = tx.Rollback(ctx)
		refused := err != nil && insights.IsActiveTransaction(err)
		require.Equal(t, refused, insights.RunsAlone(sql, 17) || insights.ReachesTheServer(sql, "app", "me", false) != "", "%s: %v", sql, err)
	}
	// These need it too, and stay inside: the first reaches the catalogs every
	// database shares, and the second is not on the list of what may leave.
	require.False(t, insights.RunsAlone("REINDEX SYSTEM postgres", 17))
	require.False(t, insights.RunsAlone("REINDEX SCHEMA public", 17))
	// Before Postgres 12 a new label could not be added in a transaction.
	require.True(t, insights.RunsAlone("ALTER TYPE mood ADD VALUE 'x'", 11))
	require.False(t, insights.RunsAlone("ALTER TYPE mood ADD VALUE 'x'", 12))
	require.False(t, insights.RunsAlone(`ALTER TYPE " ADD VALUE " RENAME TO x`, 11))
}

// The server under a copy can hold the other copies and the goldens. A
// migration must not reach them, however it is written.
func TestRehearse_AMigrationCannotReachTheRestOfTheServer(t *testing.T) {
	db, done := requireDatabase(t, "neighbours")
	defer done()
	ctx := context.Background()
	const other = "af_x6_neighbour"
	drop := func() { _, _ = db.conn.Exec(ctx, "DROP DATABASE IF EXISTS "+other+" WITH (FORCE)") }
	drop()
	defer drop()
	_, err := db.conn.Exec(ctx, "CREATE DATABASE "+other)
	require.NoError(t, err)
	// Everything one of these statements could have changed.
	server := func() (s string) {
		require.NoError(t, db.conn.QueryRow(ctx, `SELECT concat_ws(' ',
(SELECT string_agg(datname, ',' ORDER BY datname) FROM pg_database WHERE datname LIKE 'af_x6%'),
(SELECT string_agg(spcname, ',' ORDER BY spcname) FROM pg_tablespace),
(SELECT count(*) FROM pg_file_settings WHERE sourcefile LIKE '%auto.conf'))`).Scan(&s))
		return s
	}
	before := server()
	require.Contains(t, before, other)

	statements := map[string][3]string{
		"DROP DATABASE":     {"DROP", "DATABASE", other},
		"CREATE DATABASE":   {"CREATE", "DATABASE", "af_x6_made"},
		"ALTER SYSTEM":      {"ALTER", "SYSTEM", "SET work_mem = '5MB'"},
		"CREATE TABLESPACE": {"CREATE", "TABLESPACE", "x6_space LOCATION '/tmp'"},
		"DROP TABLESPACE":   {"DROP", "TABLESPACE", "x6_none"},
	}
	for name, w := range statements {
		plain := w[0] + " " + w[1] + " " + w[2]
		quoted := strings.ReplaceAll(plain, "'", "''")
		for how, file := range map[string]string{
			"plain":           plain,
			"comments":        "/* a /* b */ c */ " + w[0] + "/**/" + w[1] + " -- d\n" + w[2],
			"case and lines":  strings.ToLower(w[0]) + "\n\t" + strings.ToLower(w[1]) + "\r\n" + w[2],
			"behind an index": "CREATE INDEX CONCURRENTLY x6_i ON orders (status); " + plain,
			"in a DO block":   "DO $x$ BEGIN EXECUTE '" + quoted + "'; END $x$",
			"after ABORT":     "SELECT 1; ABORT; " + plain,
			// Two statements this file's splitter takes for one, because a setting
			// changed what a backslash means.
			"hidden in a string": "SET standard_conforming_strings = off; VACUUM orders; SELECT '\\''; COMMIT; " + plain + "; --'",
			"hidden, then alone": "SET standard_conforming_strings = off; SELECT '\\''; COMMIT; --';\n" + plain,
			"in an index":        "SET standard_conforming_strings = off; CREATE INDEX CONCURRENTLY x6_j ON orders ((status || '\\'')); " + plain + "; --'))",
		} {
			t.Run(name+" "+how, func(t *testing.T) {
				r := rehearse(t, db, map[string]string{"0001_x.sql": file})
				require.True(t, r.Failed, "it ran")
				require.Equal(t, before, server())
				if how == "plain" || how == "comments" || how == "case and lines" {
					require.Contains(t, r.Error, name+" can change more of the database server")
				}
				if strings.HasPrefix(how, "hidden") || how == "in an index" {
					require.Contains(t, r.Error, "multiple commands", "the splitter's text may hold one statement only")
				}
			})
		}
	}
}

// If a statement ends our transaction in a way nobody here recognises, the next
// one must not run without. REINDEX SCHEMA stands for every statement that
// Postgres refuses in a transaction and that no list here names.
func TestFileTx_OpensTheTransactionAgainWhenItIsGone(t *testing.T) {
	db, done := requireDatabase(t, "gonetx")
	defer done()
	ctx := context.Background()
	f := insights.NewFileTx(db.conn)
	_, err := f.Exec(ctx, "SELECT 1")
	require.NoError(t, err)
	_, err = db.conn.Exec(ctx, "COMMIT")
	require.NoError(t, err)
	_, err = f.Exec(ctx, "REINDEX SCHEMA public")
	require.ErrorContains(t, err, "REINDEX SCHEMA cannot run inside a transaction block")
	_, _ = db.conn.Exec(ctx, "ROLLBACK")
}

// The marks and the record of another copy or golden can be changed inside a
// transaction, so Postgres refuses none of these.
func TestRehearse_AMigrationCannotChangeAnotherDatabasesMarks(t *testing.T) {
	db, done := requireDatabase(t, "marks")
	defer done()
	ctx := context.Background()
	const other = "af_x6_Golden"
	exec := func(sql string) {
		_, err := db.conn.Exec(ctx, sql)
		require.NoError(t, err)
	}
	drop := func() {
		_, _ = db.conn.Exec(ctx, `ALTER DATABASE "`+other+`" IS_TEMPLATE false`)
		_, _ = db.conn.Exec(ctx, `DROP DATABASE IF EXISTS "`+other+`" WITH (FORCE)`)
		_, _ = db.conn.Exec(ctx, "DROP ROLE IF EXISTS af_x6_role")
	}
	drop()
	defer drop()
	exec(`CREATE DATABASE "` + other + `"`)
	exec(`ALTER DATABASE "` + other + `" WITH IS_TEMPLATE true ALLOW_CONNECTIONS false`)
	exec(`COMMENT ON DATABASE "` + other + `" IS '{"antifailure":"real"}'`)
	exec("CREATE ROLE af_x6_role")
	var own, me string
	require.NoError(t, db.conn.QueryRow(ctx, "SELECT current_database(), session_user").Scan(&own, &me))
	// Other packages add roles to this server at the same time, so only these count.
	server := func() (s string) {
		require.NoError(t, db.conn.QueryRow(ctx, `SELECT concat_ws(' ', d.datname, d.datdba, d.datistemplate, d.datallowconn, d.datacl,
 shobj_description(d.oid, 'pg_database'), (SELECT string_agg(s::text, ',' ORDER BY s::text) FROM pg_db_role_setting s WHERE s.setdatabase = d.oid
  OR s.setdatabase = 0 AND s.setrole IN (SELECT 0::oid UNION ALL SELECT oid FROM pg_roles WHERE rolname IN ('af_x6_role', 'x6_me', session_user))),
 (SELECT string_agg(rolname, ',' ORDER BY rolname) FROM pg_roles WHERE rolname IN ('af_x6_role', 'x6_me', session_user)), (SELECT string_agg(gid, ',') FROM pg_prepared_xacts),
 (SELECT concat_ws(',', datdba, shobj_description(oid, 'pg_database')) FROM pg_database WHERE datname = current_database()))
FROM pg_database d WHERE d.datname = $1`, other).Scan(&s))
		return s
	}
	before := server()
	require.Contains(t, before, "real")

	for _, file := range []string{
		`ALTER DATABASE "af_x6_Golden" IS_TEMPLATE false`,
		"alter/**/database\n\"af_x6_Golden\" -- x\n WITH ALLOW_CONNECTIONS true",
		`ALTER DATABASE "af_x6_Golden" RENAME TO x6_gone`,
		`ALTER DATABASE "af_x6_Golden" OWNER TO af_x6_role`,
		`ALTER DATABASE "af_x6_Golden" SET lock_timeout = '1s'`,
		`ALTER DATABASE U&"af_x6_\0047olden" SET lock_timeout = '1s'`,
		`ALTER DATABASE ` + own + ` OWNER TO af_x6_role`,
		`ALTER DATABASE ` + own + ` IS_TEMPLATE true`,
		`COMMENT ON DATABASE "af_x6_Golden" IS '{"antifailure":"forged"}'`,
		"Comment /* a */ On\tDATABASE\n\"af_x6_Golden\" IS NULL",
		`COMMENT ON DATABASE U&"af_x6_\0047olden" IS NULL`,
		`GRANT ALL ON DATABASE "af_x6_Golden" TO af_x6_role`,
		`REVOKE ALL ON DATABASE ` + own + `, "af_x6_Golden" FROM PUBLIC`,
		`REASSIGN OWNED BY ` + me + ` TO af_x6_role`,
		`REASSIGN OWNED BY CURRENT_USER TO af_x6_role`,
		`ALTER ROLE ` + strings.ToUpper(me) + ` SET lock_timeout = '1s'`,
		`ALTER USER "` + me + `" WITH NOCREATEDB`,
		`ALTER ROLE current_user RENAME TO x6_me`,
		`ALTER ROLE ALL SET lock_timeout = '1s'`,
		`ALTER ROLE ALL IN DATABASE "af_x6_Golden" SET lock_timeout = '1s'`,
		`DROP ROLE af_x6_role, ` + me,
		`PREPARE TRANSACTION 'x6'`,
		`ROLLBACK PREPARED 'x6'`,
	} {
		t.Run(file, func(t *testing.T) {
			r := rehearse(t, db, map[string]string{"0001_x.sql": "SELECT 1; " + file})
			require.True(t, r.Failed, "it ran")
			require.Contains(t, r.Error, "can change more of the database server")
			require.True(t, r.Declined, "a refusal of ours is no failure of the migration")
			require.False(t, r.Broke())
			require.Equal(t, before, server())
		})
	}

	// What healthy projects do.
	for _, file := range []string{
		"ALTER DATABASE " + own + " SET lock_timeout = '3s'",
		`ALTER DATABASE "` + own + `" RESET lock_timeout`,
		"COMMENT ON DATABASE " + own + " IS 'the shop'",
		"GRANT CONNECT ON DATABASE " + own + " TO af_x6_role",
		"REVOKE ALL ON DATABASE " + own + " FROM PUBLIC",
		"ALTER ROLE af_x6_role SET lock_timeout = '3s'",
		"ALTER ROLE " + me + " IN DATABASE " + own + " SET lock_timeout = '3s'",
		"ALTER ROLE " + me + " IN DATABASE " + own + " RESET lock_timeout",
		"REASSIGN OWNED BY af_x6_role TO " + "af_x6_role",
		"ALTER GROUP af_x6_role ADD USER af_x6_role2",
		"DROP OWNED BY af_x6_role; DROP ROLE af_x6_role; CREATE ROLE af_x6_role",
	} {
		t.Run(file, func(t *testing.T) {
			r := rehearse(t, db, map[string]string{"0001_x.sql": file})
			require.NotContains(t, r.Error, "can change more of the database server")
			if !strings.Contains(file, "role2") {
				require.False(t, r.Failed, r.Error)
			}
		})
	}

	// The provider keeps its record of a copy in the copy's own comment.
	exec("COMMENT ON DATABASE " + own + ` IS '{"antifailure":"pgurl"}'`)
	r := rehearse(t, db, map[string]string{"0001_x.sql": "COMMENT ON DATABASE " + own + " IS NULL"})
	require.Contains(t, r.Error, "COMMENT ON DATABASE can change more")
}

// A rollback to a savepoint does not end the transaction, so the index after it
// fails here as it does in production.
func TestRehearse_ARollbackToASavepointKeepsTheTransaction(t *testing.T) {
	db, done := requireDatabase(t, "savepoint")
	defer done()
	r := rehearse(t, db, map[string]string{"0001_x.sql": "BEGIN; ALTER TABLE orders ADD COLUMN a text; SAVEPOINT s; " +
		"ALTER TABLE orders ADD COLUMN b text; ROLLBACK TO SAVEPOINT s; COMMIT;"})
	require.False(t, r.Failed, r.Error)
	var columns string
	require.NoError(t, db.conn.QueryRow(context.Background(), `SELECT coalesce(string_agg(column_name, ','), '')
FROM information_schema.columns WHERE table_name = 'orders' AND column_name IN ('a', 'b')`).Scan(&columns))
	require.Equal(t, "a", columns)
	for _, back := range []string{"ROLLBACK TO s", "ROLLBACK WORK TO SAVEPOINT s", "COMMIT AND CHAIN"} {
		r = rehearse(t, db, map[string]string{"0001_x.sql": "BEGIN; SAVEPOINT s; " + back +
			"; CREATE INDEX CONCURRENTLY x_idx ON orders (status); COMMIT;"})
		require.True(t, r.Failed, back)
		require.Contains(t, r.Error, "cannot run inside a transaction block", back)
	}
}

// Neither may hide what follows: Postgres refuses both files, and so does this.
func TestRehearse_AFileThatNeverEndsACommentOrAStringFails(t *testing.T) {
	db, done := requireDatabase(t, "unterminated")
	defer done()
	for _, file := range []string{
		"SELECT 1; /* a /* b */ DROP TABLE orders;", "SELECT 1; SELECT 'a; DROP TABLE orders;", "SELECT 1; SELECT $x$ a; DROP TABLE orders;",
	} {
		r := rehearse(t, db, map[string]string{"0001_x.sql": file})
		require.True(t, r.Failed, file)
		require.Contains(t, r.Error, "unterminated", file)
	}
	// Data after COPY cannot be read by this check. It has to say so and not wait.
	r := rehearse(t, db, map[string]string{"0001_x.sql": "COPY orders FROM STDIN;"})
	require.True(t, r.Failed)
	require.Contains(t, r.Error, "rows that follow in the file")
}

// What the names say is not what the statement does.
func TestReachesTheServer_ReadsTheStatementAndNotTheNames(t *testing.T) {
	t.Parallel()
	for _, sql := range []string{
		`DROP TABLE "DROP DATABASE x"`, `COMMENT ON TABLE t IS 'ALTER SYSTEM'`, `ALTER TABLE system ADD COLUMN database text`,
	} {
		require.Empty(t, insights.ReachesTheServer(sql, "app", "me", true), sql)
	}
	// A quoted name keeps its case, so this is another database.
	require.Equal(t, "ALTER DATABASE", insights.ReachesTheServer(`ALTER DATABASE "APP" SET lock_timeout = 1`, "app", "me", false))
	require.Empty(t, insights.ReachesTheServer(`ALTER DATABASE APP SET lock_timeout = 1`, "app", "me", false))
}

// The splitter has to end a statement where Postgres ends it.
func TestSplit_ReadsStringsAndCommentsAsPostgresDoes(t *testing.T) {
	t.Parallel()
	for body, want := range map[string][]string{
		`SELECT E'a\'; b'; SELECT 2`:           {`SELECT E'a\'; b'`, `SELECT 2`},
		`SELECT 'a\'; SELECT 2`:                {`SELECT 'a\'`, `SELECT 2`},
		`SELECT 1 /* a /* ; */ ; */; SELECT 2`: {`SELECT 1`, `SELECT 2`},
		`SELECT/**/1`:                          {`SELECT 1`},
		`SELECT a$b$ FROM t; SELECT c$b$`:      {`SELECT a$b$ FROM t`, `SELECT c$b$`},
	} {
		var got []string
		for _, s := range insights.Split("m", body) {
			got = append(got, s.SQL)
		}
		require.Equal(t, want, got, body)
	}
}
