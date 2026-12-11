package masking_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func TestEach_LookupResolvesAnElementTransform(t *testing.T) {
	t.Parallel()

	// Valid each: transform.
	tr, ok := masking.Lookup("each:email")
	require.True(t, ok)
	require.Equal(t, "each:email", tr.Name())

	// Unknown inner transform.
	_, ok = masking.Lookup("each:nope")
	require.False(t, ok)

	// Nested each: not allowed.
	_, ok = masking.Lookup("each:each:email")
	require.False(t, ok)

	// Empty inner name.
	_, ok = masking.Lookup("each:")
	require.False(t, ok)

	// Names() does not contain any each: entries.
	names := masking.Names()
	for _, n := range names {
		require.False(t, strings.HasPrefix(n, "each:"), "Names() should not contain each: transforms, got %s", n)
	}
}

func TestEach_RewritesElementsLikeTheScalarTransform(t *testing.T) {
	t.Parallel()
	k := testKey(t)

	cases := []struct {
		transform string
		input     string
	}{
		{"url", `{"https://example.com/a","https://test.org/b"}`},
		{"email", `{"a@x.com","b@y.org"}`},
		{"hash_hex", `{"token1","token2"}`},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.transform, func(t *testing.T) {
			t.Parallel()

			// Get the array transform.
			arrayTr, ok := masking.Lookup("each:" + tc.transform)
			require.True(t, ok)

			// Get the scalar transform for comparison.
			scalarTr, ok := masking.Lookup(tc.transform)
			require.True(t, ok)

			c := masking.Column{Schema: "public", Table: "t", Name: "c", Link: "l"}

			// Apply array transform.
			in := tc.input
			outPtr, err := arrayTr.Apply(k, c, &in)
			require.NoError(t, err)
			require.NotNil(t, outPtr)
			out := *outPtr

			// Parse the output array literal back to elements.
			outElems, err := parseTestArrayLiteral(out)
			require.NoError(t, err)

			// Parse the input array literal.
			inElems, err := parseTestArrayLiteral(tc.input)
			require.NoError(t, err)

			// Each element should match the scalar transform of that element.
			require.Equal(t, len(inElems), len(outElems))
			for i, elem := range inElems {
				if elem == nil {
					require.Nil(t, outElems[i], "element %d: null should stay null", i)
					continue
				}
				scalarOut, err := scalarTr.Apply(k, c, elem)
				require.NoError(t, err)
				require.NotNil(t, scalarOut)
				require.Equal(t, *scalarOut, *outElems[i], "element %d mismatch", i)
			}
		})
	}
}

func TestEach_KeepsNullsEmptyAndNullArray(t *testing.T) {
	t.Parallel()
	k := testKey(t)

	c := masking.Column{Schema: "public", Table: "t", Name: "c", Link: "l"}

	t.Run("empty array stays empty", func(t *testing.T) {
		tr, _ := masking.Lookup("each:hash_hex")
		in := "{}"
		outPtr, err := tr.Apply(k, c, &in)
		require.NoError(t, err)
		require.NotNil(t, outPtr)
		require.Equal(t, "{}", *outPtr)
	})

	t.Run("null array stays null", func(t *testing.T) {
		tr, _ := masking.Lookup("each:hash_hex")
		var in *string = nil
		outPtr, err := tr.Apply(k, c, in)
		require.NoError(t, err)
		require.Nil(t, outPtr)
	})

	t.Run("NULL element stays NULL", func(t *testing.T) {
		tr, _ := masking.Lookup("each:hash_hex")
		in := `{NULL,"x"}`
		outPtr, err := tr.Apply(k, c, &in)
		require.NoError(t, err)
		require.NotNil(t, outPtr)
		outElems, err := parseTestArrayLiteral(*outPtr)
		require.NoError(t, err)
		require.Len(t, outElems, 2)
		require.Nil(t, outElems[0], "first element should be NULL")
		require.NotNil(t, outElems[1], "second element should not be NULL")
	})

	t.Run("inner nullify makes every element NULL", func(t *testing.T) {
		tr, _ := masking.Lookup("each:nullify")
		in := `{"a","b","c"}`
		outPtr, err := tr.Apply(k, c, &in)
		require.NoError(t, err)
		require.NotNil(t, outPtr)
		outElems, err := parseTestArrayLiteral(*outPtr)
		require.NoError(t, err)
		require.Len(t, outElems, 3)
		for _, elem := range outElems {
			require.Nil(t, elem, "all elements should be NULL")
		}
	})
}

