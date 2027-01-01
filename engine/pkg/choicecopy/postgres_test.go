package choicecopy

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func TestLocalAdmin(t *testing.T) {
	const branch = "postgres://antifailure@db:5432/antifailure?sslmode=disable"
	t.Setenv("DATABASE_URL", branch)
	t.Setenv("AF_CHOICE_COPIES", "postgres-v1")
	t.Setenv("AF_ENV_ID", "choice-local")
	t.Setenv("ANTIFAILURE", "1")
	parse := func(raw string) *pgx.ConnConfig {
		t.Helper()
		cfg, err := pgx.ParseConfig(raw)
		require.NoError(t, err)
		return cfg
	}
	require.False(t, localAdmin(nil))
	require.True(t, localAdmin(parse("postgres://test@127.0.0.1:15432/postgres?sslmode=disable")))
	cfg := parse(branch)
	require.False(t, localAdmin(cfg))
	cfg.Database = "postgres"
	require.True(t, localAdmin(cfg))
	for _, key := range []string{"DATABASE_URL", "AF_CHOICE_COPIES", "AF_ENV_ID", "ANTIFAILURE"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "")
			require.False(t, localAdmin(cfg))
		})
	}
	for _, raw := range []string{
		"postgres://antifailure@db:5433/antifailure?sslmode=disable",
		"postgres://antifailure@db:5432/other?sslmode=disable",
		"postgres://antifailure@remote.invalid/antifailure?sslmode=disable",
		"postgres://antifailure@db,remote.invalid/antifailure?sslmode=disable",
	} {
		t.Setenv("DATABASE_URL", raw)
		require.False(t, localAdmin(cfg))
		other := parse(raw)
		other.Database = "postgres"
		require.False(t, localAdmin(other))
	}
}
