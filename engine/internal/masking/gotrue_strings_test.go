package masking_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

var goTrueStringColumns = []string{
	"confirmation_token", "recovery_token", "email_change_token_new", "email_change_token_current",
	"email_change", "phone_change", "phone_change_token", "reauthentication_token",
}

// GoTrue scans these into a Go string, so a null in any of them makes every
// lookup of the user fail with "Database error finding user" (fifth Posthouse
// proof, where the draft nullified two of them and the persona rows held null).
func TestSupabasePreset_GoTrueStringColumnsAreEmptyNotNullAndNotHashed(t *testing.T) {
	tables := supabaseCatalog()
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign(tables)
	seen := 0
	for _, c := range goTrueStringColumns {
		a := findAssignment(assignments, "auth.users", c)
		if a == nil {
			continue // the shared fixture does not carry every column
		}
		seen++
		require.Equal(t, "empty_string", a.Transform, c)
		require.Empty(t, a.Problem, "%s: %s", c, a.Problem)
	}
	require.GreaterOrEqual(t, seen, 6, "the fixture lost the columns this test is about")
}

func TestEmptyString_NullStaysNullAndTextBecomesEmpty(t *testing.T) {
	tr, ok := masking.Lookup("empty_string")
	require.True(t, ok)
	k := testKey(t)
	out, err := tr.Apply(k, col("users", "email_change"), nil)
	require.NoError(t, err)
	require.Nil(t, out)
	v := "someone@realcorp.com"
	out, err = tr.Apply(k, col("users", "email_change"), &v)
	require.NoError(t, err)
	require.NotNil(t, out)
	require.Equal(t, "", *out)
}

// A token column is unique only where it is not empty, which is how every row
// can hold nothing. empty_string is allowed there and refused under a full
// unique index.
func TestEmptyString_PartialUniqueAllowedFullUniqueRefused(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE tokens (
  id integer PRIMARY KEY,
  partial_tok varchar(255),
  full_tok varchar(255) UNIQUE
);
CREATE UNIQUE INDEX tokens_partial ON tokens (partial_tok) WHERE partial_tok !~ '^[0-9 ]*$';
INSERT INTO tokens VALUES (1, 'abc', 'x1'), (2, 'def', 'x2');`)
	defer done()
	ctx := context.Background()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	rs, err := masking.NewRuleSet([]masking.Rule{
		{Table: "tokens", Column: "partial_tok", Transform: "empty_string", Why: "decided"},
		{Table: "tokens", Column: "full_tok", Transform: "empty_string", Why: "decided"},
	})
	require.NoError(t, err)
	byCol := map[string]masking.Assignment{}
	for _, a := range rs.Assign(tables) {
		if a.Table.Name == "tokens" {
			byCol[a.Column.Name] = a
		}
	}
	require.Empty(t, byCol["partial_tok"].Problem)
	require.Contains(t, byCol["full_tok"].Problem, "uniqueness")

	rs, err = masking.NewRuleSet([]masking.Rule{
		{Table: "tokens", Column: "partial_tok", Transform: "empty_string", Why: "decided"},
	})
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rs.Assign(tables), "test")
	var mine []masking.TablePlan
	for _, tp := range plan.Tables {
		if tp.Table.Name == "tokens" {
			mine = append(mine, tp)
		}
	}
	plan.Tables = mine
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t)})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.Equal(t, []string{"", ""}, selectAll(t, conn, `SELECT partial_tok FROM tokens ORDER BY id`))
}
