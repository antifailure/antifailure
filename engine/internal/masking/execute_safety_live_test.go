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

// copiedRows is a trigger function that keeps the old row in a table. The table
// sorts before the ones it watches: it is masked as well, and one that came after
// them would be emptied by its own plan and show nothing.
const copiedRows = `CREATE TABLE a_copied (was text);
CREATE FUNCTION keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO a_copied VALUES (OLD::text); RETURN COALESCE(NEW, OLD); END $$;
`

// connectAgain opens a new session on the same database, which takes the settings
// of the database and the role as they are now.
func connectAgain(t *testing.T, conn *pgx.Conn, user string) *pgx.Conn {
	t.Helper()
	cfg := conn.Config().Copy()
	if user != "" {
		cfg.User, cfg.Password = user, "made-up"
	}
	again, err := pgx.ConnectConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = again.Close(context.Background()) })
	return again
}

const replicaSession = copiedRows + `
CREATE TABLE people (id int PRIMARY KEY, ref uuid UNIQUE, email text);
INSERT INTO people SELECT i, ('11111111-1111-4111-8111-' || (100000000000 + i))::uuid, 'ann' || i || '@realcorp.com' FROM generate_series(1, 5) i;
CREATE TABLE kids (id int PRIMARY KEY, ref uuid REFERENCES people (ref) ON UPDATE CASCADE);
INSERT INTO kids SELECT id, ref FROM people;
CREATE TRIGGER "Keep it" AFTER UPDATE ON people FOR EACH ROW EXECUTE FUNCTION keep();
ALTER TABLE people ENABLE REPLICA TRIGGER "Keep it";
DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET session_replication_role = replica', current_database()); END $$;`

var replicaSessionRules = []masking.Rule{
	{Table: "people", Column: "email", Transform: "email", Why: "decided"},
	{Table: "people", Column: "ref", Transform: "uuid_remap", Why: "decided"},
}

// A database can put every session into the replica role by a setting of its own.
// A replica trigger then fires on an ordinary write, and a foreign key does not
// carry a new value to its children. Masking writes outside that role.
func TestApply_ASessionThatStartsInTheReplicaRoleStoresNoRealRow(t *testing.T) {
	run := func(t *testing.T, rules []masking.Rule) *pgx.Conn {
		first, done := openLiveDatabase(t, replicaSession)
		t.Cleanup(done)
		conn := connectAgain(t, first, "")
		_, err := applyRules(t, conn, rules)
		require.NoError(t, err)
		require.Empty(t, selectAll(t, conn, `SELECT was FROM a_copied`), "the trigger copied real rows while masking ran")
		require.Empty(t, selectAll(t, conn, `SELECT email FROM people WHERE email LIKE '%realcorp%'`))
		require.Equal(t, []string{"R"}, selectAll(t, conn, `SELECT tgenabled::text FROM pg_trigger WHERE tgname = 'Keep it'`))
		require.Equal(t, []string{"replica"}, selectAll(t, conn, `SHOW session_replication_role`), "the session is left as it was")
		return conn
	}
	t.Run("its trigger", func(t *testing.T) { run(t, replicaSessionRules[:1]) })
	t.Run("a key with children", func(t *testing.T) {
		conn := run(t, replicaSessionRules)
		require.Empty(t, selectAll(t, conn, `SELECT ref::text FROM kids WHERE ref::text LIKE '11111111-1111-4111-8111-1%'`), "a child kept the real value")
	})
}

// A role that may not leave the replica role is told so before anything is written.
func TestApply_ARoleThatCannotLeaveTheReplicaRoleIsStopped(t *testing.T) {
	first, done := openLiveDatabase(t, replicaSession+`
DROP ROLE IF EXISTS af_masker_stuck; CREATE ROLE af_masker_stuck LOGIN PASSWORD 'made-up';
ALTER TABLE people OWNER TO af_masker_stuck; ALTER TABLE kids OWNER TO af_masker_stuck; ALTER TABLE a_copied OWNER TO af_masker_stuck;`)
	defer done()
	defer func() {
		_, _ = first.Exec(context.Background(), "DROP OWNED BY af_masker_stuck")
		_, _ = first.Exec(context.Background(), "DROP ROLE IF EXISTS af_masker_stuck")
	}()
	// The plan says it, and a run with a plan that was made in another session as well.
	ctx, stuck := context.Background(), connectAgain(t, first, "af_masker_stuck")
	tables, err := masking.ReadCatalog(ctx, stuck)
	require.NoError(t, err)
	said := masking.BuildPlan(tables, mustAssign(t, replicaSessionRules, tables), "test")
	require.Contains(t, masking.DescribeProblems(said.Problems), "session_replication_role")
	tables, err = masking.ReadCatalog(ctx, first)
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t)})
	require.NoError(t, err)
	res, err := exec.Apply(ctx, stuck, masking.BuildPlan(tables, mustAssign(t, replicaSessionRules, tables), "test"))
	require.ErrorContains(t, err, "session_replication_role")
	require.ErrorContains(t, err, "nothing was written")
	require.True(t, res.Refused)
	require.Equal(t, []string{"5"}, selectAll(t, first, `SELECT count(*)::text FROM people WHERE email LIKE '%realcorp%'`))
	require.Empty(t, selectAll(t, first, `SELECT was FROM a_copied`))
}

