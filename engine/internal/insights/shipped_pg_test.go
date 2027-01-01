package insights_test

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

const (
	oldUsers  = "CREATE TABLE users (id serial PRIMARY KEY, fax text, email text);\nCREATE INDEX users_email ON users (email);\n"
	oldDrop   = "ALTER TABLE users DROP COLUMN fax;\n"
	newRename = "ALTER TABLE users RENAME COLUMN email TO address;\n"
)

// tested runs every database check on a copy, as af ci does.
func tested(t *testing.T, name, before string, files, base map[string]string, unreadable string) insights.Full {
	t.Helper()
	if base == nil {
		return testedOn(t, name, before, files, nil)
	}
	b := &insights.Base{SQL: map[string]string{}, Unreadable: unreadable}
	for file, sql := range base {
		b.SQL[pathOf(file)] = strings.TrimSpace(sql)
	}
	return testedOn(t, name, before, files, b)
}

func testedOn(t *testing.T, name, before string, files map[string]string, b *insights.Base) insights.Full {
	t.Helper()
	db, done := requireDatabase(t, "shipped_"+name)
	defer done()
	ctx := context.Background()
	// The template these tests share holds tables. A copy that starts empty does not.
	_, err := db.conn.Exec(ctx, `DO $$ DECLARE t regclass; BEGIN
FOR t IN SELECT c.oid FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
  WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') LOOP
  EXECUTE 'DROP TABLE IF EXISTS ' || t || ' CASCADE';
END LOOP; END $$`)
	require.NoError(t, err)
	if before != "" {
		_, err := db.conn.Exec(ctx, before)
		require.NoError(t, err)
	}
	disk := diskOf(files)
	full, err := insights.Run(ctx, insights.Options{
		Config: insights.Configure(nil), Branch: db.conn,
		Rehearsal: &insights.Target{
			Conn: db.conn, Watch: db.watch, URL: db.url, Set: insights.Discover(disk),
			Applier: &insights.SQLApplier{}, Base: b, Files: disk,
		},
	})
	require.NoError(t, err)
	require.NotNil(t, full.Rehearsal)
	return full
}

// pathOf puts a bare file name into migrations/ and leaves a path alone.
func pathOf(file string) string {
	if strings.Contains(file, "/") {
		return file
	}
	return "migrations/" + file
}

func diskOf(files map[string]string) fstest.MapFS {
	out := fstest.MapFS{}
	for file, sql := range files {
		out[pathOf(file)] = &fstest.MapFile{Data: []byte(sql)}
	}
	return out
}

func pendingNames(full insights.Full) []string {
	out := []string{}
	for _, m := range full.Rehearsal.Pending {
		out = append(out, m.Name)
	}
	return out
}

func saysLeftOut(full insights.Full) string {
	for _, m := range full.Missing {
		if strings.Contains(m, "left out: ") || strings.Contains(m, "counts as new") {
			return m
		}
	}
	return ""
}

// A branch that touched one page was warned about every migration ever merged.
func TestShipped_OnAnEmptyCopyOnlyTheChangeIsTested(t *testing.T) {
	base := map[string]string{"0001_users.sql": oldUsers, "0002_drop.sql": oldDrop}

	none := tested(t, "none", "", base, base, "")
	require.False(t, none.Rehearsal.Failed, none.Rehearsal.Error)
	require.Empty(t, none.Rehearsal.Pending)
	require.Empty(t, none.Rehearsal.Lint)
	require.Empty(t, none.Rehearsal.Statements)
	require.Empty(t, none.Rehearsal.Locks)
	require.Equal(t, "2 old migrations were left out: the base branch already has them, and this copy started empty", saysLeftOut(none))
	for _, m := range none.Missing {
		require.NotContains(t, m, "no ledger table was found", "it says that every file is pending")
	}

	// The new one is tested on the schema the old ones built, also when its
	// number comes before theirs.
	for _, name := range []string{"0003_rename.sql", "0001_a_rename.sql"} {
		files := map[string]string{"0001_users.sql": oldUsers, "0002_drop.sql": oldDrop, name: newRename}
		one := tested(t, "one", "", files, base, "")
		require.False(t, one.Rehearsal.Failed, one.Rehearsal.Error)
		require.Equal(t, []string{name}, pendingNames(one))
		require.Len(t, one.Rehearsal.Statements, 1)
		rules := map[insights.Rule]bool{}
		for _, l := range one.Rehearsal.Lint {
			require.Equal(t, "users", strings.TrimPrefix(l.Table, "public."))
			rules[l.Rule] = true
		}
		require.True(t, rules[insights.RuleRenameColumnInUse], "the new one is still judged")
		require.Contains(t, saysLeftOut(one), "2 old migrations")
	}
}

