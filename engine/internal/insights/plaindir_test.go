package insights_test

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func statementsOf(set insights.MigrationSet) (out []string) {
	for _, m := range set.Migrations {
		for _, st := range m.Statements() {
			out = append(out, st.SQL)
		}
	}
	return out
}

func namesOf(migrations []insights.Migration) (out []string) {
	for _, m := range migrations {
		out = append(out, m.Name)
	}
	return out
}

// What each tool sends on a deploy, as its own source reads the file.
func TestStatements_LeaveOutWhatUndoesAMigration(t *testing.T) {
	t.Parallel()
	const add, undo = "ALTER TABLE users ADD nickname text", "ALTER TABLE users DROP nickname"
	const fn = "CREATE FUNCTION f() RETURNS int LANGUAGE plpgsql AS $$\nBEGIN\n  -- migrate:down;\n  RETURN 1;\nEND $$"
	for name, c := range map[string]struct {
		file string
		want []string
	}{
		"dbmate":                                  {"-- migrate:up\n" + add + ";\n\n-- migrate:down\n" + undo + ";\n", []string{add}},
		"dbmate without a semicolon":              {"--migrate:up\n" + add + "\n--migrate:down transaction:false\n" + undo, []string{add}},
		"dbmate with more than one part":          {"-- migrate:up\n" + add + "\n-- migrate:down\n" + undo + "\n-- migrate:up\n" + fn + ";\n-- migrate:down\nDROP FUNCTION f()", []string{add, fn}},
		"dbmate with nothing to do":               {"-- migrate:up\n-- migrate:down\n" + undo + ";\n", nil},
		"dbmate with a note on top":               {"-- Adds a name. It goes down again below.\n-- migrate:up\n" + add + ";\n-- migrate:down\n" + undo, []string{add}},
		"goose":                                   {"-- +goose Up\n-- +goose StatementBegin\n" + fn + ";\n-- +goose StatementEnd\n" + add + ";\n-- +goose DOWN --\n" + undo + ";", []string{fn, add}},
		"goose with another tool's words":         {"-- +goose Up\n-- Up migration\n" + add + ";\n-- Down migration\n" + fn + ";\n-- +goose Down\n" + undo + ";", []string{add, fn}},
		"sql-migrate":                             {"-- +migrate Up notransaction\n" + add + ";\n-- +migrate Down notransaction\n" + undo + ";", []string{add}},
		"node-pg-migrate":                         {"-- Up Migration\n" + add + ";\n\n-- Down Migration\n" + undo + ";", []string{add}},
		"node-pg-migrate with more words":         {"--- Up Migration ---\n" + add + ";\n-- Down Migration: takes the name away again\n" + undo + ";", []string{add}},
		"node-pg-migrate with a note in the undo": {"-- Down Migration\n-- Up migration goes first in production\n" + add + ";\n-- Down Migration\n-- Up Migration\n" + fn + ";", []string{add, fn}},
		"node-pg-migrate reads the first lines":   {"-- Up Migration\n" + add + ";\n-- Down Migration\n-- Up migration named it wrong\n" + undo + ";", []string{add}},
		"a statement above the first line":        {"SET lock_timeout = '5s';\n-- +migrate Up\n" + add + ";\n-- +migrate Down\n" + undo + ";", []string{add}},
		"lines that end as on Windows":            {"-- migrate:up\r\n" + add + ";\r\n-- migrate:down\r\n" + undo + ";\r\n", []string{add}},
		"a file without parts":                    {"-- migrate:down is not used here\n" + add + ";\n-- Down migration\n" + undo + ";", []string{add, undo}},
	} {
		found := insights.Discover(fstest.MapFS{"db/migrations/0001_name.sql": file(c.file)})
		require.Equal(t, c.want, statementsOf(found), name)
		require.Equal(t, c.file, found.Migrations[0].SQL, "%s: the file itself stays as it is", name)
		declared := insights.Declared(fstest.MapFS{"sql/0001_name.sql": file(c.file)}, &schema.Migrations{Dir: "sql"})
		require.Equal(t, c.want, statementsOf(declared), name)
	}
}

