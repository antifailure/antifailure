package personas_test

import (
	"context"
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
			done, err := personas.EmptySessions(context.Background(), conn, nil)
			require.NoError(t, err)
			require.Len(t, done.Tables, 1)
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
	done, err := personas.EmptySessions(context.Background(), conn, []string{"s8.gone"})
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
			done, err := personas.EmptySessions(ctx, conn, []string{"s8.logins"})
			require.NoError(t, err)
			require.Zero(t, count("logins"))
			require.Equal(t, c.left, count("carts"))
			require.Zero(t, count("carts WHERE login IS NOT NULL"))
			require.Equal(t, []string{"s8.carts"}, done.Also)
		})
	}
	t.Run("nothing, and may not be empty", func(t *testing.T) {
		conn, count := inSchema(t, loginsAnd+`CREATE TABLE carts (login int NOT NULL REFERENCES logins); INSERT INTO carts VALUES (1)`)
		_, err := personas.EmptySessions(ctx, conn, []string{"s8.logins"})
		require.ErrorContains(t, err, "Add s8.carts to auth.sessions")
		require.Equal(t, 2, count("logins"))
		require.Equal(t, 1, count("carts"))
		_, err = personas.EmptySessions(ctx, conn, []string{"s8.logins", "s8.carts"})
		require.NoError(t, err, "and what the message says to do works")
		require.Zero(t, count("logins"))
	})
	t.Run("a table that refers and holds no such row says nothing", func(t *testing.T) {
		conn, count := inSchema(t, loginsAnd+`CREATE TABLE carts (login int REFERENCES logins); INSERT INTO carts VALUES (NULL)`)
		done, err := personas.EmptySessions(ctx, conn, []string{"s8.logins"})
		require.NoError(t, err)
		require.Empty(t, done.Also)
		require.Equal(t, 1, count("carts"))
	})
}

// With one table outside, the tables inside are deleted from one by one, and one of
// them may have to wait for another.
func TestSessionTablesThatReferToEachOtherAreEmptiedInTheRightOrder(t *testing.T) {
	conn, count := inSchema(t, loginsAnd+`CREATE TABLE tokens (id int PRIMARY KEY, login int NOT NULL REFERENCES logins); INSERT INTO tokens VALUES (1, 1);
		CREATE TABLE carts (login int REFERENCES logins ON DELETE SET NULL); INSERT INTO carts VALUES (1)`)
	done, err := personas.EmptySessions(context.Background(), conn, []string{"s8.logins", "s8.tokens"})
	require.NoError(t, err)
	require.Equal(t, []string{"s8.logins", "s8.tokens"}, done.Tables)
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

			_, err := personas.EmptySessions(context.Background(), conn, []string{"s8.far"})
			require.ErrorContains(t, err, "another server")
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
	_, err := personas.EmptySessions(ctx, conn, []string{"s8.logins"})
	require.Error(t, err)
	_, rerr := conn.Exec(ctx, "RESET ROLE")
	require.NoError(t, rerr)
	require.Equal(t, 2, count("logins"))
	_, _ = conn.Exec(ctx, "DROP OWNED BY s8_role; DROP ROLE s8_role")
}