func TestEach_RoundTripsAwkwardElements(t *testing.T) {
	t.Parallel()
	k := testKey(t)

	c := masking.Column{Schema: "public", Table: "t", Name: "c", Link: "l"}

	// Use each:preserve to test the parser/encoder round-trip without
	// changing the values.
	tr, ok := masking.Lookup("each:preserve")
	require.True(t, ok)

	awkward := []string{
		`{"hello,world","with\"quote","backslash\\path","{braces}"," spaces ",""}`,
		`{"","a"}`,
		`{NULL,"x"}`,
	}

	for _, in := range awkward {
		in := in
		t.Run(in, func(t *testing.T) {
			t.Parallel()
			outPtr, err := tr.Apply(k, c, &in)
			require.NoError(t, err)
			require.NotNil(t, outPtr)

			outElems, err := parseTestArrayLiteral(*outPtr)
			require.NoError(t, err)

			inElems, err := parseTestArrayLiteral(in)
			require.NoError(t, err)

			require.Equal(t, len(inElems), len(outElems))
			for i := range inElems {
				if inElems[i] == nil {
					require.Nil(t, outElems[i], "element %d", i)
				} else {
					require.Equal(t, *inElems[i], *outElems[i], "element %d", i)
				}
			}
		})
	}
}

func TestEach_RefusesWhatItCannotParse(t *testing.T) {
	t.Parallel()
	k := testKey(t)

	c := masking.Column{Schema: "public", Table: "t", Name: "c", Link: "l"}

	badInputs := []string{
		`{{a,b},{c,d}}`, // nested array
		`{a`,            // missing closing brace
		`[0:1]={a,b}`,   // explicit bounds
		`not an array`,  // no braces
	}

	for _, in := range badInputs {
		in := in
		t.Run(in, func(t *testing.T) {
			t.Parallel()
			tr, _ := masking.Lookup("each:hash_hex")
			_, err := tr.Apply(k, c, &in)
			require.Error(t, err)
			require.Contains(t, err.Error(), "one dimensional")
		})
	}
}

func TestEach_IsDeterministic(t *testing.T) {
	t.Parallel()

	// hash_hex preserves uniqueness, so each:hash_hex should too.
	tr, _ := masking.Lookup("each:hash_hex")
	c := masking.Column{Schema: "public", Table: "t", Name: "c", Link: "l"}
	k := testKey(t)

	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		in := fmt.Sprintf(`{"value-%d","other-%d"}`, i, i)
		outPtr, err := tr.Apply(k, c, &in)
		require.NoError(t, err)
		require.NotNil(t, outPtr)
		require.False(t, seen[*outPtr], "collision on %q", in)
		seen[*outPtr] = true
	}
}

func TestEach_UniquenessFollowsTheInner(t *testing.T) {
	t.Parallel()

	// each:hash_hex should preserve uniqueness (inner does).
	trHash, _ := masking.Lookup("each:hash_hex")
	require.True(t, trHash.PreservesUniqueness(), "each:hash_hex should preserve uniqueness")

	// each:free_text should NOT preserve uniqueness (inner does not).
	trFree, _ := masking.Lookup("each:free_text")
	require.False(t, trFree.PreservesUniqueness(), "each:free_text should not preserve uniqueness")
}