// Production has not run it, whoever merged it, so the risk is real.
func TestShipped_WithAProductionDatabaseWhatIsPendingIsNew(t *testing.T) {
	files := map[string]string{"0001_users.sql": oldUsers, "0002_drop.sql": oldDrop}
	copied := oldUsers + "CREATE TABLE schema_migrations (name text); INSERT INTO schema_migrations VALUES ('0001_users.sql');"

	full := tested(t, "prod", copied, files, nil, "")
	require.Equal(t, []string{"0002_drop.sql"}, pendingNames(full))
	require.NotEmpty(t, full.Rehearsal.Lint)
	require.Empty(t, saysLeftOut(full))

	// And a copy that holds tables is not empty, even with a base at hand.
	full = tested(t, "tables", copied, files, files, "")
	require.Equal(t, []string{"0002_drop.sql"}, pendingNames(full))
	require.NotEmpty(t, full.Rehearsal.Lint)
	require.Empty(t, saysLeftOut(full))

	// A new project's production can be empty. None of this has run there.
	full = testedOn(t, "bare", "", files, &insights.Base{Production: true, SQL: map[string]string{
		"migrations/0001_users.sql": strings.TrimSpace(oldUsers), "migrations/0002_drop.sql": strings.TrimSpace(oldDrop),
	}})
	require.Len(t, full.Rehearsal.Pending, 2)
	require.NotEmpty(t, full.Rehearsal.Lint)
	require.Empty(t, saysLeftOut(full))
}

func TestShipped_NoWarningIsLostWhenTheBaseIsNoHelp(t *testing.T) {
	files := map[string]string{"0001_users.sql": oldUsers, "0002_drop.sql": oldDrop}

	full := tested(t, "unread", "", files, map[string]string{}, "git said no")
	require.Equal(t, []string{"0001_users.sql", "0002_drop.sql"}, pendingNames(full))
	require.NotEmpty(t, full.Rehearsal.Lint)
	require.Contains(t, saysLeftOut(full), "every migration counts as new on this empty copy")
	require.Contains(t, saysLeftOut(full), "git said no")

	// The change edited the old drop, so it is new, and so is all after it.
	full = tested(t, "edited", "", map[string]string{
		"0001_users.sql": oldUsers, "0002_drop.sql": "ALTER TABLE users DROP COLUMN email;\n", "0003_x.sql": "SELECT 1;\n",
	}, map[string]string{"0001_users.sql": oldUsers, "0002_drop.sql": oldDrop, "0003_x.sql": "SELECT 1;\n"}, "")
	require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
	require.Equal(t, []string{"0002_drop.sql", "0003_x.sql"}, pendingNames(full))
	require.Contains(t, saysLeftOut(full), "1 old migration was left out")

	// It renamed the first file. What follows still needs it, so nothing moves.
	full = tested(t, "renamed", "", map[string]string{"0001_people.sql": oldUsers, "0002_drop.sql": oldDrop}, files, "")
	require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
	require.Len(t, full.Rehearsal.Pending, 2)
}

