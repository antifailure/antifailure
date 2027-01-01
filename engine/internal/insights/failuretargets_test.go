package insights

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

func TestMigrationFailureTargets(t *testing.T) {
	const file = "migrations/0002.sql"
	const sql = `SELECT 'literal;inside';
/* a ;
   b */
ALTER TABLE "Shop"."Orders"
  ALTER COLUMN "Amount" TYPE numeric(6,2),
  ALTER item TYPE varchar(12);
UPDATE public.totals SET n=0 FROM public.orders JOIN other ON true;
SELECT * FROM orders AS o, public.users u
`
	set := MigrationSet{Migrations: []Migration{{Name: "0002.sql", Path: file, SQL: sql}}}
	exact := []FailureTarget{{"Shop", "Orders", "Amount"}, {"Shop", "Orders", "item"}}
	for _, tc := range []struct {
		name, where string
		want        []FailureTarget
	}{
		{"container path", "/app/" + file + ":6", exact},
		{"statement index", "0002.sql statement 2", exact},
		{"table fallback", file + ":7", []FailureTarget{{"public", "totals", ""}, {"public", "orders", ""}, {"", "other", ""}}},
		{"aliased tables", file + ":8", []FailureTarget{{"", "orders", ""}, {"public", "users", ""}}},
		{"no such line", file + ":20", nil},
		{"not a migration", "/app/file.sql:6", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { require.Equal(t, tc.want, set.FailureTargets(tc.where)) })
	}
	set.Migrations = append(set.Migrations, Migration{Path: "other/0002.sql", SQL: sql})
	require.Empty(t, set.FailureTargets("0002.sql:6"))
}

func TestFailureCodeSource(t *testing.T) {
	const where = "002.sql:1"
	const alter = "ALTER TABLE t ALTER c TYPE bigint USING "
	const update = "UPDATE t SET n = "
	want := FailureTarget{Table: "t", Column: "c"}
	require.Equal(t, FailureTarget{Table: "t", Column: "type"}, keyFile(update+"type::int").FailureCodeSource(where, nil))
	for _, expr := range []string{"c::bigint", "trim(c)::bigint", "nullif(c,'')::bigint", "replace(c,'-','')::bigint", "replace(c,' ','')::int", "CAST(btrim(c) AS bigint)", "c::text::pg_catalog.int8"} {
		for _, prefix := range []string{alter, update} {
			require.Equal(t, want, keyFile(prefix+expr).FailureCodeSource(where, nil), prefix+expr)
		}
	}
	for _, tc := range []struct{ name, sql string }{
		{"letters", alter + "replace(c,'INV-','')::bigint"},
		{"digit", update + "trim(replace(c,'0',''))::int"},
		{"replacement", update + "replace(c,'-','a')::int"},
		{"unicode", update + "replace(c,'É','')::int"},
		{"delimiter", update + `replace(c,'-','"')::int`},
		{"where", update + "c::bigint WHERE n IS NULL"},
		{"from", update + "c::bigint FROM m"},
		{"join", update + "c::bigint FROM m JOIN x ON true"},
		{"unknown expression", update + "f(c)::bigint"},
		{"custom cast", update + "c::app.code::bigint"},
		{"custom input", alter + "CAST(c AS code)::bigint"},
		{"custom target", "ALTER TABLE t ALTER c SET DATA TYPE code USING c::bigint"},
		{"two columns", alter + "c::bigint, ALTER d TYPE bigint"},
		{"two statements", "BEGIN; " + alter + "c::bigint"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Empty(t, keyFile(tc.sql).FailureCodeSource(where, nil))
		})
	}
	require.Empty(t, keyFile(alter+"c::bigint").FailureCodeSource("missing.sql:1", nil))
}

