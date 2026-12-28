package cli

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/verify"
)

// The app copy will not work with such a column, so the refresh says it where the person
// looks, and the line to copy stands alone.
func TestPrintVerifyCoverage_SaysThatKeysWereReplaced(t *testing.T) {
	report := verify.Report{ReplacedKeys: []verify.ReplacedKeys{{Column: "public.people.phone", Keys: 12, Keep: "keep_keys: true"}}}
	env := testEnv()
	var out bytes.Buffer
	env.Out = NewOutput(&out, &out)
	printVerifyCoverage(env, report)
	require.Contains(t, out.String(), "public.people.phone")
	require.Contains(t, out.String(), "may not be able")
	require.Contains(t, out.String(), "\n      keep_keys: true\n")
	require.Contains(t, report.ReplacedKeys[0].String(), "add this to the masking rule of this column")
	report.ReplacedKeys[0].Keep = "- {a rule}"
	require.Contains(t, report.ReplacedKeys[0].String(), "add this as the first rule in your masking rules")
	require.Equal(t, report.ReplacedKeys, verifyJSON(report).ReplacedKeys)
}

func TestPrintVerifyRefusal_NamesWhatIsKeptAndTheLineThatKeepsIt(t *testing.T) {
	report := verify.Report{
		Kept:     []verify.KeptColumn{{Schema: "public", Table: "track", Column: "notes", Looks: verify.LooksUnclear, Rows: 2, Read: 3}},
		Findings: []verify.Finding{{Schema: "public", Table: "track", Column: "composer", Detector: verify.LooksPerson, Rows: 2, Read: 3, Keep: "- {a rule}"}},
	}
	env := testEnv()
	var out bytes.Buffer
	env.Out = NewOutput(&out, &out)
	printVerifyRefusal(env, report)
	require.Contains(t, out.String(), "public.track.notes is kept as it is. It holds text that nobody has judged (the first 3 values read)")
	require.Contains(t, out.String(), "2 of 3 look like names of people")
	require.Contains(t, out.String(), "add this as the first rule in your masking rules: - {a rule}")
	doc := verifyJSON(report)
	require.Equal(t, report.Kept, doc.Kept)
	require.Equal(t, "- {a rule}", doc.Findings[0].Keep)
}