// A script of the project's own runs every file it does not know, so a .down.sql that comes
// later would take the table away in production. The tools never run one, and a script that
// has passed over one does not either.
func TestRehearse_AScriptRunsAFileThatUndoesAMigration(t *testing.T) {
	const up, down, late = "9_users.up.sql", "9_users.down.sql", "10_late.up.sql"
	byName := func(names ...string) string {
		return "CREATE TABLE schema_migrations (name text); INSERT INTO schema_migrations VALUES ('" + strings.Join(names, "'), ('") + "');"
	}
	files := map[string]string{up: oldUsers, down: "DROP TABLE users;\n", late: "CREATE TABLE late (id int);\n"}
	only := func(names ...string) map[string]string {
		out := map[string]string{}
		for _, name := range names {
			out[name] = files[name]
		}
		return out
	}
	const passes, unknown = insights.UndoLeftOut, insights.UndoMayRun + down
	for name, c := range map[string]struct {
		history, unreadable string
		base                map[string]string
		pending             []string
		note                string
		missed              int
	}{
		"the first one":                {byName(up), "", only(up), []string{late, down}, "", 0},
		"it has passed over one":       {byName(up), "", only(up, down), []string{late}, passes, 0},
		"an old one is merged only":    {byName(up, "8_older.up.sql"), "", map[string]string{up: oldUsers, "8_older.up.sql": "SELECT 1;", "8_older.down.sql": "SELECT 1;"}, []string{late}, unknown, 0},
		"it has run one":               {byName(up, "8_older.up.sql", "8_older.down.sql"), "", only(up, "8_older.up.sql", "8_older.down.sql"), []string{late, down}, "", 0},
		"it has not met the last ones": {byName(up), "", only(up, "8_older.up.sql", "8_older.down.sql"), []string{late, "8_older.down.sql", "8_older.up.sql", down}, "", 0},
		"it has run this one":          {byName(up, down), "", map[string]string{up: oldUsers, down: "SELECT 1;"}, []string{late}, "", 1},
		"it writes numbers down":       {"CREATE TABLE schema_migrations (version text); INSERT INTO schema_migrations VALUES ('9');", "", only(up, down), []string{late}, "", 0},
		"a number it does not have":    {"CREATE TABLE schema_migrations (version text); INSERT INTO schema_migrations VALUES ('7');", "", only(up, down), []string{late, down, up}, "", 0},
		"it passed over one, then not": {"CREATE TABLE schema_migrations (version text); INSERT INTO schema_migrations VALUES ('9');", "", map[string]string{up: oldUsers, down: files[down], "11_x.up.sql": "SELECT 1;", "11_x.down.sql": "SELECT 1;"}, []string{late, "11_x.up.sql"}, insights.UndoMayRun + "11_x.down.sql", 0},
		"numbers, and the first one":   {"CREATE TABLE schema_migrations (version text); INSERT INTO schema_migrations VALUES ('9');", "", only(up), []string{late}, "", 1},
		"nobody asked":                 {byName(up), "", nil, []string{late}, unknown, 0},
		"nobody could read the base":   {byName(up), "git said no", map[string]string{}, []string{late}, unknown, 0},
		"golang-migrate never does":    {"CREATE TABLE schema_migrations (version bigint, dirty bool); INSERT INTO schema_migrations VALUES (9, false);", "", only(up), []string{late}, passes, 0},
		"node-pg-migrate can do both":  {"CREATE TABLE pgmigrations (id serial, name varchar(255), run_on timestamp); INSERT INTO pgmigrations (name) VALUES ('9_users');", "", only(up), []string{late}, unknown, 0},
		"node-pg-migrate passed over":  {"CREATE TABLE pgmigrations (id serial, name varchar(255), run_on timestamp); INSERT INTO pgmigrations (name) VALUES ('9_users');", "", only(up, down), []string{late}, passes, 0},
		"it only looks like a tool's":  {"CREATE TABLE schema_migrations (filename text, dirty bool, applied_at timestamptz); INSERT INTO schema_migrations VALUES ('9_users.up.sql');", "", only(up), []string{late, down}, "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			change := maps.Clone(files)
			if _, older := c.base["8_older.up.sql"]; older {
				change["8_older.up.sql"], change["8_older.down.sql"] = "SELECT 1;", "SELECT 1;"
			}
			if _, newer := c.base["11_x.up.sql"]; newer {
				change["11_x.up.sql"], change["11_x.down.sql"] = "SELECT 1;", "SELECT 1;"
			}
			full := tested(t, "down", oldUsers+c.history, change, c.base, c.unreadable)
			require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
			require.Equal(t, c.pending, pendingNames(full))
			said := slices.IndexFunc(full.Missing, func(note string) bool { return strings.HasPrefix(note, "what undoes a migration") })
			require.Equal(t, c.note != "", said >= 0, full.Missing)
			if said >= 0 {
				require.Equal(t, c.note, full.Missing[said])
			}
			require.Len(t, full.Rehearsal.Files(diskOf(change), nil).Missed([]string{"migrations/" + down}, full.Rehearsal), c.missed)
		})
	}
}

