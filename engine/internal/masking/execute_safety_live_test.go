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
	// The plan now refuses a referenced key without a cascade and a table whose
	// triggers cannot be switched off before anything runs. These tests are
	// about the executor's own defences for the case where the catalog the plan
	// was made from is behind the database (a constraint added since), so the
	// plan is made from a catalog that does not know about either.
	for i := range tables {
		tables[i].ReferencedBy = nil
		tables[i].UpdateTriggers = nil
		tables[i].TriggersControllable = false
		tables[i].ReplicaAllowed = false
	}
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

func selectAll(t *testing.T, conn *pgx.Conn, q string) []string {
	t.Helper()
	rows, err := conn.Query(context.Background(), q)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v *string
		require.NoError(t, rows.Scan(&v))
		if v == nil {
			out = append(out, "<null>")
		} else {
			out = append(out, *v)
		}
	}
	return out
}

const realA = "11111111-1111-4111-8111-111111111111"
const realB = "22222222-2222-4222-8222-222222222222"

// A key that children reference stays enforced while it is rewritten: with ON
// UPDATE CASCADE the database rewrites the children too, in a table the plan
// never mentions, so none of them keeps what production had. (With foreign keys
// switched off the cascade would not run and the real value would survive.)
func TestMaskingACascadeRewritesAChildOutsideThePlan(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE parents (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL);
CREATE TABLE kids (id integer PRIMARY KEY, parent_ref uuid REFERENCES parents(ref) ON UPDATE CASCADE);
INSERT INTO parents VALUES (1, '`+realA+`'), (2, '`+realB+`');
INSERT INTO kids VALUES (1, '`+realA+`'), (2, '`+realB+`'), (3, NULL);`)
	defer done()
	_, err := applyRules(t, conn, []masking.Rule{{Table: "parents", Column: "ref", Transform: "uuid_remap", Why: "decided"}})
	require.NoError(t, err)
	require.Empty(t, selectAll(t, conn, `SELECT parent_ref::text FROM kids WHERE parent_ref IN ('`+realA+`', '`+realB+`')`), "no child holds a real value")
	require.Equal(t, []string{"2"}, selectAll(t, conn, `SELECT count(*)::text FROM kids k JOIN parents p ON p.ref = k.parent_ref`), "the children follow their parents")
}

// Without ON UPDATE CASCADE the rewrite of a referenced column is refused before
// anything is written, and the message names the constraint.
func TestMaskingRefusesAReferencedColumnThatDoesNotCascade(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE parents (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL);
CREATE TABLE kids (id integer PRIMARY KEY, parent_ref uuid, CONSTRAINT kids_parent_fk FOREIGN KEY (parent_ref) REFERENCES parents(ref));
INSERT INTO parents VALUES (1, '`+realA+`');
INSERT INTO kids VALUES (1, '`+realA+`');`)
	defer done()
	_, err := applyRules(t, conn, []masking.Rule{{Table: "parents", Column: "ref", Transform: "uuid_remap", Why: "decided"}})
	require.Error(t, err)
	require.Contains(t, err.Error(), "kids_parent_fk")
	require.Contains(t, err.Error(), "ON UPDATE CASCADE")
	require.NotContains(t, err.Error(), realA)
	require.Equal(t, []string{realA}, selectAll(t, conn, `SELECT ref::text FROM parents`), "nothing was written")
}

// A composite key is read from pg_constraint like any other: it cascades when it
// says so, and a child that was rewritten alone is found.
func TestMaskingChecksACompositeForeignKey(t *testing.T) {
	ddl := `
CREATE TABLE parents (id integer PRIMARY KEY, a uuid NOT NULL, b integer NOT NULL, UNIQUE (a, b));
CREATE TABLE kids (id integer PRIMARY KEY, a uuid, b integer,
  CONSTRAINT kids_composite_fk FOREIGN KEY (a, b) REFERENCES parents(a, b) ON UPDATE CASCADE);
INSERT INTO parents VALUES (1, '` + realA + `', 7), (2, '` + realB + `', 8);
INSERT INTO kids VALUES (1, '` + realA + `', 7), (2, '` + realB + `', 8);`
	t.Run("the cascade carries the child", func(t *testing.T) {
		conn, done := openLiveDatabase(t, ddl)
		defer done()
		_, err := applyRules(t, conn, []masking.Rule{{Table: "parents", Column: "a", Transform: "uuid_remap", Why: "decided"}})
		require.NoError(t, err)
		require.Empty(t, selectAll(t, conn, `SELECT a::text FROM kids WHERE a IN ('`+realA+`', '`+realB+`')`))
	})
	t.Run("a child rewritten alone is orphaned and named", func(t *testing.T) {
		conn, done := openLiveDatabase(t, ddl)
		defer done()
		_, err := applyRules(t, conn, []masking.Rule{{Table: "kids", Column: "a", Transform: "uuid_remap", Why: "decided"}})
		require.Error(t, err)
		require.Contains(t, err.Error(), "kids_composite_fk")
		require.Contains(t, err.Error(), "2 rows")
		require.NotContains(t, err.Error(), realA)
	})
}

