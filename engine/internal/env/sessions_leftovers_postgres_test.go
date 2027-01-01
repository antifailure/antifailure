package env

import (
	"context"
	"errors"
	"fmt"
	neturl "net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// notedDB is a database whose planner has notes about real sessions, copied as a provider
// copies a masked database for an environment. It gives the address of the login that the
// application gets.
func notedDB(t *testing.T, owner bool, ddl string) string {
	t.Helper()
	role := "s9_" + strings.ToLower(strings.NewReplacer("/", "", "_", "", ",", "", "-", "", "'", "").Replace(t.Name()))
	role = role[:min(len(role), 40)] + fmt.Sprint(len(role))
	var admin string
	t.Cleanup(func() {
		if admin != "" && owner {
			runSQL(t, admin, "DROP ROLE IF EXISTS "+role)
		}
	})
	golden := seedCandidate(t)
	admin = replaceDatabase(golden, "postgres")
	runSQL(t, golden, ddl)
	runSQL(t, golden, "ANALYZE")
	at, err := neturl.Parse(golden)
	require.NoError(t, err)
	name := strings.TrimPrefix(at.Path, "/")
	branch := name + "_b"
	runSQL(t, admin, "CREATE DATABASE "+branch+" TEMPLATE "+name)
	t.Cleanup(func() { runSQL(t, admin, "DROP DATABASE IF EXISTS "+branch+" WITH (FORCE)") })
	url := replaceDatabase(golden, branch)
	if !owner {
		return url
	}
	runSQL(t, admin, "DROP ROLE IF EXISTS "+role+"; CREATE ROLE "+role+" LOGIN PASSWORD 'test'")
	runSQL(t, url, fmt.Sprintf(`GRANT ALL ON SCHEMA public TO %[1]s; DO $$ DECLARE t record; BEGIN
		FOR t IN SELECT c.oid::regclass AS name, CASE relkind WHEN 'm' THEN 'MATERIALIZED VIEW' ELSE 'TABLE' END AS kind FROM pg_class c
			WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p', 'm') LOOP
		EXECUTE format('ALTER %%s %%s OWNER TO %[1]s', t.kind, t.name); END LOOP; END $$`, role))
	at, err = neturl.Parse(url)
	require.NoError(t, err)
	at.User = neturl.UserPassword(role, "test")
	return at.String()
}

func asSuperuser(t *testing.T, url string) string {
	t.Helper()
	at, err := neturl.Parse(url)
	require.NoError(t, err)
	at.User = neturl.UserPassword("postgres", "test")
	return at.String()
}

// shownValues is every column about which this login is shown a real value.
func shownValues(t *testing.T, url string) (common, bounds int) {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), url)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	require.NoError(t, conn.QueryRow(context.Background(), `SELECT count(*) FILTER (WHERE most_common_vals::text LIKE '%real%'),
		count(*) FILTER (WHERE histogram_bounds::text LIKE '%real%') FROM pg_stats WHERE schemaname = 'public'`).Scan(&common, &bounds))
	return common, bounds
}

const manySessions = `CREATE TABLE app_logins (id text PRIMARY KEY, token text, email text);
	INSERT INTO app_logins SELECT 'real id ' || i, 'real token ' || i, 'real name ' || i % 5 FROM generate_series(1, 300) i;`

