package masking_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func planOne(t *testing.T, rules []masking.Rule, tables ...masking.Table) (map[string]masking.Assignment, masking.Plan) {
	t.Helper()
	return planWithSample(t, nil, rules, tables...)
}

func planWithSample(t *testing.T, sample masking.CheckProber, rules []masking.Rule, tables ...masking.Table) (map[string]masking.Assignment, masking.Plan) {
	t.Helper()
	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	if sample != nil {
		rs = rs.Probing(sample)
	}
	assignments := rs.WithDeferredKeys().Assign(tables)
	out := map[string]masking.Assignment{}
	for _, a := range assignments {
		out[a.Table.Name+"."+a.Column.Name] = a
	}
	return out, masking.BuildPlan(tables, assignments, "h")
}

// Every type that can hold what somebody wrote, NOT NULL, with a name no rule
// knows. Not one of them is copied.
func TestUnknownText_IsReplacedWhateverItsType(t *testing.T) {
	for _, tc := range []struct {
		col  masking.ColumnInfo
		want string
	}{
		{masking.ColumnInfo{Type: "text"}, "string_remap:shape"},
		{masking.ColumnInfo{Type: "character varying", SQLType: "character varying(20)"}, "string_remap:shape"},
		{masking.ColumnInfo{Type: "character", SQLType: "character(3)"}, "string_remap:shape"},
		{masking.ColumnInfo{Type: "USER-DEFINED", SQLType: "public.citext"}, "string_remap:shape"},
		{masking.ColumnInfo{Type: "USER-DEFINED", SQLType: "handle", Category: "S"}, "string_remap:shape"},
		{masking.ColumnInfo{Type: "xml"}, "free_text"},
		{masking.ColumnInfo{Type: "jsonb"}, "empty_json"},
		{masking.ColumnInfo{Type: "bytea"}, "hash_hex"},
		{masking.ColumnInfo{Type: "USER-DEFINED", SQLType: "hstore"}, "empty_string"},
		{masking.ColumnInfo{Type: "tsvector", SQLType: "tsvector"}, "empty_string"},
		{masking.ColumnInfo{Type: "inet"}, "ip"},
		{masking.ColumnInfo{Type: "ARRAY", SQLType: "text[]"}, "each:free_text"},
		{masking.ColumnInfo{Type: "ARRAY", SQLType: "character(3)[]"}, "each:free_text"},
		{masking.ColumnInfo{Type: "ARRAY", SQLType: "public.citext[]"}, "each:free_text"},
		{masking.ColumnInfo{Type: "ARRAY", SQLType: "jsonb[]"}, "empty_list"},
		{masking.ColumnInfo{Type: "ARRAY", SQLType: "bytea[]"}, "empty_list"},
		{masking.ColumnInfo{Type: "text", Unique: true, InUnique: true}, "string_remap:shape"},
		{masking.ColumnInfo{Type: "text", InUnique: true}, "string_remap:shape"},
	} {
		c := tc.col
		c.Name = "thing"
		got, plan := planWithSample(t, variedSample(), nil, tableOf("public", "t", c))
		a := got["t.thing"]
		require.Equal(t, tc.want, a.Transform, "%s %s", c.Type, c.SQLType)
		require.Empty(t, a.Problem, "%s %s", c.Type, c.SQLType)
		require.Empty(t, plan.CopiedUnchanged(), "%s %s", c.Type, c.SQLType)
	}
}

// With nothing safe to write, the plan stops by name.
func TestUnknownText_WithNoSafeReplacementIsRefusedAndNotCopied(t *testing.T) {
	for _, c := range []masking.ColumnInfo{
		{Type: "jsonb", Unique: true, InUnique: true},
		{Type: "USER-DEFINED", SQLType: "address_type", Category: "C"},
		{Type: "text", SQLType: "short_name", Domain: true, Category: "S"},
		{Type: "USER-DEFINED", SQLType: "hstore", Unique: true, InUnique: true},
	} {
		c.Name = "thing"
		got, plan := planOne(t, nil, tableOf("public", "t", c))
		require.False(t, plan.Runnable(), c.SQLType)
		require.NotEmpty(t, got["t.thing"].Problem, c.SQLType)
		require.Contains(t, masking.DescribeProblems(plan.Problems), "public.t.thing", c.SQLType)
		require.Empty(t, plan.CopiedUnchanged(), c.SQLType)

		_, kept := planOne(t, []masking.Rule{{Table: "t", Column: "thing", Transform: "preserve", Why: "mine"}}, tableOf("public", "t", c))
		require.True(t, kept.Runnable(), "a rule that keeps the column keeps it")
	}
}

