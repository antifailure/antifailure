package masking_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func applyRules(t *testing.T, conn *pgx.Conn, rules []masking.Rule) (masking.Result, error) {
	t.Helper()
	ctx := context.Background()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rs.Assign(tables), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t)})
	require.NoError(t, err)
	return exec.Apply(ctx, conn, plan)
}

const guardDDL = `
CREATE TABLE admin_audit (
  id integer PRIMARY KEY,
  admin_email text NOT NULL,
  note text
);
CREATE FUNCTION admin_audit_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.admin_email IS DISTINCT FROM OLD.admin_email THEN
    RAISE EXCEPTION 'admin_audit: who is never rewritten';
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER admin_audit_guard BEFORE UPDATE ON admin_audit
  FOR EACH ROW EXECUTE FUNCTION admin_audit_guard();
INSERT INTO admin_audit VALUES (1, 'real.admin@realcorp.com', 'a note'), (2, 'other.admin@realcorp.com', 'b');
`

// A guard trigger on an append only audit table refused the masking UPDATE and
// the golden refresh stopped (fourth Posthouse proof, P4-4). The trigger is
// suspended for the transaction and is exactly as it was afterwards.
func TestMaskingSuspendsAGuardTriggerAndPutsItBack(t *testing.T) {
	conn, done := openLiveDatabase(t, guardDDL)
	defer done()
	ctx := context.Background()

	res, err := applyRules(t, conn, []masking.Rule{
		{Table: "admin_audit", Column: "admin_email", Transform: "email", Why: "decided"},
		{Table: "admin_audit", Column: "note", Transform: "free_text", Why: "decided"},
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, res.Rows)

	var left int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM admin_audit WHERE admin_email LIKE '%realcorp.com'`).Scan(&left))
	require.Zero(t, left, "the rows were rewritten")

	var enabled string
	require.NoError(t, conn.QueryRow(ctx, `SELECT tgenabled::text FROM pg_trigger WHERE tgname = 'admin_audit_guard'`).Scan(&enabled))
	require.Equal(t, "O", enabled, "the trigger is enabled again, as it was")
	_, err = conn.Exec(ctx, `UPDATE admin_audit SET admin_email = 'x@y.test' WHERE id = 1`)
	require.Error(t, err, "and it guards the table again")
}

// A trigger that was disabled by its owner stays disabled, and one set to fire
// always comes back as always.
func TestMaskingRestoresEachTriggersOwnState(t *testing.T) {
	conn, done := openLiveDatabase(t, guardDDL+`
CREATE TRIGGER admin_audit_always AFTER UPDATE ON admin_audit FOR EACH ROW EXECUTE FUNCTION admin_audit_guard();
ALTER TABLE admin_audit ENABLE ALWAYS TRIGGER admin_audit_always;
CREATE TRIGGER admin_audit_off BEFORE UPDATE ON admin_audit FOR EACH ROW EXECUTE FUNCTION admin_audit_guard();
ALTER TABLE admin_audit DISABLE TRIGGER admin_audit_off;`)
	defer done()
	_, err := applyRules(t, conn, []masking.Rule{
		{Table: "admin_audit", Column: "admin_email", Transform: "email", Why: "decided"},
		{Table: "admin_audit", Column: "note", Transform: "free_text", Why: "decided"},
	})
	require.NoError(t, err)
	states := map[string]string{}
	rows, err := conn.Query(context.Background(), `SELECT tgname, tgenabled::text FROM pg_trigger WHERE NOT tgisinternal`)
	require.NoError(t, err)
	for rows.Next() {
		var n, e string
		require.NoError(t, rows.Scan(&n, &e))
		states[n] = e
	}
	rows.Close()
	require.Equal(t, map[string]string{"admin_audit_guard": "O", "admin_audit_always": "A", "admin_audit_off": "D"}, states)
}

// A role that does not own the table cannot disable its triggers, and falls back
// to the replica role when it is allowed to set it. A role that may do neither
// gets an error that names the triggers and the reason, not the trigger's own
// message.
func TestMaskingReplicaRoleFallbackAndRefusal(t *testing.T) {
	conn, done := openLiveDatabase(t, guardDDL+`
CREATE ROLE af_masker_replica NOLOGIN;
CREATE ROLE af_masker_plain NOLOGIN;
GRANT USAGE ON SCHEMA public TO af_masker_replica, af_masker_plain;
GRANT SELECT, UPDATE ON admin_audit TO af_masker_replica, af_masker_plain;
GRANT SET ON PARAMETER session_replication_role TO af_masker_replica;`)
	defer done()
	ctx := context.Background()
	defer func() {
		_, _ = conn.Exec(ctx, "RESET ROLE")
		_, _ = conn.Exec(ctx, "REVOKE SET ON PARAMETER session_replication_role FROM af_masker_replica")
		_, _ = conn.Exec(ctx, "DROP OWNED BY af_masker_replica, af_masker_plain")
		_, _ = conn.Exec(ctx, "DROP ROLE IF EXISTS af_masker_replica, af_masker_plain")
	}()
	rules := []masking.Rule{
		{Table: "admin_audit", Column: "admin_email", Transform: "email", Why: "decided"},
		{Table: "admin_audit", Column: "note", Transform: "free_text", Why: "decided"},
	}

	_, err := conn.Exec(ctx, "SET ROLE af_masker_replica")
	require.NoError(t, err)
	_, err = applyRules(t, conn, rules)
	require.NoError(t, err, "the replica role is allowed, so the rows are rewritten")
	_, err = conn.Exec(ctx, "RESET ROLE")
	require.NoError(t, err)
	var left int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM admin_audit WHERE admin_email LIKE '%realcorp.com'`).Scan(&left))
	require.Zero(t, left)

	_, err = conn.Exec(ctx, `UPDATE admin_audit SET note = 'x'`)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "SET ROLE af_masker_plain")
	require.NoError(t, err)
	_, err = applyRules(t, conn, rules)
	require.Error(t, err)
	require.Contains(t, err.Error(), "admin_audit_guard")
	require.Contains(t, err.Error(), "neither disable them")
	require.NotContains(t, err.Error(), "never rewritten", "the trigger's own message is not the answer")
}