// The rows are gone, and what the planner noted about them is not a row. pg_stats shows it
// to the application, most common values and the bounds of the histogram, as they are.
func TestNoRealSessionStaysInTheStatisticsOfABranch(t *testing.T) {
	const manifest = builtManifest + "auth: {sessions: [app_logins, new_logins]}\n"
	for name, ddl := range map[string]string{
		"emptied at once": manySessions,
		"one goes with it, one loses the reference": manySessions + `
			CREATE TABLE notes (login text REFERENCES app_logins ON DELETE CASCADE, body text); INSERT INTO notes SELECT id, token FROM app_logins;
			CREATE TABLE partly (login text REFERENCES app_logins ON DELETE CASCADE, body text); INSERT INTO partly SELECT id, token FROM app_logins; INSERT INTO partly VALUES (NULL, 'mine');
			CREATE TABLE carts (login text REFERENCES app_logins, note text); INSERT INTO carts SELECT id, 'mine' FROM app_logins`,
		"tokens of an account": `CREATE TABLE accounts (provider text, "providerAccountId" text, access_token text, id_token text);
			INSERT INTO accounts SELECT 'google', i, 'real token ' || i, 'real ' || i % 5 FROM generate_series(1, 300) i`,
		"the table above it": manySessions + `CREATE TABLE every (kind text, word text); CREATE TABLE new_logins () INHERITS (every);
			CREATE TABLE another () INHERITS (every); INSERT INTO new_logins SELECT 'real ' || i % 5, 'real ' || i FROM generate_series(1, 300) i`,
		"another table has old ones":    manySessions + `CREATE TABLE apart (w text); INSERT INTO apart SELECT 'mine ' || i FROM generate_series(1, 300) i; ANALYZE apart; DELETE FROM apart;`,
		"a policy that binds the owner": manySessions + `ALTER TABLE app_logins ENABLE ROW LEVEL SECURITY; ALTER TABLE app_logins FORCE ROW LEVEL SECURITY;`,
		"a stored view with other rows": manySessions + `CREATE MATERIALIZED VIEW stored AS SELECT token, email FROM app_logins UNION ALL SELECT 'mine', 'mine'`,
	} {
		for _, owner := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, owner %v", name, owner), func(t *testing.T) {
				url := notedDB(t, owner, ddl)
				common, bounds := shownValues(t, asSuperuser(t, url))
				require.NotZero(t, common, "the control: the values are there before")
				require.NotZero(t, bounds, "the control: the values are there before")
				if !strings.HasPrefix(name, "a policy") || !owner {
					mine, its := shownValues(t, url)
					require.Equal(t, [2]int{common, bounds}, [2]int{mine, its}, "the control: the login of the application is shown them")
				}
				env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
				env.rt.look = func() {
					common, bounds := shownValues(t, asSuperuser(t, url))
					require.Equal(t, [2]int{}, [2]int{common, bounds}, "columns with real most common values, and with real bounds of a histogram")
				}
				_, err := env.o.Up(t.Context())
				require.NoError(t, err)
				require.Contains(t, env.log.snapshot(), "runtime.up")
				require.Equal(t, strings.HasPrefix(name, "a policy"), countRows(t, url, "pg_class WHERE relname = 'app_logins' AND relforcerowsecurity") == 1)
			})
		}
	}
	t.Run("a table that a migration names", func(t *testing.T) {
		url := notedDB(t, true, manySessions+"ALTER TABLE app_logins RENAME TO old_logins")
		env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
		env.rt.look = func() { runSQL(t, url, "ALTER TABLE old_logins RENAME TO new_logins") }
		_, err := env.o.Up(t.Context())
		require.NoError(t, err)
		common, bounds := shownValues(t, url)
		require.Zero(t, common+bounds)
	})
}

// Where the notes cannot be taken again, or not read, nobody can say that they are clean.
func TestABranchWhoseStatisticsCannotBeCleanedIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		ddl, after, says string
		owner            bool
	}{
		"the table had no row left":    {manySessions, "DELETE FROM app_logins", "public.app_logins", true},
		"a stored view without rows":   {manySessions + "CREATE MATERIALIZED VIEW stored AS SELECT token FROM app_logins", "", "public.stored", true},
		"ANALYZE passes over a column": {manySessions, "ALTER TABLE app_logins ALTER token SET STATISTICS 0", "public.app_logins (token)", true},
		"the login is not shown them":  {manySessions + "CREATE TABLE every (token text); ALTER TABLE app_logins INHERIT every", "ALTER TABLE every OWNER TO postgres", "public.every", true},
		"the login may not do it":      {manySessions, "ALTER TABLE app_logins OWNER TO postgres; GRANT SELECT, DELETE, TRUNCATE ON app_logins TO PUBLIC", "public.app_logins", true},
	} {
		t.Run(name, func(t *testing.T) {
			url := notedDB(t, c.owner, c.ddl)
			if c.after != "" {
				runSQL(t, asSuperuser(t, url), c.after)
			}
			env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest+"auth: {sessions: [app_logins]}\n")
			_, err := env.o.Up(t.Context())
			require.Equal(t, "AF-DB-053", string(codeOf(err)))
			require.ErrorContains(t, err, c.says)
			require.NotRegexp(t, "real (id|token|name)", err.Error())
			require.NotContains(t, env.log.snapshot(), "runtime.up")
		})
	}
}