// goose and the others take any name that ends in .sql, so one that ends in .up.sql does not
// make a directory one of golang-migrate.
func TestStatements_TheLinesCountBeforeTheNames(t *testing.T) {
	t.Parallel()
	for _, lines := range [][2]string{{"-- migrate:up", "-- migrate:down"}, {"-- +goose Up", "-- +goose Down"}, {"-- +migrate Up", "-- +migrate Down"}, {"-- Up Migration", "-- Down Migration"}} {
		files := fstest.MapFS{}
		for name, n := range map[string]string{"0001_a.up.sql": "1", "0002_b.sql": "2", "0003_scale.down.sql": "3"} {
			files["migrations/"+name] = file(lines[0] + "\nSELECT " + n + ";\n" + lines[1] + "\nSELECT 0;")
		}
		require.Equal(t, []string{"SELECT 1", "SELECT 2", "SELECT 3"}, statementsOf(insights.Discover(files)), lines[0])
	}
}

// These tools send a whole file whatever a comment in it says, so nothing may be left out.
func TestStatements_OtherToolsRunTheWholeFile(t *testing.T) {
	t.Parallel()
	for _, lines := range [][2]string{{"-- migrate:up", "-- migrate:down"}, {"-- +goose Up", "-- +goose Down"}, {"-- +migrate Up", "-- +migrate Down"}, {"-- Up Migration", "-- Down Migration"}} {
		body := lines[0] + "\nSELECT 1;\n" + lines[1] + "\n-- SELECT 0;\n\n-- Fill the new column\nSELECT 2;"
		for name, files := range map[string]fstest.MapFS{
			"a script of the project": {"migrations/0001_a.sql": file("SELECT 0;"), "migrations/0002_b.sql": file(body)},
			"golang-migrate or sqlx":  {"migrations/0001_a.up.sql": file("SELECT 0;\n" + body), "migrations/0001_a.down.sql": file("SELECT 3;")},
			"names without a number":  {"migrations/a.sql": file("SELECT 0;"), "migrations/b.sql": file(body)},
			"nothing on the way back": {"migrations/0001_a.sql": file("SELECT 0;\n" + lines[0] + "\nSELECT 1;\nSELECT 2;\n" + lines[1] + "\n-- SELECT 3;")},
		} {
			require.Equal(t, []string{"SELECT 0", "SELECT 1", "SELECT 2"}, statementsOf(insights.Discover(files)), "%s: %s", name, lines[0])
		}
		// Only the files with a number say whose directory it is.
		require.Equal(t, []string{"SELECT 1", "SELECT 5"}, statementsOf(insights.Discover(fstest.MapFS{
			"migrations/0001_a.sql": file(body), "migrations/views.sql": file("SELECT 5;")})), lines[0])
	}

	const body = "-- migrate:up\nSELECT 1;\n-- migrate:down\nSELECT 2;"
	for tool, files := range map[insights.Tool]fstest.MapFS{
		insights.ToolPrisma:   {"prisma/migrations/1_a/migration.sql": file(body)},
		insights.ToolSupabase: {"supabase/config.toml": file(""), "supabase/migrations/1_a.down.sql": file(body)},
		insights.ToolFlyway:   {"sql/V1__a.down.sql": file(body)},
		insights.ToolDrizzle:  {"drizzle/0000_a.sql": file(body), "drizzle/meta/_journal.json": file(`{"entries":[{"when":1,"tag":"0000_a"}]}`)},
	} {
		set := insights.Discover(files)
		require.Equal(t, tool, set.Tool)
		require.Equal(t, []string{"SELECT 1", "SELECT 2"}, statementsOf(set), tool)
	}
}

