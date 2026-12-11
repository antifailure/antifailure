package masking_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

const checksSchema = `
CREATE DOMAIN short_code AS text CHECK (length(VALUE) < 9);
CREATE TABLE app_orders (
  id       integer PRIMARY KEY,
  status   text NOT NULL CONSTRAINT app_orders_status_check CHECK (status IN ('open','paid','void')),
  email    text NOT NULL CONSTRAINT app_orders_email_shape CHECK (email LIKE '%@%'),
  note     text,
  code     short_code,
  CONSTRAINT app_orders_pair CHECK (note IS NULL OR status <> 'void')
);
INSERT INTO app_orders (id, status, email, note, code)
SELECT i,
       CASE (i % 3) WHEN 0 THEN 'open' WHEN 1 THEN 'paid' ELSE 'void' END,
       'person' || i || '@realcorp.com',
       CASE WHEN (i % 3) = 2 THEN NULL ELSE 'note' || i END,
       'CODE' || i
FROM generate_series(1, 30) i;
`

func TestReadCatalog_ReadsCheckConstraints(t *testing.T) {
	conn, done := openLiveDatabase(t, checksSchema)
	defer done()
	ctx := context.Background()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	var orders *masking.Table
	for i := range tables {
		if tables[i].Name == "app_orders" && tables[i].Schema == "public" {
			orders = &tables[i]
			break
		}
	}
	require.NotNil(t, orders, "app_orders table not found in catalog")

	require.Len(t, orders.Checks, 3, "expected 3 table-level checks, got %d: %v", len(orders.Checks), orders.Checks)

	byName := map[string]masking.Check{}
	for _, c := range orders.Checks {
		byName[c.Name] = c
	}

	t.Run("status enumerated check", func(t *testing.T) {
		c := byName["app_orders_status_check"]
		require.True(t, c.Enumerates("status"), "Enumerates(status) should be true for status check")
		require.Equal(t, []string{"status"}, c.Columns)
	})

	t.Run("email shape check", func(t *testing.T) {
		c := byName["app_orders_email_shape"]
		require.False(t, c.Enumerates("email"), "Enumerates(email) should be false for LIKE check")
		require.Equal(t, []string{"email"}, c.Columns)
	})

	t.Run("pair check covers two columns", func(t *testing.T) {
		c := byName["app_orders_pair"]
		require.False(t, c.Enumerates("note"), "Enumerates(note) should be false for two-column check")
		require.False(t, c.Enumerates("status"), "Enumerates(status) should be false for two-column check")
		// Columns are returned in attnum order (table column order).
		require.Equal(t, []string{"status", "note"}, c.Columns)
	})

	t.Run("domain check is not in table checks", func(t *testing.T) {
		_, hasDomain := byName["short_code"]
		require.False(t, hasDomain, "domain CHECK constraint should not appear as a table check")
	})

	t.Run("ChecksOn(note) returns only the pair check", func(t *testing.T) {
		onNote := orders.ChecksOn("note")
		require.Len(t, onNote, 1)
		require.Equal(t, "app_orders_pair", onNote[0].Name)
	})
}

