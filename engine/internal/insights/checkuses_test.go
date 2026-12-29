package insights

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckDefinition(t *testing.T) {
	const file = "/app/migrations/002.sql:3"
	const sql = `SELECT 'ignore; me';
ALTER TABLE ONLY "Shop"."Order Lines" ADD CONSTRAINT other CHECK ("Other" > 0),
 ADD CONSTRAINT "Valid" CHECK ("Count" > 0 AND length("Item") <= 8), ADD UNIQUE ("Item");`
	set := keyFile(sql)
	lookup := func(where, name, table string, applied map[string]bool) AddedKey {
		return set.FailureCheck(where, name, table, applied)
	}
	key := lookup(file, "Valid", "Order Lines", nil)
	require.Equal(t, []FailureTarget{{"Shop", "Order Lines", "Count"}, {"Shop", "Order Lines", "Item"}}, key.Columns)
	require.Equal(t, map[string]CheckUse{"Count": CheckValue, "Item": CheckLength}, key.Check)
	require.Equal(t, file, key.Where)
	require.Empty(t, lookup(file, "valid", "Order Lines", nil))
	require.Empty(t, lookup(file, "Valid", "other", nil))
	require.Empty(t, lookup("002.sql:1", "Valid", "Order Lines", nil))
	require.Empty(t, lookup("", "Valid", "Order Lines", nil))
	pending := lookup("", "Valid", "Order Lines", map[string]bool{})
	require.Equal(t, "migrations/002.sql statement 2", pending.Where)
	require.Equal(t, key.Check, pending.Check)
	set.Migrations = append(set.Migrations, Migration{Name: "001.sql", Version: "001", Path: "001.sql", SQL: sql})
	require.Empty(t, lookup("", "Valid", "Order Lines", map[string]bool{}))
	require.Equal(t, pending, lookup("", "Valid", "Order Lines", map[string]bool{"001": true}))
}

func TestCheckSelection(t *testing.T) {
	for _, tc := range []struct {
		name, actions string
		ok            bool
	}{
		{"unnamed", "ADD CHECK (a > 0)", true},
		{"with key", "ADD UNIQUE (b), ADD CHECK (a > 0)", true},
		{"two unnamed", "ADD CHECK (a > 0), ADD CHECK (b > 0)", false},
		{"ambiguous function", "ADD CHECK (a > 0), ADD CHECK (lookup(b))", false},
		{"ambiguous inline", "ADD CHECK (a > 0), ADD COLUMN b int CHECK (b > 1)", false},
		{"not valid", "ADD CONSTRAINT n CHECK (a > 0) NOT VALID", false},
		{"unknown name", "ADD CONSTRAINT x CHECK (a > 0)", false},
		{"not a check", "ADD CONSTRAINT n UNIQUE (a)", false},
		{"no columns", "ADD CONSTRAINT n CHECK (false)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := keyFile("ALTER TABLE t " + tc.actions)
			hit := set.FailureCheck("002.sql:1", "n", "t", nil)
			require.Equal(t, tc.ok, len(hit.Columns) > 0)
			if tc.ok {
				require.Empty(t, set.FailureCheck("", "n", "t", map[string]bool{}))
			}
		})
	}
}

func TestCheckExpression(t *testing.T) {
	table := FailureTarget{Schema: "public", Table: "t"}
	for _, tc := range []struct {
		expr string
		want map[string]CheckUse
	}{
		{`((a > 0) AND (b >= a * 2))`, map[string]CheckUse{"a": CheckValue, "b": CheckValue}},
		{`"AND" IN ('secret', 'fake(column)', 'SELECT')`, map[string]CheckUse{"AND": CheckValue}},
		{`t."A" IS NOT NULL OR public.t.b IS NULL`, map[string]CheckUse{"A": CheckNull, "b": CheckNull}},
		{`((c)::text <> ''::text)`, map[string]CheckUse{"c": CheckEmpty}},
		{`(length((c)::text) <= 8)`, map[string]CheckUse{"c": CheckLength}},
		{`(cost > (0)::numeric)`, map[string]CheckUse{"cost": CheckValue}},
		{`(cost > (0)::external_type)`, nil},
		{`(c <> ''::text)`, map[string]CheckUse{"c": CheckEmpty}},
		{`c = '' OR c != ''`, map[string]CheckUse{"c": CheckEmpty}},
		{`char_length(c) < 12 AND character_length(c) <= 9`, map[string]CheckUse{"c": CheckLength}},
		{`c IS NOT NULL AND (length(c) <= 8 OR c <> '')`, map[string]CheckUse{"c": CheckLength | CheckNull | CheckEmpty}},
		{`length(c) <= 12 AND c <> 'secret'`, map[string]CheckUse{"c": CheckLength | CheckValue}},
		{`(length(c) <= 12) IS FALSE`, map[string]CheckUse{"c": CheckValue}},
		{`NOT (length(c) <= 9)`, map[string]CheckUse{"c": CheckValue}},
		{`length(trim(c)) <= 5`, map[string]CheckUse{"c": CheckValue}},
		{`length(c) >= 3`, map[string]CheckUse{"c": CheckValue}},
		{`octet_length(c) <= 8`, map[string]CheckUse{"c": CheckValue}},
		{`NOT (a > 1 OR b > 0)`, map[string]CheckUse{"a": CheckValue, "b": CheckValue}},
		{`c IS DISTINCT FROM b`, map[string]CheckUse{"c": CheckValue, "b": CheckValue}},
		{`CASE WHEN a > 0 THEN length(c) <= 5 ELSE b > 0 END`, map[string]CheckUse{"a": CheckValue, "c": CheckValue, "b": CheckValue}},
		{`a BETWEEN b AND c`, map[string]CheckUse{"a": CheckValue, "b": CheckValue, "c": CheckValue}},
		{`CASE WHEN a > 0 THEN lookup(c) ELSE true END`, nil},
		{`lower(c) = 'ok'`, map[string]CheckUse{"c": CheckValue}},
		{`a > 0 AND reads_other_table(c)`, nil},
		{`length(lookup(c)) <= 4`, nil},
		{`public.length(c) <= 4`, nil},
		{`random() > c`, nil},
		{`c <= current_date`, nil},
		{`c IN (SELECT id FROM users)`, nil},
		{`c > (SELECT 0)`, nil},
		{`other.c > 5`, nil},
		{`other.t.c IS NOT NULL`, nil},
		{`(c IS NULL`, nil},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			require.Equal(t, tc.want, CatalogCheck(table, tc.expr))
			key := keyFile("ALTER TABLE public.t ADD CONSTRAINT n CHECK ("+tc.expr+")").FailureCheck("002.sql:1", "n", "t", nil)
			require.Equal(t, tc.want, key.Check)
		})
	}
}
