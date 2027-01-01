package env

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	neturl "net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/golden"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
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

// Destroy does nothing for a run that was cancelled, as a real provider does.
func (d *realDB) Destroy(ctx context.Context, b provider.Branch) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.fakeDB.Destroy(ctx, b)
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

// A persona signs in, and nothing in the copy looks like a table of users. Whatever the run
// does about that, the application starts on a copy without a real login.
func TestAPersonaWithoutAUsersTableChangesNothingAboutTheSessions(t *testing.T) {
	const manifest = builtManifest + "personas:\n  - {name: owner, login: magic_link}\nauth: {sessions: [app_logins]}\n"
	for _, path := range []string{"af up", "the previous release"} {
		t.Run(path, func(t *testing.T) {
			url := seedCandidate(t)
			runSQL(t, url, realSessions)
			env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
			started := 0
			env.rt.look = func() {
				started++
				for _, table := range loginTables {
					require.Zero(t, countRows(t, url, table), table)
				}
			}
			if path == "af up" {
				_, err := env.o.Up(t.Context())
				require.NotEqual(t, aferrors.AFDB053, codeOf(err))
				require.Equal(t, 1, started)
			} else {
				_, release, _ := bringPreviousUp(t, env)
				if release != nil {
					defer release()
				}
			}
			for _, table := range loginTables {
				require.Zero(t, countRows(t, url, table), table)
			}
		})
	}
}

// The persona commands of both versions run on copies of their own, to see whether the change
// made the test users different.
func TestTheCopyThatThePersonaCommandsRunOnHasNoRealSession(t *testing.T) {
	url := seedCandidate(t)
	runSQL(t, url, realSessions)
	db := &realDB{fakeDB: newFakeDB("acmedb"), url: url}
	env := orderFixtureWith(t, db, builtManifest+"auth: {sessions: [app_logins]}\n")
	s, err := env.o.open(t.Context(), "test")
	require.NoError(t, err)
	defer s.close()
	id := env.o.envID + "-test-data-0"
	conn, _, remove, err := env.o.scratchCopy(t.Context(), s, "gv_1", id)
	require.NoError(t, err)
	for _, table := range loginTables {
		var n int
		require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM "+table).Scan(&n))
		require.Zero(t, n, table)
	}
	remove()

	sessionsFail(t)
	conn, _, _, err = env.o.scratchCopy(t.Context(), s, "gv_1", env.o.envID+"-test-data-1")
	require.Equal(t, aferrors.AFDB053, codeOf(err))
	require.Nil(t, conn, "no command runs on it")
	records, err := s.journal.Pending(t.Context(), env.o.envID)
	require.NoError(t, err)
	require.Empty(t, records, "both copies are gone, so af down has nothing to look for")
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
	// The build says something too, at the same time.
	said := &progressLog{}
	env.o.progress = said.add
	env.rt.look = func() { runSQL(t, url, "ALTER TABLE old_logins RENAME TO new_logins") }
	_, err := env.o.Up(context.Background())
	require.NoError(t, err)
	require.Zero(t, countRows(t, url, "new_logins"))
	all := strings.Join(said.snapshot(), "\n")
	require.Contains(t, all, "no such table in this copy: never_there")
	require.NotContains(t, all, "no such table in this copy: new_logins")
	require.Contains(t, all, "emptied only after your services had started: public.new_logins, 1 rows")
	require.NotContains(t, all, "emptied: public.new_logins")
	require.Contains(t, all, "not emptied: public.my_tokens")
	require.Equal(t, 1, countRows(t, url, "my_tokens"))
}

func TestACopyWhoseSessionsCannotBeRemovedIsRemoved(t *testing.T) {
	url := seedCandidate(t)
	runSQL(t, url, `CREATE TABLE logins (id int PRIMARY KEY); INSERT INTO logins VALUES (1);
		CREATE TABLE audits (login_id int NOT NULL REFERENCES logins (id)); INSERT INTO audits VALUES (1)`)
	env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest+"auth: {sessions: [logins]}\n")
	_, err := env.o.Up(context.Background())
	require.Equal(t, "AF-DB-053", string(codeOf(err)))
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
	_, err = env.o.emptySessions(context.Background(), s, provider.Branch{EnvID: env.o.envID}, nil)
	require.ErrorContains(t, err, "nothing in it was touched")
	require.Equal(t, 1, countRows(t, url, "sessions"))
}

// Only Postgres is emptied, so a MySQL table is named.
func TestAMySQLTableThatMayHoldSessionsIsNamed(t *testing.T) {
	env := orderFixtureWith(t, newFakeDB("acmedb"), builtManifest+"auth: {keep_sessions: [user_sessions]}\n")
	env.o.opts.Manifest.Datastores = []schema.Datastore{
		{Name: "shop", Engine: "mysql", SourceURLEnv: "SHOP_URL"},
		{Name: "gone", Engine: "mysql", SourceURLEnv: "GONE_URL"},
		{Name: "made", Engine: "mysql"},
		{Name: "events", Engine: "clickhouse", SourceURLEnv: "EVENTS_URL"},
	}
	real := storeTables
	t.Cleanup(func() { storeTables = real })
	storeTables = func(_ context.Context, url secret.Value) ([]masking.Table, []string, error) {
		if url.Reveal() == "gone" {
			return nil, nil, errors.New("refused")
		}
		column := func(names ...string) (out []masking.ColumnInfo) {
			for _, n := range names {
				out = append(out, masking.ColumnInfo{Name: n})
			}
			return out
		}
		return []masking.Table{{Name: "sessions"}, {Name: "user_sessions"}, {Name: "orders", Columns: column("id")},
			{Name: "accounts", Columns: column("provider", "provider_account_id", "access_token")}, {Name: "djangosession", Columns: column("a")},
			{Name: "password_resets", Columns: column("email", "token")}}, nil, nil
	}
	urls := map[string]secret.Value{}
	for _, name := range []string{"shop", "gone", "made", "events"} {
		urls[DatastoreURLVar(name)] = secret.New(name)
	}
	said := env.o.storeSessions(t.Context(), urls)
	require.Len(t, said, 2)
	require.Contains(t, said[0], "not emptied: accounts, djangosession, password_resets, sessions in the MySQL datastore shop.")
	require.Contains(t, said[1], "not read: the tables of the MySQL datastore gone,")
	require.Equal(t, said, SessionsReport{Golden: &personas.EmptiedSessions{}, Stores: said}.Lines())
	fset, files := parsePackage(t)
	require.Equal(t, []string{"up"}, sortedKeys(funcsCalling(fset, files, "storeSessions", "")))
}

