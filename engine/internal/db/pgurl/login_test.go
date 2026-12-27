package pgurl

import (
	"context"
	"crypto/rand"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Everything a schema can hold that has an owner, and the roles it names.
const ownedSeed = `
CREATE EXTENSION IF NOT EXISTS citext;
CREATE SCHEMA "Shop";
CREATE TABLE "Shop".orders (id serial PRIMARY KEY, n int GENERATED ALWAYS AS IDENTITY, note text, mail citext);
INSERT INTO "Shop".orders (note) VALUES ('masked');
CREATE TABLE "Shop".parts (n int) PARTITION BY RANGE (n);
CREATE TABLE "Shop".part1 PARTITION OF "Shop".parts FOR VALUES FROM (0) TO (9);
CREATE VIEW "Shop".v AS SELECT note FROM "Shop".orders;
CREATE MATERIALIZED VIEW "Shop".mv AS SELECT note FROM "Shop".orders;
CREATE SEQUENCE "Shop".loose;
CREATE TYPE "Shop".mood AS ENUM ('ok'); CREATE DOMAIN "Shop".small AS int CHECK (VALUE < 9);
CREATE TYPE "Shop".pair AS (a int, b "Shop".mood); CREATE TYPE "Shop".span AS RANGE (subtype = int);
CREATE FUNCTION "Shop".f(a "Shop".mood, VARIADIC b int[]) RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1';
CREATE PROCEDURE "Shop".p(INOUT a int) LANGUAGE sql AS 'SELECT 1';
CREATE AGGREGATE "Shop".total(int) (sfunc = int4pl, stype = int);
CREATE FUNCTION "Shop".eq(int, text) RETURNS bool LANGUAGE sql AS 'SELECT true';
CREATE OPERATOR "Shop".=== (LEFTARG = int, RIGHTARG = text, FUNCTION = "Shop".eq);
CREATE OPERATOR CLASS "Shop".oc FOR TYPE int USING btree AS OPERATOR 1 <, FUNCTION 1 btint4cmp(int, int);
CREATE COLLATION "Shop".c (locale = 'C'); CREATE STATISTICS "Shop".st ON id, n FROM "Shop".orders;
CREATE TEXT SEARCH CONFIGURATION "Shop".tc (COPY = simple); CREATE TEXT SEARCH DICTIONARY "Shop".td (TEMPLATE = simple);
CREATE PUBLICATION x15_pub FOR TABLE "Shop".orders;
SELECT lo_create(4242);
ALTER TABLE "Shop".orders ENABLE ROW LEVEL SECURITY;
CREATE POLICY mine ON "Shop".orders TO x15_app USING (note = 'masked');
GRANT USAGE ON SCHEMA "Shop" TO x15_app; GRANT SELECT ON "Shop".orders TO x15_app, x15_climber;
GRANT SELECT (mail) ON "Shop".orders TO x15_col;
 GRANT USAGE ON SEQUENCE "Shop".loose TO x15_seq;
 GRANT USAGE ON SCHEMA "Shop" TO x15_schema;
 GRANT EXECUTE ON FUNCTION "Shop".eq(int,text) TO x15_func;
 ALTER DEFAULT PRIVILEGES IN SCHEMA "Shop" GRANT SELECT ON TABLES TO x15_app,x15_default;`

func testVerifier(t *testing.T, password string) string {
	t.Helper()
	verifier, err := scramVerifier(password)
	require.NoError(t, err)
	return quoteLiteral(verifier)
}

func testRole() string { return "test_" + strings.ToLower(rand.Text()) }

func ownedProvider(t *testing.T, admin string) (*Provider, func(string) string) {
	t.Helper()
	prefix := testRole()
	bind := func(sql string) string { return strings.ReplaceAll(sql, "x15_", prefix+"_") }
	p := loginProvider(t, admin, bind(ownedSeed))
	for _, role := range []string{"x15_app", "x15_strong", "x15_climber", "x15_col", "x15_seq", "x15_schema", "x15_func", "x15_default"} {
		name := bind(role)
		rights := " NOLOGIN"
		if role == "x15_strong" {
			rights += " CREATEDB"
		}
		require.NoError(t, p.exec(t.Context(), "CREATE ROLE "+name+rights))
		t.Cleanup(func() { require.NoError(t, p.exec(context.Background(), "DROP ROLE "+name)) })
	}
	require.NoError(t, p.exec(t.Context(), bind("GRANT x15_strong TO x15_climber")))
	return p, bind
}

func loginProvider(t *testing.T, admin, seed string) *Provider {
	t.Helper()
	p, err := New(context.Background(), Options{
		AdminURL: secrets.New(admin), Variable: "AF_PGURL_ADMIN_URL", SeedSQL: seed, Clock: clock.New(),
	})
	require.NoError(t, err)
	return p
}

func branchOf(t *testing.T, p *Provider, version, env string) provider.Branch {
	t.Helper()
	b, err := p.Branch(t.Context(), version, env)
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Destroy(context.Background(), b) })
	return b
}