// A function can read any table, and nothing says which. The function is not run, so its
// view keeps what it had, and that is said and not published.
func TestAStoredViewOverAFunctionIsNamedAndNotPublished(t *testing.T) {
	const ddl = storedViews + `CREATE FUNCTION seen() RETURNS SETOF bigint LANGUAGE sql AS 'SELECT held FROM public.app_logins';
		CREATE MATERIALIZED VIEW hides AS SELECT s AS held FROM seen() s;
		CREATE VIEW amid AS SELECT s AS held FROM seen() s; CREATE MATERIALIZED VIEW behind AS SELECT held FROM amid;
		CREATE FUNCTION none_of_them() RETURNS SETOF bigint LANGUAGE sql AS 'SELECT 1::bigint WHERE false';
		CREATE MATERIALIZED VIEW without_rows AS SELECT s AS held FROM none_of_them() s;`
	const manifest = builtManifest + "auth: {sessions: [app_logins]}\n"
	const said = "not cleaned: public.behind, public.hides"
	t.Run("the masked copy", func(t *testing.T) {
		url := seedCandidate(t)
		runSQL(t, url, ddl)
		env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
		_, _, err := env.o.maskDatabase(t.Context(), maskPolicySession(t, env.o), secret.New(url), maskEventsKey(t), maskEventsRules(t), "h1", nil)
		require.NoError(t, err)
		require.Zero(t, countRows(t, url, "hides")+countRows(t, url, "behind"), "every view is filled again there")
	})
	t.Run("an environment", func(t *testing.T) {
		url := seedCandidate(t)
		runSQL(t, url, ddl)
		env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
		up, err := env.o.Up(t.Context())
		require.NoError(t, err)
		require.Equal(t, 1, countRows(t, url, "hides"), "the function was not run")
		lines := strings.Join(up.Sessions.Lines(), "\n")
		require.Contains(t, lines, said)
		require.NotContains(t, lines, "without_rows")
	})
	t.Run("the previous release", func(t *testing.T) {
		url := seedCandidate(t)
		runSQL(t, url, ddl)
		env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
		_, release, err := bringPreviousUp(t, env)
		defer release()
		require.ErrorContains(t, err, said)
		require.NotContains(t, env.log.snapshot(), "runtime.up")
	})
	t.Run("while the previous release runs", func(t *testing.T) {
		url := seedCandidate(t)
		runSQL(t, url, ddl+"ALTER TABLE app_logins RENAME TO old_logins")
		env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
		up, release, err := bringPreviousUp(t, env)
		require.NoError(t, err)
		defer release()
		up.workflows = nil
		got := env.o.migrateUnder(t.Context(), env.s, up, rollingInputs{Set: insights.MigrationSet{Tool: insights.ToolPrisma,
			Migrations: []insights.Migration{{Version: "0001", Name: "0001_a.sql", SQL: "ALTER TABLE old_logins RENAME TO app_logins"}}}})
		require.NotNil(t, got)
		require.Contains(t, got.Reason, said)
	})
	t.Run("a lock was in the way the first time", func(t *testing.T) {
		calls := 0
		was := emptySessionsAt
		t.Cleanup(func() { emptySessionsAt = was })
		emptySessionsAt = func(context.Context, string, personas.SessionRules) (personas.EmptiedSessions, error) {
			if calls++; calls == 1 {
				return personas.EmptiedSessions{Touched: []uint32{1}, Tables: []personas.TableRows{{Table: "public.sessions", Rows: 3}}}, errors.New("a lock was not released")
			}
			return personas.EmptiedSessions{Touched: []uint32{1}, Views: []string{"public.hides"}}, nil
		}
		env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: seedCandidate(t)}, manifest)
		s, err := env.o.open(t.Context(), "test")
		require.NoError(t, err)
		defer s.close()
		got, err := env.o.emptySessionsBy(t.Context(), s, provider.Branch{}, personas.SessionRules{}, true)
		require.NoError(t, err)
		require.Equal(t, []string{"public.hides"}, got.Views)
	})
	for name, refused := range map[string]bool{"published": true, "published, and nothing was there": false} {
		t.Run(name, func(t *testing.T) {
			url := seedCandidate(t)
			runSQL(t, url, ddl)
			if !refused {
				runSQL(t, url, "DELETE FROM app_logins")
			}
			env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
			env.o.opts.Manifest.Database.Golden = &schema.Golden{Storage: "local", StorageURL: t.TempDir()}
			store, err := env.o.goldenStore()
			require.NoError(t, err)
			open, err := env.o.open(t.Context(), "test")
			require.NoError(t, err)
			defer open.close()
			err = env.o.publishGolden(t.Context(), open, store, provider.GoldenVersion{ID: "gv_1", Verified: true}, "{}")
			if refused {
				require.Equal(t, "AF-DB-053", string(codeOf(err)))
				require.ErrorContains(t, err, said)
				listed, err := store.List(t.Context(), "")
				require.NoError(t, err)
				require.Empty(t, listed)
			} else if err != nil {
				// Taking the dump needs a real provider, so it can fail here for another reason.
				require.NotContains(t, err.Error(), "not cleaned: ")
			}
		})
	}
}

