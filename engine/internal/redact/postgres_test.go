package redact_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

func TestPostgresStatement(t *testing.T) {
	t.Parallel()
	const mask = "'" + redact.Marker + "'"
	const line = "-" + "- a quote ' and a ;\n"
	for _, verb := range []string{"ALTER", "CREATE"} {
		for _, kind := range []string{"ROLE", "USER", "GROUP"} {
			for _, option := range []string{"PASSWORD", "ENCRYPTED PASSWORD"} {
				prefix := verb + " " + kind + " test_role WITH LOGIN " + option + " "
				t.Run(prefix, func(t *testing.T) {
					got := redact.PostgresStatement(prefix + "'test_secret' VALID UNTIL 'infinity'")
					require.NotContains(t, got, "test_secret")
					require.Equal(t, prefix+mask+" VALID UNTIL "+mask, got)
				})
			}
		}
	}

	for _, tc := range []struct{ name, before, value, after string }{
		{"case and comments", "cReAtE/**/uSeR \"p;w\"  WiTh\tEnCrYpTeD /* /* nested */ ' */ pAsSwOrD " + line, "'test_secret'", " LOGIN"},
		{"doubled quotes", "ALTER GROUP t PASSWORD", "'test_secret'';still_hidden'", " NOLOGIN"},
		{"escape", "CREATE USER t PASSWORD ", "E'test_secret\\'still_hidden'';x'", " LOGIN"},
		{"lower escape", "ALTER USER t PASSWORD ", "e'test_secret\\\\'", " NOLOGIN"},
		{"unicode", "CREATE ROLE t PASSWORD ", "U&'test_secret'", ";"},
		{"dollar", "CREATE ROLE t PASSWORD ", "$$test_secret';$$", "; SELECT $1"},
		{"tagged dollar", "ALTER USER t PASSWORD ", "$t_2$test_secret$$;/*$t_2$", " LOGIN"},
		{"verifier", "ALTER ROLE antifailure PASSWORD ", "'SCRAM-SHA-256$4096:test_secret$stored:server'", ";"},
		{"md5", "ALTER USER t PASSWORD ", "'md5test_secret'", ";"},
		{"cut", "CREATE ROLE t PASSWORD ", "'test_secret", ""},
		{"cut escape", "ALTER ROLE t PASSWORD ", "E'test_secret\\'still_hidden\\", ""},
		{"cut dollar", "CREATE GROUP t PASSWORD ", "$pw$test_secret';$p", ""},
		{"beyond display limit", "ALTER ROLE t PASSWORD ", "'test_secret" + strings.Repeat("x", 400) + "'", " LOGIN"},
		{"subscription", "CREATE SUBSCRIPTION sub CONNECTION ", "'host=replica password=test_secret'", " PUBLICATION pub"},
		{"change subscription", "AlTeR Subscription sub CONNECTION/*x*/", "$dsn$postgresql://u:test_secret@db/app$dsn$", ";"},
		{"mapping", "CREATE USER MAPPING FOR t SERVER s OPTIONS (user 't', password ", "'test_secret'", ")"},
		{"change mapping", "ALTER USER MAPPING FOR t SERVER s OPTIONS (SET \"password\" ", "'test_secret'", ", DROP user)"},
		{"server", "CREATE SERVER s FOREIGN DATA WRAPPER postgres_fdw OPTIONS (host 'db', PASSWORD ", "'test_secret'", ", port '5432')"},
		{"change server", "ALTER SERVER s OPTIONS (ADD password ", "E'test_secret\\'x'", ")"},
		{"fdw conninfo", "ALTER SERVER s OPTIONS (SET dbname ", "'host=db password=''test_secret two words'''", ")"},
		{"dblink", "SELECT * FROM dblink(", "'dbname=db Password = test_secret'", ", 'SELECT 1') AS t(n int)"},
		{"dblink URI", "SELECT dblink_connect('remote', ", "'postgres://u:test_secret@host/db'", ")"},
		{"dblink cut URI", "SELECT dblink_connect(", "'postgresql://u:test_secret", ""},
		{"dblink dollar", "SELECT dblink_exec(", "$q$host=db password='test_secret x'$q$", ", 'DELETE FROM t')"},
		{"dblink escape", "SELECT dblink_connect(", "E'host=db\\npassword=test_secret'", ")"},
		{"nested utility", "DO ", "$body$ BEGIN ALTER USER t PASSWORD 'test_secret'; END $body$", ";"},
		{"format in a body", "DO ", "$$ BEGIN EXECUTE format('ALTER USER t PASSWORD %L', 'test_secret'); END $$", ";"},
		{"comment in a body", "DO ", "$b$ BEGIN ALTER USER t PASSWORD " + line + " 'test_secret'; END $b$", ""},
		{"variable in a body", "DO ", "$$ DECLARE password text := 'test_secret'; BEGIN END $$", ";"},
		{"longer name in a body", "DO ", "$$ DECLARE db_password text := 'test_secret'; BEGIN END $$", ";"},
		{"plain quoted body", "DO ", "'BEGIN EXECUTE format(''ALTER USER t PASSWORD %L'', ''test_secret''); END'", ";"},
		{"nested dollar body", "DO ", "$a$ BEGIN PERFORM set_password($b$test_secret$b$); END $a$", ";"},
		{"cut body", "DO ", "$$ DECLARE password text := 'test_sec", ""},
		{"named argument", "CALL new_user(name => 'ann', password => ", "'test_secret'", ", admin => 'no')"},
		{"assigned argument", "CALL new_user(password := ", "'test_secret'", ", name := 'ann')"},
		{"argument with a cast", "CALL new_user(password => CAST(", "'test_secret'", " AS text), name => 'ann')"},
		{"argument through a function", "CALL new_user(password => lower(btrim(", "'test_secret'", ")), name => 'ann')"},
		{"setting", "SET app.password TO ", "'test_secret'", ";"},
		{"longer setting", "ALTER ROLE r SET app.db_password = ", "'test_secret'", ";"},
		{"quoted setting", "ALTER ROLE r SET \"app.db_password\" = ", "'test_secret'", ";"},
		{"longer argument", "CALL f(p_password => ", "'test_secret'", ", name => 'ann')"},
		{"function name", "SELECT set_password(", "'test_secret'", "), 'kept'"},
		{"function name and a cast", "SELECT set_password($1, lower(", "'test_secret'", ")), 'kept'"},
		{"operator and a function", "UPDATE users SET password = crypt(", "'test_secret'", ", gen_salt('bf'))"},
		{"operator and a cast", "UPDATE users SET password = CAST(", "'test_secret'", " AS text)"},
		{"not equal", "DELETE FROM users WHERE password <> ", "'test_secret'", ""},
		{"parentheses", "UPDATE users SET password = (", "'test_secret'", ")"},
		{"token setting", "ALTER DATABASE d SET app.jwt_secret = ", "'test_secret'", ";"},
		{"key setting", "ALTER SYSTEM SET app.api_key TO ", "'test_secret'", ";"},
		{"key option", "CREATE USER MAPPING FOR t SERVER s OPTIONS (secret_access_key ", "'test_secret'", ")"},
		{"stripe key", "SET app.stripe_private_key = ", "'test_secret'", ""},
		{"value alone", "SELECT f(", "'https://ann:test_secret@host/x'", ")"},
		{"short", "ALTER USER t PASSWORD ", "'x'", ";"},
		{"SSL key", "CREATE USER MAPPING FOR t SERVER s OPTIONS (sslpassword ", "'test_secret'", ")"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := redact.PostgresStatement(tc.before + tc.value + tc.after)
			require.NotContains(t, got, "test_secret")
			require.NotContains(t, got, "still_hidden")
			require.Contains(t, got, mask)
			require.Equal(t, got, redact.PostgresStatement(got), "a second pass changes nothing")
		})
	}
}