func openAs(t *testing.T, p *Provider, b provider.Branch) *pgx.Conn {
	t.Helper()
	u, err := p.ConnString(t.Context(), b, provider.ConnDirect)
	require.NoError(t, err)
	c, err := pgx.Connect(t.Context(), u.Reveal())
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// The application, a migration and a check all use this one address. Each line
// worked before, with the admin login in it.
func TestALoginOpensItsOwnCopyAndNothingElse(t *testing.T) {
	admin := requirePostgres(t)
	p, bind := ownedProvider(t, admin)
	g := refresh(t, p, t.Context())
	mine, other := branchOf(t, p, g.ID, testRole()), branchOf(t, p, g.ID, testRole())
	golden := goldenPrefix + g.ID
	candidate := candidatePrefix + "151515"
	require.NoError(t, p.createDatabase(t.Context(), candidate, ""))
	require.NoError(t, p.comment(t.Context(), candidate, meta{Antifailure: marker, Kind: "candidate", CreatedAt: p.clock.Now()}))
	t.Cleanup(func() { _ = p.dropDatabase(context.Background(), candidate) })

	secret, err := url.Parse(admin)
	require.NoError(t, err)
	adminPassword, _ := secret.User.Password()
	raw, err := p.ConnString(t.Context(), mine, provider.ConnDirect)
	require.NoError(t, err)
	mineURL, err := url.Parse(raw.Reveal())
	require.NoError(t, err)
	require.NotEqual(t, secret.User.Username(), mineURL.User.Username())
	require.Equal(t, mine.ProviderRef, mineURL.User.Username())
	mineSecret, _ := mineURL.User.Password()
	require.NotContains(t, mineSecret, adminPassword)

	// Other packages make databases and roles on this server at the same time, so
	// only what this test made, and what every server has, is compared.
	q := quoteIdent
	databases := []string{mine.ProviderRef, other.ProviderRef, golden, candidate, "postgres", "template1"}
	roles := []string{mine.ProviderRef, other.ProviderRef, secret.User.Username(), bind("x15_strong"), bind("x15_climber")}
	server := func() string {
		var d, r string
		queryAdmin(t, admin, `SELECT string_agg(concat_ws(' ', d.datname, d.datdba, d.datistemplate, d.datallowconn, d.datacl,
			shobj_description(d.oid, 'pg_database')), ';' ORDER BY d.datname) FROM pg_database d WHERE d.datname = ANY($1)`, databases, &d)
		queryAdmin(t, admin, `SELECT string_agg(concat_ws(' ', rolname, rolsuper, rolcreatedb, rolcreaterole, rolcanlogin), ';' ORDER BY rolname)
			FROM pg_roles WHERE rolname = ANY($1)`, roles, &r)
		return d + "\n" + r
	}
	// What the login tries to make, and any database it owns under another name.
	made := func() string {
		var names, owned string
		queryAdmin(t, admin, `SELECT coalesce(string_agg(n, ','), '') FROM (SELECT datname::text n FROM pg_database
			UNION ALL SELECT rolname::text FROM pg_roles) x WHERE n = ANY($1)`, []string{"af_g_gv_9999", bind("x15_copy"), bind("x15_new")}, &names)
		queryAdmin(t, admin, `SELECT coalesce(string_agg(datname, ','), '') FROM pg_database
			WHERE datdba = (SELECT oid FROM pg_roles WHERE rolname = $1)`, mine.ProviderRef, &owned)
		return names + owned
	}
	before := server()
	require.Empty(t, made())

	for _, name := range databases[1:] {
		u := *mineURL
		u.Path = "/" + name
		_, err := pgx.Connect(t.Context(), u.String())
		require.Error(t, err, "opened %s", name)
		if name != golden {
			require.ErrorContains(t, err, "permission denied for database")
		}
		u.User = url.UserPassword(other.ProviderRef, mineSecret)
		_, err = pgx.Connect(t.Context(), u.String())
		require.Error(t, err, "opened %s with the neighbour's name", name)
	}

	c := openAs(t, p, mine)
	var super, createdb, createrole, bypass, replication bool
	require.NoError(t, c.QueryRow(t.Context(), `SELECT rolsuper, rolcreatedb, rolcreaterole, rolbypassrls, rolreplication
		FROM pg_roles WHERE rolname = current_user`).Scan(&super, &createdb, &createrole, &bypass, &replication))
	require.Equal(t, [5]bool{}, [5]bool{super, createdb, createrole, bypass, replication})
	for _, sql := range []string{
		"DROP DATABASE " + q(other.ProviderRef) + " WITH (FORCE)",
		"ALTER DATABASE " + q(golden) + " IS_TEMPLATE false", "ALTER DATABASE " + q(golden) + " ALLOW_CONNECTIONS true",
		"DROP DATABASE " + q(golden), "ALTER DATABASE " + q(other.ProviderRef) + " SET lock_timeout = 1",
		"COMMENT ON DATABASE " + q(golden) + " IS 'forged'", "COMMENT ON DATABASE " + q(other.ProviderRef) + " IS 'forged'",
		"COMMENT ON DATABASE " + q(mine.ProviderRef) + " IS 'forged'", "ALTER DATABASE " + q(mine.ProviderRef) + " IS_TEMPLATE true",
		"DO $$ BEGIN EXECUTE 'COMMENT ON DATABASE " + q(golden) + " IS ''forged'''; END $$",
		"CREATE DATABASE af_g_gv_9999", "CREATE DATABASE x15_copy TEMPLATE " + q(golden), "CREATE DATABASE x15_copy TEMPLATE " + q(other.ProviderRef),
		"GRANT CONNECT ON DATABASE " + q(other.ProviderRef) + " TO CURRENT_USER",
		"CREATE ROLE x15_new", "ALTER ROLE " + q(other.ProviderRef) + " PASSWORD " + testVerifier(t, "x"), "ALTER ROLE " + q(mine.ProviderRef) + " CREATEDB",
		"SET ROLE " + q(other.ProviderRef), "SET ROLE " + q(secret.User.Username()), "SET ROLE x15_strong", "SET ROLE x15_climber",
		"COPY (SELECT 1) TO PROGRAM 'true'", "SELECT pg_read_file('postgresql.conf')", "ALTER SYSTEM SET work_mem = '5MB'",
	} {
		_, err := c.Exec(t.Context(), bind(sql))
		require.Error(t, err, sql)
		if strings.HasPrefix(sql, "GRANT CONNECT") {
			continue
		}
		require.NotContains(t, err.Error(), "syntax error", sql)
	}
	require.Equal(t, before, server())
	require.Empty(t, made())
	// Its neighbour still works, with its row.
	var note string
	require.NoError(t, openAs(t, p, other).QueryRow(t.Context(), `SELECT note FROM "Shop".orders`).Scan(&note))
	require.Equal(t, "masked", note)
}

// The other direction: the login can do with its own copy what the
// application's own role does in production.
func TestALoginOwnsWhatIsInItsCopy(t *testing.T) {
	p, bind := ownedProvider(t, requirePostgres(t))
	g := refresh(t, p, t.Context())
	b := branchOf(t, p, g.ID, testRole())
	c := openAs(t, p, b)

	rows, err := c.Query(t.Context(), `
WITH ext AS (SELECT classid, objid FROM pg_depend WHERE deptype = 'e'), me AS (SELECT oid FROM pg_roles WHERE rolname = current_user),
s AS (SELECT oid FROM pg_namespace WHERE nspname NOT LIKE 'pg\_%' AND nspname <> 'information_schema'), all_of AS (
SELECT 'pg_class'::regclass c, oid, relname::text n, relowner o FROM pg_class WHERE relnamespace IN (SELECT oid FROM s)
UNION ALL SELECT 'pg_proc'::regclass, oid, proname, proowner FROM pg_proc WHERE pronamespace IN (SELECT oid FROM s)
UNION ALL SELECT 'pg_type'::regclass, oid, typname, typowner FROM pg_type WHERE typnamespace IN (SELECT oid FROM s)
UNION ALL SELECT 'pg_operator'::regclass, oid, oprname, oprowner FROM pg_operator WHERE oprnamespace IN (SELECT oid FROM s)
UNION ALL SELECT 'pg_opclass'::regclass, oid, opcname, opcowner FROM pg_opclass WHERE opcnamespace IN (SELECT oid FROM s)
UNION ALL SELECT 'pg_opfamily'::regclass, oid, opfname, opfowner FROM pg_opfamily WHERE opfnamespace IN (SELECT oid FROM s)
UNION ALL SELECT 'pg_collation'::regclass, oid, collname, collowner FROM pg_collation WHERE collnamespace IN (SELECT oid FROM s)
UNION ALL SELECT 'pg_ts_config'::regclass, oid, cfgname, cfgowner FROM pg_ts_config WHERE cfgnamespace IN (SELECT oid FROM s)
UNION ALL SELECT 'pg_ts_dict'::regclass, oid, dictname, dictowner FROM pg_ts_dict WHERE dictnamespace IN (SELECT oid FROM s)
UNION ALL SELECT 'pg_statistic_ext'::regclass, oid, stxname, stxowner FROM pg_statistic_ext WHERE stxnamespace IN (SELECT oid FROM s)
UNION ALL SELECT 'pg_publication'::regclass, oid, pubname, pubowner FROM pg_publication
UNION ALL SELECT 'pg_largeobject'::regclass, oid, 'large object', lomowner FROM pg_largeobject_metadata
UNION ALL SELECT 'pg_namespace'::regclass, oid, nspname, nspowner FROM pg_namespace WHERE oid IN (SELECT oid FROM s))
SELECT a.c::text || ' ' || a.n, a.o = (SELECT oid FROM me) FROM all_of a
WHERE NOT EXISTS (SELECT 1 FROM ext WHERE ext.classid = a.c AND ext.objid = a.oid)
  AND NOT EXISTS (SELECT 1 FROM ext JOIN pg_type e ON e.oid = ext.objid AND ext.classid = 'pg_type'::regclass WHERE a.c = 'pg_type'::regclass AND e.typarray = a.oid)
  -- Before 17 the multirange type Postgres makes for a range keeps its owner,
  -- and nobody may change it. It goes with the range, which is tried below.
  AND NOT (a.c = 'pg_type'::regclass AND a.n IN ('span_multirange', '_span_multirange'))`)
	require.NoError(t, err)
	seen := 0
	for rows.Next() {
		var what string
		var mine bool
		require.NoError(t, rows.Scan(&what, &mine))
		require.True(t, mine, "%s still belongs to the admin login", what)
		seen++
	}
	require.NoError(t, rows.Err())
	require.Greater(t, seen, 40)
	var visible int
	require.NoError(t, c.QueryRow(t.Context(), `SELECT count(*) FROM "Shop".orders`).Scan(&visible))
	require.Equal(t, 1, visible)
	_, err = c.Exec(t.Context(), `ALTER TABLE "Shop".orders FORCE ROW LEVEL SECURITY`)
	require.NoError(t, err)
	// No applicable policy for this row, even through the application group.
	_, err = c.Exec(t.Context(), `ALTER POLICY mine ON "Shop".orders USING (false)`)
	require.NoError(t, err)
	require.NoError(t, c.QueryRow(t.Context(), `SELECT count(*) FROM "Shop".orders`).Scan(&visible))
	require.Zero(t, visible)
	_, err = c.Exec(t.Context(), `ALTER TABLE "Shop".orders NO FORCE ROW LEVEL SECURITY`)
	require.NoError(t, err)

	for _, sql := range []string{
		`ALTER TABLE "Shop".orders ADD COLUMN extra text`, `CREATE INDEX CONCURRENTLY i ON "Shop".orders (note)`,
		`UPDATE "Shop".orders SET note = 'changed'`, `DROP FUNCTION "Shop".f`, `ALTER TYPE "Shop".mood ADD VALUE 'bad'`,
		`DROP TYPE "Shop".span`, "CREATE SCHEMA fresh", "CREATE TABLE public.t (id serial)", "CREATE EXTENSION IF NOT EXISTS citext", "CREATE EXTENSION hstore",
		"REFRESH MATERIALIZED VIEW \"Shop\".mv", "ALTER TABLE \"Shop\".orders DISABLE ROW LEVEL SECURITY", "TRUNCATE \"Shop\".orders RESTART IDENTITY",
		"SET ROLE x15_col", "RESET ROLE", "SET ROLE x15_seq", "RESET ROLE", "SET ROLE x15_schema", "RESET ROLE", "SET ROLE x15_func", "RESET ROLE", "SET ROLE x15_default", "RESET ROLE",
		"GRANT SELECT ON public.t TO x15_app", "SET ROLE x15_app", "SELECT note FROM \"Shop\".orders", "RESET ROLE",
		`CREATE TABLE "Shop".later (id int)`, "SELECT lo_unlink(4242)",
	} {
		_, err := c.Exec(t.Context(), bind(sql))
		require.NoError(t, err, sql)
	}
	var granted bool
	require.NoError(t, c.QueryRow(t.Context(), bind(`SELECT has_table_privilege('x15_app', '"Shop".later', 'SELECT')`)).Scan(&granted))
	require.True(t, granted, "default privileges did not come along")
}

// af down has to leave nothing, also after a copy did what it could to stay.
func TestTheLoginGoesWithItsCopy(t *testing.T) {
	admin := requirePostgres(t)
	p, _ := ownedProvider(t, admin)
	g := refresh(t, p, t.Context())
	gone := testRole()
	b := branchOf(t, p, g.ID, gone)
	exists := func() (n int) {
		queryAdmin(t, admin, `SELECT (SELECT count(*) FROM pg_roles WHERE rolname = $1) + (SELECT count(*) FROM pg_database WHERE datname = $1)`, b.ProviderRef, &n)
		return n
	}
	require.Equal(t, 2, exists())
	u, err := p.ConnString(t.Context(), b, provider.ConnDirect)
	require.NoError(t, err)
	in, err := url.Parse(u.Reveal())
	require.NoError(t, err)
	in.Path = "/postgres"
	if c, err := pgx.Connect(t.Context(), in.String()); err == nil {
		// Everybody may create here before Postgres 15. A name that this package
		// uses must not be found.
		_, _ = c.Exec(t.Context(), "CREATE FUNCTION public.concat_ws(text, name) RETURNS text LANGUAGE sql AS 'SELECT NULL::text'")
		_, _ = c.Exec(t.Context(), "CREATE TABLE public.x15_left (id int)")
		defer func() { _ = c.Close(context.Background()) }()
	}
	require.NoError(t, p.Destroy(t.Context(), b))
	require.Zero(t, exists())
	require.NoError(t, p.Destroy(t.Context(), b), "a second teardown")

	// Reusing a live copy keeps the credential. Recreating it rotates it.
	next := refresh(t, p, t.Context())
	b2 := branchOf(t, p, next.ID, gone)
	first, err := p.ConnString(t.Context(), b2, provider.ConnDirect)
	require.NoError(t, err)
	reused, err := p.Branch(t.Context(), next.ID, gone)
	require.NoError(t, err)
	same, err := p.ConnString(t.Context(), reused, provider.ConnDirect)
	require.NoError(t, err)
	require.True(t, first.Equal(same))
	require.False(t, first.Equal(u))
	require.Error(t, pgcopy.Ping(t.Context(), u))
	require.NoError(t, p.Reset(t.Context(), b2))
	again, err := p.ConnString(t.Context(), b2, provider.ConnDirect)
	require.NoError(t, err)
	require.False(t, again.Equal(first))
	require.Error(t, pgcopy.Ping(t.Context(), first))
	require.NoError(t, pgcopy.Ping(t.Context(), again))
}

// Every place a run can die in, and what the next one does.
func TestARunThatDiedBetweenTheStepsIsFinished(t *testing.T) {
	admin := requirePostgres(t)
	p, _ := ownedProvider(t, admin)
	g := refresh(t, p, t.Context())
	died := testRole()
	name, err := branchName(died)
	require.NoError(t, err)
	b := provider.Branch{EnvID: died, ProviderRef: name}
	t.Cleanup(func() { _ = p.Destroy(context.Background(), b) })
	record := meta{Antifailure: marker, Kind: "branch", Version: g.ID, EnvID: died, CreatedAt: p.clock.Now(), Pending: true}
	for step, make := range []func(){
		func() {},
		func() { require.NoError(t, p.makeRole(t.Context(), name)) },
		func() { require.NoError(t, p.giveLogin(t.Context(), name)) },
	} {
		require.NoError(t, p.createDatabase(t.Context(), name, goldenPrefix+g.ID))
		require.NoError(t, p.comment(t.Context(), name, record))
		make()
		_, err := p.ConnString(t.Context(), b, provider.ConnDirect)
		require.ErrorContains(t, err, "is not ready", "step %d", step)
		got, err := p.Branch(t.Context(), g.ID, died)
		require.NoError(t, err)
		_, err = openAs(t, p, got).Exec(t.Context(), `ALTER TABLE "Shop".orders ADD COLUMN extra text`)
		require.NoError(t, err, "step %d", step)
		require.NoError(t, p.Destroy(t.Context(), got))
	}
	// A login without its database is swept by the next refresh.
	require.NoError(t, p.createDatabase(t.Context(), name, goldenPrefix+g.ID))
	require.NoError(t, p.makeRole(t.Context(), name))
	require.NoError(t, p.exec(t.Context(), "DROP DATABASE "+quoteIdent(name)))
	require.NoError(t, p.sweepLogins(t.Context()))
	var n int
	queryAdmin(t, admin, "SELECT count(*) FROM pg_roles WHERE rolname = $1", name, &n)
	require.Zero(t, n)

	// A role with that name that is not ours is refused and stays.
	require.NoError(t, p.exec(t.Context(), "CREATE ROLE "+quoteIdent(name)))
	defer func() { _ = p.exec(context.Background(), "DROP ROLE IF EXISTS "+quoteIdent(name)) }()
	_, err = p.Branch(t.Context(), g.ID, died)
	require.Error(t, err)
	require.NoError(t, p.Destroy(t.Context(), b))
	queryAdmin(t, admin, "SELECT count(*) FROM pg_roles WHERE rolname = $1", name, &n)
	require.Equal(t, 1, n)
}

// An older copy can be removed but must never give out the shared login.
func TestACopyFromBeforeRefusesTheSharedLoginAndIsClosed(t *testing.T) {
	admin := requirePostgres(t)
	p, _ := ownedProvider(t, admin)
	g := refresh(t, p, t.Context())
	older := testRole()
	old, err := branchName(older)
	require.NoError(t, err)
	require.NoError(t, p.exec(t.Context(), "CREATE DATABASE "+quoteIdent(old)+" TEMPLATE "+quoteIdent(goldenPrefix+g.ID)))
	b := provider.Branch{EnvID: older, ProviderRef: old}
	t.Cleanup(func() { _ = p.Destroy(context.Background(), b) })
	require.NoError(t, p.comment(t.Context(), old, meta{Antifailure: marker, Kind: "branch", Version: g.ID, EnvID: older, CreatedAt: p.clock.Now()}))
	kept, err := p.Branch(t.Context(), g.ID, older)
	require.NoError(t, err)
	u, err := p.ConnString(t.Context(), kept, provider.ConnDirect)
	require.ErrorContains(t, err, "af down and af up")
	require.True(t, u.IsZero())
	health, herr := p.Health(t.Context(), kept)
	require.NoError(t, herr)
	require.Contains(t, health.Detail, "af down")
	require.ErrorContains(t, err, "before copies had a login")

	fresh := branchOf(t, p, g.ID, testRole())
	raw, err := p.ConnString(t.Context(), fresh, provider.ConnDirect)
	require.NoError(t, err)
	in, err := url.Parse(raw.Reveal())
	require.NoError(t, err)
	in.Path = "/" + old
	_, err = pgx.Connect(t.Context(), in.String())
	require.ErrorContains(t, err, "permission denied for database")
}

// Two admin logins with fewer rights. One may create roles and one may not.
func TestAnAdminLoginThatIsNoSuperuser(t *testing.T) {
	admin := requirePostgres(t)
	in, err := url.Parse(admin)
	require.NoError(t, err)
	seed := `CREATE SCHEMA s; CREATE TABLE s.t (id serial, note text); CREATE FUNCTION s.f() RETURNS int LANGUAGE sql AS 'SELECT 1'; CREATE VIEW s.v AS SELECT * FROM s.t`
	for _, able := range []bool{true, false} {
		role := testRole()
		t.Run(role, func(t *testing.T) {
			root := loginProvider(t, admin, seed)
			require.NoError(t, root.closeMaintenance(t.Context()))
			rights := "CREATEDB"
			if able {
				rights += " CREATEROLE"
			}

			require.NoError(t, root.exec(t.Context(), "CREATE ROLE "+role+" LOGIN PASSWORD "+testVerifier(t, "pw")+" "+rights))
			t.Cleanup(func() { require.NoError(t, root.exec(context.Background(), "DROP ROLE "+role)) })
			if in.Path == "/postgres" || in.Path == "" {
				require.NoError(t, root.exec(t.Context(), "GRANT CONNECT ON DATABASE postgres TO "+role))
				t.Cleanup(func() {
					require.NoError(t, root.exec(context.Background(), "REVOKE CONNECT ON DATABASE postgres FROM "+role))
				})
			}
			u := *in
			u.User = url.UserPassword(role, "pw")
			p := loginProvider(t, u.String(), seed)
			g := refresh(t, p, t.Context())
			if !able {
				_, err := p.Branch(t.Context(), g.ID, testRole())
				require.ErrorContains(t, err, "may not create roles")
				require.ErrorContains(t, err, "cannot be isolated")
				return
			}
			b := branchOf(t, p, g.ID, testRole())

			c := openAs(t, p, b)
			_, err = c.Exec(t.Context(), "ALTER TABLE s.t ADD COLUMN x int; DROP VIEW s.v; CREATE TABLE s.u (id int)")
			require.NoError(t, err)
			_ = c.Close(t.Context())
			require.Equal(t, b.ProviderRef, c.Config().User)
			other := branchOf(t, p, g.ID, testRole())
			raw, err := p.ConnString(t.Context(), b, provider.ConnDirect)
			require.NoError(t, err)
			x, err := url.Parse(raw.Reveal())
			require.NoError(t, err)
			x.Path = "/" + other.ProviderRef
			_, err = pgx.Connect(t.Context(), x.String())
			require.ErrorContains(t, err, "permission denied for database")
			require.NoError(t, p.Destroy(t.Context(), b))
			require.NoError(t, p.Destroy(t.Context(), other))
		})
	}
}

// A superuser's session stands in for the server's automatic cleanup, which no test
// can start on a server it shares. Postgres refuses to close either of them.
func TestACopyIsDroppedWhileASessionMayNotBeClosed(t *testing.T) {
	admin := requirePostgres(t)
	root := loginProvider(t, admin, "")
	role := testRole()
	require.NoError(t, root.exec(t.Context(), "CREATE ROLE "+role+" LOGIN CREATEDB CREATEROLE PASSWORD "+testVerifier(t, "pw")))
	t.Cleanup(func() { require.NoError(t, root.exec(context.Background(), "DROP ROLE "+role)) })
	low, err := url.Parse(admin)
	require.NoError(t, err)
	low.User = url.UserPassword(role, "pw")
	if low.Path == "/postgres" || low.Path == "" {
		low.Path = "/template1"
	}
	p := loginProvider(t, low.String(), "")

	held := func(t *testing.T) (string, *pgx.Conn) {
		name := candidatePrefix + testRole()
		require.NoError(t, p.createDatabase(t.Context(), name, ""))
		t.Cleanup(func() {
			require.NoError(t, root.exec(context.Background(), "DROP DATABASE IF EXISTS "+quoteIdent(name)+" WITH (FORCE)"))
		})
		require.NoError(t, p.comment(t.Context(), name, meta{Antifailure: marker, Kind: "candidate", CreatedAt: p.clock.Now()}))
		inside, err := url.Parse(admin)
		require.NoError(t, err)
		inside.Path = "/" + name
		c, err := pgx.Connect(t.Context(), inside.String())
		require.NoError(t, err)
		t.Cleanup(func() { _ = c.Close(context.Background()) })
		require.True(t, notAllowed(p.exec(t.Context(), "DROP DATABASE "+quoteIdent(name)+" WITH (FORCE)")))
		return name, c
	}

	t.Run("it leaves", func(t *testing.T) {
		name, c := held(t)
		done := make(chan struct{})
		go func() {
			defer close(done)
			time.Sleep(time.Second)
			_ = c.Close(context.Background())
		}()
		require.NoError(t, p.dropDatabase(t.Context(), name))
		<-done
		_, found, err := p.lookup(t.Context(), name)
		require.NoError(t, err)
		require.False(t, found)
	})
	t.Run("it stays", func(t *testing.T) {
		name, c := held(t)
		err := p.dropDatabase(t.Context(), name)
		require.ErrorContains(t, err, "drop the database "+name)
		require.ErrorContains(t, err, "Still connected, and not ours to close: "+c.Config().User)
		require.NoError(t, c.Ping(t.Context()))
	})
}

func TestPgurlReadBack(t *testing.T) {
	p, ctx := newProvider(t)
	g := refresh(t, p, ctx)
	b := branchOf(t, p, g.ID, "test-"+rand.Text()[:12])
	role := quoteIdent(b.ProviderRef)
	for _, step := range []struct{ change, restore string }{
		{"REVOKE CREATE ON DATABASE " + role + " FROM " + role, "GRANT CREATE ON DATABASE " + role + " TO " + role},
		{"ALTER ROLE " + role + " CREATEDB", "ALTER ROLE " + role + " NOCREATEDB"},
		{"GRANT CONNECT ON DATABASE postgres TO " + role, "REVOKE CONNECT ON DATABASE postgres FROM " + role},
	} {
		require.NoError(t, p.exec(ctx, step.change))
		value, err := p.ConnString(ctx, b, provider.ConnDirect)
		require.NoError(t, p.exec(ctx, step.restore))
		require.Error(t, err)
		require.True(t, value.IsZero())
	}
}

func TestPgurlInterruptedCreate(t *testing.T) {
	p, ctx := newProvider(t)
	g := refresh(t, p, ctx)
	env := "test-" + rand.Text()[:12]
	name, err := branchName(env)
	require.NoError(t, err)
	require.NoError(t, p.createDatabase(ctx, name, goldenPrefix+g.ID))
	t.Cleanup(func() { _ = p.Destroy(ctx, provider.Branch{EnvID: env}) })
	r, found, err := p.lookup(ctx, name)
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, r.meta.Pending)
	require.Equal(t, marker, r.meta.Antifailure)
}

