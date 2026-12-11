package env

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// A table is left alone on the claim that the copy brought none of production's
// rows into it. The run checks the claim on the candidate before it writes
// anything, and a table that holds rows, or cannot be read, stops it, naming the
// table and no value.
func TestLeftAloneTablesAreEmptyRefusesATableWithRows(t *testing.T) {
	url := os.Getenv("AF_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("no test Postgres")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.Exec(ctx, `
CREATE SCHEMA IF NOT EXISTS af_leftalone;
DROP TABLE IF EXISTS af_leftalone.tokens, af_leftalone.empty_one;
CREATE TABLE af_leftalone.tokens (token text);
CREATE TABLE af_leftalone.empty_one (token text);
INSERT INTO af_leftalone.tokens VALUES ('real-secret-canary');`)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = conn.Exec(ctx, "DROP SCHEMA af_leftalone CASCADE") })

	require.NoError(t, leftAloneTablesAreEmpty(ctx, conn, []masking.Table{{Schema: "af_leftalone", Name: "empty_one"}}))

	err = leftAloneTablesAreEmpty(ctx, conn, []masking.Table{{Schema: "af_leftalone", Name: "tokens"}})
	require.Error(t, err)
	require.Contains(t, err.Error(), "af_leftalone.tokens")
	require.NotContains(t, err.Error(), "real-secret-canary")

	err = leftAloneTablesAreEmpty(ctx, conn, []masking.Table{{Schema: "af_leftalone", Name: "does_not_exist"}})
	require.Error(t, err, "a table that cannot be read is not known to be empty")
}