func TestDiscover_LeavesOutFilesThatOnlyUndo(t *testing.T) {
	t.Parallel()
	set := insights.Discover(fstest.MapFS{
		"migrations/000001_users.down.sql": file("DROP TABLE users;"),
		"migrations/000001_users.up.sql":   file("CREATE TABLE users (id int);"),
		"migrations/000002_slow-down.sql":  file("SELECT 1;"),
	})
	require.Equal(t, []string{"000001_users.up.sql", "000002_slow-down.sql"}, namesOf(set.Migrations))
	// A file with the same number has to be the change, whatever it is called.
	named := insights.Discover(fstest.MapFS{"migrations/2_add_name.up.sql": file("SELECT 1;"), "migrations/002_drop_name.down.sql": file("SELECT 1;"),
		"migrations/2_slow-down.sql": file("SELECT 1;")})
	require.Equal(t, []string{"2_add_name.up.sql", "2_slow-down.sql"}, namesOf(named.Migrations))
	for up, down := range map[string]string{"0002_scale.up.sql": "0003_scale.down.sql", "m002_scale.up.sql": "m003_scale.down.sql", "a.up.sql": "b.down.sql",
		"2026-01-05_scale.up.sql": "2026-03-01_scale.down.sql", "1.2_scale.up.sql": "1.3_scale.down.sql"} {
		alone := insights.Discover(fstest.MapFS{"migrations/" + up: file("SELECT 1;"), "migrations/" + down: file("SELECT 1;"),
			"migrations/" + strings.Replace(up, ".up", ".down", 1): file("SELECT 1;")})
		require.Equal(t, []string{up, down}, namesOf(alone.Migrations))
	}
	// Nobody has to be told that a deploy skips it.
	r := &insights.Rehearsal{Pending: set.Migrations, Statements: []insights.StatementTiming{{Migration: "000001_users.up.sql"}, {Migration: "000002_slow-down.sql"}}}
	require.Empty(t, set.Missed([]string{"migrations/000001_users.up.sql", "migrations/000001_users.down.sql"}, r))
	// Where nothing was rehearsed, no file was checked.
	require.Len(t, set.Missed([]string{"migrations/000001_users.down.sql"}, nil), 1)

	set = insights.Discover(fstest.MapFS{"sql/U1__users.sql": file("DROP TABLE users;"), "sql/V1__users.sql": file("CREATE TABLE users (id int);")})
	require.Equal(t, insights.ToolFlyway, set.Tool)
	require.Equal(t, []string{"V1__users.sql"}, namesOf(set.Migrations))
}

// dbmate and a project's own script take the file names as they come. The others sort by
// number. For a directory in antifailure.yaml, the manual promises the order of the names.
func TestDiscover_RunsTheFilesInTheOrderOfTheTool(t *testing.T) {
	t.Parallel()
	numbered := []string{"0_a", "008_b", "9_b", "10_c", "10_d", "011_e", "20260101000000_f", "seed", "views"}
	byName := slices.Sorted(slices.Values(numbered))
	order := func(end, firstLine string) []string {
		files := fstest.MapFS{}
		for _, name := range numbered {
			files["migrations/"+name+end] = file(firstLine + "\nSELECT 1;\n" + strings.Replace(strings.Replace(firstLine, "Up", "Down", 1), "up", "down", 1) + "\nSELECT 2;")
		}
		bare := func(set insights.MigrationSet) []string {
			names := namesOf(set.Migrations)
			for i := range names {
				names[i] = strings.TrimSuffix(names[i], end)
			}
			return names
		}
		require.Equal(t, byName, bare(insights.Declared(files, &schema.Migrations{Dir: "migrations"})), end+firstLine)
		return bare(insights.Discover(files))
	}
	for _, firstLine := range []string{"-- +goose Up", "-- +migrate Up", "-- Up Migration"} {
		require.Equal(t, numbered, order(".sql", firstLine), firstLine)
	}
	require.Equal(t, numbered, order(".up.sql", ""))
	pairs := fstest.MapFS{}
	for _, name := range []string{"9_a.up", "9_a.down", "10_b.up", "10_b.down", "schema"} {
		pairs["migrations/"+name+".sql"] = file("SELECT 1;")
	}
	require.Equal(t, []string{"9_a.up.sql", "10_b.up.sql", "schema.sql"}, namesOf(insights.Discover(pairs).Migrations))
	mixed := insights.Discover(fstest.MapFS{"migrations/9_a.up.sql": file("SELECT 1;"), "migrations/10_b.sql": file("SELECT 1;")})
	require.Equal(t, []string{"10_b.sql", "9_a.up.sql"}, namesOf(mixed.Migrations), "golang-migrate takes no 10_b.sql")
	dotted := insights.Discover(fstest.MapFS{"migrations/9.1_a.up.sql": file("SELECT 1;"), "migrations/10.1_b.up.sql": file("SELECT 1;")})
	require.Equal(t, []string{"10.1_b.up.sql", "9.1_a.up.sql"}, namesOf(dotted.Migrations), "and no 10.1_b.up.sql")
	require.Equal(t, byName, order(".sql", ""))
	require.Equal(t, byName, order(".sql", "-- migrate:up"))
}

