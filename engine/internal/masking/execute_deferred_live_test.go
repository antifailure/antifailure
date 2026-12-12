package masking_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// Live tests for keys masked together in one transaction (execute_deferred.go).
// Every database is a scratch one from openLiveDatabase and is dropped afterwards.
// The data is synthetic: the real-looking uuids are fixtures, not anybody's.

// deferredDDL builds a parent with two rows and a child with two rows and a NULL,
// joined by kids_parent_fk, which carries the given clause.
func deferredDDL(fkClause string) string {
	return `
CREATE TABLE parents (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL);
CREATE TABLE kids (id integer PRIMARY KEY, parent_ref uuid,
  CONSTRAINT kids_parent_fk FOREIGN KEY (parent_ref) REFERENCES parents(ref) ` + fkClause + `);
INSERT INTO parents VALUES (1, '` + realA + `'), (2, '` + realB + `');
INSERT INTO kids VALUES (1, '` + realA + `'), (2, '` + realB + `'), (3, NULL);`
}

// deferredRules rewrites both sides of the key with the same transform and Link.
var deferredRules = []masking.Rule{
	{Table: "parents", Column: "ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
	{Table: "kids", Column: "parent_ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
}

// deferredApply plans rules against conn and runs them with opts, the way the
// other live tests do: the catalog the plan is made from does not know about the
// keys, so the executor's own refusals are what is under test.
func deferredApply(t *testing.T, conn *pgx.Conn, rules []masking.Rule, opts masking.ExecutorOptions) (masking.Result, error) {
	t.Helper()
	ctx := context.Background()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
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
	opts.Key = testKey(t)
	exec, err := masking.NewExecutor(opts)
	require.NoError(t, err)
	return exec.Apply(ctx, conn, plan)
}

// deferredConstraint reads kids_parent_fk as Postgres describes it now.
func deferredConstraint(t *testing.T, conn *pgx.Conn) (def string, deferrable, deferred bool) {
	t.Helper()
	err := conn.QueryRow(context.Background(),
		`SELECT pg_get_constraintdef(oid), condeferrable, condeferred FROM pg_constraint WHERE conname = 'kids_parent_fk'`).
		Scan(&def, &deferrable, &deferred)
	require.NoError(t, err)
	return def, deferrable, deferred
}

// checkpointsThatWouldResume answers every table with a checkpoint that could not
// be resumed from. A group table that took the resume path would fail on it, so a
// clean run shows the group never asked for one; it also records every save.
type checkpointsThatWouldResume struct{ saves []string }

func (c *checkpointsThatWouldResume) Save(_ context.Context, table, _ string) error {
	c.saves = append(c.saves, table)
	return nil
}

func (c *checkpointsThatWouldResume) Load(context.Context, string) (string, bool, error) {
	return "keys:[\"not a key\"]", true, nil
}

func (c *checkpointsThatWouldResume) Clear(context.Context) error { return nil }

// Condition 1 and the refusal it keeps: with the option off, the plan is refused
// with the text it always had, and nothing is written.
func TestDeferredKeysRefusedWithoutTheOption(t *testing.T) {
	conn, done := openLiveDatabase(t, deferredDDL(""))
	defer done()

	_, err := deferredApply(t, conn, deferredRules, masking.ExecutorOptions{})
	require.Error(t, err)
	require.Contains(t, err.Error(), "masking: public.parents is rewritten and the foreign key kids_parent_fk on public.kids (parent_ref) references it with no ON UPDATE CASCADE, "+
		"so the database would refuse the update")
	require.NotContains(t, err.Error(), realA)
	require.Equal(t, []string{realA, realB}, selectAll(t, conn, `SELECT ref::text FROM parents ORDER BY id`), "nothing was written")
}

// Conditions 6 and 8, the happy path: the parent and the child are rewritten in
// one transaction, every child still joins a parent, the key is still enforced,
// its definition is byte for byte what it was, and no checkpoint was written or
// asked for.
func TestDeferredKeysHappyPath(t *testing.T) {
	conn, done := openLiveDatabase(t, deferredDDL(""))
	defer done()
	ctx := context.Background()
	defBefore, _, _ := deferredConstraint(t, conn)

	cp := &checkpointsThatWouldResume{}
	res, err := deferredApply(t, conn, deferredRules, masking.ExecutorOptions{AllowDeferredKeys: true, Checkpoints: cp})
	require.NoError(t, err)
	require.Equal(t, 2, res.Tables)
	require.EqualValues(t, 5, res.Rows, "two parents and three children, the NULL one included")
	require.Empty(t, cp.saves, "a group takes no checkpoint")

	parents := selectAll(t, conn, `SELECT ref::text FROM parents`)
	require.Len(t, parents, 2)
	require.NotContains(t, parents, realA)
	require.NotContains(t, parents, realB)
	require.Equal(t, []string{"2"}, selectAll(t, conn, `SELECT count(*)::text FROM kids k JOIN parents p ON p.ref = k.parent_ref`),
		"every child that has a parent still joins one")
	require.Equal(t, []string{"1"}, selectAll(t, conn, `SELECT count(*)::text FROM kids WHERE parent_ref IS NULL`),
		"the NULL child stays NULL")

	defAfter, deferrable, deferred := deferredConstraint(t, conn)
	require.Equal(t, defBefore, defAfter, "the definition is byte for byte what it was")
	require.False(t, deferrable, "the key is NOT DEFERRABLE again")
	require.False(t, deferred)

	_, err = conn.Exec(ctx, `INSERT INTO kids VALUES (9, '33333333-3333-4333-8333-333333333333')`)
	require.Error(t, err, "an orphan child is still rejected after the rewrite")
	require.Contains(t, err.Error(), "kids_parent_fk")
}

// Condition 6: a key that was DEFERRABLE comes back exactly as it was, whether it
// was INITIALLY IMMEDIATE or INITIALLY DEFERRED.
func TestDeferredKeysKeepTheirDefinitionExactly(t *testing.T) {
	cases := []struct {
		name     string
		clause   string
		wantDef  bool
		wantInit bool
	}{
		{name: "deferrable, initially immediate", clause: "DEFERRABLE INITIALLY IMMEDIATE", wantDef: true, wantInit: false},
		{name: "deferrable, initially deferred", clause: "DEFERRABLE INITIALLY DEFERRED", wantDef: true, wantInit: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			conn, done := openLiveDatabase(t, deferredDDL(c.clause))
			defer done()
			defBefore, _, _ := deferredConstraint(t, conn)

			_, err := deferredApply(t, conn, deferredRules, masking.ExecutorOptions{AllowDeferredKeys: true})
			require.NoError(t, err)

			defAfter, deferrable, deferred := deferredConstraint(t, conn)
			require.Equal(t, defBefore, defAfter)
			require.Equal(t, c.wantDef, deferrable)
			require.Equal(t, c.wantInit, deferred)
		})
	}
}

// Conditions 2 to 5: what cannot be deferred keeps the refusal, with the same text,
// and nothing is written.
func TestDeferredKeysRefuseWhatCannotBeDeferred(t *testing.T) {
	composite := `
CREATE TABLE parents (id integer PRIMARY KEY, a uuid NOT NULL, b integer NOT NULL, UNIQUE (a, b));
CREATE TABLE kids (id integer PRIMARY KEY, a uuid, b integer,
  CONSTRAINT kids_parent_fk FOREIGN KEY (a, b) REFERENCES parents(a, b));
INSERT INTO parents VALUES (1, '` + realA + `', 7), (2, '` + realB + `', 8);
INSERT INTO kids VALUES (1, '` + realA + `', 7), (2, '` + realB + `', 8);`
	compositeRules := []masking.Rule{
		{Table: "parents", Column: "a", Transform: "uuid_remap", Link: "customer", Why: "decided"},
		{Table: "kids", Column: "a", Transform: "uuid_remap", Link: "customer", Why: "decided"},
	}
	cases := []struct {
		name  string
		ddl   string
		rules []masking.Rule
		probe string
	}{
		{name: "ON UPDATE RESTRICT", ddl: deferredDDL("ON UPDATE RESTRICT"), rules: deferredRules,
			probe: `SELECT ref::text FROM parents ORDER BY id`},
		{name: "ON UPDATE SET NULL", ddl: deferredDDL("ON UPDATE SET NULL"), rules: deferredRules,
			probe: `SELECT ref::text FROM parents ORDER BY id`},
		{name: "a different transform", ddl: deferredDDL(""), probe: `SELECT ref::text FROM parents ORDER BY id`,
			rules: []masking.Rule{
				{Table: "parents", Column: "ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
				{Table: "kids", Column: "parent_ref", Transform: "nullify", Link: "customer", Why: "decided"},
			}},
		{name: "a composite key", ddl: composite, rules: compositeRules,
			probe: `SELECT a::text FROM parents ORDER BY id`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			conn, done := openLiveDatabase(t, c.ddl)
			defer done()

			_, err := deferredApply(t, conn, c.rules, masking.ExecutorOptions{AllowDeferredKeys: true})
			require.Error(t, err)
			require.Contains(t, err.Error(), "ON UPDATE CASCADE", "the old refusal, unchanged")
			require.NotContains(t, err.Error(), realA)
			require.Equal(t, []string{realA, realB}, selectAll(t, conn, c.probe), "nothing was written")
		})
	}
}

// Condition 4: the same transform with a different Link maps the two sides to
// different values, so the parent and child are not deferred. The refusal stays.
func TestDeferredKeysRefuseADifferentLink(t *testing.T) {
	conn, done := openLiveDatabase(t, deferredDDL(""))
	defer done()
	rules := []masking.Rule{
		{Table: "parents", Column: "ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
		{Table: "kids", Column: "parent_ref", Transform: "uuid_remap", Link: "other", Why: "decided"},
	}

	_, err := deferredApply(t, conn, rules, masking.ExecutorOptions{AllowDeferredKeys: true})
	require.Error(t, err)
	require.Contains(t, err.Error(), "ON UPDATE CASCADE", "refused as before, not run and checked by the database")
	require.Equal(t, []string{realA, realB}, selectAll(t, conn, `SELECT ref::text FROM parents ORDER BY id`), "nothing was written")
}

// Condition 6, the failure case: a write that fails inside the group rolls back the
// deferral with the data. A CHECK that every masked value breaks stands in for the
// failure. The constraint must be exactly as it was afterwards.
func TestDeferredKeysRollBackTheDefinitionWithTheData(t *testing.T) {
	conn, done := openLiveDatabase(t, deferredDDL("")+`
ALTER TABLE kids ADD CONSTRAINT kids_masked_never_matches CHECK (parent_ref::text LIKE 'never%') NOT VALID;`)
	defer done()
	defBefore, deferrableBefore, _ := deferredConstraint(t, conn)

	// The rule declares satisfies_checks, which tells the plan not to test the CHECK
	// itself. The masked values do break it, so the database refuses the write.
	rules := []masking.Rule{
		{Table: "parents", Column: "ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
		{Table: "kids", Column: "parent_ref", Transform: "uuid_remap", Link: "customer", Why: "decided", SatisfiesChecks: true},
	}
	_, err := deferredApply(t, conn, rules, masking.ExecutorOptions{AllowDeferredKeys: true})
	require.Error(t, err)
	require.NotContains(t, err.Error(), realA)

	defAfter, deferrable, deferred := deferredConstraint(t, conn)
	require.Equal(t, defBefore, defAfter, "the deferral was rolled back with the data")
	require.Equal(t, deferrableBefore, deferrable)
	require.False(t, deferred)
	require.Equal(t, []string{realA, realB}, selectAll(t, conn, `SELECT ref::text FROM parents ORDER BY id`), "nothing was written")
	require.Equal(t, []string{realA, realB}, selectAll(t, conn, `SELECT parent_ref::text FROM kids WHERE parent_ref IS NOT NULL ORDER BY id`))
}

// Condition 6, one transaction: while the group is open on its connection, another
// connection cannot see a half rewritten state. The group's locks hold a plain read
// off until commit, so the read either waits out the timeout or returns the old
// values, and the definition it reads from the catalog is the old one. The progress
// callback runs inside the transaction, after the first table of the group.
func TestDeferredKeysAreOneTransaction(t *testing.T) {
	conn, done := openLiveDatabase(t, deferredDDL(""))
	defer done()
	ctx := context.Background()
	other, err := pgx.ConnectConfig(ctx, conn.Config().Copy())
	require.NoError(t, err)
	defer func() { _ = other.Close(ctx) }()
	_, err = other.Exec(ctx, "SET lock_timeout = '2s'")
	require.NoError(t, err)

	observed := false
	var readErr error
	var seenParents []string
	var seenDeferrable bool
	progress := func(p masking.Progress) {
		if !p.Finished || observed {
			return
		}
		observed = true
		rows, err := other.Query(ctx, `SELECT ref::text FROM parents ORDER BY id`)
		if err != nil {
			readErr = err
		} else {
			for rows.Next() {
				var v string
				require.NoError(t, rows.Scan(&v))
				seenParents = append(seenParents, v)
			}
			require.NoError(t, rows.Err())
			rows.Close()
		}
		_, seenDeferrable, _ = deferredConstraint(t, other)
	}

	_, err = deferredApply(t, conn, deferredRules, masking.ExecutorOptions{AllowDeferredKeys: true, Progress: progress})
	require.NoError(t, err)
	require.True(t, observed, "the callback ran inside the transaction")
	if readErr != nil {
		var pgErr *pgconn.PgError
		require.ErrorAs(t, readErr, &pgErr)
		require.Equal(t, "55P03", pgErr.Code, "blocked by the group's lock until commit")
	} else {
		require.Equal(t, []string{realA, realB}, seenParents, "or it reads the old parents")
	}
	require.False(t, seenDeferrable, "the catalog shows the old definition")
	require.NotEqual(t, []string{realA, realB}, selectAll(t, conn, `SELECT ref::text FROM parents ORDER BY id`), "after commit the new values are there")
}

// Condition 7: a group table is never run under the replica role. The role below
// owns the child, may set session_replication_role and may not disable the trigger
// on the parent. The replica role would let it through; the group must be refused.
func TestDeferredKeysNeverUseTheReplicaRole(t *testing.T) {
	conn, done := openLiveDatabase(t, deferredDDL("")+`
CREATE FUNCTION parents_are_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'parents is append only'; END $$;
CREATE TRIGGER parents_guard BEFORE UPDATE ON parents FOR EACH ROW EXECUTE FUNCTION parents_are_append_only();
CREATE ROLE af_masker_group NOLOGIN;
GRANT USAGE ON SCHEMA public TO af_masker_group;
GRANT SELECT, UPDATE ON parents TO af_masker_group;
GRANT SET ON PARAMETER session_replication_role TO af_masker_group;
ALTER TABLE kids OWNER TO af_masker_group;`)
	defer done()
	ctx := context.Background()
	defer func() {
		_, _ = conn.Exec(ctx, "RESET ROLE")
		_, _ = conn.Exec(ctx, "REVOKE SET ON PARAMETER session_replication_role FROM af_masker_group")
		_, _ = conn.Exec(ctx, "DROP OWNED BY af_masker_group")
		_, _ = conn.Exec(ctx, "DROP ROLE IF EXISTS af_masker_group")
	}()

	_, err := conn.Exec(ctx, "SET ROLE af_masker_group")
	require.NoError(t, err)
	_, err = deferredApply(t, conn, deferredRules, masking.ExecutorOptions{AllowDeferredKeys: true})
	require.Error(t, err)
	require.Contains(t, err.Error(), "never run under session_replication_role = replica")
	require.NotContains(t, err.Error(), realA)
	_, err = conn.Exec(ctx, "RESET ROLE")
	require.NoError(t, err)
	require.Equal(t, []string{realA, realB}, selectAll(t, conn, `SELECT ref::text FROM parents ORDER BY id`), "nothing was written")
}

// Condition 7, observed from inside the database: a trigger set to fire only under
// the replica role logs the role it saw. A group run must log nothing, because it
// never runs under that role.
func TestDeferredKeysRunInTheOriginRole(t *testing.T) {
	conn, done := openLiveDatabase(t, deferredDDL("")+`
CREATE TABLE kids_role_log (seen text);
CREATE FUNCTION kids_log_role() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN INSERT INTO kids_role_log VALUES (current_setting('session_replication_role')); RETURN NEW; END $$;
CREATE TRIGGER kids_role_probe BEFORE UPDATE ON kids FOR EACH ROW EXECUTE FUNCTION kids_log_role();
ALTER TABLE kids ENABLE REPLICA TRIGGER kids_role_probe;`)
	defer done()

	_, err := deferredApply(t, conn, deferredRules, masking.ExecutorOptions{AllowDeferredKeys: true})
	require.NoError(t, err)
	require.Equal(t, []string{"0"}, selectAll(t, conn, `SELECT count(*)::text FROM kids_role_log`),
		"the replica-only trigger never fired, so no row was written under the replica role")
	require.Equal(t, []string{"2"}, selectAll(t, conn, `SELECT count(*)::text FROM kids k JOIN parents p ON p.ref = k.parent_ref`))
}

// Condition 5: a key whose child column is the referenced column of another key is
// refused rather than chained, and a key whose child table takes a rewritten child
// side key outside the group is refused rather than grouped with it. Each refusal
// has the old text and writes nothing.
func TestDeferredKeysRefuseAChainOrAStrayKey(t *testing.T) {
	chain := `
CREATE TABLE parents (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL);
CREATE TABLE kids (id integer PRIMARY KEY, parent_ref uuid UNIQUE,
  CONSTRAINT kids_parent_fk FOREIGN KEY (parent_ref) REFERENCES parents(ref));
CREATE TABLE grandkids (id integer PRIMARY KEY, kid_ref uuid,
  CONSTRAINT grandkids_kid_fk FOREIGN KEY (kid_ref) REFERENCES kids(parent_ref));
INSERT INTO parents VALUES (1, '` + realA + `');
INSERT INTO kids VALUES (1, '` + realA + `');
INSERT INTO grandkids VALUES (1, '` + realA + `');`
	chainRules := []masking.Rule{
		{Table: "parents", Column: "ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
		{Table: "kids", Column: "parent_ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
		{Table: "grandkids", Column: "kid_ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
	}
	stray := `
CREATE TABLE parents (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL);
CREATE TABLE others (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL);
CREATE TABLE kids (id integer PRIMARY KEY, parent_ref uuid, other_ref uuid,
  CONSTRAINT kids_parent_fk FOREIGN KEY (parent_ref) REFERENCES parents(ref),
  CONSTRAINT kids_other_fk FOREIGN KEY (other_ref) REFERENCES others(ref));
INSERT INTO parents VALUES (1, '` + realA + `'), (2, '` + realB + `');
INSERT INTO others VALUES (1, '` + realA + `');
INSERT INTO kids VALUES (1, '` + realA + `', '` + realA + `');`
	strayRules := []masking.Rule{
		{Table: "parents", Column: "ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
		{Table: "kids", Column: "parent_ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
		{Table: "kids", Column: "other_ref", Transform: "uuid_remap", Link: "other", Why: "decided"},
	}
	cases := []struct {
		name  string
		ddl   string
		rules []masking.Rule
	}{
		{name: "a chain of three", ddl: chain, rules: chainRules},
		{name: "a stray rewritten key on the child", ddl: stray, rules: strayRules},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			conn, done := openLiveDatabase(t, c.ddl)
			defer done()

			_, err := deferredApply(t, conn, c.rules, masking.ExecutorOptions{AllowDeferredKeys: true})
			require.Error(t, err)
			require.Contains(t, err.Error(), "ON UPDATE CASCADE", "refused as before")
			require.NotContains(t, err.Error(), realA)
			require.Equal(t, []string{realA}, selectAll(t, conn, `SELECT ref::text FROM parents WHERE id = 1`), "nothing was written")
		})
	}
}
