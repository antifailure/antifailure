package masking

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestShapePlanMemoryLimit(t *testing.T) {
	for _, tc := range []struct {
		rows   int64
		unique bool
		want   string
	}{
		{-1, true, "string_remap"},
		{0, true, shapeRemap},
		{maxShapeRows, true, shapeRemap},
		{maxShapeRows + 1, true, "string_remap"},
		{100_000_000, true, "string_remap"},
		{-1, false, shapeRemap},
		{100_000_000, false, shapeRemap},
	} {
		for _, declared := range []bool{false, true} {
			var rules []Rule
			if declared {
				rules = []Rule{{Table: "items", Column: "sku", Transform: shapeRemap, Why: "saved draft"}}
			}
			rs, err := NewRuleSet(rules)
			require.NoError(t, err)
			tables := []Table{{Schema: "public", Name: "items", Rows: tc.rows, PrimaryKey: []string{"id"}, Columns: []ColumnInfo{
				{Name: "id", Type: "integer"}, {Name: "sku", Type: "text", InUnique: tc.unique},
			}}}
			assignments := rs.Probing(shapeTestProbe{}).Assign(tables)
			plan := BuildPlan(tables, assignments, "test")
			require.True(t, plan.Runnable(), DescribeProblems(plan.Problems))
			a := assignments[1]
			require.Equal(t, tc.want, a.Transform)
			if tc.want == shapeRemap {
				require.Equal(t, `shape/"public"."items"."sku"`, a.Link)
			} else {
				require.Equal(t, tc.want, a.Link)
			}
			require.False(t, a.KeptFacts().Length)
			require.False(t, a.KeptFacts().CharacterKinds)
			tp := readWhole(plan.Tables[0])
			if tc.unique && tc.want == shapeRemap {
				require.Zero(t, tp.ChunkSize)
			} else {
				require.Equal(t, DefaultChunkSize, tp.ChunkSize)
			}
			if tc.want == "string_remap" {
				require.Contains(t, a.Why, "length")
				require.Contains(t, a.Why, "digits can become letters")
			}
		}
	}
}

func TestShapePrivateNames(t *testing.T) {
	rs, err := NewRuleSet(nil)
	require.NoError(t, err)
	for _, name := range []string{
		"health", "mentalHealthStatus", "religion", "political_views", "sex", "sexual_orientation",
		"ethnic_origin", "criminalRecord", "trade_union", "annual_income", "race", "disability",
		"marital", "nationality", "citizen", "citizenship", "pregnancy", "medication", "allergy",
		"blood", "HIV", "genetic", "biometric", "caste", "tribe", "immigration", "veteran",
		"userHIVStatus", "foodAllergies", "unionizedAtTime",
	} {
		for _, nullable := range []bool{true, false} {
			c := ColumnInfo{Name: name, Type: "text", Nullable: nullable}
			a := rs.Probing(shapeTestProbe{}).Assign([]Table{{Schema: "public", Name: "items", Columns: []ColumnInfo{c}}})[0]
			want := "free_text"
			if nullable {
				want = "nullify"
			}
			require.Equal(t, want, a.Transform, name)
			require.Contains(t, a.Why, "sensitive")
			require.False(t, a.KeptFacts().CharacterKinds)
		}
	}
}

func TestShapeShortVocabulary(t *testing.T) {
	for _, tc := range []struct {
		sample string
		hide   bool
	}{
		{"yes no yes", true}, {"1 100", true}, {"是 否", true}, {"red 青", true},
		{"no no", true}, {"on up", true}, {"low medium high", true},
		{"a bb ccc dddd eeeee ffffff", false}, {"a b c d e f g h", false}, {"a b c d e f a a a a a a a", true},
	} {
		var values []*string
		for _, word := range strings.Fields(tc.sample) {
			values = append(values, &word)
		}
		require.Equal(t, tc.hide, fewValues(shapeCounts(values)))
	}
}

type shapeTestProbe struct{ patternTestProber }