func TestFailureTargets_CountsTheLinesOfTheWholeFile(t *testing.T) {
	t.Parallel()
	set := insights.Discover(fstest.MapFS{"db/migrations/0001_names.sql": file(`-- migrate:up
UPDATE users SET name = 'x';
-- migrate:down
UPDATE users SET email = 'y';
-- migrate:up
UPDATE orders SET total = 1;
`)})
	orders := []insights.FailureTarget{{Table: "orders"}}
	require.Equal(t, orders, set.FailureTargets("db/migrations/0001_names.sql:6"))
	require.Equal(t, orders, set.FailureTargets("db/migrations/0001_names.sql statement 2"))
	require.Empty(t, set.FailureTargets("db/migrations/0001_names.sql:4"))
}

// When the app reports an error, the pending migrations are searched for its cause.
func TestFailure_WhatUndoesAMigrationIsNoCause(t *testing.T) {
	t.Parallel()
	search := func(body string) insights.MigrationSet {
		return insights.Discover(fstest.MapFS{"db/migrations/0001_users.sql": file(body)})
	}
	const drop, add = "ALTER TABLE users DROP CONSTRAINT one_mail;\n", "ALTER TABLE users ADD CONSTRAINT one_mail UNIQUE (email);\n"
	none := map[string]bool{}
	require.Empty(t, search("-- migrate:up\n"+drop+"-- migrate:down\n"+add).FailureKey("", "one_mail", "users", false, none))
	require.Equal(t, []insights.FailureTarget{{Table: "users", Column: "email"}},
		search("-- migrate:up\n"+add+"-- migrate:down\n"+drop).FailureKey("", "one_mail", "users", false, none).Columns)

	codes := search(`-- migrate:up
SET lock_timeout = '5s';
-- migrate:down
UPDATE users SET code = 0;
-- migrate:up
CREATE TABLE more (id int);
ALTER TABLE users ALTER code TYPE int USING code::int;
`)
	require.Equal(t, insights.FailureTarget{Table: "users", Column: "code"},
		codes.FailureCodeSource("db/migrations/0001_users.sql statement 3", none))
}

// A copy of production on which the tool itself has run every migration but the last. The
// tables are the ones each tool creates.
func TestRehearse_RunsWhatTheMigrationToolWouldRun(t *testing.T) {
	const users, name, late = "CREATE TABLE users (id int PRIMARY KEY, email text);\n", "ALTER TABLE users ADD name text;\n", "ALTER TABLE users ADD nickname text;\n"
	parts := func(up, down, change string) *fstest.MapFile {
		return file(up + "\n" + change + down + "\nDROP TABLE users;\n")
	}
	pairs := fstest.MapFS{
		"migrations/000001_users.up.sql": file(users), "migrations/000001_users.down.sql": file("DROP TABLE users;"),
		"migrations/000002_name.up.sql": file(name), "migrations/000002_name.down.sql": file("DROP TABLE users;"),
		"migrations/000003_late.up.sql": file(late), "migrations/000003_late.down.sql": file("DROP TABLE users;"),
	}
	inOneFile := func(up, down string) fstest.MapFS {
		return fstest.MapFS{"db/migrations/00001_users.sql": parts(up, down, users), "db/migrations/00002_name.sql": parts(up, down, name), "db/migrations/00003_late.sql": parts(up, down, late)}
	}
	for tool, c := range map[string]struct {
		history string
		files   fstest.MapFS
		pending string
	}{
		"golang-migrate": {`CREATE TABLE schema_migrations (version bigint NOT NULL PRIMARY KEY, dirty boolean NOT NULL);
			INSERT INTO schema_migrations VALUES (2, false)`, pairs, "000003_late.up.sql"},
		"sqlx": {`CREATE TABLE _sqlx_migrations (version bigint PRIMARY KEY, description text NOT NULL, installed_on timestamptz NOT NULL DEFAULT now(),
				success boolean NOT NULL, checksum bytea NOT NULL, execution_time bigint NOT NULL);
			INSERT INTO _sqlx_migrations SELECT n, 'x', now(), true, '', 1 FROM generate_series(1, 2) n`, pairs, "000003_late.up.sql"},
		"goose": {`CREATE TABLE goose_db_version (id integer PRIMARY KEY GENERATED BY DEFAULT AS IDENTITY, version_id bigint NOT NULL,
				is_applied boolean NOT NULL, tstamp timestamp NOT NULL DEFAULT now());
			INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, true), (1, true), (2, true)`,
			inOneFile("-- +goose Up", "-- +goose Down"), "00003_late.sql"},
		"dbmate": {`CREATE TABLE schema_migrations (version varchar PRIMARY KEY);
			INSERT INTO schema_migrations VALUES ('00001'), ('00002')`, inOneFile("-- migrate:up", "-- migrate:down"), "00003_late.sql"},
		"sql-migrate": {`CREATE TABLE gorp_migrations (id text NOT NULL PRIMARY KEY, applied_at timestamptz);
			INSERT INTO gorp_migrations VALUES ('00001_users.sql'), ('00002_name.sql')`, inOneFile("-- +migrate Up", "-- +migrate Down"), "00003_late.sql"},
		"node-pg-migrate": {`CREATE TABLE pgmigrations (id serial PRIMARY KEY, name varchar(255) NOT NULL, run_on timestamp NOT NULL);
			INSERT INTO pgmigrations (name, run_on) VALUES ('00001_users', now()), ('00002_name', now())`,
			inOneFile("-- Up Migration", "-- Down Migration"), "00003_late.sql"},
		"node-pg-migrate with two files": {`CREATE TABLE pgmigrations (id serial PRIMARY KEY, name varchar(255) NOT NULL, run_on timestamp NOT NULL);
			INSERT INTO pgmigrations (name, run_on) VALUES ('000001_users', now()), ('000002_name', now())`, pairs, "000003_late.up.sql"},
	} {
		t.Run(tool, func(t *testing.T) {
			db, done := requireDatabase(t, "migrationtool")
			defer done()
			_, err := db.conn.Exec(t.Context(), "DROP TABLE IF EXISTS users CASCADE; "+users+name+"INSERT INTO users VALUES (1, 'a@example.com', 'A'); "+c.history)
			require.NoError(t, err)
			set := insights.Discover(c.files)
			r, err := insights.Rehearse(t.Context(), db.conn, db.watch, db.url, set, &insights.SQLApplier{}, 0)
			require.NoError(t, err)
			require.False(t, r.Failed, r.Error)
			require.Equal(t, []string{c.pending}, namesOf(r.Pending))
			if tool == "node-pg-migrate with two files" {
				require.Contains(t, r.Missing, insights.UndoMayRun+"000003_late.down.sql and 2 more", "it depends on how the tool is started")
			} else {
				require.Contains(t, r.Missing, insights.UndoLeftOut)
			}
			require.Len(t, r.Lint, 1, "no lock timeout, and nothing about a table that only the undo drops")
			var there string
			require.NoError(t, db.conn.QueryRow(t.Context(), "SELECT concat_ws(' ', id, email, name, nickname IS NULL) FROM users").Scan(&there))
			require.Equal(t, "1 a@example.com A t", there)
		})
	}
}

