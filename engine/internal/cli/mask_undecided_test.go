package cli

// WHAT af mask init PRINTS ABOUT COLUMNS THAT NEED A DECISION.
//
// An undecided column matched a built in rule but was refused, so the person
// must write a rule for it. The plan shows the column and the reason it was
// refused, and the JSON carries the same information.

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func TestRenderUndecided_PrintsTheHeadingTheColumnAndTheReason(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}

	written := &maskingWritten{
		Undecided: []maskingUndecided{
			{Table: "app.users", Column: "email", Reason: "This column holds a person's email address and the built in email rule refuses to run because the column is not nullable."},
		},
	}
	renderUndecided(e, written)

	text := buf.String()
	require.Contains(t, text, "Needs your decision")
	require.Contains(t, text, "app.users.email")
	require.Contains(t, text, "This column holds a person's email address")
	require.Contains(t, text, "af mask plan refuses these")
}

func TestRenderUndecided_PrintsNothingWhenThereIsNoUndecidedColumn(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}

	written := &maskingWritten{
		Undecided: []maskingUndecided{},
	}
	renderUndecided(e, written)

	require.Empty(t, buf.String())
}

func TestRenderUndecided_ListsEveryColumnInOrder(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}

	written := &maskingWritten{
		Undecided: []maskingUndecided{
			{Table: "app.users", Column: "email", Reason: "first reason"},
			{Table: "app.users", Column: "phone", Reason: "second reason"},
		},
	}
	renderUndecided(e, written)

	text := buf.String()
	first := strings.Index(text, "app.users.email")
	second := strings.Index(text, "app.users.phone")
	require.True(t, first >= 0, "first column not found in output")
	require.True(t, second >= 0, "second column not found in output")
	require.Less(t, first, second, "first column should appear before second")
}

func TestMaskingWritten_JSONCarriesTheUndecidedArray(t *testing.T) {
	t.Parallel()

	// With one undecided column
	written := &maskingWritten{
		Path:    "/path/to/masking.yaml",
		Source:  "the configured source",
		Tables:  2,
		Columns: 5,
		Rules:   3,
		Undecided: []maskingUndecided{
			{Table: "app.users", Column: "email", Reason: "a reason"},
		},
	}

	var buf bytes.Buffer
	require.NoError(t, json.NewEncoder(&buf).Encode(written))

	var doc map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &doc))

	undecided, ok := doc["undecided"].([]any)
	require.True(t, ok, "undecided key missing or not an array")
	require.Len(t, undecided, 1)
	item := undecided[0].(map[string]any)
	require.Equal(t, "app.users", item["table"])
	require.Equal(t, "email", item["column"])
	require.Equal(t, "a reason", item["reason"])

	// With no undecided columns - the key should be omitted due to omitempty
	written2 := &maskingWritten{
		Path:      "/path/to/masking.yaml",
		Source:    "the configured source",
		Tables:    2,
		Columns:   5,
		Rules:     3,
		Undecided: []maskingUndecided{},
	}

	buf.Reset()
	require.NoError(t, json.NewEncoder(&buf).Encode(written2))

	var doc2 map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &doc2))

	_, hasUndecided := doc2["undecided"]
	require.False(t, hasUndecided, "undecided key should be omitted when empty")
}

// A drafted rule the plan will refuse is listed as a decision, next to the
// columns the built in rules could not decide, and the section says the plan
// refuses them until masking.yaml says what to do with each.
func TestRenderUndecided_ListsARefusedDraftRuleWithTheNewClosingSentence(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}

	refused := []masking.Assignment{{
		Table:   masking.Table{Schema: "public", Name: "mcp_oauth_codes"},
		Column:  masking.ColumnInfo{Name: "hash", Type: "text"},
		Problem: "hash is rewritten by hash_hex, and mcp_oauth_tokens_code_hash_fkey references it without ON UPDATE CASCADE.",
	}}
	written := &maskingWritten{Undecided: undecidedEntries(nil, refused)}
	renderUndecided(e, written)

	text := buf.String()
	require.Contains(t, text, "Needs your decision")
	require.Contains(t, text, "public.mcp_oauth_codes.hash")
	require.Contains(t, text, "mcp_oauth_tokens_code_hash_fkey")
	require.Contains(t, text, "af mask plan refuses these until masking.yaml says what to do with each")
	require.NotContains(t, text, "has a rule for each")
}

// undecidedEntries lists a column once, even when both sources name it, and in
// table then column order.
func TestUndecidedEntries_DedupesAndSorts(t *testing.T) {
	t.Parallel()
	undecided := []masking.Assignment{
		{Table: masking.Table{Schema: "public", Name: "b"}, Column: masking.ColumnInfo{Name: "x"}, Problem: "first"},
	}
	refused := []masking.Assignment{
		{Table: masking.Table{Schema: "public", Name: "a"}, Column: masking.ColumnInfo{Name: "y"}, Problem: "second"},
		{Table: masking.Table{Schema: "public", Name: "b"}, Column: masking.ColumnInfo{Name: "x"}, Problem: "again"},
	}
	out := undecidedEntries(undecided, refused)
	require.Len(t, out, 2)
	require.Equal(t, "public.a", out[0].Table)
	require.Equal(t, "public.b", out[1].Table)
	require.Equal(t, "first", out[1].Reason)
}