// Without a production database there is no history to ask. The first .down.sql of a project,
// for a migration that has run, can then be one that its own script runs.
func TestShipped_TheFirstFileThatUndoesAnOldMigrationIsNamed(t *testing.T) {
	const up, down, next, back = "0001_users.up.sql", "0001_users.down.sql", "0002_late.up.sql", "0002_late.down.sql"
	files := map[string]string{up: oldUsers, down: "DROP TABLE users;\n", next: "CREATE TABLE late (id int);\n", back: "-- nothing to undo\n"}
	for _, c := range []struct {
		base, change []string
		note         string
	}{
		{[]string{up}, []string{down}, insights.UndoMayRun + down},
		{[]string{up}, []string{next, back}, insights.UndoLeftOut},
		{[]string{up, next, back}, []string{down}, insights.UndoLeftOut},
		{[]string{up, next}, []string{back}, insights.UndoLeftOut},
	} {
		base, change := map[string]string{}, map[string]string{}
		for _, name := range c.base {
			base[name], change[name] = files[name], files[name]
		}
		for _, name := range c.change {
			change[name] = files[name]
		}
		full := tested(t, "firstundo", "", change, base, "")
		require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
		require.Contains(t, full.Missing, c.note, "%v on %v", c.change, c.base)
	}
}

// Without a production database the copy holds what the base branch's own migrations make. A
// table called migrations among that is no history, and no reason to run what undoes them.
func TestShipped_ATableThatAMigrationMadeIsNoHistory(t *testing.T) {
	const up, down, next, back = "0001_init.up.sql", "0001_init.down.sql", "0002_note.up.sql", "0002_note.down.sql"
	for _, table := range []string{
		"CREATE TABLE schema_migrations (name text PRIMARY KEY, applied_at timestamptz);\n",
		"CREATE TABLE schema_migrations (version text);\n",
		"CREATE TABLE migrations (id int, name text);\n",
	} {
		base := map[string]string{up: table + oldUsers, down: "DROP TABLE IF EXISTS users;\n"}
		same := tested(t, "made", "", base, base, "")
		require.Empty(t, pendingNames(same), table)
		change := maps.Clone(base)
		change[next], change[back] = "ALTER TABLE users ADD COLUMN note text;\n", "ALTER TABLE users DROP COLUMN IF EXISTS note;\n"
		full := tested(t, "made", "", change, base, "")
		require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
		require.Equal(t, []string{next}, pendingNames(full), table)
		require.Contains(t, full.Missing, insights.UndoLeftOut)

		// The check with the previous release asks a copy of its own.
		db, done := requireDatabase(t, "madeagain")
		_, err := db.conn.Exec(t.Context(), "DROP TABLE IF EXISTS schema_migrations, migrations CASCADE;"+table)
		require.NoError(t, err)
		set := full.Rehearsal.Files(diskOf(change), nil)
		applied, err := set.Applied(t.Context(), db.conn)
		require.NoError(t, err)
		require.Equal(t, []string{up, next}, namesOf(set.Pending(applied)), table)
		done()
	}
}

