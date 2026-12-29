package masking_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func sp(s string) *string { return &s }

func textCol(name string) masking.ColumnInfo {
	return masking.ColumnInfo{Name: name, Type: "text", SQLType: "text", Nullable: true}
}

func tableOf(schema, name string, cols ...masking.ColumnInfo) masking.Table {
	return masking.Table{Schema: schema, Name: name, Columns: cols}
}

// supabaseCatalog is enough of a Supabase project for the preset to apply.
func supabaseShape() []masking.Table {
	return []masking.Table{
		tableOf("auth", "users", textCol("email")),
		tableOf("auth", "identities", textCol("provider")),
	}
}

func assignIn(t *testing.T, rules []masking.Rule, p masking.CheckProber, tables []masking.Table, schema, table, col string) masking.Assignment {
	t.Helper()
	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	if p != nil {
		rs = rs.Probing(p)
	}
	for _, a := range rs.Assign(tables) {
		if a.Table.Schema == schema && a.Table.Name == table && a.Column.Name == col {
			return a
		}
	}
	t.Fatalf("no assignment for %s.%s.%s", schema, table, col)
	return masking.Assignment{}
}

func sampling(values ...string) *fakeProber {
	return &fakeProber{sample: func() ([]*string, error) {
		out := make([]*string, len(values))
		for i, v := range values {
			out[i] = sp(v)
		}
		return out, nil
	}}
}

// brands.timezone was masked with free_text and the application logged about
// 190 "Invalid time zone" errors (fourth Posthouse proof). A name is not proof,
// so the column is kept only when every sampled value is a member of the set
// the name stands for.
func TestAVocabularyColumnIsKeptOnlyWhenEveryValueIsAMember(t *testing.T) {
	for _, tc := range []struct {
		col    string
		values []string
		kind   string
	}{
		{"timezone", []string{"America/Chicago", "Europe/London", "UTC"}, "time zone"},
		{"time_zone", []string{"Asia/Kolkata"}, "time zone"},
		{"tz", []string{"Australia/Sydney"}, "time zone"},
		{"locale", []string{"en-US", "fr_FR", "pt"}, "locale"},
		{"currency", []string{"USD", "EUR", "JPY"}, "currency"},
		{"currency_code", []string{"GBP"}, "currency"},
		{"country_code", []string{"US", "DE", "IN"}, "country code"},
	} {
		tables := []masking.Table{tableOf("public", "brands", textCol(tc.col))}
		a := assignIn(t, nil, sampling(tc.values...), tables, "public", "brands", tc.col)
		require.Equal(t, masking.PreserveTransform, a.Transform, tc.col)
		require.Contains(t, a.Why, tc.kind, tc.col)
		for _, v := range tc.values {
			require.NotContains(t, a.Why, v, "no value in the reason")
		}

		// One value outside the set and the column is not kept.
		bad := append(append([]string{}, tc.values...), "not-a-member-123")
		a = assignIn(t, nil, sampling(bad...), tables, "public", "brands", tc.col)
		require.NotEqual(t, masking.PreserveTransform, a.Transform, tc.col+" with a non member")
	}
}

// Payment services write codes in small letters, and an emptied currency stops
// an app that needs one.
func TestACodeInSmallLettersIsKept(t *testing.T) {
	for _, tc := range []struct {
		col, values string
		kept        bool
	}{
		{"currency", "usd eur", true},
		{"currency", "usd EUR", true},
		{"country_code", "us de", true},
		{"currency", "usd Eur", false},
		{"currency", "usd ann", false},
		{"country_code", "us xx", false},
	} {
		tables := []masking.Table{tableOf("public", "invoices", textCol(tc.col))}
		a := assignIn(t, nil, sampling(strings.Fields(tc.values)...), tables, "public", "invoices", tc.col)
		require.Equal(t, tc.kept, a.Transform == masking.PreserveTransform, tc)
	}
}