// keyAtAPartition is a table whose partition is pointed at by itself, not through
// the partitioned table. The table is also the child of another key that is emptied,
// which is when a run may take the replica role, where no key is enforced.
const keyAtAPartition = `
CREATE TABLE cities (name text PRIMARY KEY); INSERT INTO cities VALUES ('Zanzibar');
CREATE TABLE people (id int, ref uuid, city text REFERENCES cities (name)) PARTITION BY RANGE (id);
CREATE TABLE people_low PARTITION OF people FOR VALUES FROM (0) TO (100) PARTITION BY RANGE (id);
CREATE TABLE "People 1" PARTITION OF people_low FOR VALUES FROM (0) TO (100); ALTER TABLE "People 1" ADD UNIQUE (ref);
INSERT INTO people SELECT i, ('11111111-1111-4111-8111-' || (100000000000 + i))::uuid, 'Zanzibar' FROM generate_series(1, 5) i;
CREATE TABLE "Kids" (id int PRIMARY KEY, ref uuid); INSERT INTO "Kids" SELECT id, ref FROM people;
`

func keyAtAPartitionRules(city string) []masking.Rule {
	return []masking.Rule{
		{Table: "cities", Column: "name", Transform: "preserve", Why: "decided"},
		{Table: "people", Column: "city", Transform: city, Why: "decided"},
		{Table: "people", Column: "ref", Transform: "uuid_remap", Why: "decided"},
	}
}

// A foreign key can point at one partition. The rows behind it follow the masked
// value, or the run stops before it writes. The key is added after the plan was
// made, so this is the run's own answer and not the plan's.
func TestApply_AKeyThatPointsAtAPartitionLeavesNoRealValueInItsChild(t *testing.T) {
	for _, city := range []string{"nullify", "preserve"} {
		for action, follows := range map[string]bool{
			"ON UPDATE CASCADE": true, "": false, "ON DELETE CASCADE": false, "ON UPDATE SET NULL": false, "NOT VALID": false,
		} {
			t.Run(city+" "+action, func(t *testing.T) {
				conn, done := openLiveDatabase(t, keyAtAPartition)
				defer done()
				ctx := context.Background()
				tables, err := masking.ReadCatalog(ctx, conn)
				require.NoError(t, err)
				plan := masking.BuildPlan(tables, mustAssign(t, keyAtAPartitionRules(city), tables), "test")
				require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
				_, err = conn.Exec(ctx, `ALTER TABLE "Kids" ADD CONSTRAINT "Kids at one" FOREIGN KEY (ref) REFERENCES "People 1" (ref) `+action)
				require.NoError(t, err)
				exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t)})
				require.NoError(t, err)
				res, err := exec.Apply(ctx, conn, plan)
				const kept = `SELECT ref::text FROM "Kids" WHERE ref::text LIKE '11111111-1111-4111-8111-1%'`
				if follows {
					require.NoError(t, err)
					require.Empty(t, selectAll(t, conn, kept), "a child kept the real value")
					require.Equal(t, []string{"5"}, selectAll(t, conn, `SELECT count(*)::text FROM "Kids" k JOIN "People 1" p USING (ref)`))
					return
				}
				require.ErrorContains(t, err, "Kids at one")
				require.ErrorContains(t, err, "ON UPDATE CASCADE")
				require.NotContains(t, err.Error(), "11111111")
				require.True(t, res.Refused)
				require.Equal(t, []string{"5"}, selectAll(t, conn, `SELECT count(*)::text FROM people WHERE ref::text LIKE '11111111-1111-4111-8111-1%'`), "nothing was written")
			})
		}
	}
}

