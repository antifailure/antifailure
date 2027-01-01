package insights_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

func TestRecordEdges(t *testing.T) {
	db, done := requireDatabase(t, "record_edges")
	defer done()
	const seed = "CREATE TABLE items(id int,note text); INSERT INTO items SELECT i,'filled' FROM generate_series(1,3)i;"
	const line = "-- antifailure: removes records from "
	const reason = " because stale entries\n"
	const del = "DELETE FROM items WHERE id=1"
	for _, tc := range []struct{ name, setup, sql, want, avoid string }{
		{"allow", "", line + "items" + reason + del, "Warning: public.items lost 1 record", "Failure:"},
		{"empty", "", line + "public.items" + reason + "UPDATE items SET note=NULL", "file says this is intended", "Failure:"},
		{"quoted", `ALTER TABLE items RENAME TO "Test Table";`, line + `"Test Table"` + reason + `DELETE FROM "Test Table"`, "file says this is intended", "Failure:"},
		{"other", "", line + "other" + reason + del, "antifailure: removes records from public.items", "Warning:"},
		{"missing", "", line + "items because   \n" + del, "antifailure: removes records from public.items", "Warning:"},
		{"string", "", "SELECT $$\n" + line + "items" + reason + "$$;" + del, "antifailure: removes records from public.items", "Warning:"},
		{"comment", "", "/*\n" + line + "items" + reason + "*/;" + del, "antifailure: removes records from public.items", "Warning:"},
		{"old", "CREATE TABLE schema_migrations(name text PRIMARY KEY,digest text); INSERT INTO schema_migrations VALUES ('001_old.sql','x');", del, "antifailure: removes records from public.items", "Warning:"},
		{"unrun", "", del, "Failure: public.items", "stale entries"},
		{"failed", "", del, "Failure: public.items", "stale entries"},
		{"qualified", "CREATE SCHEMA other; CREATE TABLE other.items AS TABLE items;", line + "other.items" + reason + "DELETE FROM items; DELETE FROM other.items", "Warning: other.items lost", "Warning: public.items"},
		{"two", "CREATE TABLE other AS TABLE items;", line + "items" + reason + "DELETE FROM items; DELETE FROM other", "Warning: public.items lost", "Warning: public.other"},
		{"both", "CREATE TABLE other AS TABLE items;", line + "items" + reason + line + "other" + reason + "DELETE FROM items; DELETE FROM other", "Warning: public.other lost", "Failure:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := db.conn.Exec(context.Background(), "DROP SCHEMA public CASCADE; DROP SCHEMA IF EXISTS other CASCADE; CREATE SCHEMA public;"+seed+tc.setup)
			require.NoError(t, err)
			files := map[string]string{"002_current.sql": tc.sql}
			if tc.name == "old" {
				files["001_old.sql"] = line + "items" + reason + "SELECT 1"
			}
			if tc.name == "unrun" {
				files["003_note.sql"] = line + "items" + reason
			}
			if tc.name == "failed" {
				files["003_fail.sql"] = line + "items" + reason + "SELECT 1/0"
			}
			r := rehearse(t, db, files)
			if tc.name == "old" && len(r.Pending) != 1 {
				t.Fatal("old migration was not excluded")
			}
			if r.Failed != (tc.name == "failed") || !strings.Contains(r.RecordSummary(), tc.want) || strings.Contains(r.RecordSummary(), tc.avoid) {
				t.Error("unexpected record verdict")
			}
			if tc.name == "two" && !strings.Contains(r.RecordSummary(), "Failure: public.other") {
				t.Error("second table not failed")
			}
		})
	}
}

func TestRecordScope(t *testing.T) {
	db, done := requireDatabase(t, "scope")
	defer done()
	const bare = "-- antifailure: removes records from orders because expired\n"
	const qualified = "-- antifailure: removes records from archive.orders because expired\n"
	const duplicate = "CREATE TABLE public.orders AS TABLE archive.orders;"
	for _, tc := range []struct{ name, setup, sql, want string }{
		{"ambiguous", duplicate, bare + "DELETE FROM public.orders", "Failure: public.orders lost 1 record"},
		{"schema_hint", duplicate, bare + "DELETE FROM archive.orders", "write the schema"},
		{"unique", "", bare + "DELETE FROM archive.orders", "Warning: archive.orders lost 1 record"},
		{"moved", "", "-- antifailure: removes records from other.orders because expired\nCREATE SCHEMA other; ALTER TABLE archive.orders SET SCHEMA other; DELETE FROM other.orders", "Warning: archive.orders lost 1 record"},
		{"moved_elsewhere", "", "-- antifailure: removes records from public.orders because expired\nCREATE SCHEMA other; ALTER TABLE archive.orders SET SCHEMA other; DELETE FROM other.orders", "Failure: archive.orders lost 1 record"},
		{"qualified", duplicate, qualified + "DELETE FROM archive.orders", "Warning: archive.orders lost 1 record"},
		{"other", duplicate, qualified + "DELETE FROM public.orders", "Failure: public.orders lost 1 record"},
		{"empty", "CREATE TABLE public.blank(i int);", "SELECT 1", ""},
		{"words", "", "UPDATE archive.orders SET note=NULL", "column note of archive.orders has 1 fewer filled value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := db.conn.Exec(context.Background(), "DROP SCHEMA public CASCADE; DROP SCHEMA IF EXISTS other CASCADE; CREATE SCHEMA public; DROP SCHEMA IF EXISTS archive CASCADE; CREATE SCHEMA archive; CREATE TABLE archive.orders(note text);INSERT INTO archive.orders VALUES('x');"+tc.setup)
			require.NoError(t, err)
			r := rehearse(t, db, map[string]string{"001_scope.sql": tc.sql})
			got := r.RecordSummary()
			if r.Failed || !strings.Contains(got, tc.want) || tc.want == "" && len(r.Records) != 0 || strings.Contains(got, "became empty") {
				t.Error("unexpected verdict", got)
			}
		})
	}
}