func TestPgurlRevokeMustTakeEffect(t *testing.T) {
	p, ctx := newProvider(t)
	role := "test_" + strings.ToLower(rand.Text())
	require.NoError(t, p.exec(ctx, "CREATE ROLE "+role+" LOGIN CREATEDB CREATEROLE PASSWORD "+testVerifier(t, "pw")))
	t.Cleanup(func() { require.NoError(t, p.exec(ctx, "DROP ROLE "+role)) })
	// This fixture needs a fresh server with stock permissions.
	var open bool
	queryAdmin(t, p.admin.Reveal(), "SELECT has_database_privilege($1,'postgres','CONNECT')", role, &open)
	if !open {
		t.Skip("maintenance access is already closed")
	}
	limited := loginProvider(t, withRole(p.admin.Reveal(), role, "pw"), "")
	require.ErrorContains(t, limited.closeMaintenance(ctx), "cannot isolate")
}

func TestPgurlUnfinishedDatabase(t *testing.T) {
	p, ctx := newProvider(t)
	g := refresh(t, p, ctx)
	for _, retry := range []bool{false, true} {
		env := testRole()
		name, err := branchName(env)
		require.NoError(t, err)
		stage := p.stageName(name)
		require.NoError(t, p.exec(ctx, "CREATE DATABASE "+quoteIdent(stage)+" TEMPLATE "+quoteIdent(g.ProviderRef)+" ALLOW_CONNECTIONS false"))
		t.Cleanup(func() { _ = p.exec(ctx, "DROP DATABASE IF EXISTS "+quoteIdent(stage)) })
		if retry {
			b := branchOf(t, p, g.ID, env)
			require.NoError(t, openAs(t, p, b).Ping(ctx))
		} else {
			require.NoError(t, p.Destroy(ctx, provider.Branch{EnvID: env}))
		}
		_, found, err := p.lookup(ctx, stage)
		require.NoError(t, err)
		require.False(t, found)
	}
}