func TestPostgresStatementMultiple(t *testing.T) {
	t.Parallel()
	const line = "-" + "-"
	for _, tc := range []struct{ sql, want string }{
		{"SELECT $1, 'a;''b', $$;$$; ALTER USER t PASSWORD 'first_secret'\n'second_secret'; CREATE ROLE u PASSWORD E'third_secret'",
			"SELECT $1, '[redacted]', '[redacted]'; ALTER USER t PASSWORD '[redacted]'\n'[redacted]'; CREATE ROLE u PASSWORD '[redacted]'"},
		{"SELECT dblink_connect('host=db password=' || 'test_secret')", "SELECT dblink_connect('[redacted]' || '[redacted]')"},
		{"ALTER ROLE t PASSWORD /* test_secret */ " + line + " test_secret\n'other_secret' LOGIN",
			"ALTER ROLE t PASSWORD /* [redacted] */ " + line + " [redacted]\n'[redacted]' LOGIN"},
		{"ALTER ROLE \"o'brien\" PASSWORD 'test_secret' VALID UNTIL 'infinity'",
			"ALTER ROLE \"o'brien\" PASSWORD '[redacted]' VALID UNTIL '[redacted]'"},
	} {
		require.Equal(t, tc.want, redact.PostgresStatement(tc.sql))
	}
}

// Postgres already replaced the values of these, so they stay readable.
func TestPostgresStatementKeepsQueries(t *testing.T) {
	t.Parallel()
	for _, sql := range []string{
		"SELECT * FROM users WHERE password = $1",
		"SELECT password, password_hash, token FROM users WHERE password = $1234",
		"SELECT \"password\" FROM users WHERE password IS NOT NULL",
		"ALTER ROLE t PASSWORD NULL",
		"SELECT dblink_connect($1, $2)",
		"DO $$ BEGIN PERFORM 'a'; END $$",
		"ALTER TABLE orders ADD COLUMN state text DEFAULT 'open' /* why */",
		"CREATE INDEX CONCURRENTLY i ON orders (state) WHERE state = 'open'",
	} {
		require.Equal(t, sql, redact.PostgresStatement(sql))
	}
}
