package masking_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// "nullify does not preserve uniqueness" was refused on a unique index whose
// predicate leaves NULL out (sixth Posthouse proof), and would be on any unique
// column. Postgres treats NULLs as distinct in a unique index unless it says
// NULLS NOT DISTINCT, so nulling every row of such a column cannot collide.
func TestNullify_IsAllowedWhereNullsCannotCollide(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE people (
  id integer PRIMARY KEY,
  plain text UNIQUE,
  partial text,
  nnd text,
  nnd_partial text
);
CREATE UNIQUE INDEX people_partial ON people (partial) WHERE partial IS NOT NULL;
CREATE UNIQUE INDEX people_nnd ON people (nnd) NULLS NOT DISTINCT;
CREATE UNIQUE INDEX people_nnd_partial ON people (nnd_partial) NULLS NOT DISTINCT WHERE nnd_partial IS NOT NULL;
INSERT INTO people VALUES (1, 'a', 'b', 'c', 'd'), (2, 'e', 'f', 'g', 'h');`)
	defer done()
	ctx := context.Background()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules := []masking.Rule{}
	for _, c := range []string{"plain", "partial", "nnd", "nnd_partial"} {
		rules = append(rules, masking.Rule{Table: "people", Column: c, Transform: "nullify", Why: "decided"})
	}
	byCol := assignmentsFor(t, tables, rules)
	require.Empty(t, byCol["people.plain"].Problem, "NULLs are distinct in a plain unique index")
	require.Empty(t, byCol["people.partial"].Problem, "and in one whose predicate leaves NULL out")
	require.Empty(t, byCol["people.nnd_partial"].Problem, "NULLS NOT DISTINCT does not matter when the predicate leaves NULL out")
	require.Contains(t, byCol["people.nnd"].Problem, "uniqueness", "two NULLs collide under NULLS NOT DISTINCT")

	// And the run does what the plan said it would.
	_, err = applyRules(t, conn, rules[:3:3][:2])
	require.NoError(t, err)
	require.Equal(t, []string{"<null>", "<null>"}, selectAll(t, conn, `SELECT plain FROM people ORDER BY id`))
	require.Equal(t, []string{"<null>", "<null>"}, selectAll(t, conn, `SELECT partial FROM people ORDER BY id`))
}
