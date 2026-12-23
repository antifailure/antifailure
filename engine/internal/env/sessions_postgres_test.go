package env

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// realSessions is a copy of production as masking leaves it: a live login in one
// table, and an application's own rows beside it.
const realSessions = `
CREATE TABLE sessions (id text PRIMARY KEY, "sessionToken" text NOT NULL, "userId" text);
INSERT INTO sessions VALUES ('1', 'a real customer''s token', '7');
CREATE TABLE django_session (session_key text PRIMARY KEY, session_data text, expire_date timestamptz);
INSERT INTO django_session VALUES ('k', 'a real customer', now());
CREATE TABLE app_logins (token text);
INSERT INTO app_logins VALUES ('a real customer''s token');
CREATE TABLE orders (id int PRIMARY KEY, session_id text REFERENCES sessions (id) ON DELETE SET NULL);
INSERT INTO orders VALUES (1, '1'), (2, NULL);`

const usersTable = `
CREATE TABLE users (id serial PRIMARY KEY, email text UNIQUE, role text);
INSERT INTO users (email) VALUES ('masked@example.test');`

type realDB struct {
	*fakeDB
	url string
}

func (d *realDB) ConnString(context.Context, provider.Branch, provider.ConnMode) (secret.Value, error) {
	// A name and not 127.0.0.1, which the relay to a hosted database refuses.
	return secret.New(strings.Replace(d.url, "127.0.0.1", "localhost", 1)), nil
}

func countRows(t *testing.T, url, table string) int {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), url)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	var n int
	require.NoError(t, conn.QueryRow(context.Background(), "SELECT count(*) FROM "+table).Scan(&n))
	return n
}

func runSQL(t *testing.T, url, sql string) {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), url)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(context.Background(), sql)
	require.NoError(t, err)
}

var loginTables = []string{"sessions", "django_session", "app_logins"}

var personaCases = map[string]string{
	"no personas":                 "",
	"none, without a users table": "personas:\n  - {name: visitor, login: none}\n",
	"none, with a users table":    "personas:\n  - {name: visitor, login: none}\n",
	"seed":                        "personas:\n  - {name: owner}\nauth: {adapter: seed, seed: 'true', sessions: [app_logins]}\n",
	"supabase_api":                "personas:\n  - {name: owner}\nauth: {adapter: supabase_api, url: 'https://x.example.test', token_env: T_KEY, sandbox: true, sessions: [app_logins]}\n",
	"clerk":                       "personas:\n  - {name: owner}\nauth: {adapter: clerk, token_env: T_KEY, sandbox: true, sessions: [app_logins]}\n",
	"auth0":                       "personas:\n  - {name: owner}\nauth: {adapter: auth0, domain: x.example.test, token_env: T_KEY, sandbox: true, sessions: [app_logins]}\n",
	"workos":                      "personas:\n  - {name: owner}\nauth: {adapter: workos, token_env: T_KEY, sandbox: true, sessions: [app_logins]}\n",
	"own table":                   "personas:\n  - {name: owner, login: magic_link}\n",
	"own table and none":          "personas:\n  - {name: owner, login: magic_link}\n  - {name: visitor, login: none}\n",
}

// Every way of having personas, on both paths that start an application on a copy.
func TestNoRealSessionIsInACopyThatAnApplicationStartsOn(t *testing.T) {
	for name, extra := range personaCases {
		for _, path := range []string{"af up", "the previous release"} {
			t.Run(name+", "+path, func(t *testing.T) {
				url := seedCandidate(t)
				runSQL(t, url, realSessions)
				if name != "none, without a users table" && name != "no personas" {
					runSQL(t, url, usersTable)
				}
				if !strings.Contains(extra, "auth:") {
					extra += "auth: {sessions: [app_logins]}\n"
				}
				env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest+extra)
				started := 0
				look := func() {
					started++
					for _, table := range loginTables {
						require.Zero(t, countRows(t, url, table), "the application starts with a real login in %s", table)
					}
				}
				env.rt.look = look
				if path == "af up" {
					_, err := env.o.Up(context.Background())
					require.NoError(t, err)
				} else {
					_, _, err := bringPreviousUp(t, env)
					if err != nil && !strings.Contains(err.Error(), "personas") {
						require.NoError(t, err)
					}
				}
				for _, table := range loginTables {
					require.Zero(t, countRows(t, url, table), "a real login is left in %s", table)
				}
				require.Equal(t, 2, countRows(t, url, "orders"), "an application's own rows are not sessions")
				if path == "af up" {
					require.Equal(t, 1, started)
				}
			})
		}
	}
}