// The whole path with a real provider, whose login owns the copy and may not bypass a policy.
func TestACopyOnTheCustomersServerIsEmptiedBehindAPolicy(t *testing.T) {
	ctx := t.Context()
	o := orchestrator(t, &schema.Database{Provider: schema.DBPgURL}, map[string]string{"PGURL_ADMIN_URL": pgurlTestServer(t)})
	p, err := o.newDatabaseProvider(ctx)
	require.NoError(t, err)
	defer func() { _ = p.Close() }()
	g, err := p.RefreshGolden(ctx, provider.GoldenSpec{Version: p.Capabilities().SupportedVersions[0], RulesHash: "abcdef01",
		Verify: func(_ context.Context, url secrets.Value) (string, error) {
			runSQL(t, url.Reveal(), realSessions+"ALTER TABLE sessions ENABLE ROW LEVEL SECURITY; ALTER TABLE sessions FORCE ROW LEVEL SECURITY")
			return "test", nil
		}})
	require.NoError(t, err)
	defer func() { require.NoError(t, p.DestroyGolden(context.Background(), g.ID)) }()
	b, err := p.Branch(ctx, g.ID, "test-"+rand.Text()[:12])
	require.NoError(t, err)
	defer func() { require.NoError(t, p.Destroy(context.Background(), b)) }()
	done, err := o.emptySessions(ctx, &session{dbProv: p}, b, nil)
	require.NoError(t, err)
	require.Equal(t, []personas.TableRows{{Table: "public.django_session", Rows: 1}, {Table: "public.sessions", Rows: 1}}, done.Tables)
}

func TestSamePlace(t *testing.T) {
	require.Equal(t, placeSame, samePlace("postgres://a:b@localhost/app", "postgres://c@127.0.0.1:5432/app?sslmode=disable"))
	require.Equal(t, placeSame, samePlace("postgres://a@DB.example.com/app", "postgres://b@db.example.com:5432/app"))
	require.Equal(t, placeOther, samePlace("postgres://a@db.example.com/app", "postgres://a@db.example.com/app_copy"))
	require.Equal(t, placeOther, samePlace("postgres://a@db.example.com/app", "postgres://a@db.example.com:6432/app"))
	for _, broken := range []string{"postgres://a@db.example.com:no/app", "host=db.example.com port=no"} {
		require.Equal(t, placeUnknown, samePlace(broken, "postgres://a@db.example.com/app"))
		require.Equal(t, placeUnknown, samePlace("postgres://a@db.example.com/app", broken))
	}
}

type lockedStore struct{}

func (lockedStore) Name() string { return "a keyring" }
func (lockedStore) Lookup(context.Context, string) (secret.Value, bool, error) {
	return secret.Value{}, false, errors.New("the keyring is locked")
}
func (lockedStore) Available(context.Context) (bool, string) { return true, "" }

// An address that is there and cannot be compared stops the run. A login that is only
// missing does not, because an environment can start from a finished golden without it.
func TestAnUnreadableSourceStopsAndAMissingOneDoesNot(t *testing.T) {
	for name, c := range map[string]struct {
		source secrets.Source
		stops  bool
	}{
		"not a url":       {secrets.NewProvidedSource("production", map[string]string{"PROD_URL": "postgres://a@db.example.com:no/app"}), true},
		"not a string":    {secrets.NewProvidedSource("production", map[string]string{"PROD_URL": "host=db.example.com port=no"}), true},
		"no login here":   {secrets.NewProvidedSource("production", map[string]string{}), false},
		"a locked store":  {lockedStore{}, false},
		"another address": {secrets.NewProvidedSource("production", map[string]string{"PROD_URL": "postgres://a@db.example.com/app"}), false},
	} {
		t.Run(name, func(t *testing.T) {
			url := seedCandidate(t)
			runSQL(t, url, realSessions)
			env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest)
			env.o.opts.Manifest.Database.SourceURLEnv = "PROD_URL"
			env.o.opts.Secrets = secrets.NewChain(c.source)
			s, err := env.o.open(t.Context(), "test")
			require.NoError(t, err)
			defer s.close()
			_, err = env.o.emptySessions(t.Context(), s, provider.Branch{EnvID: env.o.envID}, nil)
			if c.stops {
				require.ErrorContains(t, err, "could not be compared")
				require.ErrorContains(t, err, "PROD_URL")
				require.Equal(t, 1, countRows(t, url, "sessions"), "nothing was touched")
				return
			}
			require.NoError(t, err)
			require.Zero(t, countRows(t, url, "sessions"))
		})
	}
}

func TestAnEnvironmentStartsFromAFinishedGoldenWithoutALoginOfTheSource(t *testing.T) {
	url := seedCandidate(t)
	runSQL(t, url, realSessions)
	db := &realDB{fakeDB: newFakeDB("acmedb"), url: url}
	env := orderFixtureWith(t, db, builtManifest)
	env.o.opts.Manifest.Database.SourceURLEnv = "PROD_URL"
	identity, err := env.o.GoldenIdentity()
	require.NoError(t, err)
	db.goldens = []provider.GoldenVersion{{ID: "gv_20260101000000_00000000", Verified: true, Provenance: identity}}
	_, err = env.o.Up(t.Context())
	require.NoError(t, err)
	require.Len(t, db.goldens, 1, "no golden was made")
	require.Contains(t, env.log.snapshot(), "runtime.up")
	require.Zero(t, countRows(t, url, "sessions"))
}

// everyByte is what a database holds: each row with the place it stands at and the
// transaction that wrote it.
func everyByte(t *testing.T, url string) string {
	t.Helper()
	return askDB[string](t, secret.New(url), `SELECT string_agg(format('%s %s', c.oid::regclass, query_to_xml(
		format('SELECT ctid::text, xmin::text, xmax::text, t::text AS line FROM %s t', c.oid::regclass), true, true, '')), ' ' ORDER BY c.relname)
		FROM pg_class c WHERE c.relkind = 'r' AND c.relnamespace = 'public'::regnamespace`)
}

