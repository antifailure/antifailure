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
	require.Equal(t, report.ReplacedKeys, verifyJSON(report).ReplacedKeys)
}
