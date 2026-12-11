package supabase

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// TestEmptyTargetHandlesAnIdentityColumnsSequence runs the emptying against a
// real Postgres. A table with `generated always as identity` has a sequence that
// depends on its column internally, and DROP SEQUENCE on it fails with
// "cannot drop sequence ... because column id of table ... requires it" even with
// CASCADE, which stopped the first golden refresh of the fourth Posthouse proof
// before it restored anything. Dropping the table takes the sequence, so the
// statement list must not name it.
//
// It needs a server: set AF_SUPABASE_TEST_PG to a URL that can create databases,
// as AF_MASKING_TEST_PG does for the masking tests. Without it the test skips.
func TestEmptyTargetHandlesAnIdentityColumnsSequence(t *testing.T) {
	adminURL := os.Getenv("AF_SUPABASE_TEST_PG")
	if adminURL == "" {
		t.Skip("AF_SUPABASE_TEST_PG is not set")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, adminURL)
	require.NoError(t, err)
	defer func() { _ = admin.Close(ctx) }()
	name := "af_empty_" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "_"))
	_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	_, err = admin.Exec(ctx, "CREATE DATABASE "+name)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)") })

	target := adminURL[:strings.LastIndex(adminURL, "/")+1] + name
	conn, err := pgx.Connect(ctx, target)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.Exec(ctx, `
		CREATE TABLE public.post_events (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, body text);
		CREATE TABLE public.serial_things (id serial PRIMARY KEY);
		CREATE SEQUENCE public.lonely_seq;
		CREATE FUNCTION public.claim_free() RETURNS int LANGUAGE sql AS 'select 1';
		CREATE SCHEMA extra; CREATE TABLE extra.t (id int);`)
	require.NoError(t, err)

	p := &Provider{}
	require.NoError(t, p.emptyTarget(ctx, secrets.New(target), []string{"auth"}))

	var left int
	require.NoError(t, conn.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname IN ('public', 'extra') AND c.relkind IN ('r','S'))
		     + (SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'public')
		     + (SELECT count(*) FROM pg_namespace WHERE nspname = 'extra')`).Scan(&left))
	require.Equal(t, 0, left, "everything the application made is gone, the identity sequence with its table")
}
