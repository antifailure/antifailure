package personas_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/personas"
)

// inSchema runs a test in a schema of its own, and gives a way to count.
func inSchema(t *testing.T, ddl string) (*pgx.Conn, func(string) int) {
	t.Helper()
	conn, done := requireDatabase(t)
	ctx := context.Background()
	_, err := conn.Exec(ctx, "DROP SCHEMA IF EXISTS s8, auth CASCADE; CREATE SCHEMA s8; SET search_path = s8;"+ddl)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = conn.Exec(context.Background(), "DROP SCHEMA IF EXISTS s8 CASCADE"); done() })
	return conn, func(table string) int {
		var n int
		require.NoError(t, conn.QueryRow(ctx, "SELECT count(*) FROM s8."+table).Scan(&n))
		return n
	}
}

// One row in each table, as the framework's own migration makes it.
func TestEachFrameworksSessionTableIsKnown(t *testing.T) {
	for name, ddl := range map[string]string{
		"Auth.js, Prisma":           `CREATE TABLE "Session" (id text, "sessionToken" text, "userId" text, expires timestamp); INSERT INTO "Session" VALUES ('1');ALTER TABLE "Session" RENAME TO x`,
		"Auth.js, verification":     `CREATE TABLE x (identifier text, token text, expires timestamp); INSERT INTO x VALUES ('1')`,
		"Better Auth":               `CREATE TABLE x (id text, token text, "userId" text, "expiresAt" timestamp); INSERT INTO x VALUES ('1')`,
		"Better Auth, verification": `CREATE TABLE x (id text, identifier text, value text, "expiresAt" timestamp); INSERT INTO x VALUES ('1')`,
		"Lucia":                     `CREATE TABLE x (id text, user_id text, expires_at timestamptz); INSERT INTO x VALUES ('1')`,
		"connect-pg-simple":         `CREATE TABLE x (sid text, sess json, expire timestamp); INSERT INTO x VALUES ('1')`,
		"Rails":                     `CREATE TABLE x (id bigint, session_id text, data text); INSERT INTO x VALUES (1)`,
		"Laravel":                   `CREATE TABLE x (id text, user_id bigint, payload text, last_activity int); INSERT INTO x VALUES ('1')`,
		"Django":                    `CREATE TABLE x (session_key text, session_data text, expire_date timestamptz); INSERT INTO x VALUES ('1')`,
		"Django REST":               `CREATE TABLE x (key text, created timestamptz, user_id int); INSERT INTO x VALUES ('1')`,
		"Sanctum":                   `CREATE TABLE x (id bigint, tokenable_type text, tokenable_id bigint, token text); INSERT INTO x VALUES (1)`,
		"Laravel, password reset":   `CREATE TABLE x (email text, token text); INSERT INTO x VALUES ('1')`,
		"Passport":                  `CREATE TABLE x (id text, user_id bigint, client_id text, revoked bool); INSERT INTO x VALUES ('1')`,
		"Passport, code":            `CREATE TABLE x (id text, user_id bigint, client_id text, revoked bool); INSERT INTO x VALUES ('1')`,
		"Passport, refresh":         `CREATE TABLE x (id text, access_token_id text, revoked bool); INSERT INTO x VALUES ('1')`,
		"Doorkeeper":                `CREATE TABLE x (id bigint, resource_owner_id bigint, token text); INSERT INTO x VALUES (1)`,
		"Phoenix":                   `CREATE TABLE x (id bigint, user_id bigint, token bytea, context text); INSERT INTO x VALUES (1)`,
	} {
		table := map[string]string{
			"Auth.js, Prisma": `"Session"`, "Auth.js, verification": "verification_token", "Better Auth": "session",
			"Better Auth, verification": "verification", "Lucia": "user_session", "connect-pg-simple": "session", "Rails": "sessions",
			"Laravel": "sessions", "Django": "django_session", "Django REST": "authtoken_token", "Sanctum": "personal_access_tokens",
			"Laravel, password reset": "password_reset_tokens", "Passport": "oauth_access_tokens", "Passport, code": "oauth_auth_codes",
			"Passport, refresh": "oauth_refresh_tokens", "Doorkeeper": "oauth_access_grants", "Phoenix": "users_tokens",
		}[name]
		t.Run(name, func(t *testing.T) {
			conn, count := inSchema(t, ddl+";ALTER TABLE x RENAME TO "+table)
			require.Equal(t, 1, count(table))
			done, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{})
			require.NoError(t, err)
			require.Len(t, done.Tables, 1)
			require.Empty(t, done.Unknown, "what was emptied is not also said to be untouched")
			require.Zero(t, count(table))
		})
	}
}

func TestATableThatOnlySharesTheNameIsLeftAlone(t *testing.T) {
	conn, count := inSchema(t, `CREATE TABLE sessions (id int, tutor text, starts_at timestamptz, user_id int); INSERT INTO sessions VALUES (1);
		CREATE TABLE verification (id int, document text); INSERT INTO verification VALUES (1);
		CREATE TABLE user_session (id int, user_id int, expires_at timestamptz, course text); INSERT INTO user_session VALUES (1);
		CREATE TABLE refresh_tokens (user_id int, token text); INSERT INTO refresh_tokens VALUES (1); CREATE TABLE device_tokens (t text);
		CREATE TABLE api_keys (user_id int, token text); INSERT INTO api_keys VALUES (1)`)
	done, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{Named: []string{"s8.gone"}})
	require.NoError(t, err)
	require.Empty(t, done.Tables)
	require.Equal(t, []string{"s8.gone"}, done.Missing)
	require.Equal(t, []string{"s8.refresh_tokens", "s8.sessions", "s8.user_session"}, done.Unknown, "said, and not touched; an empty one is not worth a word")
	for _, table := range []string{"sessions", "verification", "api_keys", "user_session", "refresh_tokens"} {
		require.Equal(t, 1, count(table), table)
	}
}

const loginsAnd = `CREATE TABLE logins (id int PRIMARY KEY); INSERT INTO logins VALUES (1), (2);`