// Three ways from the copy to production, and each is there while the sessions are emptied:
// a trigger on the session table, one on the accounts, and a partition that stands there.
func TestARefreshWritesNothingToProduction(t *testing.T) {
	production, url := seedCandidate(t), seedCandidate(t)
	runSQL(t, production, `CREATE TABLE audit (line text); INSERT INTO audit VALUES ('production''s own');
		CREATE TABLE sessions_old (id int, "sessionToken" text, at date); INSERT INTO sessions_old VALUES (1, 'planted', '2026-02-01')`)
	at, err := neturl.Parse(production)
	require.NoError(t, err)
	password, _ := at.User.Password()
	runSQL(t, url, `CREATE EXTENSION postgres_fdw;
		DO $$ BEGIN EXECUTE format('CREATE SERVER production FOREIGN DATA WRAPPER postgres_fdw OPTIONS (host %L, port %L, dbname %L)', '127.0.0.1', current_setting('port'), '`+strings.TrimPrefix(at.Path, "/")+`');
		EXECUTE format('CREATE USER MAPPING FOR PUBLIC SERVER production OPTIONS (user %L, password %L)', '`+at.User.Username()+`', '`+password+`'); END $$;
		CREATE FOREIGN TABLE audit (line text) SERVER production;
		CREATE FUNCTION note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO public.audit VALUES (TG_OP || coalesce(OLD::text, '')); RETURN coalesce(NEW, OLD); END $$;
		CREATE TABLE sessions (id int, "sessionToken" text, at date) PARTITION BY RANGE (at);
		CREATE TABLE sessions_new PARTITION OF sessions FOR VALUES FROM ('2027-01-01') TO ('2028-01-01');
		CREATE FOREIGN TABLE sessions_old PARTITION OF sessions FOR VALUES FROM ('2026-01-01') TO ('2027-01-01') SERVER production;
		INSERT INTO sessions_new VALUES (2, 'planted', '2027-02-01');
		CREATE TABLE accounts (provider text, "providerAccountId" text, access_token text); INSERT INTO accounts VALUES ('google', '7', 'planted')`)
	runSQL(t, url, `CREATE TRIGGER note BEFORE DELETE ON sessions_new FOR EACH ROW EXECUTE FUNCTION note();
		CREATE TRIGGER note_all BEFORE TRUNCATE ON sessions_new EXECUTE FUNCTION note();
		CREATE TRIGGER note BEFORE UPDATE ON accounts FOR EACH ROW EXECUTE FUNCTION note()`)
	require.Equal(t, 2, countRows(t, url, "sessions"), "the control: one of the two stands on production")

	before := everyByte(t, production)
	env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest)
	var said []string
	env.o.progress = func(line string) { said = append(said, line) }
	_, _, err = env.o.maskDatabase(t.Context(), maskPolicySession(t, env.o), secret.New(url), maskEventsKey(t), maskEventsRules(t), "h1", nil)
	require.Equal(t, before, everyByte(t, production), "production was written to")
	require.NoError(t, err)
	require.Zero(t, countRows(t, url, "sessions"), "the part that stands here is empty")
	require.Zero(t, countRows(t, url, "accounts WHERE access_token IS NOT NULL"))
	require.Zero(t, countRows(t, url, "pg_foreign_server"))
	require.Equal(t, 1, strings.Count(strings.Join(said, "\n"), "the foreign server production"), "it is said, and once")

	// The control: without the refresh each of the three does reach production.
	runSQL(t, production, "INSERT INTO audit VALUES ('a change')")
	require.NotEqual(t, before, everyByte(t, production))
}

// Every path that makes a branch empties it, except the one that only reads it and
// destroys it.
func TestEveryPathThatUsesACopyEmptiesItsSessions(t *testing.T) {
	fset, files := parsePackage(t)
	require.ElementsMatch(t, []string{"up", "prepareDatabases", "publishGolden", "rehearsalBranch", "scratchCopy"},
		sortedKeys(funcsCalling(fset, files, "emptySessions", "")))
	require.ElementsMatch(t, []string{"emptySessions", "bringUpPreviousRelease", "migrateUnder", "emptyNamedSessions"},
		sortedKeys(funcsCalling(fset, files, "emptySessionsBy", "")))
	require.ElementsMatch(t, []string{"branchFrom", "scratchBranch"},
		sortedKeys(funcsCalling(fset, files, "guardedBranch", "")))
	require.ElementsMatch(t, []string{"bringUpPreviousRelease", "publishGolden", "rehearsalBranch", "scratchCopy", "VerifyGolden"},
		sortedKeys(funcsCalling(fset, files, "scratchBranch", "")))
}

func TestAGoldenHoldsNoRealSession(t *testing.T) {
	url := seedCandidate(t)
	runSQL(t, url, realSessions+`
		CREATE TABLE visits (session_token text, magic_code int NOT NULL, otp_sent_at timestamptz); INSERT INTO visits VALUES ('x', 7, now());
		CREATE TABLE accounts (provider text, "providerAccountId" text, "accessToken" text NOT NULL, otp int NOT NULL, refresh_token bytea DEFAULT 'r');
		INSERT INTO accounts VALUES ('google', '7', 'a', 7);
		CREATE TABLE verification_token (identifier text, token text); INSERT INTO verification_token VALUES ('a', 'b');
		ALTER TABLE app_logins ADD magic_code int`)
	env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url},
		builtManifest+"auth: {sessions: [app_logins], keep_sessions: [verification_token]}\n")
	_, _, err := env.o.maskDatabase(t.Context(), maskPolicySession(t, env.o), secret.New(url), maskEventsKey(t), maskEventsRules(t), "h1", nil)
	require.NoError(t, err)
	for _, table := range loginTables {
		require.Zero(t, countRows(t, url, table), table)
	}
	require.Equal(t, 1, countRows(t, url, "verification_token"), "a kept table is not touched")
	require.Equal(t, 1, countRows(t, url, "visits"))
	_, att, err := env.o.verifyDatabase(t.Context(), maskPolicySession(t, env.o), secret.New(url), "h1", "p")
	require.NoError(t, err)
	var signed verify.Attestation
	require.NoError(t, json.Unmarshal([]byte(att), &signed))
	require.NotNil(t, signed.Report.Sessions, "the golden says what was emptied")
	lines := strings.Join(sessionLines(*signed.Report.Sessions), "\n")
	require.Contains(t, lines, "emptied: public.sessions, 1 rows")
	require.Contains(t, lines, "not emptied: public.verification_token, because auth.keep_sessions keeps it")
	require.Contains(t, lines, "not emptied: public.visits")
	require.Equal(t, []string{"public.accounts.otp", "public.visits.magic_code"}, signed.Report.Sessions.Columns,
		"session_token has a rule built in, and a time lets nobody in")
	require.Contains(t, lines, "{table: visits, column: magic_code, transform: nullify}")
}

