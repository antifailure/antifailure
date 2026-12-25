package insights_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

// Alembic and Knex leave the word COLUMN out. The rolling deploy check called
// their rename a migration that only adds things, and did not run.
func TestARenameWithoutTheWordColumnIsARename(t *testing.T) {
	t.Parallel()
	for _, sql := range []string{
		`ALTER TABLE orders RENAME email TO contact`,               // Alembic
		`alter table "orders" rename "email" to "contact"`,         // Knex
		`ALTER TABLE public.orders RENAME COLUMN email TO contact`, // Rails and Django
	} {
		c := insights.NarrowingChanges(insights.Split("m", sql))
		require.Len(t, c, 1, sql)
		require.Equal(t, insights.ChangeRenameColumn, c[0].Kind, sql)
		require.Equal(t, []string{"orders", "email", "contact"}, []string{c[0].Table, c[0].Column, c[0].NewName}, sql)
		require.Contains(t, rulesIn(lintOne(t, sql)), insights.RuleRenameColumnInUse, sql)
	}
	for _, sql := range []string{
		`ALTER TABLE orders RENAME CONSTRAINT a TO b`,
		`ALTER INDEX a RENAME TO b`,
		`ALTER TABLE orders RENAME TO sales`,
		`ALTER TABLE orders ALTER COLUMN email SET DEFAULT 'rename a to b'`,
	} {
		for _, c := range insights.NarrowingChanges(insights.Split("m", sql)) {
			require.NotEqual(t, insights.ChangeRenameColumn, c.Kind, sql)
		}
		require.NotContains(t, rulesIn(lintOne(t, sql)), insights.RuleRenameColumnInUse, sql)
	}
}