// What refers to a session keeps its rows, as its foreign key says.
func TestWhatRefersToASessionIsNotEmptiedWithIt(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		ddl  string
		left int
	}{
		"set null":           {`CREATE TABLE carts (id int, login int REFERENCES logins ON DELETE SET NULL); INSERT INTO carts VALUES (1, 1), (2, NULL)`, 2},
		"cascade":            {`CREATE TABLE carts (id int, login int REFERENCES logins ON DELETE CASCADE); INSERT INTO carts VALUES (1, 1), (2, NULL)`, 1},
		"nothing, may empty": {`CREATE TABLE carts (id int, login int REFERENCES logins); INSERT INTO carts VALUES (1, 1), (2, NULL)`, 2},
	} {
		t.Run(name, func(t *testing.T) {
			conn, count := inSchema(t, loginsAnd+c.ddl)
			done, err := personas.EmptySessions(ctx, conn, personas.SessionRules{Named: []string{"s8.logins"}})
			require.NoError(t, err)
			require.Zero(t, count("logins"))
			require.Equal(t, c.left, count("carts"))
			require.Zero(t, count("carts WHERE login IS NOT NULL"))
			if c.left == 1 {
				require.Equal(t, []personas.TableRows{{Table: "s8.carts", Rows: 1}}, done.Removed)
				require.Empty(t, done.Unlinked)
			} else {
				require.Equal(t, []string{"s8.carts"}, done.Unlinked)
				require.Empty(t, done.Removed)
			}
		})
	}
	t.Run("nothing, and may not be empty", func(t *testing.T) {
		conn, count := inSchema(t, loginsAnd+`CREATE TABLE carts (login int NOT NULL REFERENCES logins); INSERT INTO carts VALUES (1)`)
		_, err := personas.EmptySessions(ctx, conn, personas.SessionRules{Named: []string{"s8.logins"}})
		require.ErrorContains(t, err, "Add s8.carts to auth.sessions")
		require.Equal(t, 2, count("logins"))
		require.Equal(t, 1, count("carts"))
		_, err = personas.EmptySessions(ctx, conn, personas.SessionRules{Named: []string{"s8.logins", "s8.carts"}})
		require.NoError(t, err, "and what the message says to do works")
		require.Zero(t, count("logins"))
	})
	t.Run("a table that refers and holds no such row says nothing", func(t *testing.T) {
		conn, count := inSchema(t, loginsAnd+`CREATE TABLE carts (login int REFERENCES logins); INSERT INTO carts VALUES (NULL)`)
		done, err := personas.EmptySessions(ctx, conn, personas.SessionRules{Named: []string{"s8.logins"}})
		require.NoError(t, err)
		require.Empty(t, append(done.Unlinked, done.Names()[1:]...))
		require.Equal(t, 1, count("carts"))
	})
}

// With one table outside, the tables inside are deleted from one by one, and one of
// them may have to wait for another.
func TestSessionTablesThatReferToEachOtherAreEmptiedInTheRightOrder(t *testing.T) {
	conn, count := inSchema(t, loginsAnd+`CREATE TABLE tokens (id int PRIMARY KEY, login int NOT NULL REFERENCES logins); INSERT INTO tokens VALUES (1, 1);
		CREATE TABLE carts (login int REFERENCES logins ON DELETE SET NULL); INSERT INTO carts VALUES (1)`)
	done, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{Named: []string{"s8.logins", "s8.tokens"}})
	require.NoError(t, err)
	require.Equal(t, []string{"s8.logins", "s8.tokens"}, done.Names())
	require.Zero(t, count("logins"))
	require.Zero(t, count("tokens"))
	require.Equal(t, 1, count("carts"))
}

// Its rows live on another server, and emptying it there can be emptying production.
func TestATableOnAnotherServerIsRefused(t *testing.T) {
	for name, ddl := range map[string]string{
		"itself":      `CREATE FOREIGN TABLE far (id int) SERVER s8_far`,
		"a partition": `CREATE TABLE far (id int) PARTITION BY RANGE (id); CREATE FOREIGN TABLE far_1 PARTITION OF far FOR VALUES FROM (0) TO (9) SERVER s8_far`,
	} {
		t.Run(name, func(t *testing.T) {
			conn, _ := inSchema(t, `CREATE EXTENSION IF NOT EXISTS postgres_fdw; DROP SERVER IF EXISTS s8_far CASCADE; CREATE SERVER s8_far FOREIGN DATA WRAPPER postgres_fdw;`+ddl)

			for _, refresh := range []bool{false, true} {
				_, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{Named: []string{"s8.far"}, Refresh: refresh})
				require.ErrorContains(t, err, "another server")
			}
			_, _ = conn.Exec(context.Background(), "DROP SERVER s8_far CASCADE")
		})
	}
}

// A role that may not see every row must not report that none is left.
func TestRowsAPolicyHidesAreNotReportedAsGone(t *testing.T) {
	ctx := context.Background()
	conn, count := inSchema(t, loginsAnd+`CREATE TABLE carts (login int REFERENCES logins ON DELETE SET NULL); INSERT INTO carts VALUES (1);
		ALTER TABLE logins ENABLE ROW LEVEL SECURITY; DROP ROLE IF EXISTS s8_role; CREATE ROLE s8_role;
		GRANT USAGE ON SCHEMA s8 TO s8_role; GRANT ALL ON ALL TABLES IN SCHEMA s8 TO s8_role; SET ROLE s8_role`)
	_, err := personas.EmptySessions(ctx, conn, personas.SessionRules{Named: []string{"s8.logins"}})
	require.Error(t, err)
	_, rerr := conn.Exec(ctx, "RESET ROLE")
	require.NoError(t, rerr)
	require.Equal(t, 2, count("logins"))
	_, _ = conn.Exec(ctx, "DROP OWNED BY s8_role; DROP ROLE s8_role")
}

// The login of a copy on the customer's own server owns the tables and may not bypass a
// policy. FORCE binds an owner too, and it has to be there again afterwards.
func TestAnOwnerBoundByItsOwnPolicyStillEmptiesTheTable(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct{ ddl, table, left string }{
		"emptied whole": {"", "logins", ""},
		"emptied by row, with a check that waits": {`CREATE TABLE carts (login int REFERENCES logins DEFERRABLE INITIALLY DEFERRED);
			INSERT INTO carts VALUES (1)`, "logins", "carts WHERE login IS NULL"},
		"a table that refers to it": {`CREATE TABLE carts (login int REFERENCES logins ON DELETE SET NULL);
			INSERT INTO carts VALUES (1)`, "carts", "carts WHERE login IS NULL"},
		"the tokens of an account": {`CREATE TABLE accounts (provider text, "providerAccountId" text, access_token text);
			INSERT INTO accounts VALUES ('google', '7', 'a')`, "accounts", "accounts WHERE access_token IS NULL"},
		"one that nobody knows": {"CREATE TABLE gate_tokens (t text); INSERT INTO gate_tokens VALUES ('x')", "gate_tokens", "gate_tokens"},
	} {
		t.Run(name, func(t *testing.T) {
			conn, count := inSchema(t, loginsAnd+c.ddl)
			_, err := conn.Exec(ctx, `DROP ROLE IF EXISTS s8_owner; CREATE ROLE s8_owner; GRANT ALL ON SCHEMA s8 TO s8_owner;
				DO $$ DECLARE t text; BEGIN FOR t IN SELECT tablename FROM pg_tables WHERE schemaname = 's8' LOOP
				EXECUTE format('ALTER TABLE s8.%I OWNER TO s8_owner', t); END LOOP; END $$;
				ALTER TABLE `+c.table+` ENABLE ROW LEVEL SECURITY; ALTER TABLE `+c.table+` FORCE ROW LEVEL SECURITY; SET ROLE s8_owner`)
			require.NoError(t, err)
			t.Cleanup(func() { _, _ = conn.Exec(ctx, "RESET ROLE; DROP OWNED BY s8_owner CASCADE; DROP ROLE s8_owner") })
			done, err := personas.EmptySessions(ctx, conn, personas.SessionRules{Named: []string{"s8.logins"}})
			require.NoError(t, err)
			require.Equal(t, []personas.TableRows{{Table: "s8.logins", Rows: 2}}, done.Tables)
			require.NotContains(t, strings.Join(done.Unread, " "), "s8.")
			if c.table == "gate_tokens" {
				require.Equal(t, []string{"s8.gate_tokens"}, done.Unknown)
			}
			var forced bool
			require.NoError(t, conn.QueryRow(ctx, "SELECT relforcerowsecurity FROM pg_class WHERE oid = $1::regclass", "s8."+c.table).Scan(&forced))
			require.True(t, forced, "the policy binds the owner again")
			_, err = conn.Exec(ctx, "RESET ROLE")
			require.NoError(t, err)
			require.Zero(t, count("logins"))
			if c.left != "" {
				require.Equal(t, 1, count(c.left))
			}
		})
	}
}

