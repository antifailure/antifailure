package masking_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

const shapeMode = "string_remap:shape"

func TestPlainTextPlan(t *testing.T) {
	for _, c := range []masking.ColumnInfo{
		{Type: "text"},
		{Type: "character varying", SQLType: "character varying(2)", Unique: true},
		{Type: "character", SQLType: "character(1)"},
		{Type: "USER-DEFINED", SQLType: "public.citext"},
		{Type: "text", SQLType: "public.ticket", Domain: true},
		{Type: "USER-DEFINED", SQLType: "public.label", Domain: true, Category: "S"},
	} {
		for _, nullable := range []bool{true, false} {
			c.Name, c.Nullable = "serial", nullable
			tables := []masking.Table{tableOf("public", "items", c)}
			a := assignIn(t, nil, variedSample(), tables, "public", "items", "serial")
			require.Empty(t, a.Problem)
			require.Equal(t, shapeMode, a.Transform)
			require.Equal(t, `shape/"public"."items"."serial"`, a.Link)
			require.True(t, a.Rewrites())
			for _, fact := range []string{"length", "punctuation", "repeat patterns"} {
				require.Contains(t, a.Why, fact)
			}
			tr, ok := masking.Lookup(a.Transform)
			require.True(t, ok)
			require.True(t, tr.PreservesUniqueness())
			require.Equal(t, shapeMode, tr.Name())
			require.Contains(t, a.Why, tr.Describe())
			col := masking.Column{Link: a.Link}
			key := testKey(t)
			got, err := tr.Apply(key, col, nil)
			require.NoError(t, err)
			require.Nil(t, got)
			for _, v := range []string{"", "Q", "界"} {
				got, err = tr.Apply(key, col, &v)
				require.NoError(t, err)
				require.NotNil(t, got)
				require.Equal(t, utf8.RuneCountInString(v), utf8.RuneCountInString(*got))
				if v != "" {
					require.NotEqual(t, v, *got)
				}
			}
		}
	}
}

func TestPlainTextProseAndPrivateShapes(t *testing.T) {
	for _, tc := range []struct {
		value    string
		nullable bool
		want     string
	}{
		{strings.Repeat("private sample ", 20), true, "nullify"},
		{strings.Repeat("private sample ", 20), false, "free_text"},
		{"private-sample@fixture.test", true, "nullify"},
		{"4111 1111 1111 1111", false, "free_text"},
	} {
		tables := []masking.Table{tableOf("public", "items", masking.ColumnInfo{Name: "memo", Type: "text", Nullable: tc.nullable})}
		a := assignIn(t, nil, sampling("X", tc.value), tables, "public", "items", "memo")
		require.Equal(t, tc.want, a.Transform)
		require.True(t, a.Rewrites())
		require.NotContains(t, a.Why+a.Problem+a.Link, tc.value)
		require.NotContains(t, a.Why, "repeat patterns")
	}
}

func TestPlainTextNumbersAndKinds(t *testing.T) {
	for _, v := range []string{
		"", "  ", "? /!", "0", "000", "-000", "+00", "0012", "  -0012 ", "+001.00", "-.50", ".0", "00.0", "1.2.3", "1,2", "001e+2", "1X2", "0e0", "0b1", "0o8", "0x2A", "0xG7", "0Y02", "1E3", "e", "E", "42x",
		"Ab-9/ 3", "ＡＦ１２", "山田太郎", "आकाश", "αβΓЖ", "École", "a\u0308", "7７٨", "١٢٣", "💡a!", "\t1\n",
		strings.Repeat("AB-7", 1500),
		"32767", "32768", "-32768", "-32769", "+002147483647", "2147483648", "-2147483648", "-2147483649",
		"9223372036854775807", "9223372036854775808", "-9223372036854775808", "-9223372036854775809",
	} {
		c := col("items", "serial")
		raw, blocked := masking.RawShapeForTest(testKey(t), c, v)
		checkPlainShape(t, v, raw)
		if blocked {
			tr, _ := masking.Lookup(shapeMode)
			got, err := tr.Apply(testKey(t), c, &v)
			require.Error(t, err)
			require.Nil(t, got)
			continue
		}
		got := apply(t, shapeMode, c, v)
		checkPlainShape(t, v, got)
	}
}