func TestApplied_ReadsTheNumbersOfAPlainDirectory(t *testing.T) {
	const golangMigrate, dbmate, sqlx = "schema_migrations (version bigint, dirty boolean)", "schema_migrations (version varchar)", "_sqlx_migrations (version bigint)"
	for _, c := range []struct {
		table, rows string
		pending     []string
	}{
		{golangMigrate, "(9, false)", []string{"10_c.sql"}},
		{dbmate, "('8'), ('9')", []string{"10_c.sql"}},
		{dbmate, "('9')", []string{"10_c.sql", "8_a.sql"}},
		{sqlx, "(8), (10)", []string{"9_b.sql"}},
		// The first rows of a table that says nothing about versions.
		{"schema_migrations (id serial)", "(8), (9)", []string{"10_c.sql", "8_a.sql", "9_b.sql"}},
		// Postgres counts the rows, so the number is not the one of a file.
		{"schema_migrations (version serial, file text)", "(8, 'a'), (9, 'b')", []string{"10_c.sql", "8_a.sql", "9_b.sql"}},
		{"schema_migrations (version int GENERATED BY DEFAULT AS IDENTITY, filename text)", "(9, '8_a.sql'), (10, '9_b.sql')", []string{"10_c.sql"}},
		// goose sorts by number, also where no file has a way back.
		{"goose_db_version (id serial, version_id bigint)", "(1, 8)", []string{"9_b.sql", "10_c.sql"}},
	} {
		db, done := requireDatabase(t, "numbers")
		_, err := db.conn.Exec(t.Context(), "CREATE TABLE "+c.table+"; INSERT INTO "+strings.Fields(c.table)[0]+" VALUES "+c.rows)
		require.NoError(t, err)
		files := fstest.MapFS{"migrations/8_a.sql": file("SELECT 1;"), "migrations/9_b.sql": file("SELECT 1;"), "migrations/10_c.sql": file("SELECT 1;")}
		set := insights.Discover(files)
		applied, err := set.Applied(t.Context(), db.conn)
		require.NoError(t, err)
		require.NotNil(t, applied, "%s is a history, also when it does not say which files have run", c.table)
		require.Equal(t, c.pending, namesOf(set.Pending(applied)), "%s %s", c.table, c.rows)

		// The order in a directory that antifailure.yaml names is a promise.
		byName := slices.Sorted(slices.Values(c.pending))
		require.Equal(t, byName, namesOf(insights.Declared(files, &schema.Migrations{Dir: "migrations"}).Pending(applied)), c.table)
		done()
	}

	// 1.2 is a version of its own, and no 1. dbmate only reads what stands before the dot.
	for _, c := range []struct{ line, rows, pending string }{
		{"", "('1'), ('1.1')", "1.2_c.sql"},
		{"-- migrate:up\n", "('1')", ""},
	} {
		db, done := requireDatabase(t, "dotted")
		_, err := db.conn.Exec(t.Context(), "CREATE TABLE schema_migrations (version varchar); INSERT INTO schema_migrations VALUES "+c.rows)
		require.NoError(t, err)
		files := fstest.MapFS{}
		for _, name := range []string{"1_a.sql", "1.1_b.sql", "1.2_c.sql"} {
			files["migrations/"+name] = file(c.line + "SELECT 1;\n")
			if c.line != "" {
				files["migrations/"+name].Data = append(files["migrations/"+name].Data, "-- migrate:down\nSELECT 2;\n"...)
			}
		}
		set := insights.Declared(files, &schema.Migrations{Dir: "migrations"})
		applied, err := set.Applied(t.Context(), db.conn)
		require.NoError(t, err)
		require.Equal(t, c.pending, strings.Join(namesOf(set.Pending(applied)), " "), c.rows)
		done()
	}

	// The lines in the files say more than the table. goose and sql-migrate can give it another
	// name, and dbmate can go on with the one of golang-migrate.
	for _, c := range []struct{ up, down, table, rows, pending string }{
		{"-- +migrate Up", "-- +migrate Down", "migrations (id text, applied_at timestamptz)", "('8_a.sql', now())", "9_b.sql 10_c.sql"},
		{"-- +goose Up", "-- +goose Down", "schema_migrations (id serial, version_id bigint, is_applied boolean, tstamp timestamp)", "(1, 8, true, now())", "9_b.sql 10_c.sql"},
		{"-- migrate:up", "-- migrate:down", "schema_migrations (version bigint, dirty boolean)", "(8, false), (10, false)", "9_b.sql"},
	} {
		db, done := requireDatabase(t, "ownname")
		_, err := db.conn.Exec(t.Context(), "CREATE TABLE "+c.table+"; INSERT INTO "+strings.Fields(c.table)[0]+" VALUES "+c.rows)
		require.NoError(t, err)
		body := file(c.up + "\nSELECT 1;\n" + c.down + "\nSELECT 2;\n")
		set := insights.Discover(fstest.MapFS{"migrations/8_a.sql": body, "migrations/9_b.sql": body, "migrations/10_c.sql": body})
		applied, err := set.Applied(t.Context(), db.conn)
		require.NoError(t, err)
		require.Equal(t, c.pending, strings.Join(namesOf(set.Pending(applied)), " "), c.table)
		for _, m := range set.Pending(applied) {
			require.Len(t, m.Statements(), 1, "%s is the tool's own, so the way back stays out", c.table)
		}
		done()
	}

	first := insights.Discover(fstest.MapFS{"migrations/000_init.sql": file("SELECT 1;"), "migrations/views.sql": file("SELECT 1;")})
	require.Equal(t, []string{"views.sql"}, namesOf(first.Pending(map[string]bool{"000": true})))

	for _, dir := range []string{"migrations/", "database/changes/"} {
		pair := insights.Discover(fstest.MapFS{dir + "2_items.up.sql": file("SELECT 1;"), dir + "2_items.down.sql": file("SELECT 1;")})
		require.Len(t, pair.Migrations, 1, dir)
		for _, name := range []string{"2_items.up.sql", "2_items.up", "2_items"} {
			require.Empty(t, pair.Pending(map[string]bool{name: true}), "%s %s", dir, name)
		}
		require.Len(t, pair.Pending(map[string]bool{"2_items.down": true, "2": true}), 1, dir)
	}
}
