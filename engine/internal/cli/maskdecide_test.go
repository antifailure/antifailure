package cli

// WHAT af mask decide ACCEPTS, AND WHAT IT SAYS BACK.
//
// The command answers one question under "Needs your decision" by writing a
// rule. These tests cover the column argument and the output; the file work is
// tested in the masking package.

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSplitColumnArgument_SplitsAtTheLastDot(t *testing.T) {
	t.Parallel()
	table, column, err := splitColumnArgument("public.maker_accounts.id")
	require.NoError(t, err)
	require.Equal(t, "public.maker_accounts", table)
	require.Equal(t, "id", column)

	table, column, err = splitColumnArgument("auth.users.raw_user_meta_data")
	require.NoError(t, err)
	require.Equal(t, "auth.users", table)
	require.Equal(t, "raw_user_meta_data", column)
}

func TestSplitColumnArgument_RefusesAnythingThatIsNotSchemaTableColumn(t *testing.T) {
	t.Parallel()
	for _, arg := range []string{"", "id", "maker_accounts.id", "public.maker_accounts.", ".maker_accounts.id", "public..id"} {
		_, _, err := splitColumnArgument(arg)
		require.Error(t, err, "%q must be refused", arg)
		require.Contains(t, err.Error(), "schema.table.column")
	}
}

func TestRenderDecision_SaysWhatWasRecordedAndWhereToCheckIt(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}

	require.NoError(t, renderDecision(e, decideJSON{
		Table: "public.maker_accounts", Column: "id", Transform: "preserve",
	}))
	text := buf.String()
	require.Contains(t, text, "recorded: public.maker_accounts.id preserve")
	require.Contains(t, text, "Check it with: af mask plan")
	require.NotContains(t, text, "replaced")
}

func TestRenderDecision_SaysWhenAnExistingRuleWasReplaced(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}

	require.NoError(t, renderDecision(e, decideJSON{
		Table: "public.users", Column: "bio", Transform: "free_text", Replaced: true,
	}))
	require.Contains(t, buf.String(), "replaced the rule for public.users.bio free_text")
}

func TestDecideJSON_CarriesEveryField(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}
	e.Out.Format = FormatJSON

	require.NoError(t, renderDecision(e, decideJSON{
		Path: "/repo/masking.yaml", Table: "public.maker_accounts", Column: "id", Transform: "preserve", Replaced: false,
	}))
	var doc map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &doc))
	require.Equal(t, "/repo/masking.yaml", doc["path"])
	require.Equal(t, "public.maker_accounts", doc["table"])
	require.Equal(t, "id", doc["column"])
	require.Equal(t, "preserve", doc["transform"])
	require.Equal(t, false, doc["replaced"])
}