// The whole refresh as on a hosted database: the role is no superuser, the statistics of
// production are there, and one session table stands on another server.
func TestARefreshWithoutASuperuserIsNotStoppedByTheSessionsItEmptied(t *testing.T) {
	url := seedCandidate(t)
	role := "af_sess_" + strings.ToLower(rand.Text()[:8])
	runSQL(t, url, realSessions+`
		INSERT INTO sessions SELECT i::text, 'a real token ' || i, i FROM generate_series(100, 400) i;
		CREATE EXTENSION postgres_fdw; CREATE SERVER far FOREIGN DATA WRAPPER postgres_fdw OPTIONS (host 'production.invalid');
		CREATE FOREIGN TABLE user_sessions (id text, user_id text, expires_at timestamptz) SERVER far;
		CREATE ROLE `+role+` LOGIN BYPASSRLS PASSWORD 'test'; ALTER SERVER far OWNER TO `+role+`; ALTER FOREIGN TABLE user_sessions OWNER TO `+role+`;
		ALTER TABLE sessions OWNER TO `+role+`; ALTER TABLE django_session OWNER TO `+role+`; ALTER TABLE app_logins OWNER TO `+role+`; ALTER TABLE orders OWNER TO `+role+`;
		GRANT ALL ON SCHEMA public TO `+role+`; ANALYZE sessions, django_session, app_logins, orders;
		DO $$ BEGIN EXECUTE format('GRANT ALL ON DATABASE %I TO `+role+`', current_database()); END $$`)
	t.Cleanup(func() {
		runSQL(t, url, "DROP SERVER IF EXISTS far CASCADE; DROP OWNED BY "+role+" CASCADE; DROP ROLE "+role)
	})
	at, err := neturl.Parse(url)
	require.NoError(t, err)
	at.User = neturl.UserPassword(role, "test")
	env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: at.String()}, builtManifest+"auth: {sessions: [app_logins]}\n")
	_, _, err = env.o.maskDatabase(t.Context(), maskPolicySession(t, env.o), secret.New(at.String()), maskEventsKey(t), maskEventsRules(t), "h1", nil)
	require.NoError(t, err)
	require.Zero(t, countRows(t, url, "sessions"))
	require.Zero(t, countRows(t, url, "pg_foreign_server"))
	require.Zero(t, countRows(t, url, `pg_stats WHERE tablename = 'sessions' AND (most_common_vals IS NOT NULL OR histogram_bounds IS NOT NULL)`))
}

func TestAMigrationThatRenamesASessionTableIsSaid(t *testing.T) {
	url := seedCandidate(t)
	runSQL(t, url, `CREATE TABLE logins (token text); INSERT INTO logins VALUES ('real')`)
	env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest+"auth: {sessions: [logins]}\n")
	env.rt.look = func() {
		require.Zero(t, countRows(t, url, "logins"), "emptied before the migration renames it")
		runSQL(t, url, "ALTER TABLE logins RENAME TO entries")
	}
	up, err := env.o.Up(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{"logins"}, up.Sessions.Renamed)
	require.Contains(t, strings.Join(up.Sessions.Lines(), "\n"), "a migration renamed or removed logins")
	require.NotContains(t, strings.Join(up.Sessions.Lines(), "\n"), "no such table", "it is said once")
}

// Every way to a copy stops when auth.sessions names a view, with a table of users and
// without one. The sessions are in the table behind it, which nobody named.
func TestAViewInAuthSessionsStopsTheRun(t *testing.T) {
	const behind = `CREATE TABLE entries (held text); INSERT INTO entries VALUES ('real');`
	for users, made := range map[string]string{"without users": "", "with users": "CREATE TABLE users (id text PRIMARY KEY, email text, password_hash text);"} {
		for kind, view := range map[string]string{
			"a view": "CREATE VIEW logins AS SELECT * FROM entries", "a materialized view": "CREATE MATERIALIZED VIEW logins AS SELECT * FROM entries"} {
			fixture := func(t *testing.T, sql string) (*orderEnv, string) {
				url := seedCandidate(t)
				runSQL(t, url, behind+made+sql)
				return orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest+"auth: {sessions: [logins]}\n"), url
			}
			stopped := func(t *testing.T, err error) {
				t.Helper()
				require.Equal(t, aferrors.AFDB053, codeOf(err))
				require.ErrorContains(t, err, "logins, which auth.sessions names, is "+kind)
			}
			t.Run(users+", "+kind, func(t *testing.T) {
				env, _ := fixture(t, view)
				_, err := env.o.Up(context.Background())
				stopped(t, err)
				require.NotContains(t, env.log.snapshot(), "runtime.up")

				env, url := fixture(t, view)
				_, _, err = env.o.maskDatabase(t.Context(), maskPolicySession(t, env.o), secret.New(url), maskEventsKey(t), maskEventsRules(t), "h1", nil)
				stopped(t, err)

				// A migration makes the view, on a copy that had a table of that name.
				table := "CREATE TABLE logins (token text)"
				moves := "ALTER TABLE logins RENAME TO moved; " + view
				env, url = fixture(t, table)
				env.rt.look = func() { runSQL(t, url, moves) }
				_, err = env.o.Up(context.Background())
				stopped(t, err)

				env, url = fixture(t, table)
				env.migrate = func() { runSQL(t, url, moves) }
				_, _, err = bringPreviousUp(t, env)
				stopped(t, err)
				require.NotContains(t, env.log.snapshot(), "runtime.up")
			})
		}
	}
}

