package env

import (
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// The next step printed "Add a Dockerfile to {path}", with the braces.
func TestNoWayToBuild_NamesTheFolder(t *testing.T) {
	t.Parallel()
	for dir, want := range map[string]string{
		"engine/cmd/proxy": "Add a Dockerfile to engine/cmd/proxy,",
		"":                 "Add a Dockerfile to the repository root,",
	} {
		var coded *aferrors.Error
		require.True(t, aferrors.As(noWayToBuild("proxy", dir), &coded))
		require.Contains(t, coded.NextStep(), want)
		require.NotContains(t, coded.NextStep(), "{")
	}
}