var plainDecimal = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[Ee][+-]?[0-9]+)?$`)

func checkPlainShape(t *testing.T, in, out string) {
	t.Helper()
	require.True(t, utf8.ValidString(out))
	x, y := []rune(in), []rune(out)
	require.Len(t, y, len(x))
	for i, r := range x {
		switch {
		case unicode.IsLower(r):
			require.True(t, unicode.IsLower(y[i]))
		case unicode.IsUpper(r):
			require.True(t, unicode.IsUpper(y[i]))
		case unicode.IsLetter(r):
			require.True(t, unicode.IsLetter(y[i]))
		case unicode.IsDigit(r):
			require.True(t, unicode.IsDigit(y[i]))
		case unicode.IsMark(r):
			require.True(t, unicode.IsMark(y[i]))
		default:
			require.Equal(t, r, y[i])
		}
	}
	a, b := strings.TrimSpace(in), strings.TrimSpace(out)
	require.Equal(t, plainDecimal.MatchString(a), plainDecimal.MatchString(b))
	for _, base := range []string{"0b", "0o", "0x"} {
		if strings.HasPrefix(strings.ToLower(a), base) {
			_, errA := strconv.ParseInt(a, 0, 64)
			_, errB := strconv.ParseInt(b, 0, 64)
			require.Equal(t, errA == nil, errB == nil)
		}
	}
	for _, bits := range []int{16, 32, 64} {
		_, errA := strconv.ParseInt(a, 10, bits)
		_, errB := strconv.ParseInt(b, 10, bits)
		require.Equal(t, errA == nil, errB == nil)
	}
	if plainDecimal.MatchString(a) {
		zeros := func(s string) int {
			s = strings.TrimLeft(s, "+-")
			return len(s) - len(strings.TrimLeft(s, "0"))
		}
		require.Equal(t, zeros(a), zeros(b))
	}
	if strings.IndexFunc(in, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) && r != '0' || unicode.IsMark(r) }) >= 0 {
		require.NotEqual(t, in, out)
	}
}

func TestPlainTextPermutation(t *testing.T) {
	tr, ok := masking.Lookup(shapeMode)
	require.True(t, ok)
	k := testKey(t)
	c := masking.Column{Link: shapeMode}
	seen := map[string]string{}
	rawSeen := map[string]string{}
	check := func(v string) {
		t.Helper()
		raw, blocked := masking.RawShapeForTest(k, c, v)
		checkPlainShape(t, v, raw)
		if prev, found := rawSeen[raw]; found {
			require.Equal(t, prev, v, "raw collision")
		}
		rawSeen[raw] = v
		got, err := tr.Apply(k, c, &v)
		if blocked {
			require.Error(t, err)
			require.Nil(t, got)
			return
		}
		require.NoError(t, err)
		require.NotNil(t, got)
		checkPlainShape(t, v, *got)
		if prev, found := seen[*got]; found {
			require.Equal(t, prev, v, "two inputs collided")
		}
		seen[*got] = v
		again, err := tr.Apply(k, c, &v)
		require.NoError(t, err)
		require.Equal(t, *got, *again)
	}
	for _, a := range "abcdefghijklmnopqrstuvwxyz" {
		check(string(a))
		for _, b := range "abcdefghijklmnopqrstuvwxyz" {
			check(string([]rune{a, b}))
		}
	}
	for i := range 1000 {
		check(fmt.Sprintf("%d", i))
		check(fmt.Sprintf("%03d", i))
		check(fmt.Sprintf("%dX%d", i/10, i%10))
	}
	rng := rand.New(rand.NewPCG(100, 2026))
	alphabet := []rune("aZbCeE120009+-. /éÉßαЖא安١\u0301")
	for i := range 12000 {
		v := make([]rune, 1+rng.IntN(32))
		for j := range v {
			if i%3 == 0 {
				v[j] = '0' + rune(rng.IntN(10))
			} else {
				v[j] = alphabet[rng.IntN(len(alphabet))]
			}
		}
		check(string(v))
	}
	require.Greater(t, len(seen), 10000)
}

func TestPlainTextSharesKeysAcrossColumns(t *testing.T) {
	as, plan := planWithSample(t, variedSample(), []masking.Rule{{Column: "sku", Transform: shapeMode, Link: "product"}, {Column: "item_ref", Transform: shapeMode, Link: "product"}}, tableOf("public", "items", textCol("sku")), tableOf("public", "orders", masking.ColumnInfo{Name: "item_ref", Type: "text", Nullable: true}))
	require.True(t, plan.Runnable())
	a, b := as["items.sku"], as["orders.item_ref"]
	input := "Été-ЖCatalog-001235"
	mask := func(key *masking.Key, a masking.Assignment, v string) string {
		tr, ok := masking.Lookup(a.Transform)
		require.True(t, ok)
		got, err := tr.Apply(key, masking.Column{Table: a.Table.Name, Name: a.Column.Name, Link: a.Link}, &v)
		require.NoError(t, err)
		require.NotNil(t, got)
		return *got
	}
	k := testKey(t)
	got := mask(k, a, input)
	require.Equal(t, got, mask(k, b, input))
	require.Equal(t, got+"  ", mask(k, b, input+"  "))
	require.Equal(t, strings.ToLower(got), mask(k, b, strings.ToLower(input)))
	other, err := masking.NewKeyFromBytes([]byte("different-test-project-key"))
	require.NoError(t, err)
	require.NotEqual(t, got, mask(other, a, input))
}

func TestPlainTextProbeErrorDoesNotExposeSample(t *testing.T) {
	const secret = "private-sample-not-for-errors"
	table := tableOf("public", "items", masking.ColumnInfo{Name: "serial", Type: "text"})
	table.Checks = []masking.Check{{Name: "limit_length", Definition: "CHECK (length(serial)>0)", Columns: []string{"serial"}}}
	p := &fakeProber{sample: func() ([]*string, error) { return nil, errors.New(secret) }}
	a := assignIn(t, nil, p, []masking.Table{table}, "public", "items", "serial")
	require.NotEmpty(t, a.Problem)
	require.NotContains(t, a.Problem+a.Link+a.Why, secret)
	require.Empty(t, masking.DraftRules([]masking.Table{table}, []masking.Assignment{a}))
}

func TestPlainTextKeyDoesNotOverridePersonalData(t *testing.T) {
	tables := textKeyTables("a")
	tables[1].Columns[0].Name = "email"
	tables[0].ReferencedBy[0].ChildColumns = []string{"email"}
	tables[1].References[0].ChildColumns = []string{"email"}
	got, plan := planWithSample(t, variedSample(), nil, tables...)
	require.Equal(t, "email", got["posts.email"].Transform)
	require.False(t, plan.Runnable())
	require.Contains(t, masking.DescribeProblems(plan.Problems), "public.users.id")
}

func variedSample() *fakeProber { return sampling(reviewCodes(32)...) }

func TestShapeNeedsEvidence(t *testing.T) {
	table := tableOf("public", "items", textCol("answer"))
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	for _, p := range []masking.CheckProber{nil, sampling(), sampling("", " ", "", "", "", "", "", "", ""),
		&fakeProber{sample: func() ([]*string, error) { return make([]*string, 16), nil }}, sampling("A", "B", "C", "D", "E", "F", "G")} {
		active := rs
		if p != nil {
			active = rs.Probing(p)
		}
		as := active.Assign([]masking.Table{table})
		require.Equal(t, "nullify", as[0].Transform)
		draft := masking.DraftRules([]masking.Table{table}, as)
		require.Len(t, draft, 1)
		require.Equal(t, "nullify", draft[0].Transform)
	}
	require.Equal(t, shapeMode, rs.Probing(variedSample()).Assign([]masking.Table{table})[0].Transform)
}

func TestShapeSavedRuleRechecked(t *testing.T) {
	tables := []masking.Table{tableOf("public", "items", textCol("answer"))}
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rules := masking.DraftRules(tables, rs.Probing(variedSample()).Assign(tables))
	require.Len(t, rules, 1)
	require.Equal(t, shapeMode, rules[0].Transform)
	rules[0].Link = "common"
	rules[0].SatisfiesChecks = true
	for _, p := range []masking.CheckProber{nil, sampling(), sampling("on", "up", "on", "up", "up", "up", "up", "up")} {
		a := assignIn(t, rules, p, tables, "public", "items", "answer")
		require.Equal(t, "nullify", a.Transform)
		require.False(t, a.KeptFacts().Null)
		require.Contains(t, a.Why, "saved")
	}
	a := assignIn(t, rules, variedSample(), tables, "public", "items", "answer")
	require.Equal(t, shapeMode, a.Transform)
	require.Equal(t, "common", a.Link)
	tables[0].Columns[0].Name = "patientHIVStatus"
	rules[0].Column = "patientHIVStatus"
	require.Equal(t, "nullify", assignIn(t, rules, variedSample(), tables, "public", "items", "patientHIVStatus").Transform)
	rules[0].Column = "email"
	tables[0].Columns[0].Name = "email"
	require.Equal(t, "email", assignIn(t, rules, variedSample(), tables, "public", "items", "email").Transform)
}

func TestShapeCodesNeedProof(t *testing.T) {
	for _, tc := range []struct {
		column string
		values []string
		check  bool
		want   string
	}{
		{"currency", []string{"USD", "EUR"}, false, "preserve"},
		{"country_code", []string{"GB", "US"}, false, "preserve"},
		{"status", []string{"ok", "no"}, true, "preserve"},
		{"status", []string{"ok", "no", "ok", "no", "ok", "no", "ok", "no"}, false, "nullify"},
		{"country_code", []string{"XY", "ZZ"}, false, "nullify"},
		{"answer", []string{"AA", "BB", "CC", "DD", "EE", "AA", "BB", "CC"}, false, "nullify"},
		{"answer", []string{"AA", "BB", "CC", "DD", "EE", "FF", "AA", "BB"}, false, "nullify"},
		{"answer", reviewCodes(30), false, shapeMode},
		{"health_status", []string{"ok", "no"}, true, "nullify"},
	} {
		table := tableOf("public", "items", textCol(tc.column))
		if tc.check {
			table.Checks = []masking.Check{{Name: "fixed", Columns: []string{tc.column}, Definition: "CHECK ((" + tc.column + " = ANY (ARRAY['ok'::text,'no'::text])))"}}
		}
		a := assignIn(t, nil, sampling(tc.values...), []masking.Table{table}, "public", "items", tc.column)
		require.Equal(t, tc.want, a.Transform, tc.column)
		require.Empty(t, a.Problem)
	}
}