// What the planner noted about a session is a session too, and only a superuser may delete
// it. The role here owns nothing, as on a hosted database, and one table goes by a cascade.
func TestARefreshLeavesNoSessionInTheStatistics(t *testing.T) {
	ctx := context.Background()
	conn, count := inSchema(t, `CREATE TABLE sessions (id int PRIMARY KEY, session_token text, "userId" int);
		CREATE TABLE a_note (id int PRIMARY KEY, session int NOT NULL REFERENCES sessions ON DELETE CASCADE, body text);
		CREATE TABLE z_lines (note int NOT NULL REFERENCES a_note ON DELETE CASCADE, body text);
		CREATE TABLE carts (session int REFERENCES sessions, body text);
		INSERT INTO sessions SELECT i, 'real ' || i, i FROM generate_series(1, 300) i;
		INSERT INTO a_note SELECT i, i, 'real ' || i FROM generate_series(1, 300) i;
		INSERT INTO z_lines SELECT i, 'real ' || i FROM generate_series(1, 300) i;
		INSERT INTO carts SELECT i, 'mine ' || i FROM generate_series(1, 300) i; ANALYZE sessions, a_note, z_lines, carts;
		DROP ROLE IF EXISTS s8_hosted; CREATE ROLE s8_hosted; GRANT ALL ON SCHEMA s8 TO s8_hosted; GRANT ALL ON ALL TABLES IN SCHEMA s8 TO s8_hosted`)
	t.Cleanup(func() { _, _ = conn.Exec(ctx, "RESET ROLE; DROP OWNED BY s8_hosted CASCADE; DROP ROLE s8_hosted") })
	noted := func() (n int) {
		require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM pg_stats WHERE schemaname = 's8' AND tablename <> 'carts'
			AND (most_common_vals IS NOT NULL OR histogram_bounds IS NOT NULL)`).Scan(&n))
		return n
	}
	require.Equal(t, 8, noted())
	major := 0
	require.NoError(t, conn.QueryRow(ctx, "SELECT current_setting('server_version_num')::int / 10000").Scan(&major))
	if major >= 17 {
		_, err := conn.Exec(ctx, "GRANT MAINTAIN ON ALL TABLES IN SCHEMA s8 TO s8_hosted")
		require.NoError(t, err)
	} else {
		_, err := conn.Exec(ctx, "ALTER TABLE sessions OWNER TO s8_hosted; ALTER TABLE a_note OWNER TO s8_hosted; ALTER TABLE z_lines OWNER TO s8_hosted")
		require.NoError(t, err)
	}
	_, err := conn.Exec(ctx, "SET ROLE s8_hosted")
	require.NoError(t, err)
	done, err := personas.EmptySessions(ctx, conn, personas.SessionRules{Refresh: true})
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "RESET ROLE")
	require.NoError(t, err)
	require.Contains(t, done.Tables, personas.TableRows{Table: "s8.sessions", Rows: 300}, "the report counts the rows that were there")
	require.Equal(t, []personas.TableRows{{Table: "s8.a_note", Rows: 300}, {Table: "s8.z_lines", Rows: 300}}, done.Removed)
	require.Equal(t, []string{"s8.carts"}, done.Unlinked)
	require.Zero(t, count("sessions"))
	require.Equal(t, 300, count("carts WHERE session IS NULL"))
	require.Zero(t, noted(), "no real value is left in the statistics")
}

// Nothing refers to this table. A role that may empty it and not delete a row leaves the
// statistics to the masking, which stops for them, and is not stopped here.
func TestARefreshRenewsTheStatisticsOfATableThatStandsAlone(t *testing.T) {
	ctx := context.Background()
	for revoked, left := range map[string]int{"TRIGGER": 0, "DELETE": 2} {
		t.Run("without "+revoked, func(t *testing.T) {
			conn, count := inSchema(t, `CREATE TABLE sessions (id int, session_token text); INSERT INTO sessions SELECT i, 'real ' || i FROM generate_series(1, 300) i;
				ANALYZE sessions; DROP ROLE IF EXISTS s8_alone; CREATE ROLE s8_alone; GRANT USAGE ON SCHEMA s8 TO s8_alone; ALTER TABLE sessions OWNER TO s8_alone;
				REVOKE `+revoked+` ON sessions FROM s8_alone; SET ROLE s8_alone`)
			t.Cleanup(func() { _, _ = conn.Exec(ctx, "RESET ROLE; DROP OWNED BY s8_alone CASCADE; DROP ROLE s8_alone") })
			done, err := personas.EmptySessions(ctx, conn, personas.SessionRules{Named: []string{"s8.sessions"}, Refresh: true})
			require.NoError(t, err)
			require.Equal(t, []personas.TableRows{{Table: "s8.sessions", Rows: 300}}, done.Tables)
			_, err = conn.Exec(ctx, "RESET ROLE")
			require.NoError(t, err)
			require.Zero(t, count("sessions"))
			var noted int
			require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM pg_stats WHERE schemaname = 's8' AND histogram_bounds IS NOT NULL`).Scan(&noted))
			require.Equal(t, left, noted)
		})
	}
}

func TestAFrameworksTableWithAColumnOfTheApplicationIsEmptied(t *testing.T) {
	for name, columns := range map[string]string{
		"Better Auth": `id text, token text, "userId" text, "expiresAt" timestamp, "createdAt" timestamp, "updatedAt" timestamp, "ipAddress" text, "userAgent" text, "activeOrganizationId" text, theme text`,
		"Rails":       "id bigint, session_id text, data text, created_at timestamp, updated_at timestamp, theme text",
	} {
		t.Run(name, func(t *testing.T) {
			conn, count := inSchema(t, "CREATE TABLE sessions ("+columns+"); INSERT INTO sessions DEFAULT VALUES")
			done, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{})
			require.NoError(t, err)
			require.Equal(t, []personas.TableRows{{Table: "s8.sessions", Rows: 1}}, done.Tables)
			require.Zero(t, count("sessions"))
		})
	}
}

// again is a function behind a check. A write runs it, and it makes the row that was removed
// once more. Nothing holds that back, so the count at the end has to see it.
const again = `CREATE FUNCTION s8.again() RETURNS boolean LANGUAGE plpgsql AS 'BEGIN %s; RETURN true; END';`