func TestApply_TheDraftedRulesViolateNoCheck(t *testing.T) {
	conn, done := openLiveDatabase(t, checksSchema)
	defer done()
	ctx := context.Background()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	defaults, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := defaults.Assign(tables)
	rules := masking.DraftRules(tables, assignments)

	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rs.Assign(tables), "test")
	// The built in rules refuse app_orders.email because it is NOT NULL under a
	// check, and nothing recognised app_orders.note, whose check ties it to
	// another column and cannot be tested without a database (it is no longer
	// copied unchanged). The drafted file has no rule for either; plan refuses.
	require.False(t, plan.Runnable(), "plan must not be runnable: %v", masking.DescribeProblems(plan.Problems))
	require.Len(t, plan.Problems, 2)
	require.Equal(t, "email", plan.Problems[0].Column.Name)
	require.Equal(t, "note", plan.Problems[1].Column.Name)

	// With an added user rule preserve for it the run applies without a violation
	// and the email is unchanged.
	noteDecision := masking.Rule{Table: "app_orders", Column: "note", Transform: "preserve", Why: "decided: not personal data"}
	rulesWithPreserve := append(rules, masking.Rule{
		Table: "app_orders", Column: "email", Transform: "preserve", Why: "keep email unchanged",
	}, noteDecision)
	rs2, err := masking.NewRuleSet(rulesWithPreserve)
	require.NoError(t, err)
	plan2 := masking.BuildPlan(tables, rs2.Assign(tables), "test")
	require.True(t, plan2.Runnable(), "plan with user preserve must be runnable: %v", masking.DescribeProblems(plan2.Problems))

	var mine []masking.TablePlan
	for _, tp := range plan2.Tables {
		if strings.HasPrefix(tp.Table.Name, "app_") {
			mine = append(mine, tp)
		}
	}
	plan2.Tables = mine

	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan2)
	require.NoError(t, err, "apply must not violate any CHECK constraint")

	// The email column is preserved unchanged.
	emailCount := queryOne(t, conn, `SELECT count(*) FROM app_orders WHERE email LIKE '%@realcorp.com'`)
	require.Equal(t, int64(30), emailCount, "email column under non-enumerated CHECK must be preserved unchanged")

	// With a user rule email plus satisfies_checks true the run applies,
	// no constraint fails and no realcorp address is left.
	_, err = conn.Exec(ctx, `TRUNCATE app_orders RESTART IDENTITY;
INSERT INTO app_orders (id, status, email, note, code)
SELECT i,
       CASE (i % 3) WHEN 0 THEN 'open' WHEN 1 THEN 'paid' ELSE 'void' END,
       'person' || i || '@realcorp.com',
       CASE WHEN (i % 3) = 2 THEN NULL ELSE 'note' || i END,
       'CODE' || i
FROM generate_series(1, 30) i`)
	require.NoError(t, err)

	rulesWithEmail := append(rules, masking.Rule{
		Table: "app_orders", Column: "email", Transform: "email", Why: "mask email", SatisfiesChecks: true,
	}, noteDecision)
	rs3, err := masking.NewRuleSet(rulesWithEmail)
	require.NoError(t, err)
	plan3 := masking.BuildPlan(tables, rs3.Assign(tables), "test")
	require.True(t, plan3.Runnable(), "plan with user email + satisfies_checks must be runnable: %v", masking.DescribeProblems(plan3.Problems))

	mine = nil
	for _, tp := range plan3.Tables {
		if strings.HasPrefix(tp.Table.Name, "app_") {
			mine = append(mine, tp)
		}
	}
	plan3.Tables = mine

	exec, err = masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan3)
	require.NoError(t, err, "apply must not violate any CHECK constraint")

	// No realcorp address should remain
	emailCount = queryOne(t, conn, `SELECT count(*) FROM app_orders WHERE email LIKE '%@realcorp.com'`)
	require.Equal(t, int64(0), emailCount, "email column must be masked, no realcorp address left")

	// The status column has an enumerated CHECK, so it was preserved unchanged.
	statusCount := queryOne(t, conn, `SELECT count(*) FROM app_orders WHERE status IN ('open','paid','void')`)
	require.Equal(t, int64(30), statusCount, "status values must be unchanged")

	// The note column has a pair check mentioning NULL, so it is preserved unchanged.
	nullNotes := queryOne(t, conn, `SELECT count(*) FROM app_orders WHERE note IS NULL`)
	require.Equal(t, int64(10), nullNotes, "nullable note column with pair check mentioning NULL is preserved")

	// The code column uses a domain with a CHECK, but domain checks are not
	// table-level checks, so it should have been masked by a default rule.
	// The domain is text with length < 9, and code is 'CODE1'...'CODE30'.
	// The default for an unrecognised text column is nullify (nullable) or free_text (NOT NULL).
	// code is nullable (domain doesn't specify NOT NULL), so it should be nullified.
	nullCodes := queryOne(t, conn, `SELECT count(*) FROM app_orders WHERE code IS NULL`)
	require.Equal(t, int64(30), nullCodes, "code column should be nullified")
}