// The way out that the guide gives: rename without a view first, with both names in the
// list. Once production has the new name, only that is listed, and the view can come.
func TestARenamedSessionTableGetsItsViewLater(t *testing.T) {
	const view = "; CREATE VIEW logins AS SELECT * FROM moved"
	run := func(names, before, migration string) error {
		url := seedCandidate(t)
		runSQL(t, url, before)
		env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest+"auth: {sessions: ["+names+"]}\n")
		_, _, err := env.o.maskDatabase(t.Context(), maskPolicySession(t, env.o), secret.New(url), maskEventsKey(t), maskEventsRules(t), "h1", nil)
		require.NoError(t, err)
		started := false
		env.rt.look = func() {
			started = true
			require.Zero(t, countRows(t, url, names[:strings.Index(names+",", ",")]), "a service starts on a real session")
			runSQL(t, url, migration)
		}
		if _, err = env.o.Up(context.Background()); err == nil {
			require.True(t, started)
			require.Zero(t, countRows(t, url, "moved"))
		}
		return err
	}
	const old, renamed = "CREATE TABLE logins (token text); INSERT INTO logins VALUES ('real')", "CREATE TABLE moved (token text); INSERT INTO moved VALUES ('real')"
	const rename = "ALTER TABLE logins RENAME TO moved"
	err := run("logins, moved", old, rename+view)
	require.Equal(t, aferrors.AFDB053, codeOf(err))
	require.ErrorContains(t, err, "If a migration of this change makes it, leave it out of that migration.")
	require.NoError(t, run("logins, moved", old, rename))
	require.NoError(t, run("moved", renamed, "SELECT 1"+view))
	require.NoError(t, run("moved", renamed+view, "SELECT 1"))
}

// The check with the previous release migrates before anything starts.
func TestThePreviousReleaseFindsNoSessionAMigrationMoved(t *testing.T) {
	url := seedCandidate(t)
	runSQL(t, url, `CREATE TABLE old_logins (token text); INSERT INTO old_logins VALUES ('real');
		CREATE TABLE app_logins (token text); INSERT INTO app_logins VALUES ('real')`)
	env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest+"auth: {sessions: [new_logins, app_logins]}\n")
	env.migrate = func() {
		require.Zero(t, countRows(t, url, "app_logins"), "the migrations run on a real login")
		runSQL(t, url, "ALTER TABLE old_logins RENAME TO new_logins")
	}
	env.rt.look = func() { require.Zero(t, countRows(t, url, "new_logins"), "the application starts on a real login") }
	_, _, err := bringPreviousUp(t, env)
	require.NoError(t, err)
	require.Contains(t, env.log.snapshot(), "runtime.up")
	require.Zero(t, countRows(t, url, "new_logins"))
}

func TestTheReportSaysWhatTheGoldenRecords(t *testing.T) {
	db := newFakeDB("acmedb")
	att, err := json.Marshal(verify.Attestation{Report: verify.Report{Sessions: &personas.EmptiedSessions{
		Tables: []personas.TableRows{{Table: "public.sessions", Rows: 3}}}}})
	require.NoError(t, err)
	db.goldens = []provider.GoldenVersion{{ID: "gv_other"}, {ID: "gv_ours", Attestation: string(att)}}
	env := orderFixture(t, db)
	s, err := env.o.open(t.Context(), "test")
	require.NoError(t, err)
	defer s.close()
	said := env.o.sessionsReport(t.Context(), s, "gv_ours", personas.EmptiedSessions{}, personas.EmptiedSessions{}).Lines()
	require.Len(t, said, 1)
	require.Contains(t, said[0], "emptied: public.sessions, 3 rows")
	other := env.o.sessionsReport(t.Context(), s, "gv_other", personas.EmptiedSessions{}, personas.EmptiedSessions{})
	require.Equal(t, []string{goldenSaysNothing}, other.Lines())
	body, err := json.Marshal(other)
	require.NoError(t, err)
	require.Contains(t, string(body), `"golden":null`)
}

func TestAnOlderGoldenIsNotUsedAndTheReasonIsSaid(t *testing.T) {
	env := orderFixture(t, newFakeDB("acmedb"))
	old := ""
	for identity, made := range env.o.oldGoldenIdentities() {
		if made == (madeBefore{defaults: masking.DefaultsVersion}) {
			old = identity
		}
	}
	require.NotEmpty(t, old)
	now, err := env.o.GoldenIdentity()
	require.NoError(t, err)
	require.NotEqual(t, old, now)
	goldens := []provider.GoldenVersion{{ID: "gv_old", Verified: true, Provenance: old}}
	picked, _ := pickGolden(goldens, now)
	require.Empty(t, picked)
	said := env.o.goldenFromOldDefaults(goldens, "", "")
	require.ErrorContains(t, said, "gv_old was made by an earlier version of af, which did not remove the sessions of real people.")
	env.o.MarkOldGoldens(goldens)
	require.True(t, goldens[0].FromOlderAF, "so af golden gc removes it")
	require.NoError(t, env.o.goldenFromOldDefaults([]provider.GoldenVersion{{ID: "gv_other", Verified: true, Provenance: "another project"}}, "", ""))
	env.o.opts.Manifest.Auth = &schema.Auth{KeepSessions: []string{"visits"}}
	kept, err := env.o.GoldenIdentity()
	require.NoError(t, err)
	require.NotEqual(t, now, kept, "a table that is kept from now on needs a golden that has it")
}

// The runtime can fail after a migration has run and a service has started.
func TestSessionsAreEmptiedWhenTheEnvironmentDoesNotComeUp(t *testing.T) {
	url := seedCandidate(t)
	runSQL(t, url, `CREATE TABLE old_logins (token text); INSERT INTO old_logins VALUES ('real')`)
	env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest+"auth: {sessions: [new_logins]}\n")
	env.rt.look = func() { runSQL(t, url, "ALTER TABLE old_logins RENAME TO new_logins") }
	env.rt.fail = errors.New("the web service did not become ready")
	_, err := env.o.Up(context.Background())
	require.ErrorContains(t, err, "did not become ready")
	require.Zero(t, countRows(t, url, "new_logins"))
}

func TestTheSecondEmptyingIsTriedOnceMore(t *testing.T) {
	url := seedCandidate(t)
	runSQL(t, url, realSessions)
	env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest)
	real, calls, broken := emptySessionsAt, 0, 1
	t.Cleanup(func() { emptySessionsAt = real })
	emptySessionsAt = func(ctx context.Context, at string, rules personas.SessionRules) (personas.EmptiedSessions, error) {
		calls++
		if calls > 1 && calls <= 1+broken {
			return personas.EmptiedSessions{}, errors.New("a lock was not released")
		}
		return real(ctx, at, rules)
	}
	_, err := env.o.Up(context.Background())
	require.NoError(t, err)
	require.Equal(t, 3, calls)
	calls, broken = 0, 2
	_, err = env.o.Up(context.Background())
	require.Equal(t, "AF-DB-053", string(codeOf(err)), "a second failure is not a note")

	// The tables were emptied, and a lock on a view was in the way.
	emptySessionsAt = func(context.Context, string, personas.SessionRules) (personas.EmptiedSessions, error) {
		if calls++; calls == 1 {
			return personas.EmptiedSessions{Touched: []uint32{1}, Tables: []personas.TableRows{{Table: "public.sessions", Rows: 3}}}, errors.New("a lock was not released")
		}
		return personas.EmptiedSessions{Touched: []uint32{1}, Tables: []personas.TableRows{{Table: "public.sessions"}}}, nil
	}
	calls = 0
	s, err := env.o.open(t.Context(), "test")
	require.NoError(t, err)
	defer s.close()
	got, err := env.o.emptySessionsBy(t.Context(), s, provider.Branch{}, personas.SessionRules{}, true)
	require.NoError(t, err)
	require.Equal(t, 2, calls)
	require.EqualValues(t, 3, got.Tables[0].Rows, "how many there were is still said")
}