// The check after the run looks at such a key too, on either side: here only the
// child is rewritten, in the replica role, and its rows no longer have a parent.
func TestApply_AKeyThatAPartitionHoldsIsCheckedAfterTheRun(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE cities (name text PRIMARY KEY); INSERT INTO cities VALUES ('Zanzibar');
CREATE TABLE owners (ref uuid PRIMARY KEY); INSERT INTO owners VALUES ('`+realA+`');
CREATE TABLE posts (id int, ref uuid, city text REFERENCES cities (name)) PARTITION BY RANGE (id);
CREATE TABLE "Posts 1" PARTITION OF posts FOR VALUES FROM (0) TO (100);
ALTER TABLE "Posts 1" ADD CONSTRAINT "One holds it" FOREIGN KEY (ref) REFERENCES owners (ref);
INSERT INTO posts VALUES (1, '`+realA+`', 'Zanzibar');`)
	defer done()
	_, err := applyRules(t, conn, []masking.Rule{
		{Table: "cities", Column: "name", Transform: "preserve", Why: "decided"},
		{Table: "posts", Column: "city", Transform: "nullify", Why: "decided"},
		{Table: "posts", Column: "ref", Transform: "uuid_remap", Why: "decided"},
	})
	require.ErrorContains(t, err, "One holds it")
	require.NotContains(t, err.Error(), realA)
}

// The plan says it too, before anybody starts a run.
func TestPlan_AKeyThatPointsAtAPartitionIsSaidAtPlanTime(t *testing.T) {
	conn, done := openLiveDatabase(t, keyAtAPartition+`
ALTER TABLE "Kids" ADD CONSTRAINT "Kids at one" FOREIGN KEY (ref) REFERENCES "People 1" (ref);`)
	defer done()
	tables, err := masking.ReadCatalog(context.Background(), conn)
	require.NoError(t, err)
	problem := func(a []masking.Assignment) string {
		for _, one := range a {
			if one.Table.Name == "people" && one.Column.Name == "ref" {
				return one.Problem
			}
		}
		return "no such column"
	}
	require.Contains(t, problem(mustAssign(t, keyAtAPartitionRules("nullify"), tables)), "Kids at one")
	require.Empty(t, problem(mustAssign(t, nil, tables)), "a column that stays as it is needs no key to follow it")

	_, err = conn.Exec(context.Background(), `ALTER TABLE "Kids" DROP CONSTRAINT "Kids at one";
ALTER TABLE "Kids" ADD FOREIGN KEY (ref) REFERENCES "People 1" (ref) ON UPDATE CASCADE`)
	require.NoError(t, err)
	tables, err = masking.ReadCatalog(context.Background(), conn)
	require.NoError(t, err)
	require.Empty(t, problem(mustAssign(t, keyAtAPartitionRules("nullify"), tables)))
}

// moving is a table partitioned by the column that is masked, so that a masked row
// belongs in another partition about half of the time.
const moving = copiedRows + `
CREATE TABLE people (ref uuid, id int, email text) PARTITION BY HASH (ref);
CREATE TABLE people_a PARTITION OF people FOR VALUES WITH (MODULUS 2, REMAINDER 0);
CREATE TABLE people_b PARTITION OF people FOR VALUES WITH (MODULUS 2, REMAINDER 1);
INSERT INTO people SELECT ('11111111-1111-4111-8111-' || (100000000000 + i))::uuid, i, 'ann' || i || '@realcorp.com' FROM generate_series(1, 40) i;
ALTER TABLE people_a ADD PRIMARY KEY (ref), ADD UNIQUE (id);
CREATE TABLE kids (id serial PRIMARY KEY, ref uuid, person int);
INSERT INTO kids (ref, person) SELECT ref, id FROM people_a;
CREATE TRIGGER "Keep it" AFTER DELETE ON kids FOR EACH ROW EXECUTE FUNCTION keep();
`

// For a key, a row that leaves its partition can be a DELETE, and the rows that point
// at it are then deleted or emptied. A run keeps every one of them, or stops before it
// writes and names the key.
func TestApply_ARowThatChangesItsPartitionLosesNoRowThatPointsAtIt(t *testing.T) {
	const real = `LIKE '11111111-1111-4111-8111-1%'`
	const wholeKey = `ALTER TABLE people ADD PRIMARY KEY (ref); ALTER TABLE kids DISABLE TRIGGER USER; DELETE FROM kids; ALTER TABLE kids ENABLE TRIGGER USER; INSERT INTO kids (ref) SELECT ref FROM people;`
	for name, c := range map[string]struct {
		ddl  string
		rule string
		// from is the first version that carries the rows, 0 for none.
		from int
	}{
		"a key at one partition":               {`ALTER TABLE kids ADD CONSTRAINT "At one" FOREIGN KEY (ref) REFERENCES people_a (ref) ON UPDATE CASCADE ON DELETE CASCADE`, "people", 0},
		"a key at one partition that empties":  {`ALTER TABLE kids ADD CONSTRAINT "At one" FOREIGN KEY (ref) REFERENCES people_a (ref) ON UPDATE CASCADE ON DELETE SET NULL`, "people", 0},
		"a key at one partition that refuses":  {`ALTER TABLE kids ADD CONSTRAINT "At one" FOREIGN KEY (ref) REFERENCES people_a (ref) ON UPDATE CASCADE`, "people", 0},
		"a key at a column that is not masked": {`ALTER TABLE kids ADD CONSTRAINT "At one" FOREIGN KEY (person) REFERENCES people_a (id) ON DELETE CASCADE`, "people", 0},
		"a key at a partition below another one": {`CREATE TABLE "Deep" (LIKE people) PARTITION BY RANGE (id); ALTER TABLE people DETACH PARTITION people_b;
CREATE TABLE deep_1 PARTITION OF "Deep" FOR VALUES FROM (0) TO (100); INSERT INTO "Deep" SELECT * FROM people_b; DROP TABLE people_b;
ALTER TABLE people ATTACH PARTITION "Deep" FOR VALUES WITH (MODULUS 2, REMAINDER 1); ALTER TABLE deep_1 ADD UNIQUE (ref);
ALTER TABLE kids DISABLE TRIGGER USER; DELETE FROM kids; ALTER TABLE kids ENABLE TRIGGER USER; INSERT INTO kids (ref) SELECT ref FROM deep_1; ALTER TABLE kids ADD CONSTRAINT "At one" FOREIGN KEY (ref) REFERENCES deep_1 (ref) ON UPDATE CASCADE ON DELETE CASCADE`, "people", 0},
		"a partition decided by an expression": {`CREATE TABLE typed (ref uuid) PARTITION BY HASH ((ref::text));
CREATE TABLE typed_a PARTITION OF typed FOR VALUES WITH (MODULUS 2, REMAINDER 0); CREATE TABLE typed_b PARTITION OF typed FOR VALUES WITH (MODULUS 2, REMAINDER 1);
INSERT INTO typed SELECT ref FROM people; ALTER TABLE typed_a ADD UNIQUE (ref); ALTER TABLE kids DISABLE TRIGGER USER; DELETE FROM kids; ALTER TABLE kids ENABLE TRIGGER USER; INSERT INTO kids (ref) SELECT ref FROM typed_a;
ALTER TABLE kids ADD CONSTRAINT "At one" FOREIGN KEY (ref) REFERENCES typed_a (ref) ON UPDATE CASCADE ON DELETE CASCADE`, "typed", 0},
		"a masked value that another key carries there": {`CREATE TABLE owners (ref uuid PRIMARY KEY); INSERT INTO owners SELECT ref FROM people;
ALTER TABLE people ADD FOREIGN KEY (ref) REFERENCES owners (ref) ON UPDATE CASCADE;
ALTER TABLE kids ADD CONSTRAINT "At one" FOREIGN KEY (ref) REFERENCES people_a (ref) ON UPDATE CASCADE ON DELETE CASCADE`, "owners", 0},
		"a key at the whole table": {`ALTER TABLE people_a DROP CONSTRAINT people_a_pkey; ` + wholeKey +
			`ALTER TABLE kids ADD CONSTRAINT "At one" FOREIGN KEY (ref) REFERENCES people (ref) ON UPDATE CASCADE ON DELETE CASCADE`, "people", 15},
	} {
		t.Run(name, func(t *testing.T) {
			ddl, key, _ := strings.Cut(c.ddl, `ALTER TABLE kids ADD CONSTRAINT "At one"`)
			conn, done := openLiveDatabase(t, moving+ddl)
			defer done()
			const state = `SELECT concat_ws(' ', count(*), count(ref), count(person)) FROM kids`
			before := selectAll(t, conn, state)
			rules := []masking.Rule{{Table: c.rule, Column: "ref", Transform: "uuid_remap", Why: "decided"}}
			var version int
			require.NoError(t, conn.QueryRow(context.Background(), "SELECT current_setting('server_version_num')::int / 10000").Scan(&version))

			// The key is newer than the plan, so that the run itself has to see it.
			ctx := context.Background()
			tables, err := masking.ReadCatalog(ctx, conn)
			require.NoError(t, err)
			plan := masking.BuildPlan(tables, mustAssign(t, rules, tables), "test")
			require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
			_, err = conn.Exec(ctx, `ALTER TABLE kids ADD CONSTRAINT "At one"`+key)
			require.NoError(t, err)
			exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t)})
			require.NoError(t, err)
			res, err := exec.Apply(ctx, conn, plan)
			require.Equal(t, before, selectAll(t, conn, state), "a row that points at a masked one was deleted or emptied")
			require.Empty(t, selectAll(t, conn, `SELECT was FROM a_copied`), "a real row was copied while masking ran")
			if c.from != 0 && version >= c.from {
				require.NoError(t, err)
				require.Empty(t, selectAll(t, conn, `SELECT ref::text FROM kids WHERE ref::text `+real+` UNION ALL SELECT ref::text FROM people WHERE ref::text `+real))
				return
			}
			require.ErrorContains(t, err, "At one")
			require.ErrorContains(t, err, "nothing was written")
			require.True(t, res.Refused)
			require.Equal(t, []string{"40"}, selectAll(t, conn, `SELECT count(*)::text FROM people WHERE ref::text `+real))
		})
	}
}

// The plan says it before anybody starts a run.
func TestPlan_AColumnThatMovesRowsAwayFromAKeyIsSaidAtPlanTime(t *testing.T) {
	conn, done := openLiveDatabase(t, moving+`
ALTER TABLE kids ADD CONSTRAINT "At one" FOREIGN KEY (ref) REFERENCES people_a (ref) ON UPDATE CASCADE ON DELETE CASCADE`)
	defer done()
	tables, err := masking.ReadCatalog(context.Background(), conn)
	require.NoError(t, err)
	said := map[string]string{}
	for _, a := range mustAssign(t, []masking.Rule{
		{Table: "people", Column: "ref", Transform: "uuid_remap", Why: "decided"},
		{Table: "people", Column: "email", Transform: "email", Why: "decided"},
	}, tables) {
		said[a.Table.Name+"."+a.Column.Name] = a.Problem
	}
	require.Contains(t, said["people.ref"], "At one")
	require.Contains(t, said["people.ref"], "partition")
	require.Empty(t, said["people.email"])
}

// A masked column that does not decide the partition moves no row, so what the tables
// behind a key do on a DELETE stands in nobody's way, also when they belong to a role
// that masking cannot act as.
func TestApply_AColumnThatMovesNoRowIsMaskedWhateverAChildDoesOnADelete(t *testing.T) {
	for name, key := range map[string]string{"at the whole table": "people (id)", "at one partition": "people_1 (id)"} {
		t.Run(name, func(t *testing.T) {
			conn, done := openLiveDatabase(t, copiedRows+`
CREATE TABLE people (id int, email text) PARTITION BY RANGE (id);
CREATE TABLE people_1 PARTITION OF people FOR VALUES FROM (0) TO (100); CREATE TABLE people_2 PARTITION OF people FOR VALUES FROM (100) TO (200);
ALTER TABLE people ADD PRIMARY KEY (id);
INSERT INTO people SELECT i, 'ann' || i || '@realcorp.com' FROM generate_series(1, 5) i;
CREATE TABLE kids (id int PRIMARY KEY, person int REFERENCES `+key+` ON DELETE CASCADE); INSERT INTO kids SELECT id, id FROM people;
CREATE TRIGGER t AFTER DELETE ON kids FOR EACH ROW EXECUTE FUNCTION keep();
DROP ROLE IF EXISTS af_masker_other; CREATE ROLE af_masker_other NOLOGIN;
GRANT USAGE ON SCHEMA public TO af_masker_other; GRANT SELECT ON kids TO af_masker_other;
ALTER TABLE people OWNER TO af_masker_other; ALTER TABLE people_1 OWNER TO af_masker_other; ALTER TABLE people_2 OWNER TO af_masker_other; ALTER TABLE a_copied OWNER TO af_masker_other;`)
			defer done()
			ctx := context.Background()
			defer func() {
				_, _ = conn.Exec(ctx, "RESET ROLE")
				_, _ = conn.Exec(ctx, "DROP OWNED BY af_masker_other")
				_, _ = conn.Exec(ctx, "DROP ROLE IF EXISTS af_masker_other")
			}()
			_, err := conn.Exec(ctx, "SET ROLE af_masker_other")
			require.NoError(t, err)
			_, err = applyRules(t, conn, []masking.Rule{{Table: "people", Column: "email", Transform: "email", Why: "decided"}})
			require.NoError(t, err)
			require.Empty(t, selectAll(t, conn, `SELECT email FROM people WHERE email LIKE '%realcorp%'`))
			require.Equal(t, []string{"5"}, selectAll(t, conn, `SELECT count(*)::text FROM kids`))
		})
	}
}

// A run that is killed in the middle of a chunk leaves every trigger as it was, on
// the table, on its partitions and on the tables its keys reach.
func TestApply_AKilledRunLeavesNoTriggerSwitchedOff(t *testing.T) {
	conn, done := openLiveDatabase(t, copiedRows+`
CREATE FUNCTION stall(ref uuid) RETURNS int LANGUAGE plpgsql IMMUTABLE AS $$ BEGIN
  IF ref::text NOT LIKE '11111111-%' THEN PERFORM pg_sleep(60); END IF; RETURN 0; END $$;
CREATE TABLE people (id int, ref uuid, slow int GENERATED ALWAYS AS (stall(ref)) STORED, UNIQUE (id, ref)) PARTITION BY RANGE (id);
CREATE TABLE "People 1" PARTITION OF people FOR VALUES FROM (0) TO (100);
INSERT INTO people (id, ref) SELECT i, ('11111111-1111-4111-8111-' || (100000000000 + i))::uuid FROM generate_series(1, 5) i;
CREATE TABLE kids (id int, ref uuid, FOREIGN KEY (id, ref) REFERENCES people (id, ref) ON UPDATE CASCADE); INSERT INTO kids SELECT id, ref FROM people;
CREATE TRIGGER a AFTER UPDATE ON people FOR EACH ROW EXECUTE FUNCTION keep();
CREATE TRIGGER b AFTER UPDATE ON "People 1" FOR EACH ROW EXECUTE FUNCTION keep(); ALTER TABLE "People 1" ENABLE ALWAYS TRIGGER b;
CREATE TRIGGER c AFTER UPDATE ON kids FOR EACH ROW EXECUTE FUNCTION keep();`)
	defer done()
	ctx := context.Background()
	const states = `SELECT concat_ws(' ', tgrelid::regclass, tgname, tgenabled) FROM pg_trigger WHERE NOT tgisinternal ORDER BY 1`
	before := selectAll(t, conn, states)
	require.Subset(t, before, []string{`people a O`, `"People 1" b A`, `kids c O`})
	victim := connectAgain(t, conn, "")
	ended := make(chan error, 1)
	go func() {
		tables, err := masking.ReadCatalog(ctx, victim)
		if err == nil {
			var rs *masking.RuleSet
			rs, err = masking.NewRuleSet([]masking.Rule{{Table: "people", Column: "ref", Transform: "uuid_remap", Why: "decided"}})
			if err == nil {
				var exec *masking.Executor
				if exec, err = masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t)}); err == nil {
					_, err = exec.Apply(ctx, victim, masking.BuildPlan(tables, rs.Assign(tables), "test"))
				}
			}
		}
		ended <- err
	}()
	require.Eventually(t, func() bool {
		return len(selectAll(t, conn, `SELECT pid::text FROM pg_stat_activity WHERE datname = current_database() AND wait_event = 'PgSleep'`)) == 1
	}, 30*time.Second, 50*time.Millisecond, "the run never reached the row it stalls on")
	require.Len(t, selectAll(t, conn, `SELECT pg_terminate_backend(pid)::text FROM pg_stat_activity WHERE datname = current_database() AND wait_event = 'PgSleep'`), 1)
	require.Error(t, <-ended)
	require.Equal(t, before, selectAll(t, conn, states))
	require.Equal(t, []string{"5"}, selectAll(t, conn, `SELECT count(*)::text FROM people WHERE ref::text LIKE '11111111-%'`), "the chunk in flight was rolled back")
	require.Empty(t, selectAll(t, conn, `SELECT was FROM a_copied`))
}
