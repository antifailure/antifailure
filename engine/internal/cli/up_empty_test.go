package cli_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpChecksOnly(t *testing.T) {
	dir := repoWith(t, map[string]string{"antifailure.yaml": "version: 1\nname: test-empty\nchecks:\n  - name: unit\n    command: go\n    args: [test]\n"})
	got := runCLI(t, dir, nil, "up", "--branch", "test-empty")
	require.Contains(t, got.stderr, "no application service")
	require.NotZero(t, got.code)
}