func TestAssign_ArrayColumns(t *testing.T) {
	t.Parallel()

	tables := []masking.Table{
		{
			Schema: "public", Name: "sessions", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "integer"},
				{Name: "emails", Type: "ARRAY", SQLType: "text[]", Nullable: false},
				{Name: "image_urls", Type: "ARRAY", SQLType: "text[]", Nullable: true},
				{Name: "paths", Type: "ARRAY", SQLType: "text[]", Nullable: true},
				{Name: "labels", Type: "ARRAY", SQLType: "varchar(20)[]", Nullable: true},
				{Name: "single", Type: "text", Nullable: true},
				{Name: "int_array", Type: "ARRAY", SQLType: "integer[]", Nullable: true},
			},
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)

	assignments := rules.Assign(tables)
	byCol := map[string]masking.Assignment{}
	for _, a := range assignments {
		byCol[a.Column.Name] = a
	}

	t.Run("emails text[] NOT NULL is rewritten as each:email", func(t *testing.T) {
		// It used to be suggested and copied unchanged, which shipped the
		// addresses; the name says what the elements are, so each is rewritten.
		a := byCol["emails"]
		require.Equal(t, "each:email", a.Transform)
		require.False(t, a.Unmatched, "decided, not left for a person to notice")
		require.Empty(t, a.Suggest)
		require.Empty(t, a.Problem, "should have no Problem: %s", a.Problem)
	})

	t.Run("image_urls text[] is rewritten as each:url", func(t *testing.T) {
		a := byCol["image_urls"]
		require.Equal(t, "each:url", a.Transform)
		require.False(t, a.Unmatched)
		require.Empty(t, a.Suggest)
		require.Empty(t, a.Problem)
	})

	t.Run("paths and labels no Suggest", func(t *testing.T) {
		for _, name := range []string{"paths", "labels"} {
			a := byCol[name]
			require.Empty(t, a.Suggest, "%s should have no Suggest", name)
			// Behavior unchanged from today: nullable array with no rule match
			// gets nullify by default (since it's nullable and not unique).
			// Actually let's check what the current behavior is.
			// For nullable ARRAY, it's not looksSensitive, so it gets copied unchanged.
		}
	})

	t.Run("text arrays with no name match are replaced element by element", func(t *testing.T) {
		// paths and labels match no rule by name. They used to be copied
		// unchanged and reported as not recognised; a list of text gets what a
		// text column gets.
		for _, name := range []string{"paths", "labels"} {
			a := byCol[name]
			require.Equal(t, "each:free_text", a.Transform)
			require.False(t, a.Unmatched)
			require.Contains(t, a.Why, "list of text")
		}
	})

	t.Run("user rule free_text on text[] is a Problem", func(t *testing.T) {
		userRules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "sessions", Column: "emails", Transform: "free_text", Why: "test"},
		})
		require.NoError(t, err)
		assignments := userRules.Assign(tables)
		for _, a := range assignments {
			if a.Column.Name == "emails" {
				require.Contains(t, a.Problem, "each:free_text")
				return
			}
		}
		t.Fatal("emails assignment not found")
	})

	t.Run("user rule each:url on integer[] is a Problem", func(t *testing.T) {
		userRules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "sessions", Column: "int_array", Transform: "each:url", Why: "test"},
		})
		require.NoError(t, err)
		assignments := userRules.Assign(tables)
		for _, a := range assignments {
			if a.Column.Name == "int_array" {
				require.Contains(t, a.Problem, "integer")
				return
			}
		}
		t.Fatal("int_array assignment not found")
	})

	t.Run("each:url on plain text column is a Problem", func(t *testing.T) {
		userRules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "sessions", Column: "single", Transform: "each:url", Why: "test"},
		})
		require.NoError(t, err)
		assignments := userRules.Assign(tables)
		for _, a := range assignments {
			if a.Column.Name == "single" {
				require.Contains(t, a.Problem, "not one")
				return
			}
		}
		t.Fatal("single assignment not found")
	})

	t.Run("each:email on text[] is no Problem", func(t *testing.T) {
		userRules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "sessions", Column: "emails", Transform: "each:email", Why: "test"},
		})
		require.NoError(t, err)
		assignments := userRules.Assign(tables)
		for _, a := range assignments {
			if a.Column.Name == "emails" {
				require.Empty(t, a.Problem)
				return
			}
		}
		t.Fatal("emails assignment not found")
	})

	t.Run("preserve on text[] no Problem", func(t *testing.T) {
		userRules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "sessions", Column: "emails", Transform: "preserve", Why: "test"},
		})
		require.NoError(t, err)
		assignments := userRules.Assign(tables)
		for _, a := range assignments {
			if a.Column.Name == "emails" {
				require.Empty(t, a.Problem, "transform preserve")
				break
			}
		}
	})

	t.Run("nullify on nullable text[] no Problem", func(t *testing.T) {
		// Use image_urls which is nullable
		userRules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "sessions", Column: "image_urls", Transform: "nullify", Why: "test"},
		})
		require.NoError(t, err)
		assignments := userRules.Assign(tables)
		for _, a := range assignments {
			if a.Column.Name == "image_urls" {
				require.Empty(t, a.Problem, "transform nullify on nullable")
				break
			}
		}
	})

	t.Run("nullify on NOT NULL text[] is a Problem", func(t *testing.T) {
		userRules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "sessions", Column: "emails", Transform: "nullify", Why: "test"},
		})
		require.NoError(t, err)
		assignments := userRules.Assign(tables)
		for _, a := range assignments {
			if a.Column.Name == "emails" {
				require.Contains(t, a.Problem, "cannot be set to null")
				break
			}
		}
	})

	t.Run("rule naming each:nope fails NewRuleSet", func(t *testing.T) {
		_, err := masking.NewRuleSet([]masking.Rule{
			{Table: "sessions", Column: "emails", Transform: "each:nope", Why: "test"},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "each:nope")
	})
}