func TestATokenThatStaysIsAnError(t *testing.T) {
	conn, count := inSchema(t, fmt.Sprintf(again, "INSERT INTO s8.accounts VALUES (''google'', ''8'', ''b'')")+`
		CREATE TABLE accounts (provider text, "providerAccountId" text, access_token text CHECK (access_token IS NOT NULL OR s8.again()));
		INSERT INTO accounts VALUES ('google', '7', 'a')`)
	_, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{})
	require.ErrorContains(t, err, "s8.accounts still has tokens")
	require.Equal(t, 1, count("accounts WHERE access_token = 'a'"))
}

func TestAnAccountKeepsItsRowAndLosesItsTokens(t *testing.T) {
	conn, count := inSchema(t, `CREATE TABLE accounts (id int, provider text, "providerAccountId" text, refresh_token text, access_token text NOT NULL);
		INSERT INTO accounts VALUES (1, 'google', '7', 'r', 'a'); CREATE TABLE verification_token (identifier text, token text)`)
	done, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{Adapters: []string{"nextauth"}})
	require.NoError(t, err)
	require.Equal(t, []personas.TableRows{{Table: "s8.accounts", Rows: 1}}, done.Cleared)
	require.Equal(t, 1, count(`accounts WHERE refresh_token IS NULL AND access_token = '' AND "providerAccountId" = '7'`))
}

func TestAKeptTableIsNotTouched(t *testing.T) {
	conn, count := inSchema(t, `CREATE TABLE sessions (session_id text, data text); INSERT INTO sessions VALUES ('1', 'a visit');
		CREATE TABLE visit_tokens (t text); INSERT INTO visit_tokens VALUES ('x')`)
	done, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{Kept: []string{"s8.sessions", "s8.visit_tokens"}})
	require.NoError(t, err)
	require.Equal(t, []string{"s8.sessions"}, done.Kept)
	require.Empty(t, done.Tables)
	require.Empty(t, done.Unknown)
	require.Equal(t, 1, count("sessions"))
}

// What auth.keep_sessions names keeps every row, or nothing is emptied and both tables are named.
func TestAKeptTableThatWouldLoseRowsStopsEverything(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		ddl, kept, why string
		refused        bool // Postgres does not empty such tables, and the run stops
	}{
		"a foreign key": {`CREATE TABLE visits (login int REFERENCES logins ON DELETE CASCADE); INSERT INTO visits VALUES (1)`,
			"visits", "a foreign key with ON DELETE CASCADE deletes rows of s8.visits together with those of s8.logins", false},
		"a foreign key of a foreign key": {`CREATE TABLE carts (id int PRIMARY KEY, login int REFERENCES logins ON DELETE CASCADE); INSERT INTO carts VALUES (1, 1);
			CREATE TABLE visits (cart int REFERENCES carts ON DELETE CASCADE); INSERT INTO visits VALUES (1)`,
			"visits", "a foreign key with ON DELETE CASCADE deletes rows of s8.visits", false},
		"a table that inherits": {`CREATE TABLE visits () INHERITS (logins); INSERT INTO visits VALUES (3)`, "visits", "s8.visits inherits from s8.logins", false},
		"a partition": {`DROP TABLE logins; CREATE TABLE logins (id int) PARTITION BY RANGE (id); CREATE TABLE visits PARTITION OF logins FOR VALUES FROM (1) TO (9);
			INSERT INTO logins VALUES (1), (2)`, "visits", "s8.visits is a partition of s8.logins", false},
		"a foreign key of a partition": {`DROP TABLE logins; CREATE TABLE logins (id int PRIMARY KEY) PARTITION BY RANGE (id); CREATE TABLE part PARTITION OF logins FOR VALUES FROM (1) TO (9);
			INSERT INTO logins VALUES (1), (2); CREATE TABLE visits (login int REFERENCES part ON DELETE CASCADE); INSERT INTO visits VALUES (1)`,
			"visits", "a foreign key with ON DELETE CASCADE deletes rows of s8.visits", true},
		"a table above it": {`CREATE TABLE visits (id int); ALTER TABLE logins INHERIT visits`,
			"visits", "the rows of s8.logins are rows of s8.visits as well. ", false},
		"a table two above it": {`CREATE TABLE visits (id int); CREATE TABLE middle () INHERITS (visits); ALTER TABLE logins INHERIT middle`,
			"visits", "the rows of s8.logins are rows of s8.visits as well. ", false},
		"the table of a partition": {`DROP TABLE logins; CREATE TABLE visits (id int) PARTITION BY RANGE (id); CREATE TABLE logins PARTITION OF visits FOR VALUES FROM (1) TO (9);
			INSERT INTO visits VALUES (1), (2)`, "visits", "the rows of s8.logins are rows of s8.visits as well. ", false},
		"a table above one that goes with a session": {`CREATE TABLE visits (login int);
			CREATE TABLE carts (login int REFERENCES logins ON DELETE CASCADE) INHERITS (visits); INSERT INTO carts VALUES (1)`,
			"visits", "the rows of s8.carts are rows of s8.visits as well, and a foreign key with ON DELETE CASCADE deletes them together with those of s8.logins", false},
	} {
		t.Run(name, func(t *testing.T) {
			conn, count := inSchema(t, loginsAnd+c.ddl+`;CREATE TABLE sessions (sid text, sess json); INSERT INTO sessions VALUES ('1')`)
			logins, visits := count("logins"), count("visits")
			rules := personas.SessionRules{Named: []string{"s8.logins"}, Kept: []string{"s8." + c.kept}}
			_, err := personas.EmptySessions(ctx, conn, rules)
			require.ErrorContains(t, err, "auth.keep_sessions keeps s8.visits, and it would lose rows when s8.logins is emptied")
			require.ErrorContains(t, err, c.why)
			require.ErrorContains(t, err, "Take s8.visits out of auth.keep_sessions, or add s8.logins to it")
			require.Equal(t, []int{logins, visits, 1}, []int{count("logins"), count("visits"), count("sessions")}, "nothing was emptied")

			_, err = personas.EmptySessions(ctx, conn, personas.SessionRules{Kept: []string{"s8.visits", "s8.logins"}})
			require.NoError(t, err, "one way out of the message")
			require.Equal(t, []int{logins, visits, 0}, []int{count("logins"), count("visits"), count("sessions")})
			_, err = personas.EmptySessions(ctx, conn, personas.SessionRules{Named: []string{"s8.logins"}})
			if c.refused {
				require.ErrorContains(t, err, "0A000")
				return
			}
			require.NoError(t, err, "and the other")
			require.Zero(t, count("logins"))
			require.Zero(t, count("visits"))
		})
	}
	for name, ddl := range map[string]string{
		"a foreign key that only lets go": `CREATE TABLE visits (login int REFERENCES logins ON DELETE SET NULL); INSERT INTO visits VALUES (1)`,
		"the other way round":             `CREATE TABLE visits (id int PRIMARY KEY); INSERT INTO visits VALUES (1); ALTER TABLE logins ADD visit int REFERENCES visits ON DELETE CASCADE`,
	} {
		t.Run(name, func(t *testing.T) {
			conn, count := inSchema(t, loginsAnd+ddl)
			_, err := personas.EmptySessions(ctx, conn, personas.SessionRules{Named: []string{"s8.logins"}, Kept: []string{"s8.visits"}})
			require.NoError(t, err)
			require.Zero(t, count("logins"))
			require.Equal(t, 1, count("visits"))
		})
	}
}

