package insights_test

import (
	"context"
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
	} {
		t.Run(string(c.tool), func(t *testing.T) {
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
