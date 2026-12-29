package insights_test

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestMissedDiscovery(t *testing.T) {
	set := insights.Discover(fstest.MapFS{"drizzle/meta/_journal.json": file("{"), "migrations/001.sql": file("SELECT 1;")})
	require.Contains(t, set.Reason, "not a journal")
}

func TestMissedConfig(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "supabase/migrations"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "config"), nil, 0600))
	require.NoError(t, os.Symlink("../config", filepath.Join(root, "supabase/config.toml")))
	require.NoError(t, os.WriteFile(filepath.Join(root, "supabase/migrations/20250101000000_init.sql"), []byte("SELECT 1;"), 0600))
	require.Equal(t, insights.ToolSupabase, insights.Discover(os.DirFS(root)).Tool)
}

func TestMissedRepeatable(t *testing.T) {
	const p = "sql/R__views.sql"
	files := map[string]string{"sql/V1__init.sql": "SELECT 1;", p: "SELECT * FROM missing_table;"}
	full := testedOn(t, "missing_repeat", "CREATE TABLE existing(id int);", files, &insights.Base{Production: true, SQL: files})
	require.True(t, full.Rehearsal.Failed)
	require.Contains(t, full.Rehearsal.Error, "missing_table")
}

func TestMissedRecorded(t *testing.T) {
	const p = "sql/R__views.sql"
	const history = "CREATE TABLE flyway_schema_history(installed_rank int,version text,script text,checksum int,success bool); INSERT INTO flyway_schema_history VALUES(1,NULL,'R__views.sql',78787420,true),(2,NULL,'R__views.sql',798974111,true);"
	files := map[string]string{"sql/V1__init.sql": "SELECT 1;", p: "SELECT 2;"}
	full := testedOn(t, "recorded_repeat", history, files, &insights.Base{Production: true, SQL: map[string]string{p: "SELECT 1;"}})
	require.Equal(t, []string{"V1__init.sql"}, pendingNames(full))
	set := insights.Discover(diskOf(files))
	require.Empty(t, set.Missed([]string{p}, full.Rehearsal))
	files[p] = "SELECT 3;"
	changed := testedOn(t, "changed_repeat", history, files, &insights.Base{Production: true, SQL: files})
	require.Equal(t, []string{"V1__init.sql", "R__views.sql"}, pendingNames(changed))
}

func TestMissedFolders(t *testing.T) {
	const good = "db/migrations/001_init.sql"
	const gap = "billing/migrations/002.sql"
	files := map[string]string{good: "SELECT 1;", gap: "SELECT 2;", "reports/01_sales.sql": "SELECT 1;", "reports/02_costs.sql": "SELECT 2;"}
	disk := diskOf(files)
	set := insights.Declared(disk, &schema.Migrations{Dir: "db/migrations"})
	changed := []string{good, gap, "reports/01_sales.sql", "reports/02_costs.sql"}
	r := &insights.Rehearsal{Pending: set.Migrations, Statements: []insights.StatementTiming{{Migration: "001_init.sql"}}}
	require.Equal(t, []insights.SkippedMigration{{Path: gap, Reason: insights.UncheckedFile}}, set.Missed(changed, r))
	custom := insights.Declared(disk, &schema.Migrations{Dir: "schema"})
	require.Equal(t, []insights.SkippedMigration{{Path: "schema/late.sql", Reason: insights.UncheckedFile}}, custom.Missed([]string{"schema/late.sql", "schema/notes.md"}, r))
}

func TestLastDrizzle(t *testing.T) {
	db, done := requireDatabase(t, "last_drizzle")
	defer done()
	ctx := t.Context()
	_, err := db.conn.Exec(ctx, `CREATE SCHEMA drizzle; CREATE TABLE drizzle.__drizzle_migrations(created_at bigint,hash text);
 INSERT INTO drizzle.__drizzle_migrations VALUES (2000,'prior')`)
	require.NoError(t, err)
	const p = "drizzle/001_drop.sql"
	set := insights.Discover(fstest.MapFS{p: file("DROP TABLE users;"), "drizzle/meta/_journal.json": file(`{"entries":[{"when":1500,"tag":"001_drop"}]}`)})
	missed := func() []insights.SkippedMigration {
		r, err := insights.Rehearse(ctx, db.conn, db.watch, db.url, set, &insights.SQLApplier{}, 0)
		require.NoError(t, err)
		return set.Missed([]string{p}, &r)
	}
	gaps := missed()
	require.Len(t, gaps, 1)
	require.Contains(t, string(gaps[0].Reason), "older")
	_, err = db.conn.Exec(ctx, "INSERT INTO drizzle.__drizzle_migrations VALUES (1500,encode(sha256('older-content'::bytea),'hex'))")
	require.NoError(t, err)
	gaps = missed()
	require.Len(t, gaps, 1)
	require.Equal(t, insights.AlreadyApplied, gaps[0].Reason)
	_, err = db.conn.Exec(ctx, "UPDATE drizzle.__drizzle_migrations SET hash=encode(sha256('DROP TABLE users;'::bytea),'hex') WHERE created_at=1500")
	require.NoError(t, err)
	require.Empty(t, missed())
}

func TestLastEmpty(t *testing.T) {
	db, done := requireDatabase(t, "last_empty")
	defer done()
	set := insights.Discover(fstest.MapFS{"migrations/001.sql": file("/* reserved */"), "migrations/002.sql": file(""), "migrations/003.sql": file("INVALID SQL;"), "migrations/004.sql": file("")})
	r, err := insights.Rehearse(t.Context(), db.conn, db.watch, db.url, set, &insights.SQLApplier{}, 0)
	require.NoError(t, err)
	require.True(t, r.Failed)
	require.Equal(t, []insights.SkippedMigration{{Path: "migrations/004.sql", Reason: insights.UncheckedFile}}, set.Missed([]string{"migrations/001.sql", "migrations/002.sql", "migrations/004.sql"}, &r))
}

