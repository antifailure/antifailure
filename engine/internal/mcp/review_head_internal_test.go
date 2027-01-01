package mcp

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The review reads the change several times. A commit made in between must not
// split them. A model is needed to run it, so what they are handed is read.
func TestTheReviewReadsOneCommit(t *testing.T) {
	src, err := os.ReadFile("serve.go")
	require.NoError(t, err)
	for _, call := range []string{"head := o.CommitOf(ctx, branch)", "env.ChangeOptions{Head: head,", "o.NotReadNotes(ctx, head)", "newMCPReviewReader(ctx, o, opts), known,"} {
		require.Equalf(t, 1, strings.Count(string(src), call), "%s", call)
	}
}