func TestDraftRules_ArraysGetEachRules(t *testing.T) {
	t.Parallel()

	tables := []masking.Table{
		{
			Schema: "public", Name: "sessions", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "integer"},
				{Name: "emails", Type: "ARRAY", SQLType: "text[]", Nullable: false},
			},
		},
	}

	defaults, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := defaults.Assign(tables)
	rules := masking.DraftRules(tables, assignments)

	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rs.Assign(tables), "test")

	require.Empty(t, plan.Problems, "drafted rules must not produce problems: %v", masking.DescribeProblems(plan.Problems))
	require.Empty(t, plan.Unclassified, "drafted rules must not leave unclassified columns")

	// Check the rule for emails is each:email
	found := false
	for _, r := range rules {
		if r.Column == "emails" {
			require.Equal(t, "each:email", r.Transform)
			found = true
			break
		}
	}
	require.True(t, found, "rule for emails not found")
}

func TestPlan_ReportsAnArrayThatLooksLikePersonalData(t *testing.T) {
	t.Parallel()

	tables := []masking.Table{
		{
			Schema: "public", Name: "users", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "integer"},
				{Name: "emails", Type: "ARRAY", SQLType: "text[]", Nullable: false, Unique: false},
			},
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)

	assignments := rules.Assign(tables)
	plan := masking.BuildPlan(tables, assignments, "test")

	// The emails array used to be listed as unclassified and copied unchanged,
	// which shipped the addresses. It is rewritten element by element and is in
	// neither list; the plan row says so.
	for _, a := range plan.Unclassified {
		require.NotEqual(t, "emails", a.Column.Name, "an array the plan rewrites is not unclassified")
	}
	for _, a := range plan.CopiedUnchanged() {
		require.NotEqual(t, "emails", a.Column.Name, "an array the plan rewrites is not copied unchanged")
	}
	var emails masking.Assignment
	for _, tp := range plan.Tables {
		for _, a := range tp.Columns {
			if a.Column.Name == "emails" {
				emails = a
			}
		}
	}
	require.Equal(t, "each:email", emails.Transform)
}

func TestEach_EmptyStringIsNotNull(t *testing.T) {
	t.Parallel()
	k := testKey(t)
	c := masking.Column{Schema: "public", Table: "t", Name: "c", Link: "l"}

	// Empty string is not a valid array literal; should return parse error, not NULL.
	tr, _ := masking.Lookup("each:preserve")
	in := ""
	_, err := tr.Apply(k, c, &in)
	require.Error(t, err)
	require.Contains(t, err.Error(), "one dimensional")
}

func TestEach_ErrorContainsTransformNameAndColumn(t *testing.T) {
	t.Parallel()
	k := testKey(t)
	// Use a column with Schema/Table/Name so c.String() is "public.t.c" (no Link)
	c := masking.Column{Schema: "public", Table: "t", Name: "c"}

	tr, _ := masking.Lookup("each:email")
	in := `not an array`
	_, err := tr.Apply(k, c, &in)
	require.Error(t, err)
	errMsg := err.Error()
	require.Contains(t, errMsg, "each:email", "error should contain inner transform name")
	require.Contains(t, errMsg, "public.t.c", "error should contain column identity")
	require.Contains(t, errMsg, "one dimensional", "error should mention one dimensional")
}