// A script can run files that somebody copied from a tool. It sends all of each file, so what
// stands below the second line runs in production too, whatever it is.
func TestRehearse_AScriptRunsAFileWithTheLinesOfATool(t *testing.T) {
	const late = "%s\nCREATE TABLE late (id int);\n%s\n-- DROP TABLE late;\n\nALTER TABLE users DROP COLUMN email;\n"
	const byName = "CREATE TABLE schema_migrations (name text); INSERT INTO schema_migrations VALUES ('0001_users.sql');"
	const sqlx = "CREATE TABLE _sqlx_migrations (version bigint PRIMARY KEY, description text, installed_on timestamptz, success bool, checksum bytea, execution_time bigint); INSERT INTO _sqlx_migrations (version, success) VALUES (1, true);"
	for name, c := range map[string]struct{ up, down, history string }{
		"sqlx sends dbmate's files whole": {"-- migrate:up", "-- migrate:down", sqlx},
		"sqlx, and two headings":          {"-- Up migration", "-- Down migration", sqlx},
		"numbers that are no text":        {"-- migrate:up", "-- migrate:down", "CREATE TABLE schema_migrations (version bigint); INSERT INTO schema_migrations VALUES (1);"},
		"node-pg-migrate":                 {"-- Up Migration", "-- Down Migration", byName},
		"dbmate":                          {"-- migrate:up", "-- migrate:down", byName},
		"goose":                           {"-- +goose Up", "-- +goose Down", byName},
		"sql-migrate":                     {"-- +migrate Up", "-- +migrate Down", byName},
		"names in the column for numbers": {"-- migrate:up", "-- migrate:down", "CREATE TABLE schema_migrations (version varchar); INSERT INTO schema_migrations VALUES ('0001_users.sql');"},
		"numbers, and more than dbmate":   {"-- migrate:up", "-- migrate:down", "CREATE TABLE schema_migrations (version text, applied_at timestamptz); INSERT INTO schema_migrations VALUES ('0001', now());"},
	} {
		t.Run(name, func(t *testing.T) {
			base := map[string]string{"0001_users.sql": c.up + "\n" + oldUsers}
			change := maps.Clone(base)
			change["0002_late.sql"] = fmt.Sprintf(late, c.up, c.down)
			full := tested(t, "lines", oldUsers+c.history, change, base, "")
			require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
			require.Equal(t, []string{"0002_late.sql"}, pendingNames(full))
			require.Len(t, full.Rehearsal.Statements, 2)
			require.Contains(t, full.Rehearsal.Statements[1].SQL, "DROP COLUMN email")
			require.Contains(t, full.Missing, insights.UndoRan+"0002_late.sql, because the history of migrations does not show that a tool reads its lines such as -- migrate:up")
			require.NotContains(t, full.Missing, insights.UndoLeftOut)
		})
	}
}

