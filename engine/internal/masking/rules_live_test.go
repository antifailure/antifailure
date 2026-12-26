package masking_test

// A RULE ON UPDATE IS A GUARD THE REWRITE HAS TO GET PAST, LIKE A TRIGGER.
//
// It is the older way to write the same two things a trigger is used for, and
// it fails worse than a trigger does. A rule that acts INSTEAD of the UPDATE is
// how a table is made append only, and with it the rewrite changes nothing and
// reports no error. A rule that acts as well is how an audit table is kept, and
// it copies each row as production had it into a table that may already have
// been masked.

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

// maskEverything plans the database with the default rules and applies the plan.
func maskEverything(t *testing.T, conn *pgx.Conn) error {
	t.Helper()
	ctx := context.Background()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rules.Assign(tables), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	return err
}

// ruleState is how a rule is enabled, as pg_rewrite records it.
func ruleState(t *testing.T, conn *pgx.Conn, name string) string {
	t.Helper()
	var state string
	require.NoError(t, conn.QueryRow(context.Background(),
		`SELECT ev_enabled::text FROM pg_rewrite WHERE rulename = $1`, name).Scan(&state))
	return state
}

func TestApply_ARuleThatActsInsteadOfAnUpdateDoesNotLeaveTheTableUnmasked(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE ledger (id integer PRIMARY KEY, full_name text NOT NULL, street_address text);
INSERT INTO ledger SELECT g, 'Real Name ' || g, g || ' Real Street' FROM generate_series(1, 20) g;
CREATE RULE ledger_is_append_only AS ON UPDATE TO ledger DO INSTEAD NOTHING;
`)
	defer done()

	require.NoError(t, maskEverything(t, conn))

	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM ledger WHERE full_name LIKE 'Real Name%'`),
		"the rule swallowed the rewrite and the table still holds every name production had")
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM ledger WHERE street_address LIKE '%Real Street'`))
	require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM ledger`))

	// The table is append only again once the run is over.
	require.Equal(t, "O", ruleState(t, conn, "ledger_is_append_only"))
	_, err := conn.Exec(context.Background(), `UPDATE ledger SET full_name = 'written after the run'`)
	require.NoError(t, err)
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM ledger WHERE full_name = 'written after the run'`),
		"the rule was not put back, so the table the application guards is no longer guarded")
}

func TestApply_ARuleThatCopiesTheOldRowDoesNotRunDuringMasking(t *testing.T) {
	// audit_log sorts before customers, so it is rewritten first, while it is
	// still empty. Whatever the rule wrote into it afterwards stayed as written.
	conn, done := openLiveDatabase(t, `
CREATE TABLE customers (id integer PRIMARY KEY, email text NOT NULL, full_name text);
CREATE TABLE audit_log (id bigserial PRIMARY KEY, email text, full_name text);
INSERT INTO customers SELECT g, 'person' || g || '.real@example.test', 'Real Name ' || g FROM generate_series(1, 20) g;
CREATE RULE customers_audit AS ON UPDATE TO customers DO ALSO
  INSERT INTO audit_log (email, full_name) VALUES (OLD.email, OLD.full_name);
`)
	defer done()

	require.NoError(t, maskEverything(t, conn))

	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM customers WHERE email LIKE '%.real@example.test'`),
		"the table itself is not masked, so nothing below is measured")
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM audit_log`),
		"the rule ran during the rewrite and copied what production had into the audit table")

	// And it audits again once the run is over.
	require.Equal(t, "O", ruleState(t, conn, "customers_audit"))
	_, err := conn.Exec(context.Background(), `UPDATE customers SET full_name = 'changed' WHERE id = 1`)
	require.NoError(t, err)
	require.EqualValues(t, 1, queryOne(t, conn, `SELECT count(*) FROM audit_log`),
		"the rule was not put back")
}

// A rule comes back in the state it was in. One enabled ALWAYS fires for a
// replica as well, and one the application had switched off stays off.
func TestApply_ARuleIsPutBackAsItWas(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE ledger (id integer PRIMARY KEY, full_name text NOT NULL);
INSERT INTO ledger SELECT g, 'Real Name ' || g FROM generate_series(1, 5) g;
CREATE RULE always_guarded AS ON UPDATE TO ledger WHERE NEW.id < 0 DO INSTEAD NOTHING;
CREATE RULE switched_off AS ON UPDATE TO ledger DO INSTEAD NOTHING;
ALTER TABLE ledger ENABLE ALWAYS RULE always_guarded;
ALTER TABLE ledger DISABLE RULE switched_off;
`)
	defer done()

	require.NoError(t, maskEverything(t, conn))

	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM ledger WHERE full_name LIKE 'Real Name%'`))
	require.Equal(t, "A", ruleState(t, conn, "always_guarded"))
	require.Equal(t, "D", ruleState(t, conn, "switched_off"))
}

// A role that does not own the table cannot switch its rules off. Where it may
// not take the replica role either, the run is refused by the name of the rule
// and not left to rewrite nothing.
func TestApply_ARuleThisRoleCannotDisableIsNamedInTheRefusal(t *testing.T) {
	conn, _ := openLiveDatabase(t, `
