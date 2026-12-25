package env

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChecksAtOnce(t *testing.T) {
	t.Parallel()
	require.Equal(t, 1, checksAtOnce(0))
	require.Equal(t, 1, checksAtOnce(7), "a hosted runner has four and runs them in turn")
	require.Equal(t, 2, checksAtOnce(8))
	require.Equal(t, 8, checksAtOnce(32))
}