// A project can have moved from a tool to a script, and the table of the tool is still there.
func TestRehearse_WithTwoHistoriesTheFileIsNamed(t *testing.T) {
	const goose = "CREATE TABLE goose_db_version (id serial, version_id bigint, is_applied bool, tstamp timestamp); INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, true), (1, true);"
	const dbmate = "CREATE TABLE schema_migrations (version varchar(128) PRIMARY KEY); INSERT INTO schema_migrations VALUES ('0001');"
	const golangMigrate = "CREATE TABLE schema_migrations (version bigint, dirty bool); INSERT INTO schema_migrations VALUES (1, false);"
	const files = "CREATE SCHEMA IF NOT EXISTS ops; DROP TABLE IF EXISTS ops.applied; CREATE TABLE ops.applied (at timestamptz, file text); INSERT INTO ops.applied (file) VALUES ('%s');"
	inOne := func(up, down string) (base, change map[string]string) {
		base = map[string]string{"0001_users.sql": up + "\n" + oldUsers}
		change = maps.Clone(base)
		change["0002_late.sql"] = up + "\nCREATE TABLE late (id int);\n" + down + "\nALTER TABLE users DROP COLUMN email;\n"
		return base, change
	}
	pair := func(old string) (base, change map[string]string) {
		base = map[string]string{old: oldUsers}
		change = maps.Clone(base)
		change["0002_late.up.sql"], change["0002_late.down.sql"] = "CREATE TABLE late (id int);\n", "ALTER TABLE users DROP COLUMN email;\n"
		return base, change
	}
	gooseBase, gooseChange := inOne("-- +goose Up", "-- +goose Down")
	dbmateBase, dbmateChange := inOne("-- migrate:up", "-- migrate:down")
	numberBase := map[string]string{"0001.sql": dbmateBase["0001_users.sql"]}
	numberChange := map[string]string{"0001.sql": dbmateBase["0001_users.sql"], "0002.sql": dbmateChange["0002_late.sql"]}
	pairBase, pairChange := pair("0001_users.up.sql")
	mixedBase, mixedChange := pair("0001_users.sql")
	for name, c := range map[string]struct {
		history      string
		base, change map[string]string
		note         string
	}{
		"goose alone":                       {goose, gooseBase, gooseChange, insights.UndoLeftOut},
		"goose, and a script's own table":   {goose + fmt.Sprintf(files, "0001_users.sql"), gooseBase, gooseChange, insights.UndoMayRun + "0002_late.sql"},
		"a table that names something else": {goose + fmt.Sprintf(files, "report.sql"), gooseBase, gooseChange, insights.UndoLeftOut},
		"dbmate, and a table of numbers":    {dbmate + "CREATE TABLE migrations (id int); INSERT INTO migrations VALUES (1);", dbmateBase, dbmateChange, insights.UndoMayRun + "0002_late.sql"},
		"goose, and an app's own table":     {goose + "CREATE TABLE migrations (id bigint, name text); INSERT INTO migrations VALUES (1, 'geese going south');", gooseBase, gooseChange, insights.UndoLeftOut},
		"a script with number and title":    {goose + "CREATE SCHEMA ops; CREATE TABLE ops.applied (version int, title text); INSERT INTO ops.applied VALUES (1, 'users');", gooseBase, gooseChange, insights.UndoMayRun + "0002_late.sql"},
		"goose, and a table with an id":     {goose + "CREATE TABLE resources (id serial, name text, label text); INSERT INTO resources (name, label) VALUES ('users', 'Users'), ('orders', 'Orders');", gooseBase, gooseChange, insights.UndoLeftOut},
		"a column called name":              {goose + "CREATE TABLE done (name text, at timestamptz); INSERT INTO done VALUES ('0001_users.sql', now());", gooseBase, gooseChange, insights.UndoMayRun + "0002_late.sql"},
		"columns called t and line":         {goose + "CREATE TABLE done (t timestamptz, line text, value text, key text); INSERT INTO done (line) VALUES ('0001_users.sql');", gooseBase, gooseChange, insights.UndoMayRun + "0002_late.sql"},
		"a list of names":                   {goose + "CREATE TABLE done (name text[]); INSERT INTO done VALUES (ARRAY['0001_users.sql']);", gooseBase, gooseChange, insights.UndoMayRun + "0002_late.sql"},
		"a search that fails":               {goose + "CREATE TABLE done (af_kept_row text, af_file_name text); INSERT INTO done VALUES ('0001_users.sql', '');", gooseBase, gooseChange, insights.UndoMayRun + "0002_late.sql"},
		"goose, and a title without it":     {goose + "CREATE TABLE menu (place int, title text); INSERT INTO menu VALUES (7, 'users'), (1, 'all users');", gooseBase, gooseChange, insights.UndoLeftOut},
		"a script that writes paths down":   {goose + fmt.Sprintf(files, "/app/migrations/0001_users.sql"), gooseBase, gooseChange, insights.UndoMayRun + "0002_late.sql"},
		"dbmate, and an app's own number":   {dbmate + "CREATE TABLE codes (code text); INSERT INTO codes VALUES ('0001');", numberBase, numberChange, insights.UndoLeftOut},
		"golang-migrate alone":              {golangMigrate, pairBase, pairChange, insights.UndoLeftOut},
		"golang-migrate, and a script":      {golangMigrate + fmt.Sprintf(files, "0001_users"), pairBase, pairChange, insights.UndoMayRun + "0002_late.down.sql"},
		"golang-migrate passes over one":    {golangMigrate, mixedBase, mixedChange, insights.UndoLeftOut},
	} {
		t.Run(name, func(t *testing.T) {
			full := tested(t, "twice", oldUsers+c.history, c.change, c.base, "")
			require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
			require.Len(t, full.Rehearsal.Statements, 1, "%v", pendingNames(full))
			said := slices.IndexFunc(full.Missing, func(note string) bool { return strings.HasPrefix(note, "what undoes a migration") })
			require.GreaterOrEqual(t, said, 0, full.Missing)
			require.Equal(t, c.note, full.Missing[said])
		})
	}
}

// golang-migrate and sqlx pass over 0001_users.sql, so a project that has it runs its files
// in some other way, and without a history nobody can say what that does with a .down.sql.
func TestShipped_TheFirstPairOfAScriptIsNamed(t *testing.T) {
	const next, back = "0002_note.up.sql", "0002_note.down.sql"
	base := map[string]string{"0001_users.sql": oldUsers}
	change := map[string]string{"0001_users.sql": oldUsers, next: "ALTER TABLE users ADD COLUMN note text;\n", back: "ALTER TABLE users DROP COLUMN note;\n"}
	full := tested(t, "firstpair", "", change, base, "")
	require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
	require.Equal(t, []string{next}, pendingNames(full))
	require.Contains(t, full.Missing, insights.UndoMayRun+back)
	require.NotContains(t, full.Missing, insights.UndoLeftOut)

	// Once the pair is on the base branch, a later change is not held back by it.
	later := maps.Clone(change)
	later["0003_more.sql"] = "CREATE TABLE more (id int);\n"
	full = tested(t, "firstpair", "", later, change, "")
	require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
	require.NotContains(t, full.Missing, insights.UndoMayRun+back)
}

