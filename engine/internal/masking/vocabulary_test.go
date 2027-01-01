package masking_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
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
// so the column is kept only when every value is a member of the set
// the name stands for.
func TestAVocabularyColumnIsKeptOnlyWhenEveryValueIsAMember(t *testing.T) {
	conn, done := openLiveDatabase(t, "CREATE TABLE brands (timezone text, time_zone text, tz text, locale text, currency text, currency_code text, country_code text)")
	defer done()
	prober := masking.NewPostgresProber(conn)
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
		_, err := conn.Exec(t.Context(), "INSERT INTO brands ("+tc.col+") SELECT unnest($1::text[])", tc.values)
		require.NoError(t, err)
		a := assignIn(t, nil, prober, tables, "public", "brands", tc.col)
		require.Equal(t, masking.PreserveTransform, a.Transform, tc.col)
		require.Contains(t, a.Why, tc.kind, tc.col)
		for _, v := range tc.values {
			require.NotContains(t, a.Why, v, "no value in the reason")
		}

		// One value outside the set and the column is not kept.
		_, err = conn.Exec(t.Context(), "INSERT INTO brands ("+tc.col+") VALUES ('not-a-member-123')")
		require.NoError(t, err)
		a = assignIn(t, nil, prober, tables, "public", "brands", tc.col)
		require.NotEqual(t, masking.PreserveTransform, a.Transform, tc.col+" with a non member")
	}
}

// Payment services write codes in small letters, and an emptied currency stops
// an app that needs one.
func TestACodeInSmallLettersIsKept(t *testing.T) {
	conn, done := openLiveDatabase(t, "CREATE TABLE invoices (currency text, country_code text)")
	defer done()
	prober := masking.NewPostgresProber(conn)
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
		_, err := conn.Exec(t.Context(), "TRUNCATE invoices")
		require.NoError(t, err)
		_, err = conn.Exec(t.Context(), "INSERT INTO invoices ("+tc.col+") SELECT unnest($1::text[])", strings.Fields(tc.values))
		require.NoError(t, err)
		a := assignIn(t, nil, prober, tables, "public", "invoices", tc.col)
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

func TestVocabularyRequiresDatabase(t *testing.T) {
	for name, value := range map[string]string{"currency": "USD", "country_code": "us", "time_zone": "UTC", "locale": "fr_FR", "status": "pending"} {
		require.Equal(t, "nullify", reviewDecision(t, name, []string{value}).Transform, name)
		tables := []masking.Table{tableOf("public", "items", textCol(name))}
		a := assignIn(t, nil, masking.NewPostgresProber(nil), tables, "public", "items", name)
		require.Equal(t, "nullify", a.Transform, name)
	}
}

func TestVocabularyLateOutlier(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE TABLE preferences (id int PRIMARY KEY, country_code text, currency text, locale text, tz text);
INSERT INTO preferences SELECT i, 'us','usd','fr_FR','UTC' FROM generate_series(1,3000) i;
INSERT INTO preferences VALUES (3001,NULL,NULL,NULL,NULL);`)
	defer done()
	catalog, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	table := findTable(catalog, "preferences")
	p := masking.NewPostgresProber(conn)
	for _, upper := range []bool{false, true} {
		country, currency := "us", "usd"
		if upper {
			country, currency = "US", "USD"
		}
		_, err = conn.Exec(ctx, "UPDATE preferences SET country_code=$1,currency=$2,locale='fr_FR',tz='UTC' WHERE id<=3000", country, currency)
		require.NoError(t, err)
		rs, err := masking.NewRuleSet(nil)
		require.NoError(t, err)
		tables := []masking.Table{table}
		first := rs.Probing(p).Assign(tables)
		for _, a := range first {
			if a.Column.Name != "id" {
				require.Equal(t, masking.PreserveTransform, a.Transform, a.Column.Name)
			}
		}
		draft := masking.DraftRules(tables, first)
		require.Empty(t, draft)
		// A request to mask cannot silently become a preserve rule.
		saved := []masking.Rule{{Table: "preferences", Column: "country_code", Transform: shapeMode}}
		_, refused := planWithSample(t, p, saved, table)
		require.False(t, refused.Runnable())
		require.Contains(t, masking.DescribeProblems(refused.Problems), "public.preferences.country_code")
		_, err = conn.Exec(ctx, `UPDATE preferences SET country_code='Ann',currency='Ann',locale='Ann-Smith',tz='Ann' WHERE id=3000`)
		require.NoError(t, err)
		got, plan := planWithSample(t, p, draft, table)
		require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
		for _, name := range []string{"country_code", "currency", "locale", "tz"} {
			a := got["preferences."+name]
			require.NotContains(t, a.Why+a.Problem, "Ann")
			require.Equal(t, "nullify", a.Transform, name)
		}
		exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
		require.NoError(t, err)
		result, err := exec.Apply(ctx, conn, plan)
		require.NoError(t, err)
		require.False(t, result.Refused)
		require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM preferences
 WHERE country_code IS NOT NULL OR currency IS NOT NULL OR locale IS NOT NULL OR tz IS NOT NULL`))
	}
}