func TestForeignRoleMarker(t *testing.T) {
	p, ctx := newProvider(t)
	for _, record := range []string{`{"antifailure":"pgurl","kind":"login","created":42}`, `{"antifailure":"pgurl","kind":"login","created":"2026-12-01T00:00:00Z"}`} {
		name := branchPrefix + testRole()
		require.NoError(t, p.exec(ctx, "CREATE ROLE "+name))
		t.Cleanup(func() { require.NoError(t, p.exec(ctx, "DROP ROLE IF EXISTS "+name)) })
		require.NoError(t, p.exec(ctx, "COMMENT ON ROLE "+name+" IS "+quoteLiteral(record)))
		err := p.sweepLogins(ctx)
		require.Error(t, err)
		require.Error(t, p.dropRole(ctx, name))
		var n int
		queryAdmin(t, p.admin.Reveal(), "SELECT count(*) FROM pg_roles WHERE rolname=$1", name, &n)
		require.Equal(t, 1, n)
	}
}

func TestRoleProofBoundToServerAndCopy(t *testing.T) {
	p, ctx := newProvider(t)
	g := refresh(t, p, ctx)
	b := branchOf(t, p, g.ID, testRole())
	other := *p
	other.hostport = "different.invalid:5432"
	_, err := other.ConnString(ctx, b, provider.ConnDirect)
	require.ErrorContains(t, err, "cannot confirm ownership")
	var comment string
	queryAdmin(t, p.admin.Reveal(), "SELECT shobj_description(oid,'pg_authid') FROM pg_roles WHERE rolname=$1", b.ProviderRef, &comment)
	name := branchPrefix + testRole()
	require.NoError(t, p.exec(ctx, "CREATE ROLE "+name))
	t.Cleanup(func() { require.NoError(t, p.exec(ctx, "DROP ROLE "+name)) })
	require.NoError(t, p.exec(ctx, "COMMENT ON ROLE "+name+" IS "+quoteLiteral(comment)))
	require.ErrorContains(t, p.dropRole(ctx, name), "cannot confirm ownership")
}