// Numbers, dates and shapes are as they were: listed or structural, not refused.
func TestUnknownText_LeavesTypesThatHoldNoTextAlone(t *testing.T) {
	for _, c := range []masking.ColumnInfo{
		{Type: "integer"}, {Type: "date"}, {Type: "boolean"},
		{Type: "ARRAY", SQLType: "integer[]"},
		{Type: "ARRAY", SQLType: "timestamp with time zone[]"},
		{Type: "ARRAY", SQLType: "mood[]", Enum: true},
		{Type: "USER-DEFINED", SQLType: "geometry(Point,4326)", Category: "U"},
		{Type: "int4range", SQLType: "int4range", Category: "R"},
	} {
		c.Name = "thing"
		got, plan := planOne(t, nil, tableOf("public", "t", c))
		require.True(t, plan.Runnable(), c.SQLType)
		require.False(t, got["t.thing"].Rewrites(), c.SQLType)
	}
}

func TestUnknownText_TheOtherStoresToo(t *testing.T) {
	for _, tc := range []struct{ engine, typ, want string }{
		{"mysql", "varchar(255)", "free_text"},
		{"mysql", "varbinary(32)", "hash_hex"},
		{"mysql", "json", "empty_json"},
		{"clickhouse", "String", "free_text"},
		{"clickhouse", "LowCardinality(String)", "free_text"},
		{"clickhouse", "Array(String)", "empty_list"},
		{"clickhouse", "Map(String, String)", "empty_list"},
	} {
		tb := tableOf("db", "t", masking.ColumnInfo{Name: "thing", Type: tc.typ, SQLType: tc.typ})
		tb.Engine, tb.PrimaryKey = tc.engine, []string{"id"}
		got, plan := planOne(t, nil, tb)
		require.Equal(t, tc.want, got["t.thing"].Transform, "%s %s", tc.engine, tc.typ)
		require.True(t, plan.Runnable(), "%s %s: %s", tc.engine, tc.typ, masking.DescribeProblems(plan.Problems))
	}
	tb := tableOf("db", "t", masking.ColumnInfo{Name: "thing", Type: "Tuple(String, UInt8)"})
	tb.Engine, tb.PrimaryKey = "clickhouse", []string{"id"}
	_, plan := planOne(t, nil, tb)
	require.False(t, plan.Runnable(), "a tuple that holds a string is not copied")
}

// A migration tool's own names are kept, and only in a table that is its own.
func TestMigrationLedger_IsKeptAndNothingElseUnderThatName(t *testing.T) {
	col := func(n, typ string) masking.ColumnInfo { return masking.ColumnInfo{Name: n, Type: typ} }
	prisma := tableOf("public", "_prisma_migrations", col("id", "character varying"), col("checksum", "character varying"),
		col("migration_name", "character varying"), col("logs", "text"), col("started_at", "timestamp with time zone"))
	got, _ := planWithSample(t, variedSample(), nil, prisma)
	require.Equal(t, "preserve", got["_prisma_migrations.migration_name"].Transform)
	require.Equal(t, "free_text", got["_prisma_migrations.logs"].Transform, "the log of a failed migration can hold a row")

	prisma.Columns = append(prisma.Columns, col("requested_by", "text"))
	got, _ = planWithSample(t, variedSample(), nil, prisma)
	require.Equal(t, "string_remap:shape", got["_prisma_migrations.migration_name"].Transform, "a customer's own table that only has the name")

	ledger := tableOf("public", "migrations", col("id", "integer"), col("name", "text"))
	got, _ = planOne(t, nil, ledger)
	require.Equal(t, "preserve", got["migrations.name"].Transform)

	other := tableOf("public", "migrations", col("id", "integer"), col("name", "text"), col("destination", "text"))
	got, _ = planWithSample(t, variedSample(), nil, other)
	require.Equal(t, "name", got["migrations.name"].Transform, "a table about birds is not a migration tool's")
	require.Equal(t, "string_remap:shape", got["migrations.destination"].Transform)

	got, _ = planOne(t, []masking.Rule{{Table: "migrations", Column: "name", Transform: "hash_hex", Why: "mine"}}, ledger)
	require.Equal(t, "hash_hex", got["migrations.name"].Transform, "a written rule still wins")
}

