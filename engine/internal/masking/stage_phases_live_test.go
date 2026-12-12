package masking_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
)

const stagePhasesSchema = `
CREATE TABLE stage_users (
  id    integer PRIMARY KEY,
  email text NOT NULL
);
CREATE TABLE stage_notes (
  id   integer PRIMARY KEY,
  body text NOT NULL
);
INSERT INTO stage_users (id, email) VALUES
  (1, 'ada.lovelace@example.com'),
  (2, 'grace.hopper@example.com'),
  (3, 'linus.torvalds@example.com');
INSERT INTO stage_notes (id, body) VALUES
  (1, 'the secret note one'),
  (2, 'the secret note two');
`

// TestApplyRecordsOneMaskStagePerTableAndNoRowValue runs a masking plan with a
// recorder on the context and checks that each table is one stage named by
// its identifier, with a row count and nothing else. No value from a row may
// appear in a stage name or detail.
func TestApplyRecordsOneMaskStagePerTableAndNoRowValue(t *testing.T) {
	conn, done := openLiveDatabase(t, stagePhasesSchema)
	defer done()
	ctx := context.Background()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "stage_users", Column: "email", Transform: "email", Link: "mail", Why: "email addresses"},
		{Table: "stage_notes", Column: "body", Transform: "hash_hex", Why: "free text"},
	})
	require.NoError(t, err)

	assignments := rules.Assign(tables)
	plan := masking.BuildPlan(tables, assignments, "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))

	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key, Clock: clock.New()})
	require.NoError(t, err)

	rec := phasetime.New(clock.New(), nil)
	res, err := exec.Apply(phasetime.WithStages(ctx, rec, "golden"), conn, plan)
	require.NoError(t, err)
	require.Equal(t, int64(5), res.Rows)

	ts := rec.Timings()
	want := map[string]string{}
	for _, tp := range plan.Tables {
		want["golden/mask/"+tp.Table.String()] = ""
	}
	require.Len(t, ts, len(want), "one stage per table; got %+v", ts)

	rowsFor := map[string]string{}
	for _, tm := range ts {
		require.False(t, tm.Failed, "%s failed", tm.Phase)
		require.Contains(t, want, tm.Phase, "unexpected stage name")
		require.Regexp(t, `^\d+ rows$`, tm.Detail, "a stage carries a row count and nothing else")
		rowsFor[tm.Phase] = tm.Detail
		for _, secret := range []string{"ada.lovelace", "grace.hopper", "linus.torvalds", "secret note"} {
			require.False(t, strings.Contains(tm.Phase, secret), "row value in stage name %q", tm.Phase)
			require.False(t, strings.Contains(tm.Detail, secret), "row value in stage detail %q", tm.Detail)
		}
	}
	require.Equal(t, "3 rows", rowsFor["golden/mask/"+planTableName(t, plan, "stage_users")])
	require.Equal(t, "2 rows", rowsFor["golden/mask/"+planTableName(t, plan, "stage_notes")])
}

// hostileStageTable is a quoted table name with a space and a newline in it.
// It is a legal Postgres identifier, and it must never reach a phase name.
const hostileStageTable = "stage hostile\nnotes"

// hostileStageSchema creates the hostile table with two rows whose values are
// marked, so a leak into a stage name or detail is easy to see.
func hostileStageSchema() string {
	return "CREATE TABLE \"" + hostileStageTable + "\" (\n" +
		"  id   integer PRIMARY KEY,\n" +
		"  body text NOT NULL\n" +
		");\n" +
		"INSERT INTO \"" + hostileStageTable + "\" (id, body) VALUES\n" +
		"  (1, 'the hostile secret one'),\n" +
		"  (2, 'the hostile secret two');\n"
}

// TestApplyNamesAHostileTableWithoutItsName runs a masking plan over a table
// whose name has a space and a newline in it. Every recorded stage must be
// named other, with a row count and nothing else, and no part of the table
// name or its values may appear in a stage name or detail.
func TestApplyNamesAHostileTableWithoutItsName(t *testing.T) {
	conn, done := openLiveDatabase(t, hostileStageSchema())
	defer done()
	ctx := context.Background()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet([]masking.Rule{
		{Table: hostileStageTable, Column: "body", Transform: "hash_hex", Why: "free text"},
	})
	require.NoError(t, err)

	plan := masking.BuildPlan(tables, rules.Assign(tables), "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))

	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key, Clock: clock.New()})
	require.NoError(t, err)

	rec := phasetime.New(clock.New(), nil)
	res, err := exec.Apply(phasetime.WithStages(ctx, rec, "golden"), conn, plan)
	require.NoError(t, err)
	require.Equal(t, int64(2), res.Rows)

	ts := rec.Timings()
	require.NotEmpty(t, ts)
	for _, tm := range ts {
		require.False(t, tm.Failed, "%s failed", tm.Phase)
		require.Equal(t, "golden/mask/other", tm.Phase)
		require.Regexp(t, `^\d+ rows$`, tm.Detail)
		for _, part := range []string{"hostile", "notes", "\n", "secret"} {
			require.False(t, strings.Contains(tm.Phase, part), "table name in stage name %q", tm.Phase)
			require.False(t, strings.Contains(tm.Detail, part), "table name or value in stage detail %q", tm.Detail)
		}
	}
}

// planTableName returns the identifier the plan uses for a table, so the test
// reads the name the executor really records rather than guessing its format.
func planTableName(t *testing.T, plan masking.Plan, name string) string {
	t.Helper()
	for _, tp := range plan.Tables {
		if strings.HasSuffix(tp.Table.String(), name) {
			return tp.Table.String()
		}
	}
	t.Fatalf("table %s is not in the plan", name)
	return ""
}