func TestMissedOpaque(t *testing.T) {
	for _, tool := range []insights.Tool{insights.ToolKnex, insights.ToolRails, insights.ToolDjango, insights.ToolAlembic, insights.ToolSQLDir} {
		set := insights.MigrationSet{Tool: tool}
		r := &insights.Rehearsal{Tool: tool, Applier: "container"}
		require.Empty(t, set.Missed([]string{"migrations/create_orders.sql"}, r), tool)
	}
}

func TestMissedExclusions(t *testing.T) {
	set := insights.MigrationSet{Declared: true, Dir: "db/migrations"}
	for _, p := range []string{"testdata/migrations/001.sql", "vendor/x/migrations/002.sql", "node_modules/migrations/003.sql", "migrations/fixtures/004.sql", ".cache/migrate/005.sql"} {
		require.Empty(t, set.Missed([]string{p}, &insights.Rehearsal{}), p)
	}
}

func TestTouchesMigrationCode(t *testing.T) {
	for p, want := range map[string]bool{
		"internal/database/migrations.go": true, "src/migrations/001_users.ts": true, "db/Migrate.rb": true,
		"internal/cart/total.go": false, "app/migrations/README.md": false, "src/immigration.ts": false,
		"vendor/x/migrations/002.go": false, "node_modules/x/migrate.js": false, "": false,
	} {
		require.Equal(t, want, insights.TouchesMigrationCode([]string{"app.go", p}), p)
	}
	require.False(t, insights.TouchesMigrationCode(nil))
}

func TestMissedRestrictedLedger(t *testing.T) {
	db, done := requireDatabase(t, "restrictedledger")
	defer done()
	ctx := t.Context()
	_, err := db.conn.Exec(ctx, `CREATE TABLE schema_migrations(name text,digest text);
 INSERT INTO schema_migrations VALUES('001.sql','old');
 CREATE ROLE test_u15_ledger;
 GRANT USAGE ON SCHEMA public TO test_u15_ledger;
 GRANT SELECT(name) ON schema_migrations TO test_u15_ledger;
 SET ROLE test_u15_ledger`)
	require.NoError(t, err)
	defer func() {
		_, err := db.conn.Exec(ctx, "RESET ROLE; DROP OWNED BY test_u15_ledger; DROP ROLE test_u15_ledger")
		require.NoError(t, err)
	}()
	_, err = db.conn.Exec(ctx, "SELECT digest FROM schema_migrations")
	require.Error(t, err)
	set := insights.Discover(diskOf(map[string]string{"001.sql": "CREATE TABLE users(id int);"}))
	r, err := insights.Rehearse(ctx, db.conn, db.watch, db.url, set, &insights.SQLApplier{}, 0)
	require.NoError(t, err)
	require.Empty(t, r.Pending)
	require.False(t, r.Failed, r.Error)
}

func TestMissedPrisma(t *testing.T) {
	db, done := requireDatabase(t, "prismachecksum")
	defer done()
	ctx := t.Context()
	const p = "prisma/migrations/001_init/migration.sql"
	set := insights.Discover(diskOf(map[string]string{p: "SELECT 1;"}))
	_, err := db.conn.Exec(ctx, `CREATE TABLE _prisma_migrations(migration_name text,finished_at timestamptz);
 INSERT INTO _prisma_migrations VALUES ('001_init',now())`)
	require.NoError(t, err)
	missed := func() []insights.SkippedMigration {
		r, err := insights.Rehearse(ctx, db.conn, db.watch, db.url, set, &insights.SQLApplier{}, 0)
		require.NoError(t, err)
		require.Empty(t, r.Pending)
		return set.Missed([]string{p}, &r)
	}
	require.Empty(t, missed(), "checksum unavailable")
	_, err = db.conn.Exec(ctx, `ALTER TABLE _prisma_migrations ADD COLUMN checksum text;
 UPDATE _prisma_migrations SET checksum=encode(sha256('SELECT 1;'::bytea),'hex');
 INSERT INTO _prisma_migrations VALUES ('001_init',NULL,encode(sha256('SELECT 2;'::bytea),'hex'))`)
	require.NoError(t, err)
	require.Empty(t, missed(), "checksum matches")
	_, err = db.conn.Exec(ctx, "UPDATE _prisma_migrations SET checksum=encode(sha256('SELECT 2;'::bytea),'hex')")
	require.NoError(t, err)
	require.Equal(t, []insights.SkippedMigration{{Path: p, Reason: insights.AlreadyApplied}}, missed())
}

// The list is printed and saved, and a file name can hold a password.
func TestMissedHidesANameThatCanHoldASecret(t *testing.T) {
	t.Parallel()
	set := insights.Discover(fstest.MapFS{"db/migrations/001.sql": file("SELECT 1;")})
	for p, want := range map[string]string{
		"billing/migrations/002_add users.sql":                         "billing/migrations/002_add users.sql",
		"billing/migrations/password=fixture-login.sql":                "billing/migrations/(name hidden)",
		"token=fixture-login/migrations/002.sql":                       "(name hidden)",
		"billing/migrations/sk_" + "live_4eC39HqLyjWDarjtT1zdp7dc.sql": "billing/migrations/(name hidden)",
	} {
		got := set.Missed([]string{p}, nil)
		require.Len(t, got, 1, p)
		require.Equal(t, want, got[0].Path)
	}
}
