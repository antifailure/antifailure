package masking_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// The planner's end to end test for a deferred key. The plan is made from the
// catalog as it is read (the foreign key is in it, unlike deferredApply, which
// clears the references so the executor's own refusal is what is tested), with
// the option on, and run with AllowDeferredKeys. The same rules planned without
// the option must not be runnable, and applying that plan is refused.

// planDeferredFixture plans deferredRules against conn, with deferred keys on or off.
func planDeferredFixture(t *testing.T, conn *pgx.Conn, deferred bool) masking.Plan {
	t.Helper()
	ctx := context.Background()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	rs, err := masking.NewRuleSet(deferredRules)
	require.NoError(t, err)
	if deferred {
		rs = rs.WithDeferredKeys()
	}
	return masking.BuildPlan(tables, rs.Assign(tables), "deferred-plan")
}

func TestPlannedDeferredKeyRunsEndToEnd(t *testing.T) {
	conn, done := openLiveDatabase(t, deferredDDL(""))
	defer done()
	ctx := context.Background()
	defBefore, _, _ := deferredConstraint(t, conn)

	plan := planDeferredFixture(t, conn, true)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))

	opts := masking.ExecutorOptions{Key: testKey(t), AllowDeferredKeys: true}
	exec, err := masking.NewExecutor(opts)
	require.NoError(t, err)
	res, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.False(t, res.Refused)
	require.Equal(t, 2, res.Tables)

	parents := selectAll(t, conn, `SELECT ref::text FROM parents ORDER BY id`)
	require.Len(t, parents, 2)
	require.NotContains(t, parents, realA, "the parent value changed")
	require.NotContains(t, parents, realB, "the parent value changed")
	require.Equal(t, []string{"2"}, selectAll(t, conn, `SELECT count(*)::text FROM kids k JOIN parents p ON p.ref = k.parent_ref`),
		"every child that has a parent still joins one, on its new value")
	require.Equal(t, []string{"1"}, selectAll(t, conn, `SELECT count(*)::text FROM kids WHERE parent_ref IS NULL`),
		"the NULL child stays NULL")

	defAfter, deferrable, deferred := deferredConstraint(t, conn)
	require.Equal(t, defBefore, defAfter, "the constraint definition is unchanged")
	require.False(t, deferrable)
	require.False(t, deferred)
}

func TestPlannedDeferredKeyWithTheOptionOffIsRefused(t *testing.T) {
	conn, done := openLiveDatabase(t, deferredDDL(""))
	defer done()

	plan := planDeferredFixture(t, conn, false)
	require.False(t, plan.Runnable(), "a plan made without deferred keys must not be runnable")
	require.Contains(t, masking.DescribeProblems(plan.Problems), "kids_parent_fk")

	// Applying it with the executor's option on changes nothing: the plan is refused
	// before the executor looks at the key.
	opts := masking.ExecutorOptions{Key: testKey(t), AllowDeferredKeys: true}
	exec, err := masking.NewExecutor(opts)
	require.NoError(t, err)
	res, err := exec.Apply(context.Background(), conn, plan)
	require.Error(t, err)
	require.True(t, res.Refused)
	require.Equal(t, []string{realA, realB}, selectAll(t, conn, `SELECT ref::text FROM parents ORDER BY id`), "nothing was written")
}
