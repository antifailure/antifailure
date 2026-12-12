package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Every spelling a person might copy an error code in must reach the same
// catalog entry. The code is AF-SEC-001 because its placeholders, its exit
// code and its docs page are all distinct, so a mix-up shows in the output.
func TestExplainErrorCodeSpellingsPrintTheSameEntry(t *testing.T) {
	spellings := []string{"AF-SEC-001", "af-sec-001", "AFSEC001", "af-sec001", "  AF-SEC-001  "}

	want := runCLI(t, t.TempDir(), nil, "explain", "AF-SEC-001")
	require.Equal(t, 0, want.code, want.stderr)

	for _, s := range spellings {
		t.Run(s, func(t *testing.T) {
			got := runCLI(t, t.TempDir(), nil, "explain", s)
			require.Equal(t, 0, got.code, got.stderr)
			require.Equal(t, want.stdout, got.stdout)
		})
	}
}

func TestExplainErrorCodeTextShape(t *testing.T) {
	got := runCLI(t, t.TempDir(), nil, "explain", "AF-SEC-001")
	require.Equal(t, 0, got.code, got.stderr)

	lines := []string{
		"AF-SEC-001",
		"The variables <names> are declared in the manifest but were not found in any configured source.",
		"What to do:",
		"  Add them to one of the searched sources: <sources>.",
		"Exit code: 3",
		"Retryable: no",
		"More: https://antifailure.dev/docs/guides/secrets",
	}
	for _, line := range lines {
		require.Contains(t, got.stdout, line)
	}
	require.NotContains(t, got.stdout, "{", "placeholders must render as <name>, not {name}")
}

func TestExplainErrorCodeUnknownIsAnErrorAndDoesNotEchoLongInput(t *testing.T) {
	long := strings.Repeat("Z", 200)
	cases := []struct {
		name string
		arg  string
	}{
		{name: "unknown area", arg: "AF-NOPE-001"},
		{name: "malformed", arg: "not a code"},
		{name: "empty after trimming", arg: "   "},
		{name: "long input", arg: long},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runCLI(t, t.TempDir(), nil, "explain", tc.arg)
			require.NotEqual(t, 0, got.code)
			// The error is wrapped to the terminal width, so line breaks are
			// folded to spaces before the sentence is matched.
			flat := strings.Join(strings.Fields(got.stderr), " ")
			require.Contains(t, flat, "is not an error code Antifailure prints")
			require.Contains(t, flat, "AF-SEC-001")
			require.Contains(t, flat, "https://antifailure.dev/docs/reference/errors")
			require.NotContains(t, got.stderr, strings.Repeat("Z", 41),
				"an argument longer than 40 characters must not be echoed back")
		})
	}
}

func TestExplainErrorCodeJSONShape(t *testing.T) {
	got := runCLI(t, t.TempDir(), nil, "explain", "af-sec001", "-o", "json")
	require.Equal(t, 0, got.code, got.stderr)

	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(got.stdout), &doc))

	for _, key := range []string{"code", "area", "message", "next_step", "retryable", "exit_code", "docs"} {
		require.Contains(t, doc, key)
	}
	require.Len(t, doc, 7, "the JSON object must carry exactly the documented fields")
	require.Equal(t, "AF-SEC-001", doc["code"])
	require.Equal(t, "SEC", doc["area"])
	require.Equal(t, false, doc["retryable"])
	require.Equal(t, float64(3), doc["exit_code"])
	require.Equal(t, "https://antifailure.dev/docs/guides/secrets", doc["docs"])
	require.Contains(t, doc["message"], "<names>")
}

func TestExplainWithoutArgumentStillReadsTheManifest(t *testing.T) {
	// An empty directory has no manifest, so the no argument path must fail
	// there. It must not be treated as a code lookup, which would print the
	// unknown code error instead.
	got := runCLI(t, t.TempDir(), nil, "explain")
	require.NotEqual(t, 0, got.code)
	require.NotContains(t, got.stderr, "is not an error code Antifailure prints")
}