func TestASessionASeedMakesInThisRunStays(t *testing.T) {
	requirePsql(t)
	url := seedCandidate(t)
	runSQL(t, url, realSessions+usersTable)
	env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest+`personas:
  - {name: owner}
auth:
  adapter: seed
  seed: psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -c "INSERT INTO sessions VALUES ('ours', 'ours', '1')"
`)
	_, err := env.o.Up(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, countRows(t, url, "sessions"))
	require.Equal(t, 1, countRows(t, url, `sessions WHERE id = 'ours'`))
}

func TestSessionsAMigrationMovedAreEmptiedToo(t *testing.T) {
	url := seedCandidate(t)
	runSQL(t, url, `CREATE TABLE old_logins (token text); INSERT INTO old_logins VALUES ('real');
		CREATE TABLE my_tokens (t text); INSERT INTO my_tokens VALUES ('x')`)
	env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest+"auth: {sessions: [new_logins, never_there]}\n")
	var said []string
	env.o.progress = func(line string) { said = append(said, line) }
	env.rt.look = func() { runSQL(t, url, "ALTER TABLE old_logins RENAME TO new_logins") }
	_, err := env.o.Up(context.Background())
	require.NoError(t, err)
	require.Zero(t, countRows(t, url, "new_logins"))
	all := strings.Join(said, "\n")
	require.Contains(t, all, "auth.sessions names never_there")
	require.NotContains(t, all, "auth.sessions names new_logins")
	require.Contains(t, all, "emptied public.new_logins")
	require.Contains(t, all, "sessions: [new_logins, never_there, public.my_tokens]", "the line to paste keeps what is there")
	require.Equal(t, 1, countRows(t, url, "my_tokens"))
}

func TestACopyWhoseSessionsCannotBeRemovedIsRemoved(t *testing.T) {
	url := seedCandidate(t)
	runSQL(t, url, `CREATE TABLE logins (id int PRIMARY KEY); INSERT INTO logins VALUES (1);
		CREATE TABLE audits (login_id int NOT NULL REFERENCES logins (id)); INSERT INTO audits VALUES (1)`)
	env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest+"auth: {sessions: [logins]}\n")
	_, err := env.o.Up(context.Background())
	require.Equal(t, "AF-DB-052", string(codeOf(err)))
	require.ErrorContains(t, err, "public.audits")
	require.NotContains(t, env.log.snapshot(), "runtime.up")
	require.Contains(t, env.rt.down, env.o.envID)
	require.Equal(t, 1, countRows(t, url, "logins"), "nothing is half done")
}

func TestTheDatabaseThatWasCopiedIsNeverTouched(t *testing.T) {
	url := seedCandidate(t)
	runSQL(t, url, realSessions)
	env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest)
	env.o.opts.Manifest.Database.SourceURLEnv = "PROD_URL"
	env.o.opts.Getenv = func(string) string { return "" }
	env.o.opts.Secrets = secrets.NewChain(secrets.NewProvidedSource("production", map[string]string{"PROD_URL": url}))
	s, err := env.o.open(context.Background(), "test")
	require.NoError(t, err)
	defer s.close()
	_, err = env.o.emptySessions(context.Background(), s, provider.Branch{EnvID: env.o.envID}, false)
	require.ErrorContains(t, err, "nothing in it was touched")
	require.Equal(t, 1, countRows(t, url, "sessions"))
}

func TestSamePlace(t *testing.T) {
	require.True(t, samePlace("postgres://a:b@localhost/app", "postgres://c@127.0.0.1:5432/app?sslmode=disable"))
	require.True(t, samePlace("postgres://a@DB.example.com/app", "postgres://b@db.example.com:5432/app"))
	require.False(t, samePlace("postgres://a@db.example.com/app", "postgres://a@db.example.com/app_copy"))
	require.False(t, samePlace("postgres://a@db.example.com/app", "postgres://a@db.example.com:6432/app"))
}

// A path that starts something on a copy, or sends one away, empties it. The other
// two that make a branch read it, start nothing and destroy it.
func TestEveryPathThatUsesACopyEmptiesItsSessions(t *testing.T) {
	fset, files := parsePackage(t)
	require.ElementsMatch(t, []string{"Up", "bringUpPreviousRelease", "prepareDatabases", "publishGolden"},
		sortedKeys(funcsCalling(fset, files, "emptySessions", "")))
	require.ElementsMatch(t, []string{"branchFrom", "bringUpPreviousRelease", "publishGolden", "rehearsalBranch", "VerifyGolden"},
		sortedKeys(funcsCalling(fset, files, "guardedBranch", "")))
}
