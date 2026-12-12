package detect

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The display form is what a person types, so it quotes only what the shell
// would split or expand, and quotes an argument with a quote inside it correctly.
func TestDisplayArgv_QuotesOnlyWhatTheShellWouldSplit(t *testing.T) {
	t.Parallel()
	require.Equal(t, "go test ./...", displayArgv("go", []string{"test", "./..."}))
	require.Equal(t, "pnpm run lint", displayArgv("pnpm", []string{"run", "lint"}))
	require.Equal(t, "npm run 'a b'", displayArgv("npm", []string{"run", "a b"}))
	require.Equal(t, "echo ''", displayArgv("echo", []string{""}))
	require.Equal(t, `printf 'it'\''s'`, displayArgv("printf", []string{"it's"}))
	require.Equal(t, "go test -run 'TestA|TestB'", displayArgv("go", []string{"test", "-run", "TestA|TestB"}))
}

// Arguments survive the round trip through a finding's string map unchanged,
// including an empty list, which must not come back as one empty argument.
func TestSplitArgs_RoundTripsArgumentLists(t *testing.T) {
	t.Parallel()
	require.Nil(t, splitArgs(joinArgs(nil)))
	require.Equal(t, []string{"test", "./..."}, splitArgs(joinArgs([]string{"test", "./..."})))
}