// A table of the application that looks exactly like that of a framework is emptied, and the
// report names it. auth.keep_sessions keeps it.
func TestATableThatLooksLikeAFrameworksCanBeKept(t *testing.T) {
	const ddl = `CREATE TABLE sessions (sid text, sess json); INSERT INTO sessions VALUES ('a course')`
	conn, count := inSchema(t, ddl)
	done, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{Kept: []string{"s8.sessions"}})
	require.NoError(t, err)
	require.Equal(t, []string{"s8.sessions"}, done.Kept)
	require.Equal(t, 1, count("sessions"))
	done, err = personas.EmptySessions(context.Background(), conn, personas.SessionRules{})
	require.NoError(t, err)
	require.Equal(t, []personas.TableRows{{Table: "s8.sessions", Rows: 1}}, done.Tables)
}

// Better Auth's verification table is plain words. Only its own columns make it that one.
func TestAVerificationTableOfTheApplicationIsLeftAlone(t *testing.T) {
	const own = `id text, identifier text, value text, "expiresAt" timestamp, "createdAt" timestamp, "updatedAt" timestamp`
	for table, columns := range map[string]string{"verification": own, "verifications": own + ", document text"} {
		conn, count := inSchema(t, "CREATE TABLE "+table+" ("+columns+"); INSERT INTO "+table+" DEFAULT VALUES")
		done, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{})
		require.NoError(t, err)
		if table == "verification" {
			require.Zero(t, count(table))
			continue
		}
		require.Equal(t, 1, count(table))
		require.Empty(t, done.Tables)
		require.Equal(t, []string{"s8.verifications"}, done.Unknown, "it is named")
	}
}

// Three shapes are plain words, and one column more makes the table the application's.
func TestAPlainShapeWithAnotherColumnIsLeftAlone(t *testing.T) {
	for name, columns := range map[string]string{
		"Rails": "session_id text, data text, page text", "Better Auth": "token text, user_id text, expires_at timestamptz, seat text",
		"Lucia":                 "id text, user_id text, expires_at timestamptz, pool text",
		"lessons with a ticket": "id int, token text, user_id int, expires_at timestamptz, room text, tutor text",
		"visits, with one time": "id bigint, session_id text, data text, created_at timestamptz, page text",
	} {
		t.Run(name, func(t *testing.T) {
			conn, count := inSchema(t, "CREATE TABLE sessions ("+columns+"); INSERT INTO sessions DEFAULT VALUES")
			done, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{})
			require.NoError(t, err)
			require.Equal(t, []string{"s8.sessions"}, done.Unknown)
			require.Equal(t, 1, count("sessions"))
		})
	}
}

func TestARowThatStaysIsAnError(t *testing.T) {
	conn, count := inSchema(t, loginsAnd+fmt.Sprintf(again, "INSERT INTO s8.logins VALUES (9)")+`
		CREATE TABLE carts (login int REFERENCES logins ON DELETE SET NULL CHECK (login IS NOT NULL OR s8.again())); INSERT INTO carts VALUES (1)`)
	_, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{Named: []string{"s8.logins"}})
	require.ErrorContains(t, err, "s8.logins still has 1 rows")
	require.Equal(t, 2, count("logins"))
}

// history is an application that writes down every row it changes or removes, with triggers
// and with rules, on every table that is written here and on what a foreign key reaches.
const history = `
	CREATE TABLE sessions (id int PRIMARY KEY, session_token text, "userId" int); INSERT INTO sessions VALUES (1, 'planted', 7), (2, 'planted', 8);
	CREATE TABLE heirs () INHERITS (sessions); INSERT INTO heirs VALUES (3, 'planted', 9);
	CREATE TABLE accounts (provider text, "providerAccountId" text, access_token text); INSERT INTO accounts VALUES ('google', '7', 'planted');
	CREATE TABLE audit (line text);
	CREATE FUNCTION s8.note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
	  IF TG_OP = 'TRUNCATE' THEN EXECUTE format('INSERT INTO s8.audit SELECT t::text FROM %s t', TG_RELID::regclass); RETURN NULL; END IF;
	  INSERT INTO s8.audit VALUES (OLD::text); RETURN coalesce(NEW, OLD); END $$;`

const historyOfReferences = `
	CREATE TABLE carts (session int REFERENCES sessions, body text); INSERT INTO carts VALUES (1, 'planted');
	CREATE TABLE notes (id int PRIMARY KEY, session int REFERENCES sessions ON DELETE CASCADE, body text); INSERT INTO notes VALUES (1, 1, 'planted');
	CREATE TABLE lines (note int REFERENCES notes ON DELETE SET NULL, body text); INSERT INTO lines VALUES (1, 'planted');`

const historyIsWritten = `
	DO $$ DECLARE t text; BEGIN FOR t IN SELECT tablename FROM pg_tables WHERE schemaname = 's8' AND tablename <> 'audit' LOOP
	  EXECUTE format('CREATE TRIGGER keep_rows BEFORE UPDATE OR DELETE ON s8.%I FOR EACH ROW EXECUTE FUNCTION s8.note()', t);
	  EXECUTE format('CREATE TRIGGER keep_all BEFORE TRUNCATE ON s8.%I EXECUTE FUNCTION s8.note()', t);
	  EXECUTE format('CREATE RULE keep_deleted AS ON DELETE TO s8.%I DO ALSO INSERT INTO s8.audit VALUES (OLD::text)', t);
	  EXECUTE format('CREATE RULE keep_updated AS ON UPDATE TO s8.%I DO ALSO INSERT INTO s8.audit VALUES (OLD::text)', t);
	  EXECUTE format('ALTER TABLE s8.%I ENABLE %s TRIGGER keep_rows, ENABLE %s TRIGGER keep_all, ENABLE %s RULE keep_deleted, ENABLE %s RULE keep_updated', t, HOW, HOW, HOW, HOW);
	END LOOP; END $$;`