func TestRecordLast(t *testing.T) {
	db, done := requireDatabase(t, "final_records")
	defer done()
	const comment = "-- antifailure: removes records from "
	const why = " because expired\n"
	const seed = "CREATE TABLE orders(note text); INSERT INTO orders VALUES('first'),('second');"
	for _, tc := range []struct{ name, setup, sql, want string }{
		{"sql", seed, "DROP TABLE orders", "Failure: The migration removed the table public.orders, which had 2 rows."},
		{"intended", seed, comment + "public.orders" + why + "DROP TABLE orders", "Warning: The migration removed the table public.orders, which had 2 rows"},
		{"empty", "CREATE TABLE orders(i int)", "DROP TABLE orders", ""},
		{"unicode", "CREATE TABLE café$2(i int);INSERT INTO café$2 VALUES(1)", comment + "CAFé$2" + why + "DELETE FROM café$2", "Warning:"},
		{"utf8_case", "CREATE TABLE ÉTÉ(i int);INSERT INTO ÉTÉ VALUES(1)", comment + "ÉTÉ" + why + "DELETE FROM ÉTÉ", "Warning:"},
		{"schema", `CREATE SCHEMA 文;CREATE TABLE 文."a""b"(i int);INSERT INTO 文."a""b" VALUES(1)`, comment + `文."a""b"` + why + `DELETE FROM 文."a""b"`, "Warning:"},
		{"quoted", `CREATE TABLE "ÄX"(i int);INSERT INTO "ÄX" VALUES(1)`, comment + `"ÄX"` + why + `DELETE FROM "ÄX"`, "Warning:"},
		{"case", `CREATE TABLE "ÄX"(i int);INSERT INTO "ÄX" VALUES(1)`, comment + `"äX"` + why + `DELETE FROM "ÄX"`, "Failure:"},
		{"renamed", seed, "ALTER TABLE orders RENAME note TO memo;UPDATE orders SET memo=NULL", "column note (now renamed) of public.orders has 2 fewer filled values"},
		{"rails", seed, "DROP TABLE orders", "Failure: The migration removed the table public.orders, which had 2 rows."},
		{"partial", seed, "DROP TABLE orders", "Not checked: public.orders, because the migration run stopped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			_, err := db.conn.Exec(ctx, "DROP SCHEMA public CASCADE; CREATE SCHEMA public;"+tc.setup)
			require.NoError(t, err)
			var r insights.Rehearsal
			switch tc.name {
			case "rails":
				r, err = insights.Rehearse(ctx, db.conn, db.watch, db.url, insights.MigrationSet{Tool: insights.ToolRails}, &opaqueApplier{url: db.url, sql: []string{tc.sql}}, 0)
				require.NoError(t, err)
			case "partial":
				r = rehearse(t, db, map[string]string{"001_drop.sql": tc.sql, "002_fail.sql": "SELECT 1/0"})
			default:
				r = rehearse(t, db, map[string]string{"001_change.sql": tc.sql})
			}
			if r.Failed != (tc.name == "partial") || !strings.Contains(r.RecordSummary(), tc.want) || tc.want == "" && len(r.Records) != 0 {
				t.Error("wrong outcome", r.RecordSummary())
			}
		})
	}
}

func TestRecordNamesFromData(t *testing.T) {
	db, done := requireDatabase(t, "renamed_data")
	defer done()
	_, err := db.conn.Exec(context.Background(), `CREATE TABLE t(note text);INSERT INTO t VALUES ('private_fixture')`)
	require.NoError(t, err)
	r := rehearse(t, db, map[string]string{"001_name.sql": `-- antifailure: removes records from t because of private_fixture
DO $$ DECLARE n text; BEGIN SELECT note INTO n FROM t; UPDATE t SET note=NULL; EXECUTE format('ALTER TABLE t RENAME note TO %I',n); EXECUTE format('ALTER TABLE t RENAME TO %I',n||'x'); END $$`})
	if r.Failed || strings.Contains(r.RecordSummary(), "private_fixture") || !strings.Contains(r.RecordSummary(), "column note (now renamed)") {
		t.Fatal("unsafe or missing rename finding")
	}
}
