package secrets

import (
	"errors"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOnlyWindowsTakesARefusalForARemovalInProgress(t *testing.T) {
	t.Parallel()
	denied := &fs.PathError{Op: "open", Path: "generated.env.lock", Err: fs.ErrPermission}
	require.True(t, removing("windows", denied))
	require.False(t, removing("linux", denied), "a folder that cannot be written to has to be reported at once")
	require.False(t, removing("windows", errors.New("the disk is full")))
}
