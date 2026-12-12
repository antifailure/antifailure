package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The probe once asked the launched browser for executablePath(), which only
// the browser type has. The call threw after a successful launch, nothing
// closed the browser, and node waited on it until the caller's 45 second
// timeout killed it, so af doctor and af runner check took 45 seconds on a
// healthy machine. Run by hand, the fixed script finishes in about a second.
// The real launch needs a browser, so this pins the two properties that
// mattered: the path comes from the browser type, and the process ends itself.
func TestProbeScriptDoesNotWaitOnTheBrowserItStarted(t *testing.T) {
	require.NotContains(t, probeScript, "browser.executablePath",
		"executablePath belongs to chromium, and asking the browser throws after a good launch")
	require.Contains(t, probeScript, "chromium.executablePath()")
	require.Contains(t, probeScript, "browser.close()")
	require.True(t, strings.Contains(probeScript, "process.exit(0)"),
		"the probe must end itself rather than wait for the browser to be killed")
}