CREATE TABLE ledger (id integer PRIMARY KEY, full_name text NOT NULL);
INSERT INTO ledger SELECT g, 'Real Name ' || g FROM generate_series(1, 5) g;
CREATE RULE ledger_is_append_only AS ON UPDATE TO ledger DO INSTEAD NOTHING;
`)
	ctx := context.Background()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rules.Assign(tables), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))

	back := asRoleWithoutOwnership(t, conn, "ledger")
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	back()

	require.Error(t, err)
	require.Contains(t, err.Error(), "public.ledger has rules that act on UPDATE (ledger_is_append_only)")
	require.Contains(t, err.Error(), "may neither disable them")
	require.Equal(t, "O", ruleState(t, conn, "ledger_is_append_only"))
}

// A table masked with its keys in one transaction has its own place where the
// triggers are suspended, before the first write of the group, so it has its
// own place to leave a rule running.
func TestDeferredKeys_ARuleDoesNotRunWhileAGroupIsRewritten(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE owners (id uuid PRIMARY KEY);
CREATE TABLE pets (n integer PRIMARY KEY, owner_id uuid NOT NULL REFERENCES owners(id));
CREATE TABLE owner_history (was uuid);
INSERT INTO owners SELECT md5('owner-' || g)::uuid FROM generate_series(1, 20) g;
INSERT INTO pets SELECT g, md5('owner-' || g)::uuid FROM generate_series(1, 20) g;
CREATE RULE owners_history AS ON UPDATE TO owners DO ALSO INSERT INTO owner_history VALUES (OLD.id);`)
	defer done()
	ctx := context.Background()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	rules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "owners", Column: "id", Transform: "uuid_remap", Link: "owner", Why: "decided"},
		{Table: "pets", Column: "n", Transform: "preserve", Why: "decided"},
		{Table: "pets", Column: "owner_id", Transform: "uuid_remap", Link: "owner", Why: "decided"},
		{Table: "owner_history", Column: "was", Transform: "uuid_remap", Link: "owner", Why: "decided"},
	})
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rules.WithDeferredKeys().Assign(tables), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))

	exec, err := masking.NewExecutor(masking.ExecutorOptions{
		Key: testKey(t), Clock: clock.New(), AllowDeferredKeys: true,
	})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)

	require.Zero(t, queryOne(t, conn,
		`SELECT count(*) FROM owners o JOIN pets p ON p.owner_id = o.id WHERE o.id = md5('owner-' || p.n)::uuid`),
		"a key still holds the value production had")
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM owner_history`),
		"the rule ran during the rewrite and kept every key production had")
	require.Equal(t, "O", ruleState(t, conn, "owners_history"))
}

// A table whose rules this role cannot switch off is said at plan time, the
// way one with such triggers is, so the refresh does not stop on it partway.
func TestPlan_ATableWhoseRulesCannotBeSwitchedOffIsSaidAtPlanTime(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE ROLE af_rule_owner NOLOGIN;
CREATE ROLE af_rule_masker NOLOGIN;
CREATE TABLE ledger (id integer PRIMARY KEY, full_name text NOT NULL);
CREATE TABLE ledger_history (full_name text);
CREATE RULE ledger_history AS ON UPDATE TO ledger DO ALSO INSERT INTO ledger_history VALUES (OLD.full_name);
ALTER TABLE ledger OWNER TO af_rule_owner;
GRANT USAGE ON SCHEMA public TO af_rule_masker;
GRANT SELECT, UPDATE ON ledger TO af_rule_masker;`)
	defer done()
	ctx := context.Background()
	defer func() {
		_, _ = conn.Exec(ctx, "RESET ROLE")
		_, _ = conn.Exec(ctx, "DROP OWNED BY af_rule_owner, af_rule_masker")
		_, _ = conn.Exec(ctx, "DROP ROLE IF EXISTS af_rule_owner, af_rule_masker")
	}()

	_, err := conn.Exec(ctx, "SET ROLE af_rule_masker")
	require.NoError(t, err)
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	var ledger masking.Table
	for _, tb := range tables {
		if tb.Name == "ledger" {
			ledger = tb
		}
	}
	require.Equal(t, []string{"ledger_history"}, ledger.UpdateRules)
	require.Empty(t, ledger.UpdateTriggers)
	require.False(t, ledger.TriggersControllable)

	byCol := assignmentsFor(t, tables, []masking.Rule{{Table: "ledger", Column: "full_name", Transform: "name", Why: "decided"}})
	p := byCol["ledger.full_name"].Problem
	require.Contains(t, p, "public.ledger has rules that act on UPDATE (ledger_history)")
	require.Contains(t, p, "af_rule_owner")
	require.Contains(t, p, "preserve")
}