// The statistics of the planner keep real values, and a stored view can show them.
func TestAStoredViewOverTheStatisticsIsNamed(t *testing.T) {
	const ddl = `CREATE TABLE app_logins (held bigint); INSERT INTO app_logins SELECT 424242 FROM generate_series(1, 9);
		CREATE TABLE plain (n bigint); INSERT INTO plain SELECT 7 FROM generate_series(1, 9);
		ANALYZE app_logins; ANALYZE plain;
		CREATE MATERIALIZED VIEW shows AS SELECT most_common_vals::text AS v FROM pg_stats WHERE tablename IN ('app_logins', 'plain');
		CREATE MATERIALIZED VIEW mixed AS SELECT most_common_vals::text AS v, (SELECT count(*) FROM app_logins) AS n FROM pg_stats WHERE tablename = 'app_logins';
		CREATE MATERIALIZED VIEW no_rows AS SELECT most_common_vals::text AS v FROM pg_stats WHERE tablename = 'nowhere';
		CREATE MATERIALIZED VIEW counts AS SELECT n FROM plain;`
	const manifest = builtManifest + "auth: {sessions: [app_logins]}\n"
	up := func(t *testing.T, ddl string) string {
		url := seedCandidate(t)
		runSQL(t, url, ddl)
		env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
		up, err := env.o.Up(t.Context())
		require.NoError(t, err)
		require.NotZero(t, countRows(t, url, "shows"), "the control")
		return strings.Join(up.Sessions.Lines(), "\n")
	}
	require.Contains(t, up(t, ddl), "not cleaned: public.mixed, public.shows. ")
	none := strings.Replace(ddl, "INSERT INTO app_logins SELECT 424242 FROM generate_series(1, 9);", "", 1)
	require.NotContains(t, up(t, none), "not cleaned", "there was no session to remove")
}

