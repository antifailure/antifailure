package env

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A whole run against a real server: production limits every statement, a copy is
// made of it, and a migration slower than that limit is tested on the copy.
func TestAMigrationSlowerThanProductionsLimitIsNotFine(t *testing.T) {
	ctx := t.Context()
	source := seedCandidate(t)
	prod, err := pgx.Connect(ctx, source)
	require.NoError(t, err)
	defer func() { _ = prod.Close(context.Background()) }()
	name := pgx.Identifier{prod.Config().Database}.Sanitize()
	for _, sql := range []string{
		"CREATE TABLE orders (id int PRIMARY KEY, note text)",
		"INSERT INTO orders SELECT g, 'a' FROM generate_series(1, 20) g",
		"ALTER DATABASE " + name + " SET statement_timeout = '400ms'",
	} {
		_, err = prod.Exec(ctx, sql)
		require.NoError(t, err)
	}

	secretsOf := map[string]string{"PGURL_ADMIN_URL": pgurlTestServer(t), "TEST_SOURCE": source,
		MaskingKeyEnv: "a-project-key-long-enough-to-be-accepted"}
	database := &schema.Database{Provider: schema.DBPgURL, SourceURLEnv: "TEST_SOURCE",
		Golden: &schema.Golden{Storage: schema.StorageLocal, StorageURL: t.TempDir()}}
	o := orchestrator(t, database, secretsOf)
	p, err := o.newDatabaseProvider(ctx)
	require.NoError(t, err)
	defer func() { _ = p.Close() }()
	o.opts.Manifest.Database.Version = p.Capabilities().SupportedVersions[0]
	require.NoError(t, os.MkdirAll(filepath.Join(o.opts.Root, "migrations"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(o.opts.Root, "migrations", "001_backfill.sql"), []byte(
		"UPDATE orders SET note = 'b' WHERE pg_sleep(0.03) IS NOT NULL;\n"+
			"SET statement_timeout = '5s';\n"+
			"UPDATE orders SET note = 'c' WHERE pg_sleep(0.03) IS NOT NULL;\n"), 0o644))

	golden, err := o.RefreshGolden(ctx)
	require.NoError(t, err)
	require.Empty(t, golden.PublishError)
	remove := func(version string) {
		t.Cleanup(func() {
			c, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			again, err := o.newDatabaseProvider(c)
			require.NoError(t, err)
			defer func() { _ = again.Close() }()
			require.NoError(t, again.DestroyGolden(c, version))
		})
	}
	remove(golden.Version)
	b, err := p.Branch(ctx, golden.Version, o.envID)
	require.NoError(t, err)
	defer func() { require.NoError(t, p.Destroy(context.Background(), b)) }()
	url, err := p.ConnString(ctx, b, provider.ConnDirect)
	require.NoError(t, err)
	copied, err := pgx.Connect(ctx, url.Reveal())
	require.NoError(t, err)
	defer func() { _ = copied.Close(context.Background()) }()
	var limit string
	require.NoError(t, copied.QueryRow(ctx, "SHOW statement_timeout").Scan(&limit))
	require.Equal(t, "0", limit, "the limit of production does not come along with the copy")

	full, err := o.RunInsights(ctx, InsightsOptions{})
	require.NoError(t, err)
	require.NotNil(t, full.Rehearsal, "%v", full.Missing)
	require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
	require.Len(t, full.Rehearsal.Statements, 3)
	require.Greater(t, full.Rehearsal.Statements[0].MS, 400.0)

	found, _ := gate.MigrationFindings(full, report.Configure(nil))
	var over []report.Finding
	for _, f := range found {
		if f.Rule == "migration_time_limit" {
			over = append(over, f)
		}
	}
	require.Len(t, over, 1, "production stops the first statement after 400ms, the second one set its own limit. All: %+v", found)
	require.Equal(t, report.LevelFail, over[0].Level)
	require.Contains(t, over[0].Title, "production stops a statement after 400ms")
	require.Contains(t, over[0].Detail, "001_backfill.sql, statement 1: UPDATE orders SET note")
	require.Contains(t, over[0].Detail, "set on the database")
	require.Contains(t, over[0].Detail, "no login with a longer limit")
	require.False(t, full.Clean())
	require.Contains(t, full.Explain(), "production stops a statement after 400ms")

	// A runner without the login of production takes the published copy, and the limit
	// comes with it.
	delete(secretsOf, "TEST_SOURCE")
	runner := orchestrator(t, database, secretsOf)
	pulled, err := runner.PullGolden(ctx, "")
	require.NoError(t, err)
	remove(pulled.Version)
	all, err := p.ListGoldens(ctx)
	require.NoError(t, err)
	there, ok := findGolden(all, pulled.Version)
	require.True(t, ok)
	report, ok := (&session{dbProv: p}).recorded(ctx, there)
	require.True(t, ok)
	require.NotNil(t, report.Limits, "a pulled copy forgot the limits of production")
	require.EqualValues(t, 400, report.Limits.Statement.MS)
}

// A deploy often has a login with a longer limit than everybody else. Antifailure reads
// production with another login, so it must not block a migration that this one can run.
func TestALongerLimitOfAnotherLoginDoesNotBlockTheMerge(t *testing.T) {
	const longer, unread = "Some logins in production have a longer limit of their own. If your deploy uses one of them, this does not count.",
		"could not read whether some logins have a longer limit of their own"
	for _, tc := range []struct {
		name  string
		sql   []string
		level report.Level
		says  string
	}{
		{"no login has its own", nil, report.LevelFail, "no login with a longer limit"},
		{"longer", []string{"ALTER ROLE $deploy SET statement_timeout = '10min'"}, report.LevelWarn, longer},
		{"none", []string{"ALTER ROLE $deploy SET statement_timeout = 0"}, report.LevelWarn, longer},
		{"longer in this database", []string{"ALTER ROLE $deploy IN DATABASE $db SET statement_timeout = '1h'"}, report.LevelWarn, longer},
		{"shorter", []string{"ALTER ROLE $deploy SET statement_timeout = 50"}, report.LevelFail, "no login with a longer limit"},
		{"the same", []string{"ALTER ROLE $deploy SET statement_timeout = '0.2s'"}, report.LevelFail, ""},
		{"longer in another database", []string{"ALTER ROLE $deploy IN DATABASE postgres SET statement_timeout = '10min'"}, report.LevelFail, ""},
		{"longer, and shorter in this database", []string{"ALTER ROLE $deploy SET statement_timeout = '10min'",
			"ALTER ROLE $deploy IN DATABASE $db SET statement_timeout = 50"}, report.LevelFail, ""},
		{"longer, and another setting in this database", []string{"ALTER ROLE $deploy SET statement_timeout = '10min'",
			"ALTER ROLE $deploy IN DATABASE $db SET lock_timeout = 50"}, report.LevelWarn, longer},
		{"another setting", []string{"ALTER ROLE $deploy SET lock_timeout = '10min'"}, report.LevelFail, ""},
		{"longer, for a role that cannot log in", []string{"ALTER ROLE $deploy NOLOGIN", "ALTER ROLE $deploy SET statement_timeout = '10min'"}, report.LevelFail, ""},
		{"nobody may read it", []string{"REVOKE SELECT ON pg_catalog.pg_db_role_setting FROM PUBLIC"}, report.LevelWarn, unread},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			source := seedCandidate(t)
			prod, err := pgx.Connect(ctx, source)
			require.NoError(t, err)
			defer func() { _ = prod.Close(context.Background()) }()
			db := pgx.Identifier{prod.Config().Database}.Sanitize()
			reader, deploy := loginRole(t, prod), loginRole(t, prod)
			for _, sql := range append([]string{"ALTER DATABASE $db SET statement_timeout = 200"}, tc.sql...) {
				_, err := prod.Exec(ctx, strings.NewReplacer("$db", db, "$deploy", deploy).Replace(sql))
				require.NoError(t, err)
			}
			u, err := url.Parse(source)
			require.NoError(t, err)
			u.User = url.UserPassword(reader, "reader")
			limits, err := readProductionLimits(ctx, secrets.New(u.String()))
			require.NoError(t, err)
			require.EqualValues(t, 200, limits.Statement.MS)

			// The copy is another database, and it has no limit.
			branch := seedCandidate(t)
			conn, err := pgx.Connect(ctx, branch)
			require.NoError(t, err)
			defer func() { _ = conn.Close(context.Background()) }()
			watch, err := pgx.Connect(ctx, branch)
			require.NoError(t, err)
			defer func() { _ = watch.Close(context.Background()) }()
			on, off := true, false
			config := insights.Configure(nil)
			config.MigrationRehearsal, config.PlanDiff, config.QueryRegression = on, off, off
			full, err := insights.Run(ctx, insights.Options{Config: config, Branch: conn, Limit: 1,
				Rehearsal: &insights.Target{Conn: conn, Watch: watch, URL: secrets.New(branch), Applier: &insights.SQLApplier{}, Limits: limits,
					Set: insights.Discover(fstest.MapFS{"migrations/001_a.sql": {Data: []byte("SELECT pg_sleep(0.3);")}})}})
			require.NoError(t, err)
			require.NotNil(t, full.Rehearsal, "%v", full.Missing)
			require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)

			found, _ := gate.MigrationFindings(full, report.Configure(nil))
			var over []report.Finding
			for _, f := range found {
				if f.Rule == gate.RuleMigrationTimeLimit {
					over = append(over, f)
				}
			}
			require.Len(t, over, 1)
			require.Equal(t, tc.level, over[0].Level, over[0].Detail)
			require.Contains(t, over[0].Detail, tc.says)
			require.Contains(t, over[0].Detail, "SET statement_timeout")
			require.NotContains(t, over[0].Detail, deploy, "the name of a login is nobody's business")
		})
	}
}
