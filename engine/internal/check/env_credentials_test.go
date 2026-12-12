package check

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestCredentialName_Hardened covers the credential rules added in the security
// hardening: provider prefixes, secret suffixes and connection string names.
func TestCredentialName_Hardened(t *testing.T) {
	for _, name := range []string{
		// provider and engine prefixes
		"PGURL_ADMIN_URL", "pgurl_admin_url",
		"OTEL_EXPORTER_OTLP_HEADERS", "OTEL_EXPORTER_OTLP_ENDPOINT",
		"XATA_API_KEY", "DBLAB_VERIFICATION_TOKEN",
		// secret suffixes
		"STRIPE_SECRET_KEY", "X_SERVICE_KEY", "X_SIGNING_KEY",
		"X_ENCRYPTION_KEY", "X_MASTER_KEY", "X_AUTH_KEY", "X_PASSPHRASE",
		"X_CREDENTIALS", "X_CREDENTIAL", "X_JWT", "SUPABASE_SERVICE_ROLE_KEY",
		// connection strings: suffix plus a database word or token
		"PRODUCTION_DATABASE_URL", "SUPABASE_DB_URL", "APP_PG_URL", "DIRECT_URL",
		"DATABASE_URL", "MYAPP_DB_DSN", "REDIS_URI", "MONGO_URL", "POSTGRES_URL",
		// engine names: the database word is a substring, not a whole token
		"MYSQL_URL", "MYSQL_DSN", "MARIADB_URL", "MSSQL_URL", "POSTGRESQL_URI",
		"COCKROACH_URL", "CLICKHOUSE_URL",
	} {
		require.True(t, CredentialName(name), "%s is a credential", name)
	}
	for _, name := range []string{
		// connection string shape, but no database word or token
		"SENTRY_DSN", "API_URL", "REDIRECT_URL", "FEEDBACK_URL",
		"SHIPMENT_URI",
		// ordinary configuration
		"NODE_ENV", "PATH", "GOFLAGS", "LC_ALL", "X_TOKENIZER", "TOKEN_COUNT",
	} {
		require.False(t, CredentialName(name), "%s is not refused", name)
	}
}

// TestAllowedEnv_RefusesCredentials never passes a credential through, even when
// the parent holds it, and still passes the allowlisted names such as PATH.
func TestAllowedEnv_RefusesCredentials(t *testing.T) {
	parent := []string{
		"PATH=/bin",
		"PGURL_ADMIN_URL=postgres://localhost:5432/db",
		"OTEL_EXPORTER_OTLP_HEADERS=Bearer abc",
		"OTEL_EXPORTER_OTLP_ENDPOINT=https://collector.example/in",
		"STRIPE_SECRET_KEY=sk_test_abc",
		"SUPABASE_SERVICE_ROLE_KEY=secret",
		"PRODUCTION_DATABASE_URL=postgres://localhost:5432/prod",
		"SUPABASE_DB_URL=postgres://localhost:5432/supabase",
		"APP_PG_URL=postgres://localhost:5432/app",
		"DIRECT_URL=postgres://localhost:5432/direct",
		"DATABASE_URL=postgres://localhost:5432/db",
		"MYAPP_DB_DSN=postgres://localhost:5432/myapp",
		"SENTRY_DSN=https://sentry.example/1",
		"API_URL=https://api.example",
		"REDIRECT_URL=https://example/redirect",
		"FEEDBACK_URL=https://example/feedback",
		"NODE_ENV=dev",
	}
	got := AllowedEnv(parent, nil, nil, nil)
	require.Equal(t, []string{"PATH=/bin", "NODE_ENV=dev"}, got,
		"no credential may pass through AllowedEnv")
}

// TestCredentialName_NotAConnectionString keeps ordinary URL and DSN names
// passing, so the database words do not swallow them.
func TestCredentialName_NotAConnectionString(t *testing.T) {
	for _, name := range []string{"API_URL", "REDIRECT_URL", "FEEDBACK_URL", "SENTRY_DSN"} {
		require.False(t, CredentialName(name), "%s is not a credential", name)
	}
}

// TestAllowedEnv_RefusesDeclaredCredential covers the declared path. A check
// that names a credential gets nothing for it, even when the parent holds it,
// and a declared ordinary name still arrives with its value.
func TestAllowedEnv_RefusesDeclaredCredential(t *testing.T) {
	parent := []string{
		"DATABASE_URL=postgres://localhost:5432/db",
		"FOO_BAR_BAZ=baz-value",
	}
	got := AllowedEnv(parent, []string{"DATABASE_URL", "FOO_BAR_BAZ"}, nil, nil)
	require.Equal(t, []string{"FOO_BAR_BAZ=baz-value"}, got,
		"a declared credential must not pass, and a declared ordinary name must")
}

// A declared name that holds a secret word but matches no credential rule is
// refused by the declared path. The parent holds both names, and neither is
// passed; the ordinary name beside them still is.
func TestAllowedEnv_RefusesDeclaredSecretWordNames(t *testing.T) {
	for _, name := range []string{"MY_TOKEN_COUNT", "MY_AUTH_HEADER"} {
		require.False(t, CredentialName(name), "%s matches no credential rule, so only the secret word refuses it", name)
		require.True(t, DeclaredEnvRefused(name), "%s holds a secret word", name)
	}
	parent := []string{
		"MY_TOKEN_COUNT=12",
		"MY_AUTH_HEADER=auth-header-value-0001",
		"FOO_BAR_BAZ=baz-value",
	}
	got := AllowedEnv(parent, []string{"MY_TOKEN_COUNT", "MY_AUTH_HEADER", "FOO_BAR_BAZ"}, nil, nil)
	require.Equal(t, []string{"FOO_BAR_BAZ=baz-value"}, got,
		"a declared secret-word name must not pass, and a declared ordinary name must")
}
