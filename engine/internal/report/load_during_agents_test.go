package report_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

const duringAgentsLine = "Measured while the agents ran.\n"

// The sentence appears under the load line only when the phase overlapped the
// agents. Everything else in the section is the same either way, so the only
// difference a reader sees is that one line.
func TestLoad_SaysWhenItWasMeasuredWhileTheAgentsRan(t *testing.T) {
	t.Parallel()
	base := report.Load{Sent: 120, Rate: 4, ErrorRate: 0.01, P95Ms: 80}

	sequential := report.Run{Load: &base}.Markdown()
	require.NotContains(t, sequential, duringAgentsLine)

	overlapped := base
	overlapped.DuringAgents = true
	concurrent := report.Run{Load: &overlapped}.Markdown()
	require.Contains(t, concurrent, duringAgentsLine)

	// Unset output is byte identical to what it was before the field existed:
	// the overlapped output with the one sentence taken back out.
	loadLine := "Load: 120 requests at 4 a second, p95 80ms, 1.0% failed.\n"
	require.Contains(t, sequential, loadLine)
	require.Equal(t, sequential, strings.Replace(concurrent, duringAgentsLine, "", 1))
}

// The field reaches a program that reads the JSON, and only when it is set.
func TestLoad_DuringAgentsIsInTheJSONOnlyWhenSet(t *testing.T) {
	t.Parallel()
	unset, err := json.Marshal(report.Load{Sent: 1})
	require.NoError(t, err)
	require.NotContains(t, string(unset), "during_agents")

	set, err := json.Marshal(report.Load{Sent: 1, DuringAgents: true})
	require.NoError(t, err)
	require.Contains(t, string(set), `"during_agents":true`)
}