// Each of the tools keeps a history. A copy with tables and without one was not built by them,
// and a new project's empty database says nothing against them.
func TestRehearse_TablesWithoutAHistoryAreNotFromATool(t *testing.T) {
	const named = insights.UndoMayRun + "0002_note"
	inOne := map[string]string{"0002_note.sql": "-- +goose Up\nCREATE TABLE note (id int);\n-- +goose Down\nDROP TABLE users;\n"}
	pair := map[string]string{"0002_note.up.sql": "CREATE TABLE note (id int);\n", "0002_note.down.sql": "DROP TABLE users;\n"}
	for _, b := range []*insights.Base{nil, {Production: true, SQL: map[string]string{}}} {
		for before, want := range map[string]string{oldUsers: "", "": insights.UndoLeftOut} {
			for _, files := range []map[string]string{inOne, pair} {
				full := testedOn(t, "nohistory", before, files, b)
				require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
				said := slices.IndexFunc(full.Missing, func(note string) bool { return strings.HasPrefix(note, "what undoes a migration") })
				require.GreaterOrEqual(t, said, 0, full.Missing)
				if want == "" {
					require.True(t, strings.HasPrefix(full.Missing[said], named), full.Missing[said])
				} else {
					require.Equal(t, want, full.Missing[said])
				}
			}
		}
	}
}

// dbmate wants a comment about the file above its first line.
func TestRehearse_ANoteAboveTheFirstLineCounts(t *testing.T) {
	const note = "-- antifailure: removes records from users because they left\n"
	for file, meant := range map[string]bool{
		note + "-- migrate:up\nDELETE FROM users;\n-- migrate:down\nSELECT 1;\n":      true,
		"-- migrate:up\nDELETE FROM users;\n-- migrate:down\n" + note + "SELECT 1;\n": false,
		"-- migrate:up\nDELETE FROM users;\n-- migrate:down\n" + note:                 false,
	} {
		full := tested(t, "note", oldUsers+"INSERT INTO users (email) VALUES ('a@example.com'), ('b@example.com');",
			map[string]string{"1_leave.sql": file, "2_next.sql": "-- migrate:up\nSELECT 1;\n-- migrate:down\nSELECT 2;\n"}, nil, "")
		require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
		require.Len(t, full.Rehearsal.Records, 1)
		require.Equal(t, meant, full.Rehearsal.Records[0].Kind == insights.RecordRemoval, file)
	}
}

func TestShipped_AnOldMigrationThatDoesNotApplyFailsTheRehearsal(t *testing.T) {
	files := map[string]string{"0001_users.sql": "ALTER TABLE nowhere ADD COLUMN x int;\n"}
	full := tested(t, "broken", "", files, files, "")
	require.True(t, full.Rehearsal.Failed)
	require.Contains(t, full.Rehearsal.Error, "nowhere")
}