func (shapeTestProbe) Sample(context.Context, Table, ColumnInfo, int) ([]*string, error) {
	var values []*string
	for i := range 32 {
		values = append(values, str(fmt.Sprintf("A%d", i)))
	}
	return values, nil
}

func TestShapeWholeWords(t *testing.T) {
	for _, name := range []string{"trace", "embrace_id", "reunion", "original_value", "sussex", "bloodhound", "archive", "tribeck", "veterinary"} {
		require.False(t, privateTextName(name), name)
		rs, err := NewRuleSet(nil)
		require.NoError(t, err)
		a := rs.Probing(shapeTestProbe{}).Assign([]Table{{Schema: "public", Name: "items", Columns: []ColumnInfo{{Name: name, Type: "text", Nullable: true}}}})[0]
		require.Equal(t, shapeRemap, a.Transform, name)
	}
}

func TestShapeQuery(t *testing.T) {
	q := shapeQuery(Table{Schema: "public", Name: "items", PrimaryKey: []string{"id"}}, ColumnInfo{Name: "sku"})
	require.Equal(t, 2, strings.Count(q, `WHERE "sku" IS NOT NULL ORDER BY`))
	require.Contains(t, q, "pg_partition_tree")
	require.Contains(t, q, "WHERE isleaf")
	require.Contains(t, q, "pg_relation_size(relid)")
	require.Contains(t, q, "tableoid = pages.relid")
	require.Contains(t, q, "tableoid, ctid,")
	require.NotContains(t, q, ") UNION ALL (")
}

func TestShapeBlocksRealFormats(t *testing.T) {
	key, err := NewKeyFromBytes([]byte("test-shape-retry-key"))
	require.NoError(t, err)
	tr, _ := Lookup(shapeRemap)
	c := Column{Link: shapeRemap}
	for _, s := range []string{"test@example.test", "4111111111111111", "4242 4242 4242 4242", "+14155550123", "+1 (415) 555 0123", "415-555-0123"} {
		result, err := tr.Apply(key, c, &s)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotEqual(t, s, *result)
		require.False(t, unsafeShape(*result))
		require.Regexp(t, "^[a-z]{16}$", *result)
	}
	s := "ABC-234"
	result, err := tr.Apply(key, c, &s)
	require.NoError(t, err)
	require.NotEqual(t, s, *result)
}

func TestShapeRetryIsOneToOne(t *testing.T) {
	for _, prefix := range []string{"", "PO"} {
		checkShapeRetry(t, prefix)
	}
}

func checkShapeRetry(t *testing.T, prefix string) {
	t.Helper()
	// Follow a 16 digit shape for ten steps, including
	// candidates the first draw would have turned into a valid card.
	key, err := NewKeyFromBytes([]byte("test-shape-retry-key"))
	require.NoError(t, err)
	c := Column{Link: shapeRemap, codePrefix: prefix}
	tr, _ := Lookup(shapeRemap)
	sub := key.Sub(c)
	retried := 0
	for i := 0; i < 50; i++ {
		start := fmt.Sprintf("410000000000-%04d", i)
		if prefix != "" {
			start = prefix + "-" + start
		}
		seen := map[string]bool{}
		v := start
		for j := 0; j < 10; j++ {
			next := remapShape(sub, v, len(prefix))
			got, err := tr.Apply(key, c, &v)
			if unsafeShape(v) {
				require.NoError(t, err)
				require.NotNil(t, got)
				require.False(t, numberedCode.MatchString(*got))
				require.False(t, unsafeShape(*got))
				require.NotEqual(t, v, *got)
			} else {
				require.NoError(t, err)
				require.False(t, unsafeShape(*got))
				require.NotEqual(t, v, *got)
				require.True(t, strings.HasPrefix(*got, prefix))
				require.False(t, seen[*got])
				seen[*got] = true
				again, err := tr.Apply(key, c, &v)
				require.NoError(t, err)
				require.Equal(t, *got, *again)
				if unsafeShape(next) {
					retried++
					require.NotEqual(t, next, *got)
				}
			}
			v = next
		}
		require.NotEqual(t, start, v)
	}
	require.Positive(t, retried)
}