func TestTheirOwnTriggersDoNotCopyWhatIsRemoved(t *testing.T) {
	ctx := context.Background()
	for _, how := range []string{"", "ALWAYS", "REPLICA"} {
		for _, references := range []string{"", historyOfReferences} {
			for _, refresh := range []bool{false, true} {
				t.Run(fmt.Sprintf("enabled %s, references %t, refresh %t", how, references != "", refresh), func(t *testing.T) {
					conn, count := inSchema(t, history+references+strings.ReplaceAll(historyIsWritten, "HOW", "'"+how+"'"))
					// REPLICA runs only for a session in that role, and then the foreign keys are off.
					if how != "REPLICA" {
						for _, write := range []string{"UPDATE accounts SET access_token = NULL", "TRUNCATE accounts", "DELETE FROM ONLY heirs"} {
							tx, err := conn.Begin(ctx)
							require.NoError(t, err)
							_, err = tx.Exec(ctx, write)
							require.NoError(t, err)
							var lines int
							require.NoError(t, tx.QueryRow(ctx, "SELECT count(*) FROM audit WHERE line LIKE '%planted%'").Scan(&lines))
							require.Positive(t, lines, "the control: the application writes it down on %s", write)
							require.NoError(t, tx.Rollback(ctx))
						}
					}
					enabled := func() (states string) {
						require.NoError(t, conn.QueryRow(ctx, `SELECT string_agg(x, ' ' ORDER BY x) FROM (
							SELECT tgrelid::regclass || '.' || tgname || tgenabled::text FROM pg_trigger JOIN pg_class c ON c.oid = tgrelid WHERE c.relnamespace = 's8'::regnamespace
							UNION ALL SELECT ev_class::regclass || '.' || rulename || ev_enabled::text FROM pg_rewrite JOIN pg_class c ON c.oid = ev_class WHERE c.relnamespace = 's8'::regnamespace) q(x)`).Scan(&states))
						return states
					}
					before := enabled()
					done, err := personas.EmptySessions(ctx, conn, personas.SessionRules{Refresh: refresh})
					require.NoError(t, err)
					require.Contains(t, done.Tables, personas.TableRows{Table: "s8.sessions", Rows: 3})
					require.Zero(t, count("audit"), "a real token was written down again")
					require.Zero(t, count("sessions"))
					require.Equal(t, 1, count("accounts WHERE access_token IS NULL"))
					require.Equal(t, before, enabled(), "each is as it was")
					if references != "" {
						require.Equal(t, 1, count("carts WHERE session IS NULL"))
						require.Zero(t, count("notes"), "ON DELETE CASCADE goes on working")
						require.Equal(t, 1, count("lines WHERE note IS NULL"), "and so does ON DELETE SET NULL behind it")
					}
				})
			}
		}
	}
}

// A hosted database can give the tables to a role that is not ours.
func TestATriggerThatCannotBeHeldBackStopsTheRun(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		ddl           string
		replica, runs bool
	}{
		"no right to it":                         {"", false, false},
		"the replica role":                       {"", true, true},
		"one that runs in the replica role":      {"ALTER TABLE sessions ENABLE ALWAYS TRIGGER keep_history", true, false},
		"a foreign key that has something to do": {"CREATE TABLE carts (session int REFERENCES sessions ON DELETE SET NULL); INSERT INTO carts VALUES (1)", true, false},
	} {
		t.Run(name, func(t *testing.T) {
			conn, count := inSchema(t, strings.Split(history, "CREATE TABLE heirs")[0]+"CREATE TABLE audit"+strings.Split(history, "CREATE TABLE audit")[1]+`
				CREATE TRIGGER keep_history BEFORE DELETE ON sessions FOR EACH ROW EXECUTE FUNCTION s8.note();
				CREATE TRIGGER keep_all BEFORE TRUNCATE ON sessions EXECUTE FUNCTION s8.note();`+c.ddl+`;
				DROP ROLE IF EXISTS s8_hosted; CREATE ROLE s8_hosted; GRANT ALL ON SCHEMA s8 TO s8_hosted; GRANT ALL ON ALL TABLES IN SCHEMA s8 TO s8_hosted`)
			t.Cleanup(func() { _, _ = conn.Exec(ctx, "RESET ROLE; DROP OWNED BY s8_hosted CASCADE; DROP ROLE s8_hosted") })
			if c.replica {
				var version int
				require.NoError(t, conn.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version))
				if version < 150000 {
					t.Skip("skipped: before Postgres 15 only a superuser may take the replica role")
				}
				_, err := conn.Exec(ctx, "GRANT SET ON PARAMETER session_replication_role TO s8_hosted")
				require.NoError(t, err)
			}
			_, err := conn.Exec(ctx, "SET ROLE s8_hosted")
			require.NoError(t, err)
			_, err = personas.EmptySessions(ctx, conn, personas.SessionRules{})
			if c.runs {
				require.NoError(t, err)
				require.Zero(t, count("sessions"))
			} else {
				require.ErrorContains(t, err, "keep_history on s8.sessions")
				require.Equal(t, 2, count("sessions"), "nothing was written")
			}
			require.Zero(t, count("audit"))
		})
	}
}

// Once this run has made sessions of its own, they stay, and what comes to them is counted.
func TestASessionOfOurOwnStaysAndIsCounted(t *testing.T) {
	ctx := context.Background()
	conn, count := inSchema(t, loginsAnd+`CREATE TABLE moved (id int); INSERT INTO moved VALUES (1);
		DROP ROLE IF EXISTS s8_owner; CREATE ROLE s8_owner; GRANT ALL ON SCHEMA s8 TO s8_owner; ALTER TABLE logins OWNER TO s8_owner; ALTER TABLE moved OWNER TO s8_owner;
		ALTER TABLE logins ENABLE ROW LEVEL SECURITY; ALTER TABLE logins FORCE ROW LEVEL SECURITY; SET ROLE s8_owner`)
	t.Cleanup(func() { _, _ = conn.Exec(ctx, "RESET ROLE; DROP OWNED BY s8_owner CASCADE; DROP ROLE s8_owner") })
	done, err := personas.EmptySessions(ctx, conn,
		personas.SessionRules{Named: []string{"s8.logins", "s8.moved"}, Ours: []string{"s8.logins"}})
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "RESET ROLE")
	require.NoError(t, err)
	require.Len(t, done.Ours, 1)
	require.Equal(t, "s8.logins", done.Ours[0].Table)
	require.EqualValues(t, 2, done.Ours[0].Rows)
	require.Equal(t, []string{"s8.moved"}, done.Names())
	require.Equal(t, 2, count("logins"))
	require.Zero(t, count("moved"))
}

func TestACascadeIsFollowedToItsEnd(t *testing.T) {
	conn, count := inSchema(t, loginsAnd+`CREATE TABLE carts (id int PRIMARY KEY, login int REFERENCES logins ON DELETE CASCADE);
		CREATE TABLE lines (cart int REFERENCES carts ON DELETE CASCADE); INSERT INTO carts VALUES (1, 1); INSERT INTO lines VALUES (1), (1), (NULL)`)
	done, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{Named: []string{"s8.logins"}})
	require.NoError(t, err)
	require.Equal(t, []personas.TableRows{{Table: "s8.carts", Rows: 1}, {Table: "s8.lines", Rows: 2}}, done.Removed)
	require.Equal(t, 1, count("lines"))
}