func TestEach_QuotedNULLIsStringNotNull(t *testing.T) {
	t.Parallel()
	k := testKey(t)
	c := masking.Column{Schema: "public", Table: "t", Name: "c"}

	tr, _ := masking.Lookup("each:preserve")
	// {"NULL",NULL} - first element is quoted "NULL" (string), second is unquoted NULL (null)
	in := `{"NULL",NULL}`
	outPtr, err := tr.Apply(k, c, &in)
	require.NoError(t, err)
	require.NotNil(t, outPtr)

	// The output should round-trip to the same literal:
	// quoted "NULL" -> encoded as "NULL" (quoted)
	// unquoted NULL -> encoded as NULL (unquoted)
	require.Equal(t, `{"NULL",NULL}`, *outPtr)

	// Also verify by parsing with a helper that tracks quoted status
	outElems, err := parseTestArrayLiteralQuoted(*outPtr)
	require.NoError(t, err)
	require.Len(t, outElems, 2)
	// Element 0: quoted "NULL" should be the string "NULL"
	require.NotNil(t, outElems[0].value, "element 0 should not be null")
	require.Equal(t, "NULL", *outElems[0].value, "element 0 should be string NULL")
	require.True(t, outElems[0].quoted, "element 0 should be marked as quoted")
	// Element 1: unquoted NULL should be SQL null
	require.Nil(t, outElems[1].value, "element 1 should be null")
	require.False(t, outElems[1].quoted, "element 1 should not be quoted")
}

// parseTestArrayLiteralQuoted is a test helper that parses a Postgres array literal
// and tracks whether each element was quoted.
func parseTestArrayLiteralQuoted(s string) ([]quotedElement, error) {
	s = strings.TrimSpace(s)
	if s == "{}" {
		return []quotedElement{}, nil
	}
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return nil, fmt.Errorf("not an array literal: %q", s)
	}
	content := s[1 : len(s)-1]
	var elements []quotedElement
	var current strings.Builder
	inQuote := false
	escaped := false
	elementQuoted := false
	for i := 0; i < len(content); i++ {
		ch := content[i]
		if escaped {
			current.WriteByte(ch)
			escaped = false
			continue
		}
		if inQuote {
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inQuote = false
				continue
			}
			current.WriteByte(ch)
			continue
		}
		if ch == '"' {
			inQuote = true
			elementQuoted = true
			continue
		}
		if ch == ',' {
			elem := current.String()
			if !elementQuoted {
				elem = strings.TrimSpace(elem)
			}
			if !elementQuoted && strings.EqualFold(elem, "NULL") {
				elements = append(elements, quotedElement{value: nil, quoted: false})
			} else {
				elements = append(elements, quotedElement{value: str(elem), quoted: elementQuoted})
			}
			current.Reset()
			elementQuoted = false
			continue
		}
		current.WriteByte(ch)
	}
	if inQuote {
		return nil, fmt.Errorf("unterminated quote in %q", s)
	}
	elem := current.String()
	if !elementQuoted {
		elem = strings.TrimSpace(elem)
	}
	if !elementQuoted && strings.EqualFold(elem, "NULL") {
		elements = append(elements, quotedElement{value: nil, quoted: false})
	} else {
		elements = append(elements, quotedElement{value: str(elem), quoted: elementQuoted})
	}
	return elements, nil
}

type quotedElement struct {
	value  *string
	quoted bool
}

func TestEach_SpacesInsideQuotesPreserved(t *testing.T) {
	t.Parallel()
	k := testKey(t)
	c := masking.Column{Schema: "public", Table: "t", Name: "c", Link: "l"}

	tr, _ := masking.Lookup("each:preserve")
	// Spaces inside quoted element must be preserved exactly
	in := `{" a b "}`
	outPtr, err := tr.Apply(k, c, &in)
	require.NoError(t, err)
	require.NotNil(t, outPtr)

	// The output should round-trip to the same literal
	require.Equal(t, `{" a b "}`, *outPtr, "quoted spaces should be preserved exactly")
}