func TestBeforeCodeConversion(t *testing.T) {
	const cast = `ALTER TABLE ONLY public."T" ALTER "C" TYPE bigint USING "C"::bigint`
	const where = "002.sql statement 2"
	want := FailureTarget{"public", "T", "C"}
	for _, tc := range []struct{ name, sql string }{
		{"update", `UPDATE "T" SET n=0`},
		{"delete", `DELETE FROM ONLY public."T"`},
		{"insert", `INSERT INTO "T" VALUES ('x')`},
		{"merge", `MERGE INTO "T" USING m ON true WHEN MATCHED THEN DELETE`},
		{"truncate", `TRUNCATE other, "T"`},
		{"copy", `COPY "T" FROM STDIN`},
		{"cte", `WITH d AS (DELETE FROM "T" RETURNING *) SELECT * FROM d`},
		{"do", `DO $$ BEGIN PERFORM f(); END $$`},
		{"call", "CALL f()"},
		{"select", "SELECT f(1)"},
		{"execute", "EXECUTE prepared"},
		{"type", `ALTER TABLE "T" ALTER COLUMN "C" TYPE text`},
		{"rename table", `ALTER TABLE earlier RENAME TO "T"`},
		{"rename column", `ALTER TABLE "T" RENAME COLUMN old TO "C"`},
		{"trigger", `CREATE TRIGGER tr BEFORE UPDATE ON "T" EXECUTE FUNCTION f()`},
		{"unknown", "opaque command"},
		{"create as", "CREATE TABLE other AS SELECT f()"},
		{"later action", `ALTER TABLE "T" ADD COLUMN n int, ALTER "C" TYPE text`},
		{"default call", `ALTER TABLE "T" ADD COLUMN n int DEFAULT f()`},
		{"source added", `ALTER TABLE "T" ADD COLUMN IF NOT EXISTS "C" text`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Empty(t, keyFile(tc.sql+";\n"+cast).FailureCodeSource(where, nil))
		})
	}
	const safe = `-- DELETE FROM "T";
BEGIN; SET LOCAL lock_timeout='2s'; CREATE TABLE other (id int);
CREATE INDEX idx ON "T" ("C"); COMMENT ON TABLE "T" IS 'DELETE;';
ALTER TABLE "T" ADD COLUMN n int, ADD COLUMN note varchar(20); /* CALL f(); */`
	require.Equal(t, want, keyFile(safe+"\n"+cast+";\nCALL f()").FailureCodeSource("/app/migrations/002.sql:5", nil))
}

func TestPendingCodeConversion(t *testing.T) {
	set := keyFile("UPDATE t SET n=c::int")
	write := Migration{Name: "001_clean.sql", Path: "migrations/001_clean.sql", Version: "001_clean", SQL: "UPDATE t SET c=trim(c)"}
	set.Migrations = append([]Migration{write}, set.Migrations...)
	set.Migrations = append(set.Migrations, Migration{Path: "003.sql", SQL: "TRUNCATE t"})
	for _, tc := range []struct {
		name    string
		applied map[string]bool
		want    FailureTarget
	}{
		{"unknown", nil, FailureTarget{}},
		{"pending", map[string]bool{}, FailureTarget{}},
		{"applied", map[string]bool{"001": true}, FailureTarget{Table: "t", Column: "c"}},
		{"already ran", map[string]bool{"001": true, "002": true}, FailureTarget{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, set.FailureCodeSource("002.sql:1", tc.applied))
		})
	}
}

func TestUnreadCodeMigration(t *testing.T) {
	const cast = "UPDATE t SET n=c::int"
	set := Discover(fstest.MapFS{
		"prisma/migrations/001/other":         {},
		"prisma/migrations/002/migration.sql": {Data: []byte(cast)},
		"prisma/migrations/003/other":         {},
	})
	const where = "prisma/migrations/002/migration.sql:1"
	require.Empty(t, set.FailureCodeSource(where, nil))
	require.Equal(t, FailureTarget{Table: "t", Column: "c"}, set.FailureCodeSource(where, map[string]bool{"001": true}))
	require.Len(t, set.Pending(nil), 1, "unreadable files must stay out of replay")

	set = Discover(fstest.MapFS{"migrations/10_cast.up.sql": {Data: []byte(cast)}})
	set.unread = []Migration{{Name: "9_unreadable.up.sql", Path: "migrations/9_unreadable.up.sql"}}
	require.Empty(t, set.FailureCodeSource("migrations/10_cast.up.sql:1", nil), "file 9 runs before file 10")
}

// Two files share a number, and the history holds the number and one of the names.
func TestPending_ANewFileUnderItsOwnNameHasRun(t *testing.T) {
	t.Parallel()
	set := MigrationSet{Tool: ToolSQLDir, Migrations: []Migration{{Name: "005_fax.up.sql", Path: "m/005_fax.up.sql"}},
		clashes: map[string]string{"m/005_fax.up.sql": "both are 005"}, clashesAreNew: true}
	require.Len(t, set.Pending(map[string]bool{"005": true}), 1)
	for _, name := range []string{"005_fax.up.sql", "005_fax.up", "005_fax"} {
		require.Empty(t, set.Pending(map[string]bool{"005": true, name: true}), name)
	}
}