// The first start removes the rows and stops at another view. The database stays, and the
// next start finds no rows any more. The view over the function still shows them.
func TestAStoredViewIsNamedAlsoAtTheNextStart(t *testing.T) {
	url := seedCandidate(t)
	runSQL(t, url, `CREATE TABLE app_logins (held bigint); INSERT INTO app_logins VALUES (424242); CREATE TABLE gate (open boolean); INSERT INTO gate VALUES (true);
		CREATE FUNCTION seen() RETURNS SETOF bigint LANGUAGE sql AS 'SELECT held FROM public.app_logins';
		CREATE MATERIALIZED VIEW hides AS SELECT s AS held FROM seen() s;
		CREATE FUNCTION through(n bigint) RETURNS bigint LANGUAGE plpgsql AS $$ BEGIN IF NOT (SELECT open FROM public.gate) THEN RAISE 'closed'; END IF; RETURN n; END $$;
		CREATE MATERIALIZED VIEW needs AS SELECT public.through(count(*)) FROM app_logins; UPDATE gate SET open = false`)
	env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest+"auth: {sessions: [app_logins]}\n")
	s, err := env.o.open(t.Context(), "test")
	require.NoError(t, err)
	defer s.close()
	start := func() ([]string, error) {
		done, err := env.o.emptySessions(t.Context(), s, provider.Branch{EnvID: env.o.envID}, nil)
		return done.Views, err
	}
	_, err = start()
	require.ErrorContains(t, err, "public.needs")
	require.Zero(t, countRows(t, url, "app_logins"), "the control: the rows are gone")
	require.Equal(t, 1, countRows(t, url, "hides"), "the control: the view has one")
	runSQL(t, url, "UPDATE gate SET open = true; ALTER MATERIALIZED VIEW hides RENAME TO hides_still")
	for range 2 {
		views, err := start()
		require.NoError(t, err)
		require.Contains(t, views, "public.hides_still")
	}
	runSQL(t, url, "DROP MATERIALIZED VIEW needs; REFRESH MATERIALIZED VIEW hides_still")
	views, err := start()
	require.NoError(t, err)
	require.Empty(t, views)
	require.False(t, env.o.viewsLeft(t.Context(), s, env.o.envID), "it is clean, so nothing is remembered")
}

// From the database to the page that others read, for both times the tables are emptied.
func TestTheReportOfARollingDeployHoldsNoValueOfARow(t *testing.T) {
	const broken = `CREATE FUNCTION refuse(t text) RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN
			IF t IS NULL THEN RAISE EXCEPTION 'nobody has %', (SELECT v FROM public.held); END IF; RETURN true; END $$;
		CREATE TABLE accounts (provider text, "providerAccountId" text, access_token text CHECK (public.refuse(access_token)));
		INSERT INTO accounts VALUES ('google', '7', 'planted')`
	for name, first := range map[string]bool{"before the migrations": true, "after them": false} {
		t.Run(name, func(t *testing.T) {
			url := seedCandidate(t)
			runSQL(t, url, "CREATE TABLE held (v text); INSERT INTO held VALUES ('planted')")
			env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest)
			up, release, err := bringPreviousUp(t, env)
			require.NoError(t, err)
			defer release()
			up.workflows = nil
			migration := broken
			if first {
				runSQL(t, url, broken)
				migration = "SELECT 1"
			}
			got := env.o.migrateUnder(t.Context(), env.s, up, rollingInputs{Set: insights.MigrationSet{Tool: insights.ToolPrisma,
				Migrations: []insights.Migration{{Version: "0001", Name: "0001_a.sql", SQL: migration}}}})
			require.NotNil(t, got)
			full := insights.Full{Rehearsal: &insights.Rehearsal{Tool: insights.ToolPrisma}, Rolling: scrubRolling(got, env.o.opts.Redactor)}
			findings, section := gate.MigrationFindings(full, report.Configure(nil))
			run := report.Run{Findings: findings, Migration: section, Workflows: []report.Workflow{{Name: "buy", Verdict: report.VerdictPass}}}
			for _, page := range []string{run.Markdown(), run.Comment(), got.Explain()} {
				require.NotContains(t, page, "planted")
				require.Contains(t, page, "public.accounts", "the table is named")
				require.Contains(t, page, "SQLSTATE P0001")
			}
		})
	}
}