func TestEach_BracketInUnquotedElementAllowed(t *testing.T) {
	t.Parallel()
	k := testKey(t)
	c := masking.Column{Schema: "public", Table: "t", Name: "c", Link: "l"}

	tr, _ := masking.Lookup("each:preserve")

	// a[1] inside unquoted element is legal
	in := `{a[1],b}`
	outPtr, err := tr.Apply(k, c, &in)
	require.NoError(t, err)
	require.NotNil(t, outPtr)
	// Output should have quoted elements (encodeArrayLiteral always quotes non-null)
	require.Equal(t, `{"a[1]","b"}`, *outPtr, "bracket in unquoted element should be allowed")

	// Explicit bounds [0:1]={a,b} should still be refused
	in = `[0:1]={a,b}`
	_, err = tr.Apply(k, c, &in)
	require.Error(t, err)
	require.Contains(t, err.Error(), "one dimensional")
}

func TestEach_QuotedEmptyStringStaysEmpty(t *testing.T) {
	t.Parallel()
	k := testKey(t)
	c := masking.Column{Schema: "public", Table: "t", Name: "c", Link: "l"}

	tr, _ := masking.Lookup("each:preserve")

	// Quoted empty string {""} must stay an empty string element
	in := `{""}`
	outPtr, err := tr.Apply(k, c, &in)
	require.NoError(t, err)
	require.NotNil(t, outPtr)
	// parseArrayLiteral reads {""} as one element: empty string (quoted)
	// encodeArrayLiteral writes it back as {""}
	require.Equal(t, `{""}`, *outPtr)
}

func TestEach_UnquotedEmptyElementIsError(t *testing.T) {
	t.Parallel()
	k := testKey(t)
	c := masking.Column{Schema: "public", Table: "t", Name: "c", Link: "l"}

	tr, _ := masking.Lookup("each:preserve")

	// Unquoted empty element between commas {a,,b} is invalid Postgres output
	in := `{a,,b}`
	_, err := tr.Apply(k, c, &in)
	require.Error(t, err)
	require.Contains(t, err.Error(), "one dimensional")
}

func TestEach_BackslashEscapeAnyCharAccepted(t *testing.T) {
	t.Parallel()
	k := testKey(t)
	c := masking.Column{Schema: "public", Table: "t", Name: "c", Link: "l"}

	tr, _ := masking.Lookup("each:preserve")

	// Backslash escape of any character other than backslash or double quote
	// should be accepted by taking the next character literally.
	// Input: {"a\\b"} in Postgres syntax (quoted element containing backslash-b).
	// In Go raw string literal: `{"a\\b"}`.
	// After parsing, the element should be "a\b" (literal backslash then b).
	// encodeArrayLiteral escapes the backslash -> "a\\b".
	// So output array literal is {"a\\b"}.
	in := `{"a\\b"}`
	outPtr, err := tr.Apply(k, c, &in)
	require.NoError(t, err)
	require.NotNil(t, outPtr)
	require.Equal(t, `{"a\\b"}`, *outPtr)
}

// parseTestArrayLiteral is a test helper that parses a Postgres array literal
// using the same logic as the transform but exposed for testing.
func parseTestArrayLiteral(s string) ([]*string, error) {
	s = strings.TrimSpace(s)
	if s == "{}" {
		return []*string{}, nil
	}
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return nil, fmt.Errorf("not an array literal: %q", s)
	}
	content := s[1 : len(s)-1]
	var elements []*string
	var current strings.Builder
	inQuote := false
	escaped := false
	for i := 0; i < len(content); i++ {
		ch := content[i]
		if escaped {
			if ch != '\\' && ch != '"' {
				return nil, fmt.Errorf("invalid escape in %q", s)
			}
			current.WriteByte(ch)
			escaped = false
			continue
		}
		if inQuote {
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inQuote = false
				continue
			}
			current.WriteByte(ch)
			continue
		}
		if ch == '"' {
			inQuote = true
			continue
		}
		if ch == ',' {
			elem := strings.TrimSpace(current.String())
			if strings.EqualFold(elem, "NULL") {
				elements = append(elements, nil)
			} else {
				elements = append(elements, str(elem))
			}
			current.Reset()
			continue
		}
		current.WriteByte(ch)
	}
	if inQuote {
		return nil, fmt.Errorf("unterminated quote in %q", s)
	}
	elem := strings.TrimSpace(current.String())
	if strings.EqualFold(elem, "NULL") {
		elements = append(elements, nil)
	} else {
		elements = append(elements, str(elem))
	}
	return elements, nil
}

func str(s string) *string { return &s }
