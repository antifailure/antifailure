package cli

// WHAT af mask init PRINTS ABOUT COLUMNS THE PLANNER DECIDED FOR THE PERSON.
//
// An automatic choice is a transform the planner picked from a column's type
// or CHECK constraint, not one anybody wrote. The summary lists them so the
// person can see what was decided and how to choose differently, and the JSON
// carries every one.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRenderAutomatic_PrintsTheSectionTheColumnAndTheReason(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}

	written := &maskingWritten{
		Automatic: []maskingAutomatic{
			{Table: "public.posts", Column: "lease_token", Transform: "uuid_remap", Why: "This column is a uuid, which cannot hold the text hash_hex writes, so uuid_remap is used."},
		},
	}
	renderAutomatic(e, written)

	// Wrapping inserts line breaks, so the phrases are checked with their
	// whitespace collapsed, the same way prose() does in the cli_test package.
	text := strings.Join(strings.Fields(buf.String()), " ")
	require.Contains(t, text, "Chosen for you")
	require.Contains(t, text, "public.posts.lease_token")
	require.Contains(t, text, "uuid_remap")
	require.Contains(t, text, "This column is a uuid, which cannot hold the text hash_hex writes")
	require.Contains(t, text, "Each one is a replacement, never a copy.")
	require.Contains(t, text, "af mask decide <schema.table.column> <transform> --why <reason>")
}

func TestRenderAutomatic_PrintsNothingWhenThePlannerChoseNothing(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}

	renderAutomatic(e, &maskingWritten{Automatic: []maskingAutomatic{}})
	require.Empty(t, buf.String())
}

func TestRenderAutomatic_ListsEightAndSaysHowManyMoreFollow(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}

	var chosen []maskingAutomatic
	for i := 0; i < 11; i++ {
		chosen = append(chosen, maskingAutomatic{
			Table: "public.t", Column: fmt.Sprintf("c%02d", i), Transform: "free_text", Why: "a reason",
		})
	}
	renderAutomatic(e, &maskingWritten{Automatic: chosen})

	text := buf.String()
	require.Contains(t, text, "public.t.c07")
	require.NotContains(t, text, "public.t.c08", "only the first eight are listed")
	require.Contains(t, text, "and 3 more, af mask init --json lists them all")
}

func TestMaskingWritten_JSONCarriesTheAutomaticArray(t *testing.T) {
	t.Parallel()
	written := &maskingWritten{
		Path: "/path/to/masking.yaml", Source: "the configured source", Tables: 2, Columns: 5, Rules: 3,
		Automatic: []maskingAutomatic{
			{Table: "public.posts", Column: "lease_token", Transform: "uuid_remap", Why: "a uuid"},
		},
	}
	var buf bytes.Buffer
	require.NoError(t, json.NewEncoder(&buf).Encode(written))

	var doc map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &doc))
	automatic, ok := doc["automatic"].([]any)
	require.True(t, ok, "automatic key missing or not an array")
	require.Len(t, automatic, 1)
	item := automatic[0].(map[string]any)
	require.Equal(t, "public.posts", item["table"])
	require.Equal(t, "lease_token", item["column"])
	require.Equal(t, "uuid_remap", item["transform"])
	require.Equal(t, "a uuid", item["why"])

	buf.Reset()
	require.NoError(t, json.NewEncoder(&buf).Encode(&maskingWritten{Automatic: []maskingAutomatic{}}))
	require.False(t, strings.Contains(buf.String(), `"automatic"`), "the key is omitted when empty")
}