// A child column that is nulled leaves nothing without a parent.
func TestMaskingAChildColumnSetToNullBreaksNothing(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE parents (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL);
CREATE TABLE kids (id integer PRIMARY KEY, parent_ref uuid REFERENCES parents(ref));
INSERT INTO parents VALUES (1, '`+realA+`');
INSERT INTO kids VALUES (1, '`+realA+`');`)
	defer done()
	_, err := applyRules(t, conn, []masking.Rule{{Table: "kids", Column: "parent_ref", Transform: "nullify", Why: "decided"}})
	require.NoError(t, err)
}

// A role that cannot disable the table's triggers does not fall back to the
// replica role for a table whose key cascades: that would stop the cascade and
// leave the children with the real value. The error names the constraint.
func TestMaskingDoesNotUseTheReplicaRoleWhereACascadeWouldStop(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE parents (id uuid PRIMARY KEY, note text);
CREATE TABLE kids (id uuid PRIMARY KEY, CONSTRAINT kids_cascade_fk FOREIGN KEY (id) REFERENCES parents(id) ON UPDATE CASCADE);
CREATE FUNCTION guard() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'never'; END $$;
CREATE TRIGGER guard BEFORE UPDATE ON parents FOR EACH ROW EXECUTE FUNCTION guard();
INSERT INTO parents VALUES ('`+realA+`', 'n'); INSERT INTO kids VALUES ('`+realA+`');
CREATE ROLE af_masker_cascade NOLOGIN;
GRANT USAGE ON SCHEMA public TO af_masker_cascade;
GRANT SELECT, UPDATE ON parents, kids TO af_masker_cascade;
GRANT SET ON PARAMETER session_replication_role TO af_masker_cascade;`)
	defer done()
	ctx := context.Background()
	defer func() {
		_, _ = conn.Exec(ctx, "RESET ROLE")
		_, _ = conn.Exec(ctx, "REVOKE SET ON PARAMETER session_replication_role FROM af_masker_cascade")
		_, _ = conn.Exec(ctx, "DROP OWNED BY af_masker_cascade")
		_, _ = conn.Exec(ctx, "DROP ROLE IF EXISTS af_masker_cascade")
	}()
	_, err := conn.Exec(ctx, "SET ROLE af_masker_cascade")
	require.NoError(t, err)
	_, err = applyRules(t, conn, []masking.Rule{{Table: "parents", Column: "id", Transform: "uuid_remap", Link: "pid", Why: "decided"}, {Table: "parents", Column: "note", Transform: "free_text", Why: "decided"}})
	require.Error(t, err)
	require.Contains(t, err.Error(), "kids_cascade_fk")
	require.Contains(t, err.Error(), "replica")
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

// Emptying a column that points at another table takes the replica role, and that is
// when a trigger enabled for a replica fires. It is held back and is a replica trigger
// again afterwards, not an ordinary one.
func TestApply_AReplicaTriggerIsHeldBackAndPutBackAsOne(t *testing.T) {
	conn, done := openLiveDatabase(t, `CREATE TABLE owners (motto text PRIMARY KEY);
INSERT INTO owners SELECT 'Zanzibar ' || i FROM generate_series(1, 5) i;
CREATE TABLE posts (id int PRIMARY KEY, motto text REFERENCES owners (motto));
INSERT INTO posts SELECT i, 'Zanzibar ' || i FROM generate_series(1, 5) i;
CREATE TABLE copied (was text);
CREATE FUNCTION keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO copied VALUES (OLD.motto); RETURN NEW; END $$;
CREATE TRIGGER t AFTER UPDATE ON posts FOR EACH ROW EXECUTE FUNCTION keep();
ALTER TABLE posts ENABLE REPLICA TRIGGER t;`)
	defer done()
	ctx := context.Background()
	_, err := applyRules(t, conn, []masking.Rule{
		{Table: "owners", Column: "motto", Transform: "preserve", Why: "decided"},
		{Table: "posts", Column: "motto", Transform: "nullify", Why: "decided"},
	})
	require.NoError(t, err)
	var kept, copied int
	var state string
	require.NoError(t, conn.QueryRow(ctx, `SELECT (SELECT count(motto) FROM posts), (SELECT count(*) FROM copied), (SELECT tgenabled::text FROM pg_trigger WHERE tgname = 't')`).Scan(&kept, &copied, &state))
	require.Zero(t, kept)
	require.Zero(t, copied, "the trigger copied real rows while masking ran")
	require.Equal(t, "R", state)
}