func TestUndoNote_OnlyWhenSomethingWasLeftOut(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]string{
		"-- Adds a name\n-- migrate:up\nSELECT 1;":             "",
		"-- migrate:up\nSELECT 1;\n-- migrate:down\nSELECT 2;": UndoLeftOut,
		"-- migrate:up\nSELECT 1;\n-- migrate:down\n-- none":   "",
		"SELECT 0;\n-- migrate:up\nSELECT 1;\n":                "",
		"SELECT 0;\n-- migrate:up\n-- migrate:down\nSELECT 2;": AboveLeftOut + "1_a.sql",
	} {
		set := Discover(fstest.MapFS{"migrations/1_a.sql": {Data: []byte(body)}})
		set.startedEmpty = true
		require.Equal(t, want, set.undoNote(set.Migrations, nil), body)
		if want == UndoLeftOut {
			set.startedEmpty = false
			require.Equal(t, UndoMayRun+"1_a.sql", set.undoNote(set.Migrations, nil), "a database with tables, and no tool has left its history there")
		}
	}
	pair := Discover(fstest.MapFS{"migrations/1_a.up.sql": {Data: []byte("SELECT 1;")}, "migrations/1_a.down.sql": {Data: []byte("SELECT 2;")}})
	require.Equal(t, UndoMayRun+"1_a.down.sql", pair.undoNote(pair.Migrations, nil))
	pair.startedEmpty = true
	require.Equal(t, UndoLeftOut, pair.undoNote(pair.Migrations, nil))
	require.Empty(t, pair.undoNote(nil, nil), "nothing is pending, and nobody knows what is new")

	// golang-migrate and sqlx take such a file too, and send all of it.
	both := Discover(fstest.MapFS{"migrations/1_a.up.sql": {Data: []byte("-- +goose Up\nSELECT 1;\n-- +goose Down\nSELECT 2;")}})
	both.startedEmpty = true
	require.Equal(t, UndoMayRun+"1_a.up.sql", both.undoNote(both.Migrations, nil))
	require.Equal(t, UndoLeftOut, both.undoNote(both.Migrations, map[string]bool{keptByTool: true, keptProven: true}))

	// One file has no such line, so the others run as a whole.
	set := Discover(fstest.MapFS{"db/migrations/1_a.up.sql": {Data: []byte("SELECT 0;")}, "db/migrations/1_a.down.sql": {Data: []byte("SELECT 0;")},
		"db/migrations/2_b.sql": {Data: []byte("-- Up Migration\nSELECT 1;\n-- Down Migration\n-- SELECT 2;")},
		"db/migrations/3_c.sql": {Data: []byte("-- Up Migration\nSELECT 1;\n-- Down Migration\nSELECT 2;")}})
	set.startedEmpty = true
	require.Equal(t, UndoMayRun+"1_a.down.sql", set.undoNote(set.Migrations[:2], nil), "2_b.sql is not one of a pair, so a script may run all of them")
	require.Equal(t, UndoLeftOut, set.undoNote(set.Migrations[:2], map[string]bool{keptByTool: true, keptProven: true}))
	require.Equal(t, UndoRan+"3_c.sql, because not every numbered file in db/migrations has a line such as -- migrate:up", set.undoNote(set.Migrations, map[string]bool{keptByTool: true, keptProven: true}))
}

