package report_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

// A migration that refused production's rows was caught, and the comment on the
// pull request said "No workflows ran" and nothing about the migration.
func TestTheCommentSaysWhatStoppedTheEnvironment(t *testing.T) {
	t.Parallel()
	why := strings.Repeat("applying an earlier migration\n", 400) +
		"```\nPostgresError: column \"region\" of relation \"environments\" contains null values"
	got := report.Run{Stopped: why}.Markdown()

	require.Contains(t, got, `column "region" of relation "environments" contains null values`)
	require.Less(t, len(got), 6000, "a whole build log is not a comment")
	require.Equal(t, 2, strings.Count(got, "````"), "the error's own fence closed the block early")
	require.NotContains(t, report.Run{}.Markdown(), "did not start")
}
