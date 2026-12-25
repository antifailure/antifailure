package cli

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/mcp"
)

func TestLineWriter_GivesWholeLines(t *testing.T) {
	t.Parallel()
	var got []string
	w := &lineWriter{to: func(s string) { got = append(got, s) }}
	for _, part := range []string{"  one", " two\n\nthree\nfo", "ur"} {
		n, err := w.Write([]byte(part))
		require.NoError(t, err)
		require.Equal(t, len(part), n)
	}
	require.Equal(t, []string{"one two", "three"}, got)
	w.rest()
	w.rest()
	require.Equal(t, []string{"one two", "three", "four"}, got)
}

// Standard output carries the protocol, so a check that fails at once and one that
// prints must leave it alone. Not parallel, because it replaces standard output.
func TestCheckForAgent_WritesNothingToStandardOutput(t *testing.T) {
	e := testEnv()
	e.WorkDir = t.TempDir()
	read, write, err := os.Pipe()
	require.NoError(t, err)
	real := os.Stdout
	os.Stdout = write
	e.Out = NewOutput(os.Stdout, os.Stdout)
	run, checkErr := checkForAgent(context.Background(), e, mcp.CheckOptions{Progress: func(string) {}})
	os.Stdout = real
	require.NoError(t, write.Close())
	var out bytes.Buffer
	_, err = out.ReadFrom(read)
	require.NoError(t, err)
	require.Empty(t, out.String())
	require.Error(t, checkErr, "there is no antifailure.yaml here")
	require.Empty(t, run.Workflows)
}

// The refusal of af up, for the tools that start something and for check_change.
func TestMCP_RefusesTheForkThatAfUpRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		from, policy string
		refused      bool
	}{
		"a fork, and the policy is never":  {"stranger/shop", "never", true},
		"a fork without the label":         {"stranger/shop", "label", true},
		"a fork, and the policy is always": {"stranger/shop", "always", false},
		"a branch of the repository":       {"acme/shop", "never", false},
	} {
		t.Run(name, func(t *testing.T) {
			// The fork's own antifailure.yaml allows itself. It is not the one that counts.
			dir := forkRepo(t, tc.policy, "always")
			vars := prEnv(forkEvent(t, dir, tc.from))
			e := testEnv()
			e.WorkDir, e.Getenv = dir, func(k string) string { return vars[k] }
			config := mcpConfig(e, false)
			err := config.RefuseFork()
			if !tc.refused {
				require.NoError(t, err)
				return
			}
			var coded *aferrors.Error
			require.True(t, aferrors.As(err, &coded), "%v", err)
			require.Equal(t, aferrors.AFGH003, coded.Code())

			var said []string
			run, err := config.CheckChange(t.Context(), mcp.CheckOptions{Progress: func(line string) { said = append(said, line) }})
			require.True(t, aferrors.As(err, &coded), "%v", err)
			require.Equal(t, aferrors.AFGH003, coded.Code())
			require.Empty(t, run.Environment)
			require.NotContains(t, strings.Join(said, " "), "Bringing up")
		})
	}
}