func TestVocabularyLocaleProof(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `CREATE TABLE preferences (locale text)`)
	defer done()
	tables := []masking.Table{tableOf("public", "preferences", textCol("locale"))}
	p := masking.NewPostgresProber(conn)
	decision := func() masking.Assignment {
		return assignIn(t, nil, p, tables, "public", "preferences", "locale")
	}
	require.Equal(t, "nullify", decision().Transform)
	for _, v := range []string{"Ann-Smith", "HIV", "gay", "GAY", "zz", "und", "qaa"} {
		_, err := conn.Exec(ctx, "INSERT INTO preferences VALUES ($1)", v)
		require.NoError(t, err)
		a := decision()
		require.Equal(t, "nullify", a.Transform)
		require.NotContains(t, a.Why+a.Problem, v)
		_, err = conn.Exec(ctx, "TRUNCATE preferences")
		require.NoError(t, err)
	}
	// Case variants of real locales give exactly 2,000 distinct values
	// under bytewise comparison, then one more valid value.
	_, err := conn.Exec(ctx, `INSERT INTO preferences
 SELECT (CASE WHEN i&1=0 THEN 'e' ELSE 'E' END) ||
        (CASE WHEN i&2=0 THEN 'n' ELSE 'N' END) ||
        (CASE WHEN i&4=0 THEN '-' ELSE '_' END) ||
        (CASE WHEN i&8=0 THEN 'l' ELSE 'L' END) ||
        (CASE WHEN i&16=0 THEN 'a' ELSE 'A' END) ||
        (CASE WHEN i&32=0 THEN 't' ELSE 'T' END) ||
        (CASE WHEN i&64=0 THEN 'n' ELSE 'N' END) ||
        (CASE WHEN i&128=0 THEN '-' ELSE '_' END) ||
        (CASE WHEN i&256=0 THEN 'u' ELSE 'U' END) ||
        (CASE WHEN i&512=0 THEN 's' ELSE 'S' END)
 FROM generate_series(0,999) i;
 INSERT INTO preferences SELECT translate(locale,'uUsS','gGbB') FROM preferences;`)
	require.NoError(t, err)
	require.Equal(t, int64(2000), queryOne(t, conn, "SELECT count(DISTINCT locale) FROM preferences"))
	require.Equal(t, masking.PreserveTransform, decision().Transform)
	_, err = conn.Exec(ctx, "INSERT INTO preferences VALUES ('de-DE')")
	require.NoError(t, err)
	require.Equal(t, "nullify", decision().Transform)
}

func TestVocabularyRechecksOldDraft(t *testing.T) {
	old := masking.Rule{Table: "public.items", Column: "country_code", Transform: "preserve",
		Why: "Every sampled value is a country code from its standard set, which the application parses, so a generated value would not be a member; a country code names a convention, not a person."}
	require.Equal(t, "nullify", reviewDecision(t, "country_code", []string{"US", "Ann"}, old).Transform)
	old.Why = "Reviewed by the application owner."
	require.Equal(t, "preserve", reviewDecision(t, "country_code", []string{"US"}, old).Transform)
}

func TestVocabularyProbeFailure(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE VIEW slow_codes AS SELECT 'US'::text AS country_code FROM pg_sleep(0.2);
CREATE VIEW bad_codes AS SELECT (1/(i-i))::text AS country_code FROM generate_series(1,1) i;`)
	defer done()
	for _, name := range []string{"slow_codes", "bad_codes"} {
		p := masking.NewPostgresProber(conn)
		if name == "slow_codes" {
			p = masking.NewPostgresProberWithTimeout(conn, 30*time.Millisecond)
		}
		tables := []masking.Table{tableOf("public", name, textCol("country_code"))}
		a := assignIn(t, nil, p, tables, "public", name, "country_code")
		require.Equal(t, "nullify", a.Transform)
		require.Equal(t, name == "slow_codes", strings.Contains(a.Why, "The full column check timed out."))
		require.NotContains(t, a.Why+a.Problem, "US")
		require.NotContains(t, a.Why+a.Problem, "division by zero")
		// A failed proof must also leave the connection usable.
		require.Equal(t, int64(1), queryOne(t, conn, "SELECT 1"))
	}
	slow := []masking.Table{tableOf("public", "slow_codes", textCol("country_code"))}
	a := assignIn(t, nil, masking.NewPostgresProber(conn), slow, "public", "slow_codes", "country_code")
	require.Equal(t, masking.PreserveTransform, a.Transform)
}