func TestAVocabularyNameWithoutEvidenceIsAnyOtherTextColumn(t *testing.T) {
	tables := []masking.Table{tableOf("public", "brands", textCol("timezone"))}
	// No database to sample.
	require.NotEqual(t, masking.PreserveTransform, assignIn(t, nil, nil, tables, "public", "brands", "timezone").Transform)
	// A table with no rows proves nothing.
	require.NotEqual(t, masking.PreserveTransform, assignIn(t, nil, sampling(), tables, "public", "brands", "timezone").Transform)
	// A glob is a guess: a free text column that only ends in the name.
	notes := []masking.Table{tableOf("public", "leads", textCol("notes_country_code"))}
	a := assignIn(t, nil, sampling("a customer wrote this sentence", "and this one"), notes, "public", "leads", "notes_country_code")
	require.NotEqual(t, masking.PreserveTransform, a.Transform)
	// Even when its values happen to be members: only the exact names are examined.
	a = assignIn(t, nil, sampling("US", "DE"), notes, "public", "leads", "notes_country_code")
	require.NotEqual(t, masking.PreserveTransform, a.Transform)
	// An integer called tz is not a vocabulary value.
	ints := []masking.Table{tableOf("public", "brands", masking.ColumnInfo{Name: "tz", Type: "integer", SQLType: "integer"})}
	require.NotEqual(t, masking.PreserveTransform, assignIn(t, nil, sampling("1"), ints, "public", "brands", "tz").Transform)
}

// A rule the user wrote beats every built in rule whatever the scores say.
func TestAUserRuleBeatsABuiltInRule(t *testing.T) {
	tables := []masking.Table{tableOf("public", "brands", textCol("timezone"), textCol("email"))}
	rules := []masking.Rule{
		{Table: "brands", Column: "timezone", Transform: "nullify", Why: "decided"},
		{Table: "brands", Column: "email", Transform: "preserve", Why: "decided"},
	}
	// The members would have been kept, and the default for a text `email`
	// would have scored above this rule: neither is allowed to win.
	a := assignIn(t, rules, sampling("UTC", "Europe/Paris"), tables, "public", "brands", "timezone")
	require.Equal(t, "nullify", a.Transform)
	require.False(t, a.FromDefault)
	require.Equal(t, masking.PreserveTransform, assignIn(t, rules, nil, tables, "public", "brands", "email").Transform)
}

// The ledgers are named one by one. pg_net's queue and responses and
// supabase_functions.hooks carry request headers, bodies and webhook payloads
// and are never kept.
func TestOnlyTheNamedMigrationLedgersAreKept(t *testing.T) {
	ledgers := [][2]string{
		{"auth", "schema_migrations"}, {"storage", "migrations"}, {"realtime", "schema_migrations"},
		{"supabase_migrations", "schema_migrations"}, {"supabase_migrations", "seed_files"},
		{"supabase_functions", "migrations"},
	}
	var data = [][2]string{
		{"net", "http_request_queue"}, {"net", "_http_response"}, {"supabase_functions", "hooks"},
		{"supabase_migrations", "something_else"}, {"auth", "sessions"}, {"storage", "objects"}, {"realtime", "messages"}, {"supabase_functions", "migrations_archive"},
	}
	var tables = supabaseShape()
	for _, l := range append(append([][2]string{}, ledgers...), data...) {
		tables = append(tables, tableOf(l[0], l[1], textCol("payload")))
	}
	for _, l := range ledgers {
		a := assignIn(t, nil, nil, tables, l[0], l[1], "payload")
		require.Equal(t, masking.PreserveTransform, a.Transform, l[0]+"."+l[1])
		require.Contains(t, a.Why, "migration ledger")
	}
	for _, d := range data {
		a := assignIn(t, nil, nil, tables, d[0], d[1], "payload")
		require.NotEqual(t, masking.PreserveTransform, a.Transform, d[0]+"."+d[1]+" must never be kept")
	}
	// And nothing drafted for them is a preserve.
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	for _, r := range masking.DraftRules(tables, rs.Assign(tables)) {
		if r.Table == "net.http_request_queue" || r.Table == "net._http_response" || r.Table == "supabase_functions.hooks" {
			require.NotEqual(t, masking.PreserveTransform, r.Transform, r.Table)
		}
	}
}

// The preset describes Supabase's own tables and means nothing to a database
// that is not one: an application with its own storage.migrations keeps no
// special treatment. (A table with a migration tool's name and only its columns
// is kept in any database; see ledgers.go. This one has a column no tool makes.)
func TestThePresetOnlyAppliesToASupabaseCatalog(t *testing.T) {
	own := []masking.Table{tableOf("storage", "migrations", textCol("hash"))}
	require.NotEqual(t, masking.PreserveTransform, assignIn(t, nil, nil, own, "storage", "migrations", "hash").Transform)
	withSupabase := append(supabaseShape(), own...)
	require.Equal(t, masking.PreserveTransform, assignIn(t, nil, nil, withSupabase, "storage", "migrations", "hash").Transform)
}
