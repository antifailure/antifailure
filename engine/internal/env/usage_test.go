package env

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// The contract fixture the runner builds too: engine/internal/env/testdata/
// runner_result_usage.golden.json. Renaming a usage field here breaks the
// runner's contract test, and renaming it there breaks this one.
func TestRunnerResultUsageGoldenCarriesEveryUsageNumber(t *testing.T) {
	t.Parallel()
	body, err := os.ReadFile(filepath.Join("testdata", "runner_result_usage.golden.json"))
	require.NoError(t, err, "the golden fixture has to be readable beside its test")

	var report TestReport
	require.NoError(t, json.Unmarshal(body, &report), "the golden has to decode into a TestReport")

	require.Len(t, report.Results, 2)

	// sign in: a live model run, provider usage.
	require.NotNil(t, report.Results[0].Usage, "the sign in workflow reports usage")
	require.Equal(t, int64(12345), report.Results[0].Usage.InputTokens)
	require.Equal(t, int64(678), report.Results[0].Usage.OutputTokens)
	require.Equal(t, int64(19), report.Results[0].Usage.Calls)
	require.Equal(t, int64(0), report.Results[0].Usage.UnreportedCalls)
	require.Equal(t, "provider", report.Results[0].Usage.Source)

	// replay the cassette: an old recording that reported nothing, still a
	// call at zero tokens, counted as unreported so zero is not mistaken
	// for free.
	require.NotNil(t, report.Results[1].Usage, "the replayed workflow reports usage")
	require.Equal(t, int64(0), report.Results[1].Usage.InputTokens)
	require.Equal(t, int64(0), report.Results[1].Usage.OutputTokens)
	require.Equal(t, int64(1), report.Results[1].Usage.Calls)
	require.Equal(t, int64(1), report.Results[1].Usage.UnreportedCalls)
	require.Equal(t, "cassette", report.Results[1].Usage.Source)

	// top level: the sum of both workflows, mixed because the calls came
	// from two different places.
	require.NotNil(t, report.Usage, "the run reports usage")
	require.Equal(t, int64(12345), report.Usage.InputTokens)
	require.Equal(t, int64(678), report.Usage.OutputTokens)
	require.Equal(t, int64(20), report.Usage.Calls)
	require.Equal(t, int64(1), report.Usage.UnreportedCalls)
	require.Equal(t, "mixed", report.Usage.Source)

	require.Equal(t, 2, report.Passed)
	require.Equal(t, 0, report.Failed)
	require.Equal(t, 0, report.Flaky)
	require.Equal(t, 0, report.Blocked)
	require.Equal(t, 0, report.Unverified)
}
