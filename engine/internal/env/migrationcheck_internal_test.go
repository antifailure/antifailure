package env

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

const checkFailure = `check constraint "valid" of relation "orders" is violated by some row`

func checkInput(name, kind, transform string) masking.Assignment {
	return masking.Assignment{Table: masking.Table{Schema: "public", Name: "orders"}, Column: masking.ColumnInfo{Name: name, Type: kind}, Transform: transform}
}

func TestRolledBackCheckEvidence(t *testing.T) {
	f, why := migrationFrom(t, "psql:/app/migrations/002.sql:1: ERROR: "+checkFailure+"\nDETAIL: private-row")
	require.Empty(t, why)
	for _, tc := range []struct{ name, expr, c, n, blocked string }{
		{"untouched", "n > 0", "nullify", "", ""},
		{"untouched pair", "n > 0 AND c IN ('a','b')", "preserve", "", ""},
		{"phone", "length(c) <= 12", "phone", "", ""},
		{"postcode", "char_length(c) < 9", "postcode", "", ""},
		{"string fpe", "character_length(c) <= 8", "string_fpe", "", ""},
		{"length lost", "length(c) <= 12", "email", "", "orders.c"},
		{"minimum", "length(c) >= 2", "phone", "", "orders.c"},
		{"bound kept", "length(c) <= n", "phone", "preserve", ""},
		{"bound changed", "length(c) <= n", "phone", "numeric_noise", "orders.n"},
		{"empty kept", "c <> ''", "email", "", ""},
		{"empty lost", "c <> ''", "empty_string", "", "orders.c"},
		{"null kept", "c IS NOT NULL", "empty_string", "", ""},
		{"null lost", "c IS NOT NULL", "nullify", "", "orders.c"},
		{"all kept", "(length(c) <= 12 AND c IS NOT NULL) OR c = ''", "phone", "", ""},
		{"one use lost", "c <> 'x' AND length(c) <= 12", "phone", "", "orders.c"},
		{"one column lost", "n > 0 OR c <> ''", "empty_string", "", "orders.c"},
		{"local function", "lower(c) = 'x'", "preserve", "", ""},
		{"local function rewritten", "lower(c) = 'x'", "phone", "", "orders.c"},
		{"external function", "n > 0 AND allowed(c)", "preserve", "", "Could not"},
		{"subquery", "n IN (SELECT 1)", "preserve", "", "Could not"},
		{"no column", "unknown_name > 1", "preserve", "", "Could not"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := checkout{t: t, root: t.TempDir()}
			c.write("migrations/002.sql", "ALTER TABLE public.orders ADD CONSTRAINT valid CHECK ("+tc.expr+");")
			o := c.orchestrator()
			names := keyColumnsOrSQL(f, nil, func() (insights.MigrationSet, map[string]bool) {
				return insights.Locate(os.DirFS(c.root), o.opts.Manifest), nil
			})
			all := []masking.Assignment{checkInput("c", "text", tc.c), checkInput("n", "integer", tc.n), checkInput("unused", "text", "nullify")}
			b := MigrationBase{Columns: matchingColumns(all, names)}
			if len(names) > 0 {
				b.Check = names[0].check
			}
			got := b.MaskingReason(f)
			if tc.blocked == "" {
				require.Empty(t, got)
			} else {
				require.Contains(t, got, tc.blocked)
			}
			require.NotContains(t, got, "unused")
			require.NotContains(t, got, "private-row")
		})
	}
}

func TestCheckCatalogEvidence(t *testing.T) {
	f, why := migrationFrom(t, "ERROR: "+checkFailure)
	require.Empty(t, why)
	for _, tc := range []struct {
		name, expr, kind string
		proved           bool
	}{
		{"catalog length", "(length(c) <= 10)", "text", true},
		{"varchar length", "(length((c)::text) <= 10)", "character varying", true},
		{"cast byte count", "(length((c)::text) <= 10)", "bytea", false},
		{"padding", "(length(c) <= 10)", "character", false},
		{"bytes", "(length(c) <= 10)", "bytea", false},
		{"mismatch", "(length(d) <= 10)", "text", false},
		{"extra input", "(length(c) <= 10 AND n>0)", "text", false},
		{"function", "(lookup(c) > 0)", "text", false},
		{"missing expression", "", "text", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uses := insights.CatalogCheck(insights.FailureTarget{Schema: "public", Table: "orders"}, tc.expr)
			names := keyColumnsOrSQL(f, []migrationColumn{{object: "34", schema: "public", table: "orders", column: "c", check: uses}}, func() (insights.MigrationSet, map[string]bool) {
				t.Fatal("an existing CHECK must not be replaced with a definition from disk")
				return insights.MigrationSet{}, nil
			})
			b := MigrationBase{Columns: matchingColumns([]masking.Assignment{checkInput("c", tc.kind, "phone")}, names), Check: names[0].check}
			require.Equal(t, tc.proved, b.MaskingReason(f) == "")
		})
	}
}
