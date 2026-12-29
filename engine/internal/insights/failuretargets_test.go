package insights

import (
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
}
