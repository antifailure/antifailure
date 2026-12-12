package cli

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The flag is how a person asks for fewer or more independent workflows at
// once, and its default is the one that sends nothing: a zero leaves the
// runner's own choice in place, which AF_CONCURRENCY can also set. Pinned here
// so a change to the default reads as a change to the run, not a tidy-up.
func TestTestCommand_ConcurrencyFlagDefersToTheRunner(t *testing.T) {
	t.Parallel()
	cmd := newTestCommand(testEnv())
	flag := cmd.Flags().Lookup("concurrency")
	require.NotNil(t, flag, "af test has a concurrency flag")
	require.Equal(t, "0", flag.DefValue, "zero means the runner's own default, so nothing is sent")
	require.Contains(t, flag.Usage, "AF_CONCURRENCY", "the help names the variable that sets it too")
}
