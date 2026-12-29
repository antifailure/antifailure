package masking_test

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func TestKeptFactsForEveryTransform(t *testing.T) {
	all := masking.KeptFacts{Null: true, Empty: true, Equal: true, Different: true, Length: true, CharacterKinds: true, Smallest: true, Biggest: true}
	shape := masking.KeptFacts{Null: true, Empty: true, Equal: true, Different: true, Length: true, CharacterKinds: true}
	text := masking.KeptFacts{Null: true, Empty: true, Equal: true}
	apart := masking.KeptFacts{Null: true, Empty: true, Equal: true, Different: true}
	folded := masking.KeptFacts{Null: true, Empty: true, Equal: true, Different: true, CaseFolded: true}
	constant := masking.KeptFacts{Null: true, Equal: true}
	prose := masking.KeptFacts{Null: true, Empty: true, Equal: true, Length: true}
	want := map[string]masking.KeptFacts{
		"address": text, "city": text, "company": text, "credit_card": text,
		"date_shift": text, "domain": folded, "email": folded, "empty_json": constant,
		"empty_list": constant, "empty_string": constant, "first_name": text,
		"free_text": prose, "hash_hex": text, "int_fpe": text, "ip": text,
		"last_name": text, "name": text, "nullify": {}, "numeric_noise": text,
		"phone": prose, "postcode": prose, "prefixed_id": text, "preserve": all,
		"region": text, "repository": text, "string_fpe": prose, "string_remap": apart,
		"url": text, "username": text, "uuid_remap": folded,
	}
	for _, name := range masking.Names() {
		require.Contains(t, want, name, "classify every new transform")
		require.Equal(t, want[name], masking.Assignment{Transform: name}.KeptFacts(), name)
		delete(want, name)
	}
	require.Empty(t, want, "the test names an unregistered transform")
	for name, facts := range map[string]masking.KeptFacts{
		shapeMode: shape, "each:email": constant, "matches:^[A-Z]{3}$": constant,
		"unrecognised": {}, "each:unknown": {}, "matches:[": {}, "": {},
	} {
		require.Equal(t, facts, masking.Assignment{Transform: name}.KeptFacts(), name)
	}
	require.Equal(t, prose, masking.Assignment{Transform: "hash_hex", Column: masking.ColumnInfo{SQLType: "varchar(128)"}}.KeptFacts())
	require.Equal(t, text, masking.Assignment{Transform: "hash_hex", Column: masking.ColumnInfo{SQLType: "varchar(129)"}}.KeptFacts())
	require.Empty(t, masking.Assignment{Transform: shapeMode, Problem: "refused"}.KeptFacts())
	require.Empty(t, masking.Assignment{Transform: "preserve", Column: masking.ColumnInfo{Generated: true}}.KeptFacts())
	require.Equal(t, all, masking.Assignment{Column: masking.ColumnInfo{Type: "integer"}}.KeptFacts())
}

// A migration that shortens a column fails on the copy only if it fails on the real
// values. So a replacement may never be longer than what it replaces.
func TestKeptLengthOfRealValues(t *testing.T) {
	plain := []string{"+1 713 555 0142 ext 20418", "(713) 555-0142", "5550142", "12", "SW1A 1AA", "77005-1892",
		"Ünïcode Straße 7", "東京都 千代田区 1-1", "e\u0301 x 12345678", "x y tel fax", "\t+4915112345678\n", "{not json 5551234567"}
	inJSON := []string{`{"home": "+14155550132", "fax": null}`, `["\u0041\u00e9 4155550132", "a\/b"]`,
		`{"Ann Lee": {"phone": 4155550132, "note": "say \"hi\""}}`, `{"t": "\ud83d\ude00 12345678"}`, `{"x": "{\"y\": \"4155550132\"}"}`}
	for _, name := range []string{"phone", "postcode", "string_fpe"} {
		require.True(t, masking.Assignment{Transform: name}.KeptFacts().Length)
		for _, table := range []string{"a", "b", "c", "d", "e"} {
			for _, v := range plain {
				got := apply(t, name, col(table, "v"), v)
				require.Equal(t, utf8.RuneCountInString(v), utf8.RuneCountInString(got), "%s: %q became %q", name, v, got)
			}
			for _, v := range inJSON {
				got := apply(t, name, col(table, "v"), v)
				require.LessOrEqual(t, utf8.RuneCountInString(got), utf8.RuneCountInString(v), "%s: %q became %q", name, v, got)
			}
		}
	}
}

func TestKeptFactsOfShortText(t *testing.T) {
	seen := map[string]bool{}
	for i := range 20000 {
		seen[apply(t, "string_remap", col("items", "code"), strconv.Itoa(i))] = true
	}
	require.Len(t, seen, 20000)
}

func TestKeptFactsOfAnEmail(t *testing.T) {
	seen := map[string]bool{}
	for i := range 20000 {
		seen[apply(t, "email", col("users", "email"), "person"+strconv.Itoa(i)+"@shop.example")] = true
	}
	require.Len(t, seen, 20000)
	require.Equal(t, apply(t, "email", col("users", "email"), "Ann@shop.example"),
		apply(t, "email", col("users", "email"), "ann@shop.example"))
}

func TestKeptFactsFollowDatabaseWrites(t *testing.T) {
	got, plan := planWithSample(t, variedSample(), nil, textKeyTables("c")...)
	require.True(t, plan.Runnable())
	child := got["posts.user_id"]
	require.False(t, child.Rewrites())
	require.Equal(t, got["users.id"].KeptFacts(), child.KeptFacts())
	require.False(t, child.KeptFacts().Smallest)
	require.False(t, child.KeptFacts().Biggest)
}

func TestKeptFactsDoNotPromiseHashUniqueness(t *testing.T) {
	// A one character hex digest has only sixteen possible values.
	seen := map[string]bool{}
	for letter := 'a'; letter <= 'z'; letter++ {
		seen[apply(t, "hash_hex", col("items", "code"), string(letter))] = true
	}
	require.Less(t, len(seen), 26)
	require.False(t, masking.Assignment{Transform: "hash_hex"}.KeptFacts().Different)
	require.Len(t, apply(t, "hash_hex", col("items", "code"), strings.Repeat("a", 129)), 128)
}

func TestKeptFactsDescribeTheProvenFallback(t *testing.T) {
	table := tableOf("public", "items", textCol("serial"))
	table.Checks = []masking.Check{{Name: "serial_format", Definition: "CHECK (length(serial)>0)", Columns: []string{"serial"}}}
	p := variedSample()
	p.decide = func(_ []*string, _ bool) (masking.CheckResult, error) {
		return masking.CheckResult{OK: p.calls == 2}, nil
	}
	a := assignIn(t, nil, p, []masking.Table{table}, "public", "items", "serial")
	require.Equal(t, "free_text", a.Transform)
	require.True(t, a.KeptFacts().Length)
	require.False(t, a.KeptFacts().Different)
	require.Contains(t, a.Why, "Different values can become equal")
	require.NotContains(t, a.Why, "length can change")
}