func textKeyTables(onUpdate string) []masking.Table {
	ref := masking.Reference{Constraint: "posts_user_fk", Child: "public.posts", ChildColumns: []string{"user_id"},
		Parent: "public.users", ParentColumns: []string{"id"}, OnUpdate: onUpdate, OnDelete: "a"}
	users := tableOf("public", "users", masking.ColumnInfo{Name: "id", Type: "text", Unique: true, InUnique: true})
	users.PrimaryKey, users.ReferencedBy = []string{"id"}, []masking.Reference{ref}
	posts := tableOf("public", "posts", masking.ColumnInfo{Name: "user_id", Type: "text", ForeignKey: "public.users.id"})
	posts.References = []masking.Reference{ref}
	return []masking.Table{users, posts}
}

func TestTextKeys_StayJoined(t *testing.T) {
	got, plan := planWithSample(t, variedSample(), nil, textKeyTables("a")...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.Equal(t, "string_remap:shape", got["users.id"].Transform)
	require.Equal(t, got["users.id"].Transform, got["posts.user_id"].Transform)
	require.Equal(t, got["users.id"].Link, got["posts.user_id"].Link)

	got, plan = planWithSample(t, variedSample(), nil, textKeyTables("c")...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.True(t, got["users.id"].Rewrites())
	require.False(t, got["posts.user_id"].Rewrites(), "the database cascades the new value, and a second write would break the key")
	require.Contains(t, got["posts.user_id"].Why, "CASCADE")

	keep := []masking.Rule{{Table: "users", Column: "id", Transform: "preserve", Why: "opaque"}}
	for _, action := range []string{"a", "c"} {
		got, plan = planOne(t, keep, textKeyTables(action)...)
		require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
		require.False(t, got["posts.user_id"].Rewrites(), "it holds the value its parent keeps")
	}

	_, plan = planOne(t, nil, textKeyTables("r")...)
	require.False(t, plan.Runnable(), "a key that cannot be replaced is refused by name")
	require.Contains(t, masking.DescribeProblems(plan.Problems), "public.users.id")
}

// Only a validated key of one column proves that the child holds its parent's
// value. Anything else can sit on typed text, and is refused and not kept.
func TestTextKeys_AKeyThatProvesNothingIsRefusedAndNotKept(t *testing.T) {
	keep := []masking.Rule{{Table: "users", Column: "id", Transform: "preserve", Why: "opaque"}}
	for name, change := range map[string]func(r *masking.Reference){
		"not valid": func(r *masking.Reference) { r.NotValid = true },
		"composite": func(r *masking.Reference) {
			r.ChildColumns, r.ParentColumns = []string{"user_id", "n"}, []string{"id", "n"}
		},
	} {
		for _, onUpdate := range []string{"a", "c"} {
			for _, rules := range [][]masking.Rule{keep, nil} {
				if rules == nil && onUpdate == "a" {
					continue // the parent is refused, or the two are paired
				}
				tables := textKeyTables(onUpdate)
				change(&tables[0].ReferencedBy[0])
				change(&tables[1].References[0])
				got, plan := planOne(t, rules, tables...)
				require.False(t, plan.Runnable(), "%s %s", name, onUpdate)
				require.Contains(t, got["posts.user_id"].Problem, "af mask decide public.posts.user_id preserve", "%s %s", name, onUpdate)
				require.Empty(t, plan.CopiedUnchanged(), "%s %s", name, onUpdate)
			}
		}
	}
}

// One that accepts NULL is emptied instead, which copies nothing and stops nobody.
func TestTextKeys_ANullableKeyThatProvesNothingIsEmptied(t *testing.T) {
	keep := []masking.Rule{{Table: "users", Column: "id", Transform: "preserve", Why: "opaque"}}
	tables := textKeyTables("a")
	tables[1].Columns[0].Nullable = true
	tables[0].ReferencedBy[0].NotValid, tables[1].References[0].NotValid = true, true
	got, plan := planOne(t, keep, tables...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.Equal(t, "nullify", got["posts.user_id"].Transform)
}

// The report names what was replaced. A child of a kept key was not.
func TestReplacedByDefault_LeavesOutTheChildOfAKeptKey(t *testing.T) {
	tables := textKeyTables("a")
	tables[1].Columns = append(tables[1].Columns, masking.ColumnInfo{Name: "title", Type: "text"})
	keep := []masking.Rule{{Table: "users", Column: "id", Transform: "preserve", Why: "opaque"}}
	got, plan := planOne(t, keep, tables...)
	require.False(t, got["posts.user_id"].Rewrites())
	require.Equal(t, []string{"public.posts.title"}, plan.ReplacedByDefault())
}

// One golden, one key: a value has one replacement. Another key has another.
func TestStringRemap_IsStableUnderOneKeyAndDependsOnIt(t *testing.T) {
	tr, _ := masking.Lookup("string_remap")
	other, err := masking.NewKeyFromBytes([]byte("another-project-key-for-masking-0"))
	require.NoError(t, err)
	for _, in := range []string{"us", "cln8x2a4f0000qw08h3k5d7e9"} {
		require.Equal(t, remap(t, in), remap(t, in))
		out, err := tr.Apply(other, masking.Column{Schema: "public", Table: "t", Name: "c"}, &in)
		require.NoError(t, err)
		require.NotEqual(t, remap(t, in), *out)
	}
}

func remap(t *testing.T, in string) string {
	t.Helper()
	tr, ok := masking.Lookup("string_remap")
	require.True(t, ok)
	out, err := tr.Apply(testKey(t), masking.Column{Schema: "public", Table: "t", Name: "c"}, &in)
	require.NoError(t, err)
	return *out
}

// A unique index is checked row by row, so a replacement must differ from every
// other replacement and from every value that is still there.
func TestStringRemap_MeetsNoOtherValueHoweverShort(t *testing.T) {
	taken := map[string]string{}
	var all []string
	for a := 'a'; a <= 'z'; a++ {
		all = append(all, string(a), strings.ToUpper(string(a)))
		for b := 'a'; b <= 'z'; b++ {
			all = append(all, string(a)+string(b))
		}
	}
	for i := range 1000 {
		all = append(all, fmt.Sprintf("%03d", i), fmt.Sprintf("K-%03d", i), fmt.Sprintf("INV-2026-%09d", i))
	}
	all = append(all, "--", "...")
	for _, v := range all {
		taken[v] = v
	}
	for _, v := range all {
		out := remap(t, v)
		require.Empty(t, taken[out], "%q became %q, which %q has", v, out, taken[out])
		taken[out] = v
	}
	require.Equal(t, "", remap(t, ""))
	require.Len(t, remap(t, "cln8x2a4f0000qw08h3k5d7e9"), 25, "a long value keeps its length")
}

func TestUnknownText_AUniqueCodeWithNoRoomIsRefusedUnlessItsKeyIsKept(t *testing.T) {
	ref := masking.Reference{Constraint: "fk", Child: "public.prices", ChildColumns: []string{"country"},
		Parent: "public.countries", ParentColumns: []string{"code"}, OnUpdate: "a", OnDelete: "a"}
	code := func(name string) masking.ColumnInfo {
		return masking.ColumnInfo{Name: name, Type: "character", SQLType: "character(2)", Unique: name == "code", InUnique: true, ForeignKey: map[string]string{"country": "public.countries.code"}[name]}
	}
	countries, prices := tableOf("public", "countries", code("code")), tableOf("public", "prices", code("country"))
	countries.ReferencedBy, prices.References = []masking.Reference{ref}, []masking.Reference{ref}

	_, plan := planOne(t, nil, countries, prices)
	require.False(t, plan.Runnable())
	require.Contains(t, masking.DescribeProblems(plan.Problems), "af mask decide public.countries.code preserve")

	keep := []masking.Rule{{Table: "countries", Column: "code", Transform: "preserve", Why: "ISO codes"}}
	got, plan := planOne(t, keep, countries, prices)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.False(t, got["prices.country"].Rewrites())
}

func TestStringRemap_LeavesNoLetterOfAnyScript(t *testing.T) {
	for _, in := range []string{
		"Jane Doe, 4 Elm Street", "Zoë Müller", "Иван Петров", "山田太郎", "Ελένη Παπαδοπούλου", "ದೀಪಾ ರಾವ್ ಬೆಂಗಳೂರು", "محمد عبد الرحمن", "नेहा शर्मा मुंबई दिल्ली", "Lê Thị Ánh Tuyết",
		"invoice 20261234567890 for दीपिका पादुकोण",
	} {
		out := remap(t, in)
		for _, word := range strings.Fields(in) {
			if len([]rune(word)) > 2 {
				require.NotContains(t, out, word, in)
			}
		}
	}
	require.NotEqual(t, remap(t, "cln8x2a4f0000qw08h3k5d7e9"), remap(t, "cln8x2a4f0001qw08h3k5d7e9"))
}

func TestEmptyList_WritesTheListItsStoreReads(t *testing.T) {
	tr, ok := masking.Lookup("empty_list")
	require.True(t, ok)
	for in, want := range map[string]string{`{"a","b"}`: "{}", "['a','b']": "[]", "{'k':'v'}": "{}", "[0:1]={a,b}": "{}"} {
		out, err := tr.Apply(testKey(t), masking.Column{Name: "c"}, &in)
		require.NoError(t, err)
		require.Equal(t, want, *out, in)
	}
}