// A table can have a name that only one of the two releases knows, before the migrations
// and after them.
func TestThePreviousReleaseIsEmptiedByTheNamesOfBothReleases(t *testing.T) {
	url := seedCandidate(t)
	runSQL(t, url, `CREATE TABLE new_logins (token text); INSERT INTO new_logins VALUES ('real');
		CREATE TABLE old_logins (token text); INSERT INTO old_logins VALUES ('real');
		CREATE TABLE both_keep (token text); INSERT INTO both_keep VALUES ('mine');
		CREATE TABLE hidden (token text); INSERT INTO hidden VALUES ('real')`)
	env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url},
		builtManifest+"auth: {sessions: [new_logins, made_new], keep_sessions: [both_keep, old_logins]}\n")
	before := *env.o.opts.Manifest
	before.Auth = &schema.Auth{Sessions: []string{"old_logins", "made_old"}, KeepSessions: []string{"both_keep"}}
	env.previous = &before
	env.migrate = func() {
		require.Zero(t, countRows(t, url, "new_logins"), "a name of the new release")
		require.Zero(t, countRows(t, url, "old_logins"), "a name of the old release")
		runSQL(t, url, "CREATE TABLE made_new AS SELECT * FROM hidden; CREATE TABLE made_old AS SELECT * FROM hidden")
	}
	env.rt.look = func() {
		require.Zero(t, countRows(t, url, "made_new"))
		require.Zero(t, countRows(t, url, "made_old"))
	}
	_, _, err := bringPreviousUp(t, env)
	require.NoError(t, err)
	require.Contains(t, env.log.snapshot(), "runtime.up")
	require.Equal(t, 1, countRows(t, url, "both_keep"))
}

func TestBothRules(t *testing.T) {
	got := bothRules(personas.SessionRules{Named: []string{"a"}, Kept: []string{"x", "y"}, Adapters: []string{"supabase"}},
		personas.SessionRules{Named: []string{"b"}, Kept: []string{"y", "z"}, Adapters: []string{"nextauth"}})
	require.Equal(t, personas.SessionRules{Named: []string{"a", "b"}, Kept: []string{"y"}, Adapters: []string{"supabase", "nextauth"}}, got)
}

// The change's own migrations run while the previous release is up and signed in.
func TestTheChangesMigrationsBringNoRealSessionToTheRunningRelease(t *testing.T) {
	for name, c := range map[string]struct{ migration, blocked string }{
		"a table it makes":               {"CREATE TABLE made (token text); INSERT INTO made SELECT * FROM hidden", ""},
		"rows it puts in a table":        {"INSERT INTO sessions SELECT 'x', token FROM hidden", "1 rows in public.sessions were added or changed"},
		"as many rows, and others":       {"DELETE FROM sessions; INSERT INTO sessions SELECT 'x', token FROM hidden", "1 rows in public.sessions were added or changed"},
		"the table is made again":        {`DROP TABLE sessions; CREATE TABLE sessions (id text, "sessionToken" text); INSERT INTO sessions SELECT 'x', token FROM hidden`, "1 rows in public.sessions were added or changed"},
		"a table that was gone is back":  {"CREATE TABLE gone (token text); INSERT INTO gone SELECT * FROM hidden", "1 rows in public.gone were added or changed"},
		"a column that it fills":         {"ALTER TABLE sessions ADD access text; UPDATE sessions SET access = (SELECT token FROM hidden)", "1 rows in public.sessions were added or changed"},
		"a user that it puts there":      {"UPDATE sessions SET user_id = 7", "1 rows in public.sessions were added or changed"},
		"a table that cannot be emptied": {"CREATE TABLE made (token text PRIMARY KEY); INSERT INTO made SELECT * FROM hidden; CREATE TABLE needs (t text NOT NULL REFERENCES made); INSERT INTO needs SELECT * FROM hidden", "public.needs"},
	} {
		t.Run(name, func(t *testing.T) {
			url := seedCandidate(t)
			runSQL(t, url, `CREATE TABLE sessions (id text PRIMARY KEY, "sessionToken" text, user_id bigint); INSERT INTO sessions VALUES ('1', 'real');
				CREATE TABLE gone (token text);
				CREATE TABLE hidden (token text); INSERT INTO hidden VALUES ('real')`)
			env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest+"auth: {sessions: [made, gone]}\n")
			up, release, err := bringPreviousUp(t, env)
			require.NoError(t, err)
			defer release()
			require.Zero(t, countRows(t, url, "sessions"))
			runSQL(t, url, "INSERT INTO sessions VALUES ('ours', 'a persona is signed in')")
			runSQL(t, url, "DROP TABLE gone")
			up.workflows = nil // Nothing answers here, and that is not what this asks.
			got := env.o.migrateUnder(t.Context(), env.s, up, rollingInputs{Set: insights.MigrationSet{Tool: insights.ToolPrisma,
				Migrations: []insights.Migration{{Version: "0001", Name: "0001_a.sql", SQL: c.migration}}}})
			if c.blocked != "" {
				require.NotNil(t, got)
				require.Equal(t, insights.RollingBlocked, got.Verdict)
				require.Contains(t, got.Reason, c.blocked)
				return
			}
			require.Nil(t, got)
			require.Zero(t, countRows(t, url, "made"))
			require.Equal(t, 1, countRows(t, url, "sessions WHERE id = 'ours'"), "the persona is still signed in")
		})
	}
}

