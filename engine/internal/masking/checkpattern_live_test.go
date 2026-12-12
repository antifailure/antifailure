package masking_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// bareRegexLiveDDL has one column whose CHECK is only a regular expression.
// A generator can meet it, so the column gets a matches: transform instead of
// a decision for a person.
const bareRegexLiveDDL = `
CREATE TABLE digit_names (
	id   integer PRIMARY KEY,
	name text NOT NULL CONSTRAINT digit_names_digits CHECK (name ~ '^[0-9]{40}$')
);
INSERT INTO digit_names (id, name) VALUES (1, '0000000000000000000000000000000000000000');
`

// TestBareRegexCheckGetsMatchesTransformLive proves that a CHECK that is
// exactly a regular expression is satisfied by a generated matches: transform,
// that the column is therefore not a Problem, and that DraftRules writes the
// transform with satisfies_checks.
func TestBareRegexCheckGetsMatchesTransformLive(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, bareRegexLiveDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))
	assignments := rs.Assign(tables)

	var nameAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Table.Name == "digit_names" && assignments[i].Column.Name == "name" {
			nameAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, nameAssign, "digit_names.name assignment not found")
	require.Equal(t, "matches:^[0-9]{40}$", nameAssign.Transform)
	require.True(t, nameAssign.ChecksProven, "the regular expression check should be proven")
	require.True(t, nameAssign.ChecksSatisfied, "the regular expression check should be satisfied")
	require.Empty(t, nameAssign.Problem, "a bare regular expression check is not a decision for a person")
	require.False(t, nameAssign.Unmatched)

	drafted := masking.DraftRules(tables, assignments)
	var found bool
	for _, r := range drafted {
		if r.Table == "public.digit_names" && r.Column == "name" {
			found = true
			require.Equal(t, "matches:^[0-9]{40}$", r.Transform)
			require.True(t, r.SatisfiesChecks, "the drafted rule should say satisfies_checks")
		}
	}
	require.True(t, found, "DraftRules should write a rule for digit_names.name")
	require.Empty(t, masking.Undecided(assignments), "nothing in this table needs a decision")
}