// A file that undoes a migration is never left out without a word. Where nobody can tell
// whether a deploy runs it, the note is one that holds the report back.
func TestUndoNote_WhenTheChangeOnlyBringsWhatUndoesAMigration(t *testing.T) {
	t.Parallel()
	const up, down, up2, down2 = "m/1_a.up.sql", "m/1_drop.down.sql", "m/2_b.up.sql", "m/2_b.down.sql"
	set := MigrationSet{Tool: ToolSQLDir, Dir: "m", startedEmpty: true, ups: map[string]string{"1": "1_a.up.sql", "2": "2_b.up.sql"},
		undoing: []Migration{{Name: "1_drop.down.sql", Path: down, SQL: "SELECT 1;"}, {Name: "2_b.down.sql", Path: down2, SQL: "SELECT 2;"}}}
	base := func(files ...string) *Base {
		b := &Base{SQL: map[string]string{}}
		for _, p := range files {
			b.SQL[p] = "SELECT " + p[2:3] + ";"
		}
		return b
	}
	history := func(entries ...string) map[string]bool {
		out := map[string]bool{}
		for _, e := range entries {
			out[e] = true
		}
		return out
	}
	for name, c := range map[string]struct {
		base    *Base
		applied map[string]bool
		want    string
	}{
		"the project keeps such files":             {base(up, down, up2), nil, UndoLeftOut},
		"one of them is edited":                    {&Base{SQL: map[string]string{up: "", down: "SELECT 9;", up2: "", down2: "SELECT 2;"}}, nil, UndoLeftOut},
		"both are there already":                   {base(up, down, up2, down2), nil, ""},
		"the first ones, for old migrations":       {base(up, up2), nil, UndoMayRun + "2_b.down.sql and 1 more"},
		"one for an old migration, one for a new":  {base(up), nil, UndoMayRun + "1_drop.down.sql"},
		"all of it is new":                         {base(), nil, UndoLeftOut},
		"a tool, and the first ones":               {base(up, up2), history(keptByTool, keptProven), UndoLeftOut},
		"a script that has passed over one":        {base(up, down, up2), history(keptByScript, "1_a.up.sql"), UndoMayRun + "2_b.down.sql"},
		"it has, and the change brings none":       {base(up, down, up2, down2), history(keptByScript, "1_a.up.sql"), ""},
		"numbers do not say which file has run":    {base(up, down, up2), history(keptByScript, "001"), UndoMayRun + "2_b.down.sql"},
		"a script, and nobody could read the base": {nil, history(keptByScript, "1_a.up.sql", "2_b.up.sql"), UndoMayRun + "2_b.down.sql and 1 more"},
		"a script that has run one runs them":      {nil, history(keptByScript, "1_drop.down.sql"), ""},
		"a script that has not met one runs them":  {base(up, up2, down2), history(keptByScript, "1_a.up.sql"), ""},
	} {
		set.base = c.base
		require.Equal(t, c.want, set.undoNote(nil, c.applied), name)
	}
}

// The check with the previous release works on a copy of its own.
func TestFiles_PicksWhatTheRehearsalPicked(t *testing.T) {
	t.Parallel()
	disk := fstest.MapFS{"db/changes/1_a.up.sql": {Data: []byte("SELECT 1;")}, "db/changes/1_a.down.sql": {Data: []byte("SELECT 2;")}}
	applied := map[string]bool{keptByScript: true, "1_a.up.sql": true}
	r := &Rehearsal{applied: applied, base: &Base{SQL: map[string]string{"db/changes/1_a.up.sql": "SELECT 1;"}}}
	pending := r.Files(disk, nil).Pending(applied)
	require.Len(t, pending, 1)
	require.Equal(t, "1_a.down.sql", pending[0].Name)
	require.Empty(t, (*Rehearsal)(nil).Files(disk, nil).Pending(applied))
}

// Files with a number in front can also be a list of reports. A history shows that they are not.
func TestMissed_ADirectoryWithAHistoryHoldsMigrations(t *testing.T) {
	t.Parallel()
	const added = "db/changes/3_c.sql"
	set := Discover(fstest.MapFS{"db/changes/1_a.sql": {Data: []byte("SELECT 1;")}, "db/changes/2_b.sql": {Data: []byte("SELECT 1;")}, added: {Data: []byte("SELECT 1;")}})
	require.Equal(t, "db/changes", set.Dir)
	changed := []string{added, "db/changes/3_notes.md", "db/changes/README.md", "db/changes/schema.sql", "db/reports/4_d.sql"}
	for _, keeper := range []string{keptByTool, keptByScript} {
		require.Equal(t, []SkippedMigration{{added, UncheckedFile}}, set.Missed(changed, &Rehearsal{applied: map[string]bool{keeper: true}}), keeper)
	}
	require.Empty(t, set.Missed(changed, &Rehearsal{}))
	require.Empty(t, set.Missed(changed, nil))
}