func TestATableThatCannotBeReadIsSaidAndDoesNotStopTheRun(t *testing.T) {
	conn, _ := inSchema(t, loginsAnd+`CREATE TABLE gate_tokens (t text); DROP ROLE IF EXISTS s8_reader; CREATE ROLE s8_reader;
		GRANT USAGE ON SCHEMA s8 TO s8_reader; ALTER TABLE logins OWNER TO s8_reader; GRANT CREATE ON SCHEMA s8 TO s8_reader`)
	ctx := context.Background()
	_, err := conn.Exec(ctx, "SET ROLE s8_reader")
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = conn.Exec(ctx, "RESET ROLE; DROP OWNED BY s8_reader CASCADE; DROP ROLE s8_reader") })
	done, err := personas.EmptySessions(ctx, conn, personas.SessionRules{Named: []string{"s8.logins"}})
	require.NoError(t, err)
	require.Contains(t, done.Unread, "s8.gate_tokens")
	require.Equal(t, []string{"s8.logins"}, done.Names())
}

func TestLetsSomebodyIn(t *testing.T) {
	for _, c := range []string{"remember_token", "rememberToken", "reset_password_token", "confirmation_token", "otp", "otp_secret", "magic_code", "api_key"} {
		require.True(t, personas.LetsSomebodyIn(c), c)
	}
	for _, c := range []string{"option", "token_count", "magician", "key", "adopted"} {
		require.False(t, personas.LetsSomebodyIn(c), c)
	}
}

// The manifest names the scheme, so its table is taken without the table that proves it.
func TestTheAdapterInTheManifestIsBelieved(t *testing.T) {
	conn, _ := inSchema(t, `DROP TABLE IF EXISTS public.sessions; CREATE TABLE public.sessions (handle text); INSERT INTO public.sessions VALUES ('x')`)
	ctx := context.Background()
	t.Cleanup(func() { _, _ = conn.Exec(ctx, "DROP TABLE IF EXISTS public.sessions") })
	done, err := personas.EmptySessions(ctx, conn, personas.SessionRules{})
	require.NoError(t, err)
	require.Contains(t, done.Unknown, "public.sessions")
	done, err = personas.EmptySessions(ctx, conn, personas.SessionRules{Adapters: []string{"nextauth"}})
	require.NoError(t, err)
	require.Contains(t, done.Tables, personas.TableRows{Table: "public.sessions", Rows: 1})
}

// What a migration does to a table whose sessions are ours, and how many rows are not.
func TestASessionThatIsNotOursIsCounted(t *testing.T) {
	ctx := context.Background()
	const ours = `CREATE TABLE logins (id int PRIMARY KEY, token text, seen timestamptz); INSERT INTO logins VALUES (1, 'planted', now()), (2, 'b', now());`
	const numbers = `CREATE TABLE people (id bigint PRIMARY KEY); INSERT INTO people VALUES (1), (7);
		CREATE TABLE logins (token text, user_id bigint, who bigint REFERENCES people, otp int, "pickupCode" int, last_activity int, user_count int, tries int);
		INSERT INTO logins VALUES ('a', 1, 1, 1, 1, 1, 1, 1);`
	for name, c := range map[string]struct {
		before, migration string
		added             int64
	}{
		"nothing":                     {ours, "", 0},
		"one goes":                    {ours, "DELETE FROM logins WHERE id = 1", 0},
		"when it was seen":            {ours, "UPDATE logins SET seen = now() + interval '1 day'", 0},
		"other columns and names":     {ours, "ALTER TABLE logins RENAME token TO secret; ALTER TABLE logins ADD more text UNIQUE", 0},
		"one more":                    {ours, "INSERT INTO logins VALUES (3, 'c')", 1},
		"as many, and others":         {ours, "DELETE FROM logins; INSERT INTO logins VALUES (3, 'c'), (4, 'd')", 2},
		"the same key, another token": {ours, "UPDATE logins SET token = 'c' WHERE id = 1", 1},
		"made again":                  {ours, "CREATE TABLE other AS SELECT * FROM logins; DROP TABLE logins; ALTER TABLE other RENAME TO logins", 2},
		"made again, and empty":       {ours, "DROP TABLE logins; CREATE TABLE logins (token text)", 0},
		"it was not there":            {"", ours, 2},
		"a number that is unique":     {"CREATE TABLE logins (id int UNIQUE, word text); INSERT INTO logins VALUES (1, 'a')", "UPDATE logins SET id = 2", 1},
		"the same row twice":          {"CREATE TABLE logins (token text); INSERT INTO logins VALUES ('a')", "INSERT INTO logins VALUES ('a')", 1},
		"nothing but numbers":         {"CREATE TABLE logins (n int); INSERT INTO logins VALUES (1)", "UPDATE logins SET n = 2", 1},
		"a new column and its values": {ours, "ALTER TABLE logins ADD access text; UPDATE logins SET access = 'planted'", 2},
		"a new column, for one":       {ours, "ALTER TABLE logins ADD access text; UPDATE logins SET access = 'planted' WHERE id = 1", 1},
		"a new row and a new column":  {ours, "ALTER TABLE logins ADD access text; INSERT INTO logins VALUES (3, 'c', now(), 'planted')", 1},
		"a new column, the same text": {ours, "ALTER TABLE logins ADD theme text NOT NULL DEFAULT 'it''s light', ADD kind varchar(9) DEFAULT 'web', ADD note text NOT NULL DEFAULT ''; ALTER TABLE logins ALTER note DROP DEFAULT", 0},
		"a default, and then a value": {ours, "ALTER TABLE logins ADD theme text NOT NULL DEFAULT 'light'; UPDATE logins SET theme = 'planted' WHERE id = 1", 1},
		"a default that is made":      {ours, "ALTER TABLE logins ADD more text DEFAULT md5(random()::text)", 2},
		"a default that is asked for": {ours, "CREATE FUNCTION s8.asked() RETURNS text LANGUAGE sql AS $$ SELECT 'planted' $$; ALTER TABLE logins ADD more text DEFAULT s8.asked()", 2},
		"a new number with a user":    {ours, `ALTER TABLE logins ADD "userId" bigint; UPDATE logins SET "userId" = 7`, 2},
		"a new counter and a time":    {ours, "ALTER TABLE logins ADD hits int, ADD till timestamptz, ADD login_count int; UPDATE logins SET hits = 7, till = now(), login_count = 3", 0},
		"a time becomes a text":       {ours, "ALTER TABLE logins ALTER seen TYPE text USING 'planted'", 2},
		"another user, by a number":   {numbers, "UPDATE logins SET user_id = 7", 1},
		"another user, by its key":    {numbers, "UPDATE logins SET who = 7", 1},
		"another code, a number":      {numbers, "UPDATE logins SET otp = 7", 1},
		"another code, by its name":   {numbers, `UPDATE logins SET "pickupCode" = 7`, 1},
		"counters":                    {numbers, "UPDATE logins SET last_activity = 7, user_count = 7, tries = 7", 0},
	} {
		t.Run(name, func(t *testing.T) {
			conn, _ := inSchema(t, c.before)
			rules := personas.SessionRules{Named: []string{"s8.logins"}, Ours: []string{"s8.logins"}}
			first, err := personas.EmptySessions(ctx, conn, rules)
			require.NoError(t, err)
			_, err = conn.Exec(ctx, c.migration)
			require.NoError(t, err)
			rules.Before = first.Ours
			then, err := personas.EmptySessions(ctx, conn, rules)
			require.NoError(t, err)
			require.Len(t, then.Ours, 1)
			require.Equal(t, c.added, then.Ours[0].Added)
			require.NotContains(t, fmt.Sprintf("%+v", then), "planted", "a token is never kept")
		})
	}
	t.Run("what told them apart is gone", func(t *testing.T) {
		conn, _ := inSchema(t, ours)
		rules := personas.SessionRules{Ours: []string{"s8.logins"}}
		first, err := personas.EmptySessions(ctx, conn, rules)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, "ALTER TABLE logins DROP token")
		require.NoError(t, err)
		rules.Before = first.Ours
		_, err = personas.EmptySessions(ctx, conn, rules)
		require.ErrorContains(t, err, "nobody can say whether they are the same")
	})
}