// A foreign key masking broke is reported, naming the columns and a count and no
// value, and one that both sides rewrote the same way is not.
func TestMaskingReportsAForeignKeyItBroke(t *testing.T) {
	ddl := `
CREATE TABLE parents (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL, label text);
CREATE TABLE kids (id integer PRIMARY KEY, parent_ref uuid REFERENCES parents(ref));
INSERT INTO parents VALUES (1, '11111111-1111-4111-8111-111111111111', 'a'), (2, '22222222-2222-4222-8222-222222222222', 'b');
INSERT INTO kids VALUES (1, '11111111-1111-4111-8111-111111111111'), (2, '22222222-2222-4222-8222-222222222222'), (3, NULL);`
	t.Run("different links break the key", func(t *testing.T) {
		conn, done := openLiveDatabase(t, ddl)
		defer done()
		_, err := applyRules(t, conn, []masking.Rule{
			{Table: "parents", Column: "ref", Transform: "uuid_remap", Link: "parent", Why: "decided"},
			{Table: "kids", Column: "parent_ref", Transform: "uuid_remap", Link: "other", Why: "decided"},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "kids.parent_ref")
		require.Contains(t, err.Error(), "parents.ref")
		require.Contains(t, err.Error(), "2 rows")
		require.NotContains(t, err.Error(), "11111111")
	})
	t.Run("one shared link keeps it", func(t *testing.T) {
		conn, done := openLiveDatabase(t, ddl)
		defer done()
		_, err := applyRules(t, conn, []masking.Rule{
			{Table: "parents", Column: "ref", Transform: "uuid_remap", Link: "parent", Why: "decided"},
			{Table: "kids", Column: "parent_ref", Transform: "uuid_remap", Link: "parent", Why: "decided"},
		})
		require.NoError(t, err)
	})
}

// uuid_remap could not read a uuid column that is not a key: pgx returned
// [16]byte and the transform saw "[17 17 ...]" (P4-7). And the plan accepted
// hash_hex on a uuid column, which the run then failed with 22P02 (P4-6).
func TestAUuidColumnIsReadAsTextAndATextTransformOnItIsRefusedByThePlan(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE posts (id integer PRIMARY KEY, lease_token uuid, run_token uuid);
INSERT INTO posts VALUES (1, '11111111-1111-4111-8111-111111111111', '22222222-2222-4222-8222-222222222222');`)
	defer done()
	ctx := context.Background()

	_, err := applyRules(t, conn, []masking.Rule{
		{Table: "posts", Column: "lease_token", Transform: "uuid_remap", Why: "decided"},
		{Table: "posts", Column: "run_token", Transform: "nullify", Why: "decided"},
	})
	require.NoError(t, err)
	var lease string
	var run *string
	require.NoError(t, conn.QueryRow(ctx, `SELECT lease_token::text, run_token::text FROM posts`).Scan(&lease, &run))
	require.NotEqual(t, "11111111-1111-4111-8111-111111111111", lease)
	require.Len(t, lease, 36)
	require.Nil(t, run)

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	rs, err := masking.NewRuleSet([]masking.Rule{{Table: "posts", Column: "run_token", Transform: "hash_hex", Why: "grants access"}})
	require.NoError(t, err)
	var problem string
	for _, a := range rs.Assign(tables) {
		if a.Column.Name == "run_token" {
			problem = a.Problem
		}
	}
	require.Contains(t, problem, "uuid_remap")
	require.Contains(t, problem, "cannot hold it")
	// And a fresh draft writes no hash_hex for it.
	for _, r := range masking.DraftRules(tables, mustAssign(t, nil, tables)) {
		if r.Column == "run_token" || r.Column == "lease_token" {
			require.NotEqual(t, "hash_hex", r.Transform, r.Column)
		}
	}
}

func mustAssign(t *testing.T, rules []masking.Rule, tables []masking.Table) []masking.Assignment {
	t.Helper()
	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	return rs.Assign(tables)
}

// delayProxy forwards TCP to target and holds every chunk for d each way, which
// is what a network round trip of 2*d costs a client that waits on every
// statement.
func delayProxy(t *testing.T, target string, d time.Duration) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				up, err := net.Dial("tcp", target)
				if err != nil {
					_ = c.Close()
					return
				}
				pipe := func(dst, src net.Conn) {
					buf := make([]byte, 64<<10)
					for {
						n, err := src.Read(buf)
						if n > 0 {
							time.Sleep(d)
							if _, werr := dst.Write(buf[:n]); werr != nil {
								break
							}
						}
						if err != nil {
							break
						}
					}
					_ = dst.Close()
					_ = src.Close()
				}
				go pipe(up, c)
				pipe(c, up)
			}()
		}
	}()
	return ln.Addr().String()
}

// A chunk's rows are written in one round trip, not one each. With 20 ms each way
// to the database a row at a time cost 40 ms a row; this run is bounded well
// under that, so a return to one statement per row fails it.
func TestMaskingWritesAChunkInOneRoundTrip(t *testing.T) {
	const rowsToMask = 600
	conn, done := openLiveDatabase(t, fmt.Sprintf(`
CREATE TABLE people (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO people SELECT i, 'person' || i || '@realcorp.com' FROM generate_series(1, %d) i;`, rowsToMask))
	defer done()
	ctx := context.Background()

	cfg := conn.Config().Copy()
	proxy := delayProxy(t, fmt.Sprintf("%s:%d", cfg.Host, cfg.Port), 20*time.Millisecond)
	host, port, _ := strings.Cut(proxy, ":")
	cfg.Host = host
	fmt.Sscanf(port, "%d", &cfg.Port)
	cfg.TLSConfig = nil
	cfg.Fallbacks = nil
	slow, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer func() { _ = slow.Close(ctx) }()

	start := time.Now()
	res, err := applyRules(t, slow, []masking.Rule{{Table: "people", Column: "email", Transform: "email", Why: "decided"}})
	elapsed := time.Since(start)
	require.NoError(t, err)
	require.EqualValues(t, rowsToMask, res.Rows)
	t.Logf("masked %d rows through a 40 ms round trip in %s (%.0f rows/s)", rowsToMask, elapsed, float64(rowsToMask)/elapsed.Seconds())
	// One statement a row would take at least rowsToMask * 40 ms = 24 s.
	require.Less(t, elapsed, 8*time.Second)
	_ = io.EOF
}
