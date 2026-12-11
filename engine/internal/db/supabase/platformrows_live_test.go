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

// A Supabase branch's own platform tables are never empty: the migration
// ledgers and the default buckets exist from the first minute. The emptiness
// check that stood in for knowing whether the copy wrote to them refused every
// golden (sixth Posthouse proof, auth.schema_migrations "holds rows"). What the
// copy did is read by comparing each table before and after it.
func TestPlatformFingerprints_AnUntouchedLedgerIsUnchangedAndAWrittenTableIsNamed(t *testing.T) {
	adminURL := os.Getenv("AF_SUPABASE_TEST_PG")
	if adminURL == "" {
		t.Skip("AF_SUPABASE_TEST_PG is not set")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, adminURL)
	require.NoError(t, err)
	defer func() { _ = admin.Close(ctx) }()
	name := "af_fp_" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "_"))
	_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	_, err = admin.Exec(ctx, "CREATE DATABASE "+name)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)") })
	target := adminURL[:strings.LastIndex(adminURL, "/")+1] + name
	conn, err := pgx.Connect(ctx, target)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()

	// A branch the way the platform leaves it: ledgers that hold rows, a bucket,
	// the two tables the copy carries, a partitioned table.
	_, err = conn.Exec(ctx, `
		CREATE SCHEMA auth; CREATE SCHEMA storage; CREATE SCHEMA realtime;
		CREATE TABLE auth.schema_migrations (version text PRIMARY KEY);
		INSERT INTO auth.schema_migrations VALUES ('20171026211738'), ('20171026211808');
		CREATE TABLE storage.migrations (id int PRIMARY KEY, name text);
		INSERT INTO storage.migrations VALUES (1, 'create-migrations-table');
		CREATE TABLE realtime.schema_migrations (version bigint PRIMARY KEY);
		INSERT INTO realtime.schema_migrations VALUES (20211116024918);
		CREATE TABLE storage.buckets (id text PRIMARY KEY);
		INSERT INTO storage.buckets VALUES ('avatars');
		CREATE TABLE auth.users (id uuid PRIMARY KEY);
		CREATE TABLE auth.identities (id uuid PRIMARY KEY);
		CREATE TABLE realtime.messages (id int, at date) PARTITION BY RANGE (at);
		CREATE TABLE realtime.messages_2026 PARTITION OF realtime.messages FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');
		CREATE TABLE auth.sessions (id uuid PRIMARY KEY);`)
	require.NoError(t, err)

	before, err := PlatformFingerprints(ctx, secrets.New(target))
	require.NoError(t, err)
	require.Contains(t, before, "auth.schema_migrations", "a ledger with rows is fingerprinted, not refused")
	require.NotContains(t, before, "auth.users", "a table the copy carries is not a platform table here")
	require.NotContains(t, before, "auth.identities")
	require.NotContains(t, before, "realtime.messages_2026", "a partition is its parent's")
	require.Contains(t, before, "realtime.messages")

	// A copy that wrote nothing to them.
	_, err = conn.Exec(ctx, `CREATE TABLE public.app (id int); INSERT INTO public.app VALUES (1)`)
	require.NoError(t, err)
	same, err := PlatformFingerprints(ctx, secrets.New(target))
	require.NoError(t, err)
	require.Empty(t, ChangedPlatformTables(before, same), "ledgers that kept their rows are the branch's own")

	// A copy that wrote to one table, inserted a row into a partition, and
	// changed a row of another in place.
	_, err = conn.Exec(ctx, `
		INSERT INTO auth.sessions VALUES (gen_random_uuid());
		INSERT INTO realtime.messages VALUES (1, '2026-06-01');
		UPDATE storage.buckets SET id = 'avatars2';`)
	require.NoError(t, err)
	after, err := PlatformFingerprints(ctx, secrets.New(target))
	require.NoError(t, err)
	require.Equal(t, []string{"auth.sessions", "realtime.messages", "storage.buckets"}, ChangedPlatformTables(before, after))
}

func TestChangedPlatformTables_AnUnreadableOrNewOrGoneTableCountsAsChanged(t *testing.T) {
	before := map[string]string{"a.x": "1:5", "a.y": "unreadable", "a.gone": "2:3", "a.same": "0:0"}
	after := map[string]string{"a.x": "1:5", "a.y": "unreadable", "a.new": "1:9", "a.same": "0:0"}
	require.Equal(t, []string{"a.gone", "a.new", "a.y"}, ChangedPlatformTables(before, after))
}

// Rows replaced one for one leave a count unchanged, so the count alone misses
// them: the newest writing transaction does not. The same for a partitioned
// parent, whose leaves are fingerprinted like any other table.
func TestPlatformFingerprints_RowsReplacedOneForOneAndUpdatedInPlaceAreChanges(t *testing.T) {
	adminURL := os.Getenv("AF_SUPABASE_TEST_PG")
	if adminURL == "" {
		t.Skip("AF_SUPABASE_TEST_PG is not set")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, adminURL)
	require.NoError(t, err)
	defer func() { _ = admin.Close(ctx) }()
	name := "af_fp2_" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "_"))
	_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	_, err = admin.Exec(ctx, "CREATE DATABASE "+name)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)") })
	target := adminURL[:strings.LastIndex(adminURL, "/")+1] + name
	conn, err := pgx.Connect(ctx, target)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.Exec(ctx, `
		CREATE SCHEMA auth; CREATE SCHEMA storage; CREATE SCHEMA realtime;
		CREATE TABLE auth.sessions (id int PRIMARY KEY, who text);
		INSERT INTO auth.sessions VALUES (1, 'a'), (2, 'b');
		CREATE TABLE storage.objects (id int PRIMARY KEY, name text);
		INSERT INTO storage.objects VALUES (1, 'x');
		CREATE TABLE realtime.messages (id int, at date) PARTITION BY RANGE (at);
		CREATE TABLE realtime.messages_2026 PARTITION OF realtime.messages FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');
		CREATE TABLE realtime.messages_2027 PARTITION OF realtime.messages FOR VALUES FROM ('2027-01-01') TO ('2028-01-01');
		INSERT INTO realtime.messages VALUES (1, '2026-05-05'), (2, '2027-05-05');`)
	require.NoError(t, err)
	before, err := PlatformFingerprints(ctx, secrets.New(target))
	require.NoError(t, err)

	// Delete and insert the same number of rows.
	_, err = conn.Exec(ctx, `DELETE FROM auth.sessions; INSERT INTO auth.sessions VALUES (1, 'a'), (2, 'b')`)
	require.NoError(t, err)
	// An update in place.
	_, err = conn.Exec(ctx, `UPDATE storage.objects SET name = 'x'`)
	require.NoError(t, err)
	// One row in a leaf replaced by one row.
	_, err = conn.Exec(ctx, `DELETE FROM realtime.messages_2027; INSERT INTO realtime.messages VALUES (2, '2027-05-05')`)
	require.NoError(t, err)

	after, err := PlatformFingerprints(ctx, secrets.New(target))
	require.NoError(t, err)
	require.Equal(t, []string{"auth.sessions", "realtime.messages", "storage.objects"}, ChangedPlatformTables(before, after))
}