// What the tools do with a DROP COLUMN in what undoes a migration: every tool was run on every
// combination of these files. Left out means that a deploy does not run it. Where a tool
// refuses the files or passes over them, they are not its files.
func TestProofs_EveryTableWithEveryFormAndEveryLine(t *testing.T) {
	t.Parallel()
	const sqlx = "checksum bytea, description text, execution_time bigint, installed_on timestamp with time zone, success boolean, version bigint"
	const goose = "id integer, is_applied boolean, tstamp timestamp without time zone, version_id bigint"
	const sqlMigrate = "applied_at timestamp with time zone, id text"
	leftOut := map[string][]string{
		"dirty boolean, version bigint": {"pairs none", "both none", "single dbmate"},
		sqlx:                            {"pairs none", "both none"},
		"version character varying":     {"single dbmate", "only up dbmate"},
		goose:                           {"single goose", "only up goose"},
		sqlMigrate:                      {"single sql-migrate", "only up sql-migrate"},
		nodePgMigrate:                   {"single node-pg-migrate", "only up node-pg-migrate"},
		// None of these is the history of a tool, however close it comes.
		"name text": nil, "version text": nil, "version bigint": nil, "id integer, name text": nil,
		"applied_at timestamp with time zone, version character varying":    nil,
		"applied_at timestamp with time zone, dirty boolean, filename text": nil,
		"dirty boolean, version text":                                       nil,
		"id integer, is_applied boolean, version_id bigint":                 nil,
		"applied_at timestamp without time zone, id text":                   nil,
		"id integer, name text, run_on timestamp without time zone":         nil,
		goose + ", x text": nil,
	}
	lines := map[string][2]string{"none": {}, "dbmate": {"-- migrate:up\n", "-- migrate:down\n"}, "goose": {"-- +goose Up\n", "-- +goose Down\n"},
		"sql-migrate": {"-- +migrate Up\n", "-- +migrate Down\n"}, "node-pg-migrate": {"-- Up Migration\n", "-- Down Migration\n"}}
	forms := map[string][2]string{"single": {"0001_users.sql", "0002_late.sql"}, "only up": {"0001_users.up.sql", "0002_late.up.sql"},
		"pairs": {"0001_users.up.sql", "0002_late.up.sql"}, "both": {"0001_users.sql", "0002_late.up.sql"}}
	const drops = "ALTER TABLE users DROP COLUMN email"
	for columns, out := range leftOut {
		for line, l := range lines {
			for form, names := range forms {
				what := form + " " + line
				if line == "none" && (form == "single" || form == "only up") {
					continue // nothing undoes anything
				}
				body := func(up, down string) string {
					if line == "none" {
						return up
					}
					return l[0] + up + l[1] + down
				}
				files := fstest.MapFS{"migrations/" + names[0]: {Data: []byte(body("CREATE TABLE users (id int);\n", "SELECT 1;\n"))}}
				base := &Base{SQL: map[string]string{"migrations/" + names[0]: string(files["migrations/"+names[0]].Data)}}
				files["migrations/"+names[1]] = &fstest.MapFile{Data: []byte(body("CREATE TABLE late (id int);\n", drops+";\n"))}
				if form == "pairs" || form == "both" {
					files["migrations/0002_late.down.sql"] = &fstest.MapFile{Data: []byte(body(drops+";\n", "SELECT 1;\n"))}
				}
				for _, table := range []string{"schema_migrations", "goose_db_version", "_sqlx_migrations"} {
					set := Discover(files)
					set.base = base
					entries := map[string]bool{"0001": true}
					if strings.Contains(columns, "name") || strings.Contains(columns, "id text") {
						entries = map[string]bool{names[0]: true}
					}
					set.judge(keptTable{table: table, columns: columns, numbers: strings.Contains(columns, "version")}, entries)
					pending := set.Pending(entries)
					ran := false
					for _, m := range pending {
						for _, st := range m.Statements() {
							ran = ran || st.SQL == drops
						}
					}
					note := set.undoNote(pending, entries)
					if slices.Contains(out, what) {
						require.False(t, ran, "%s, %s", columns, what)
						require.Equal(t, UndoLeftOut, note, "%s, %s", columns, what)
						continue
					}
					require.NotEqual(t, UndoLeftOut, note, "%s, %s in %s", columns, what, table)
					require.True(t, ran || strings.HasPrefix(note, UndoMayRun), "%s, %s in %s: it did not run, and the report says %q", columns, what, table, note)
				}
			}
		}
	}
}