func TestCopyPreservesConnectionOptions(t *testing.T) {
	u, err := url.Parse(requirePostgres(t))
	require.NoError(t, err)
	q := u.Query()
	q.Set("options", "-csearch_path=app")
	u.RawQuery = q.Encode()
	p := loginProvider(t, u.String(), "CREATE SCHEMA app; CREATE TABLE app.orders(id int)")
	g := refresh(t, p, t.Context())
	c := openAs(t, p, branchOf(t, p, g.ID, testRole()))
	_, err = c.Exec(t.Context(), "ALTER TABLE orders ADD COLUMN note text")
	require.NoError(t, err)
	_, err = c.Exec(t.Context(), "ALTER ROLE CURRENT_USER SET statement_timeout = '5s'")
	require.NoError(t, err)
}

func TestPgurlVerificationSweep(t *testing.T) {
	p, ctx := newProvider(t)
	g := refresh(t, p, ctx)
	b := branchOf(t, p, g.ID, "verify/"+rand.Text())
	keep := branchOf(t, p, g.ID, testRole())
	visitor := *p
	visitor.clock = clock.NewFake(p.clock.Now().Add(7 * time.Hour))
	conn := openAs(t, p, b)
	visitor.sweepCandidates(ctx)
	require.NoError(t, conn.Ping(ctx))
	_, found, err := p.lookup(ctx, b.ProviderRef)
	require.NoError(t, err)
	require.True(t, found, "a copy in use stays")
	require.NoError(t, conn.Close(ctx))
	// The server ends a closed session a moment later.
	require.Eventually(t, func() bool {
		visitor.sweepCandidates(ctx)
		_, found, err := p.lookup(ctx, b.ProviderRef)
		return err == nil && !found
	}, 10*time.Second, 50*time.Millisecond)
	require.NoError(t, openAs(t, p, keep).Ping(ctx))
}
