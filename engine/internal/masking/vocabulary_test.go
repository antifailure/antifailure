package masking_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func vocabTable(schema, name string, cols ...masking.ColumnInfo) masking.Table {
	return masking.Table{Schema: schema, Name: name, Columns: cols}
}

func assignOf(t *testing.T, tbl masking.Table, col string) masking.Assignment {
	t.Helper()
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	for _, a := range rs.Assign([]masking.Table{tbl}) {
		if a.Column.Name == col {
			return a
		}
	}
	t.Fatalf("no assignment for %s", col)
	return masking.Assignment{}
}

// brands.timezone was masked with free_text and the application logged about
// 190 "Invalid time zone" errors (fourth Posthouse proof).
func TestAColumnWithAFixedVocabularyIsKeptNotRewritten(t *testing.T) {
	for _, name := range []string{"timezone", "time_zone", "user_timezone", "tz", "locale", "ui_locale", "currency", "currency_code", "billing_currency", "country_code", "shipping_country_code"} {
		tbl := vocabTable("public", "brands", masking.ColumnInfo{Name: name, Type: "text", SQLType: "text"})
		a := assignOf(t, tbl, name)
		require.Equal(t, masking.PreserveTransform, a.Transform, name)
		require.Contains(t, a.Why, "fixed vocabulary", name)
		require.Empty(t, a.Problem, name)
		// Only a text column is covered: the same name on an integer is not a
		// vocabulary value.
		n := assignOf(t, vocabTable("public", "brands", masking.ColumnInfo{Name: name, Type: "integer", SQLType: "integer"}), name)
		require.NotEqual(t, masking.PreserveTransform, n.Transform, name+" on an integer")
	}
	// A column that only looks similar is not covered.
	a := assignOf(t, vocabTable("public", "brands", masking.ColumnInfo{Name: "timezone_notes", Type: "text", SQLType: "text"}), "timezone_notes")
	require.NotEqual(t, masking.PreserveTransform, a.Transform)
	// And only a text column is: an integer called tz is not a vocabulary value.
	a = assignOf(t, vocabTable("public", "brands", masking.ColumnInfo{Name: "tz", Type: "integer", SQLType: "integer"}), "tz")
	require.NotEqual(t, masking.PreserveTransform, a.Transform)
}

// Fresh af mask init wrote hash_hex for auth.schema_migrations.version and the
// branch role answered 42501 (P4-3). The platform's ledgers are left alone, and
// the rule says why.
func TestThePlatformsOwnLedgersAreLeftAlone(t *testing.T) {
	for _, tc := range []struct{ schema, table, column string }{
		{"auth", "schema_migrations", "version"},
		{"storage", "migrations", "hash"},
		{"realtime", "schema_migrations", "version"},
		{"supabase_migrations", "schema_migrations", "version"},
		{"supabase_migrations", "seed_files", "path"},
		{"supabase_functions", "hooks", "hook_name"},
		{"supabase_functions", "migrations", "version"},
		{"net", "http_request_queue", "url"},
		{"net", "_http_response", "content"},
	} {
		tbl := vocabTable(tc.schema, tc.table, masking.ColumnInfo{Name: tc.column, Type: "text", SQLType: "text"})
		a := assignOf(t, tbl, tc.column)
		require.Equal(t, masking.PreserveTransform, a.Transform, tc.schema+"."+tc.table)
		require.Contains(t, a.Why, "Supabase creates and owns", tc.schema+"."+tc.table)
	}
	// A table of the same name in the application's own schema is not covered.
	a := assignOf(t, vocabTable("public", "schema_migrations", masking.ColumnInfo{Name: "version", Type: "text", SQLType: "text"}), "version")
	require.NotContains(t, a.Why, "Supabase creates and owns")
}
