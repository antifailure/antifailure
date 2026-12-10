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