// Somebody can stop the run while the services start, after a migration has moved the
// sessions to another name.
func TestSessionsAreEmptiedWhenTheRunIsStopped(t *testing.T) {
	for name, c := range map[string]struct {
		after string
		fail  error
		gone  bool
	}{
		"while it starts":                {"", context.Canceled, false},
		"when it is up":                  {"", nil, false},
		"while it starts, not emptied":   {"; CREATE TABLE needs (t text NOT NULL REFERENCES new_logins); INSERT INTO needs VALUES ('real')", context.Canceled, true},
		"when it is up, and not emptied": {"; CREATE TABLE needs (t text NOT NULL REFERENCES new_logins); INSERT INTO needs VALUES ('real')", nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			url := seedCandidate(t)
			runSQL(t, url, `CREATE TABLE old_logins (token text PRIMARY KEY); INSERT INTO old_logins VALUES ('real')`)
			db := &realDB{fakeDB: newFakeDB("acmedb"), url: url}
			env := orderFixtureWith(t, db, builtManifest+"auth: {sessions: [new_logins]}\n")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			env.rt.look = func() { runSQL(t, url, "ALTER TABLE old_logins RENAME TO new_logins"+c.after) }
			env.rt.done = cancel
			env.rt.fail = c.fail
			_, err := env.o.Up(ctx)
			if c.gone {
				require.ErrorContains(t, err, "public.needs")
				require.Contains(t, env.rt.down, env.o.envID, "the environment was left with a real session")
				require.Empty(t, db.branches)
				return
			}
			require.Zero(t, countRows(t, url, "new_logins"))
		})
	}
}

// pulledDB verifies what arrived, as a provider does, and keeps the attestation.
type pulledDB struct{ *realDB }

func (d pulledDB) RefreshGolden(ctx context.Context, spec provider.GoldenSpec) (provider.GoldenVersion, error) {
	gv, _ := d.realDB.RefreshGolden(ctx, spec)
	att, err := spec.Verify(ctx, secret.New(d.url))
	gv.Attestation = att
	return gv, err
}

// A golden from the store is signed again here, and keeps what it said about its sessions.
func TestAPulledGoldenStillSaysWhatWasEmptied(t *testing.T) {
	for name, was := range map[string]*personas.EmptiedSessions{
		"recorded": {Tables: []personas.TableRows{{Table: "public.sessions", Rows: 3}}}, "not recorded": nil,
	} {
		t.Run(name, func(t *testing.T) {
			env := orderFixtureWith(t, pulledDB{&realDB{fakeDB: newFakeDB("acmedb"), url: seedCandidate(t)}}, builtManifest)
			env.o.opts.Manifest.Database.Golden = &schema.Golden{Storage: "local", StorageURL: t.TempDir()}
			// Left over from a refresh that failed, and it is about another golden.
			env.o.goldenSessions = &personas.EmptiedSessions{Kept: []string{"public.another"}}
			var said []string
			env.o.progress = func(line string) { said = append(said, line) }
			store, err := env.o.goldenStore()
			require.NoError(t, err)
			identity, err := env.o.GoldenIdentity()
			require.NoError(t, err)
			body, err := json.Marshal(verify.Attestation{Provenance: identity, Report: verify.Report{Sessions: was}})
			require.NoError(t, err)
			for object, content := range map[string]string{golden.DumpName("gv_1"): "dump", golden.AttestationName("gv_1"): string(body)} {
				require.NoError(t, store.Put(t.Context(), object, int64(len(content)), strings.NewReader(content)))
			}
			pulled, err := env.o.PullGolden(t.Context(), "gv_1")
			require.NoError(t, err)
			require.Equal(t, was, pulled.Report.Sessions)
			require.Equal(t, was == nil, strings.Contains(strings.Join(said, "\n"), goldenSaysNothing))
		})
	}
}

// storedViews hold what a session table held: one straight, one through a view, one
// through another stored view, and one without rows, which stays that way. The login is a
// number, because every text gets a masking rule.
const storedViews = `
CREATE TABLE app_logins (held bigint); INSERT INTO app_logins VALUES (424242);
CREATE TABLE plain (n int); INSERT INTO plain VALUES (1);
CREATE MATERIALIZED VIEW straight AS SELECT held FROM app_logins;
CREATE VIEW between AS SELECT held FROM app_logins;
CREATE MATERIALIZED VIEW through AS SELECT held FROM between;
CREATE MATERIALIZED VIEW above AS SELECT held FROM straight;
CREATE MATERIALIZED VIEW none AS SELECT held FROM app_logins WITH NO DATA;
CREATE MATERIALIZED VIEW counts AS SELECT n FROM plain;
CREATE MATERIALIZED VIEW spare AS SELECT n FROM plain;
CREATE MATERIALIZED VIEW needs_spare AS SELECT held FROM app_logins UNION ALL SELECT n FROM spare;
REFRESH MATERIALIZED VIEW spare WITH NO DATA;`

func storedViewsAreClean(t *testing.T, url string) {
	t.Helper()
	for _, view := range []string{"straight", "through", "above"} {
		require.Zero(t, countRows(t, url, view), "%s still has a real token", view)
	}
	require.Equal(t, 1, countRows(t, url, "counts"))
	require.Equal(t, 1, countRows(t, url, "needs_spare"), "it keeps the row that is no login")
	require.Equal(t, 2, countRows(t, url, "pg_matviews WHERE NOT ispopulated AND matviewname IN ('none', 'spare')"), "one that had no rows has none")
}