// Two files with one version. The tool's history knows the version alone, so the
// new file used to pass for the old one and nobody ever looked at it.
func TestShipped_ANewFileWithAnOldVersionIsNeverLeftOut(t *testing.T) {
	const drop = "ALTER TABLE users DROP COLUMN fax;\n"
	const golangMigrate = "CREATE TABLE schema_migrations (version bigint, dirty boolean); INSERT INTO schema_migrations VALUES (5, false);"
	for _, c := range []struct {
		tool              insights.Tool
		dir, old, add     string
		history           string
		noteOnAnEmptyCopy bool
	}{
		{insights.ToolFlyway, "db/migration/", "V5__add_users.sql", "V5__drop_fax.sql",
			"CREATE TABLE flyway_schema_history (version text, success bool); INSERT INTO flyway_schema_history VALUES ('5', true);", true},
		{insights.ToolSupabase, "supabase/migrations/", "20240101000000_add_users.sql", "20240101000000_drop_fax.sql",
			"CREATE SCHEMA supabase_migrations; CREATE TABLE supabase_migrations.schema_migrations (version text); INSERT INTO supabase_migrations.schema_migrations VALUES ('20240101000000');", true},
		{insights.ToolSQLDir, "migrations/", "005_add_users.sql", "005_drop_fax.sql",
			"CREATE TABLE schema_migrations (version text); INSERT INTO schema_migrations VALUES ('005');", false},
		{insights.ToolSQLDir, "migrations/", "000005_add_users.up.sql", "000005_drop_fax.up.sql", golangMigrate, false},
		{insights.ToolSQLDir, "migrations/", "5_add_users.up.sql", "5_drop_fax.up.sql", golangMigrate, false},
	} {
		t.Run(string(c.tool)+" "+c.old, func(t *testing.T) {
			base := map[string]string{c.dir + c.old: oldUsers}
			files := map[string]string{c.dir + c.old: oldUsers, c.dir + c.add: drop}
			if c.tool == insights.ToolSupabase {
				base["supabase/config.toml"], files["supabase/config.toml"] = "x", "x"
			}
			clash := func(full insights.Full) bool {
				return slices.ContainsFunc(full.Missing, func(m string) bool {
					return strings.HasPrefix(m, insights.SharedVersion) && strings.Contains(m, c.old+" and "+c.add)
				})
			}

			empty := tested(t, "clash", "", files, base, "")
			require.Equal(t, c.tool, empty.Rehearsal.Tool)
			require.False(t, empty.Rehearsal.Failed, empty.Rehearsal.Error)
			require.Equal(t, []string{c.add}, pendingNames(empty))
			require.Equal(t, c.noteOnAnEmptyCopy, clash(empty))

			copied := tested(t, "clash", oldUsers+c.history, files, base, "")
			require.False(t, copied.Rehearsal.Failed, copied.Rehearsal.Error)
			require.Equal(t, []string{c.add}, pendingNames(copied))
			require.True(t, clash(copied), copied.Missing)

			// With no base to ask, nobody knows which one is new. It still says so.
			lost := tested(t, "clash", oldUsers+c.history, files, map[string]string{}, "git said no")
			require.True(t, slices.ContainsFunc(lost.Missing, func(m string) bool {
				return strings.HasPrefix(m, insights.SharedVersion)
			}), lost.Missing)

			// Both are on the base, so the change has nothing to do with it.
			for _, before := range []string{"", oldUsers + drop + c.history} {
				both := tested(t, "clash", before, files, files, "")
				require.False(t, both.Rehearsal.Failed, both.Rehearsal.Error)
				require.Empty(t, both.Rehearsal.Pending)
				for _, m := range both.Missing {
					require.NotContains(t, m, insights.SharedVersion)
				}
			}
		})
	}
}

// Every old file can count as pending: on a copy that holds only the tables of somebody else, with
// a base branch that cannot be read, or after an old migration was edited. Production has the
// tables of those files, so a change to them is judged as before.
func TestShipped_ATableOfAnOlderFileIsInUse(t *testing.T) {
	files := map[string]string{
		"0001_docs.sql": "CREATE TABLE docs (id bigint PRIMARY KEY, org_id bigint, body text);\nCREATE INDEX docs_org ON docs (org_id);\n",
		"0002_docs.sql": "SET lock_timeout = '3s';\nCREATE INDEX docs_body ON docs (body);\nALTER TABLE docs ALTER COLUMN body SET NOT NULL;\nALTER TABLE docs DROP COLUMN org_id;\n",
	}
	for name, full := range map[string]insights.Full{
		"somebody else's table": tested(t, "foreign", "CREATE SCHEMA auth; CREATE TABLE auth.users (id uuid PRIMARY KEY);", files, nil, ""),
		"an empty copy":         tested(t, "older", "", files, nil, ""),
	} {
		require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
		require.Len(t, full.Rehearsal.Pending, 2, name)
		var rules []insights.Rule
		for _, l := range full.Rehearsal.Lint {
			require.Equal(t, "0002_docs.sql", l.Migration, name)
			rules = append(rules, l.Rule)
		}
		require.Equal(t, []insights.Rule{insights.RuleIndexNotConcurrent, insights.RuleSetNotNull, insights.RuleTenantColumnRemoved}, rules, name)
	}
}
