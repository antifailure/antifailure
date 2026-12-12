package report

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const dbNetHeading = "**What this change does to the database and the network**"

// A checks-only run's findings are about its checks and its missing workflows,
// so the block is headed Findings and not as a statement about the database.
func TestFindingHeading_AllCheckFindingsAreHeadedFindings(t *testing.T) {
	t.Parallel()
	only := []Finding{
		{Rule: "check_failed", Level: LevelFail, Title: "1 check failed.", Where: "lint"},
		{Rule: "workflows_unverified", Level: LevelWarn, Title: "No check could be run."},
	}
	require.Equal(t, "**Findings**", findingHeading(only))

	r := Run{Findings: only}
	body := r.findingSection()
	require.Contains(t, body, "**Findings**")
	require.NotContains(t, body, dbNetHeading)
}

// Any finding from another rule keeps the database and network heading, because
// that is what those findings are about.
func TestFindingHeading_AnyOtherRuleKeepsTheDatabaseHeading(t *testing.T) {
	t.Parallel()
	mixed := []Finding{
		{Rule: "check_failed", Level: LevelFail, Title: "1 check failed."},
		{Rule: "masking", Level: LevelWarn, Title: "A column holds real data."},
	}
	require.Equal(t, dbNetHeading, findingHeading(mixed))

	r := Run{Findings: mixed}
	require.True(t, strings.Contains(r.findingSection(), dbNetHeading))
}