// The rows that a view shows are in tables that nobody named, so they would stay.
func TestANameThatIsNoTableStopsEverything(t *testing.T) {
	for kind, made := range map[string]string{
		"a view":                          "CREATE VIEW seen AS SELECT * FROM entries",
		"a materialized view":             "CREATE MATERIALIZED VIEW seen AS SELECT * FROM entries",
		"not a table that can be emptied": "CREATE SEQUENCE seen",
		"from another server":             "CREATE EXTENSION IF NOT EXISTS postgres_fdw; DROP SERVER IF EXISTS far_seen CASCADE; CREATE SERVER far_seen FOREIGN DATA WRAPPER postgres_fdw; CREATE FOREIGN TABLE seen (token text) SERVER far_seen",
	} {
		t.Run(kind, func(t *testing.T) {
			conn, count := inSchema(t, `CREATE TABLE entries (held text); INSERT INTO entries VALUES ('real');
				CREATE TABLE logins (token text); INSERT INTO logins VALUES ('real'); `+made)
			_, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{Named: []string{"s8.logins", "s8.nowhere", "s8.seen"}})
			require.ErrorContains(t, err, "s8.seen")
			require.ErrorContains(t, err, kind)
			require.Equal(t, 1, count("logins"), "nothing was emptied")
			require.Equal(t, 1, count("entries"))
		})
	}
}

func TestANameWithoutATableIsReportedWithTheOneItMeant(t *testing.T) {
	conn, count := inSchema(t, `CREATE TABLE "Logins" (token text); CREATE TABLE parts (held text, n int) PARTITION BY LIST (n);
		CREATE TABLE part_1 PARTITION OF parts FOR VALUES IN (1); CREATE TABLE part_2_tokens PARTITION OF parts FOR VALUES IN (2);
		INSERT INTO parts VALUES ('a', 1), ('b', 2)`)
	done, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{Named: []string{"s8.logins", "s8.nowhere", "s8.part_1"}})
	require.NoError(t, err)
	require.Equal(t, []string{"s8.logins", "s8.nowhere"}, done.Missing)
	require.Equal(t, map[string]string{"s8.logins": "s8.Logins"}, done.Alike)
	require.Equal(t, []personas.TableRows{{Table: "s8.part_1", Rows: 1}}, done.Tables, "a partition is emptied by its own name")
	require.Empty(t, done.Unknown, "one that nobody named is a part of its parent")
	require.Zero(t, count("part_1"))
	require.Equal(t, 1, count("part_2_tokens"), "and the others are not")
}

// Postgres repeats what a function or a key says, and that can be a value of a row. The
// message goes into a report that others read, so it has the table and the code only.
func TestAnErrorHoldsNoValueOfARow(t *testing.T) {
	const says = `CREATE FUNCTION s8.says(t text) RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN
		IF t IS NULL OR t = '' THEN RAISE EXCEPTION 'no %', (SELECT v FROM s8.held) USING DETAIL = (SELECT v FROM s8.held); END IF; RETURN true; END $$;
		CREATE TABLE held (v text); INSERT INTO held VALUES ('planted');`
	for name, c := range map[string]struct{ ddl, table string }{
		"clearing a token": {says + `CREATE TABLE accounts (provider text, "providerAccountId" text, access_token text CHECK (s8.says(access_token)));
			INSERT INTO accounts VALUES ('google', '7', 'planted')`, "s8.accounts"},
		"taking a reference away": {says + loginsAnd + `CREATE TABLE carts (login int REFERENCES logins, CHECK (s8.says(login::text))); INSERT INTO carts VALUES (1)`, "s8.carts"},
		"deleting": {says + `CREATE TABLE logins (token text PRIMARY KEY); INSERT INTO logins VALUES ('planted');
			CREATE TABLE carts (login text REFERENCES logins ON DELETE SET NULL, CHECK (s8.says(login))); INSERT INTO carts VALUES ('planted')`, "s8.logins"},
		"a check that waited": {`CREATE TABLE logins (token text PRIMARY KEY); INSERT INTO logins VALUES ('planted');
			CREATE TABLE a (login text REFERENCES logins ON DELETE SET DEFAULT DEFERRABLE INITIALLY DEFERRED); ALTER TABLE a ALTER login SET DEFAULT 'planted'; INSERT INTO a VALUES ('planted')`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			conn, _ := inSchema(t, c.ddl)
			_, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{Named: []string{"s8.logins"}})
			require.Error(t, err)
			require.NotContains(t, err.Error(), "planted")
			require.ErrorContains(t, err, c.table)
			require.ErrorContains(t, err, "SQLSTATE ")
		})
	}
}

// A database can start every session in the replica role. A trigger made for a replica
// then runs on an ordinary write, and a foreign key does not act. Neither may keep a
// real token, and the setting is left as it was.
func TestSessionsAreRemovedOutsideTheReplicaRole(t *testing.T) {
	conn, count := inSchema(t, `CREATE TABLE sessions (id text PRIMARY KEY, user_id text, expires_at timestamptz); INSERT INTO sessions VALUES ('a real token');
CREATE TABLE devices (session text REFERENCES sessions ON DELETE CASCADE); INSERT INTO devices VALUES ('a real token');
CREATE TABLE copied (was text); CREATE FUNCTION keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO s8.copied VALUES ('a row'); RETURN NULL; END $$;
CREATE TRIGGER each AFTER DELETE ON sessions FOR EACH ROW EXECUTE FUNCTION keep(); ALTER TABLE sessions ENABLE REPLICA TRIGGER each;
CREATE TRIGGER whole AFTER TRUNCATE ON sessions EXECUTE FUNCTION keep(); ALTER TABLE sessions ENABLE REPLICA TRIGGER whole;
SET session_replication_role = replica;`)
	_, err := personas.EmptySessions(context.Background(), conn, personas.SessionRules{})
	require.NoError(t, err)
	require.Zero(t, count("sessions"))
	require.Zero(t, count("devices"), "a row behind the session kept its token")
	require.Zero(t, count("copied"), "a trigger ran while the sessions were removed")
	var role string
	require.NoError(t, conn.QueryRow(context.Background(), "SHOW session_replication_role").Scan(&role))
	require.Equal(t, "replica", role)
}