// The tables are empty, and what a stored view took from them is not a row of a table. No
// column here has a masking rule, so the masking alone had no reason to fill one again.
func TestAStoredViewKeepsNoRealSession(t *testing.T) {
	const manifest = builtManifest + "auth: {sessions: [app_logins, new_logins]}\n"
	const broken = "; CREATE FUNCTION one(n bigint) RETURNS int LANGUAGE plpgsql AS $$ BEGIN IF n = 0 THEN RAISE 'no rows'; END IF; RETURN 1; END $$; " +
		"CREATE MATERIALIZED VIEW needs AS SELECT public.one(count(*)) FROM app_logins"
	mask := func(t *testing.T, url string) error {
		env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
		env.o.progress = func(line string) { require.NotContains(t, line, "masked public.", "the control: no rule applies") }
		_, _, err := env.o.maskDatabase(t.Context(), maskPolicySession(t, env.o), secret.New(url), maskEventsKey(t), maskEventsRules(t), "h1", nil)
		return err
	}
	t.Run("in the masked copy", func(t *testing.T) {
		url := seedCandidate(t)
		runSQL(t, url, storedViews)
		require.Equal(t, 1, countRows(t, url, "above WHERE held = 424242"), "the control")
		require.NoError(t, mask(t, url))
		storedViewsAreClean(t, url)
	})
	t.Run("in the masked copy, when the table was empty already", func(t *testing.T) {
		url := seedCandidate(t)
		runSQL(t, url, storedViews+"DELETE FROM app_logins")
		require.NoError(t, mask(t, url))
		storedViewsAreClean(t, url)
	})
	t.Run("in the masked copy, and it cannot be filled", func(t *testing.T) {
		url := seedCandidate(t)
		runSQL(t, url, storedViews+broken)
		require.ErrorContains(t, mask(t, url), "public.needs")
	})
	t.Run("in an environment", func(t *testing.T) {
		url := seedCandidate(t)
		runSQL(t, url, storedViews+"CREATE TABLE apart (n int); CREATE MATERIALIZED VIEW other AS SELECT n FROM apart; INSERT INTO apart VALUES (1)")
		env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
		env.rt.look = func() { storedViewsAreClean(t, url) }
		_, err := env.o.Up(context.Background())
		require.NoError(t, err)
		require.Zero(t, countRows(t, url, "other"), "a view over other tables is not filled again")
	})
	t.Run("in an environment, after a migration", func(t *testing.T) {
		url := seedCandidate(t)
		runSQL(t, url, storedViews+"ALTER TABLE app_logins RENAME TO old_logins")
		env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
		env.rt.look = func() { runSQL(t, url, "ALTER TABLE old_logins RENAME TO new_logins") }
		_, err := env.o.Up(context.Background())
		require.NoError(t, err)
		storedViewsAreClean(t, url)
	})
	t.Run("in an environment, and it cannot be filled", func(t *testing.T) {
		url := seedCandidate(t)
		runSQL(t, url, storedViews+broken)
		env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
		_, err := env.o.Up(context.Background())
		require.Equal(t, "AF-DB-053", string(codeOf(err)))
		require.ErrorContains(t, err, "public.needs")
		require.ErrorContains(t, err, "WITH NO DATA")
		require.NotContains(t, env.log.snapshot(), "runtime.up")
	})
	t.Run("over what loses its tokens or its rows with them", func(t *testing.T) {
		url := seedCandidate(t)
		runSQL(t, url, `CREATE TABLE app_logins (id int PRIMARY KEY); INSERT INTO app_logins VALUES (1);
			CREATE TABLE notes (held bigint, login int REFERENCES app_logins ON DELETE CASCADE); INSERT INTO notes VALUES (424242, 1);
			CREATE TABLE accounts (provider text, "providerAccountId" text, access_token text); INSERT INTO accounts VALUES ('google', '7', 'planted');
			CREATE TABLE everything (held bigint); CREATE TABLE new_logins () INHERITS (everything); INSERT INTO new_logins VALUES (424242);
			CREATE MATERIALIZED VIEW a AS SELECT held FROM notes; CREATE MATERIALIZED VIEW b AS SELECT held FROM everything;
			CREATE MATERIALIZED VIEW c AS SELECT access_token FROM accounts WHERE access_token IS NOT NULL`)
		env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
		_, err := env.o.Up(context.Background())
		require.NoError(t, err)
		for _, view := range []string{"a", "b", "c"} {
			require.Zero(t, countRows(t, url, view), view)
		}
	})
	t.Run("over one part of the table", func(t *testing.T) {
		url := seedCandidate(t)
		runSQL(t, url, `CREATE TABLE app_logins (held bigint, n int) PARTITION BY LIST (n); CREATE TABLE part PARTITION OF app_logins FOR VALUES IN (1);
			INSERT INTO app_logins VALUES (424242, 1); CREATE MATERIALIZED VIEW straight AS SELECT held FROM part`)
		env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, manifest)
		_, err := env.o.Up(context.Background())
		require.NoError(t, err)
		require.Zero(t, countRows(t, url, "straight"))
	})
}

// A name in auth.sessions that no table has can be a typing mistake, or a table that a
// migration makes later. So it is said, and it stops only a copy that others will use.
func TestANameWithoutATableIsSaidAndNotPublished(t *testing.T) {
	const said = "no such table in this copy: new_logins, named in auth.sessions, so nothing was emptied for it"
	const alike = ". There is public.New_Logins, and upper and lower case have to match"
	for name, c := range map[string]struct {
		ddl, line string
		refused   bool
	}{
		"nothing like it": {"SELECT 1", said, true},
		"another case":    {`CREATE TABLE "New_Logins" (token text)`, said + alike, true},
		"it is there":     {"CREATE TABLE new_logins (token text)", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			url := seedCandidate(t)
			runSQL(t, url, c.ddl)
			env := orderFixtureWith(t, &realDB{fakeDB: newFakeDB("acmedb"), url: url}, builtManifest+"auth: {sessions: [new_logins]}\n")
			var lines []string
			env.o.progress = func(line string) { lines = append(lines, line) }
			s := maskPolicySession(t, env.o)
			_, _, err := env.o.maskDatabase(t.Context(), s, secret.New(url), maskEventsKey(t), maskEventsRules(t), "h1", nil)
			require.NoError(t, err, "making the copy goes on")
			if c.line != "" {
				require.Contains(t, lines, c.line)
			} else {
				require.NotContains(t, strings.Join(lines, "\n"), "no such table")
			}

			env.o.opts.Manifest.Database.Golden = &schema.Golden{Storage: "local", StorageURL: t.TempDir()}
			store, err := env.o.goldenStore()
			require.NoError(t, err)
			open, err := env.o.open(t.Context(), "test")
			require.NoError(t, err)
			defer open.close()
			err = env.o.publishGolden(t.Context(), open, store, provider.GoldenVersion{ID: "gv_1", Verified: true}, "{}")
			if c.refused {
				require.Equal(t, "AF-DB-053", string(codeOf(err)))
				require.ErrorContains(t, err, c.line)
				listed, err := store.List(t.Context(), "")
				require.NoError(t, err)
				require.Empty(t, listed)
				return
			}
			// Taking the dump needs a real provider, so it can fail here for another reason.
			if err != nil {
				require.NotContains(t, err.Error(), "no such table")
			}
		})
	}
	t.Run("the report has the last word", func(t *testing.T) {
		missing := personas.EmptiedSessions{Missing: []string{"new_logins"}}
		require.Empty(t, SessionsReport{Golden: &missing, Branch: missing}.Lines(), "a migration made it")
		require.Equal(t, []string{said}, SessionsReport{Golden: &missing, Branch: missing, Migrated: missing}.Lines())
	})
}
