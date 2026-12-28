package insights

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMigrationFailureTargets(t *testing.T) {
	const file = "migrations/0002.sql"
	const sql = `SELECT 'literal;inside';
/* a ;
   b */
ALTER TABLE "Shop"."Orders"
  ALTER COLUMN "Amount" TYPE numeric(6,2),
  ALTER item TYPE varchar(12);
UPDATE public.totals SET n=0 FROM public.orders JOIN other ON true;
SELECT * FROM orders AS o, public.users u
`
	set := MigrationSet{Migrations: []Migration{{Name: "0002.sql", Path: file, SQL: sql}}}
	exact := []FailureTarget{{"Shop", "Orders", "Amount"}, {"Shop", "Orders", "item"}}
	for _, tc := range []struct {
		name, where string
		want        []FailureTarget
	}{
		{"container path", "/app/" + file + ":6", exact},
		{"statement index", "0002.sql statement 2", exact},
		{"table fallback", file + ":7", []FailureTarget{{"public", "totals", ""}, {"public", "orders", ""}, {"", "other", ""}}},
		{"aliased tables", file + ":8", []FailureTarget{{"", "orders", ""}, {"public", "users", ""}}},
		{"no such line", file + ":20", nil},
		{"not a migration", "/app/file.sql:6", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { require.Equal(t, tc.want, set.FailureTargets(tc.where)) })
	}
	set.Migrations = append(set.Migrations, Migration{Path: "other/0002.sql", SQL: sql})
	require.Empty(t, set.FailureTargets("0002.sql:6"))
}
