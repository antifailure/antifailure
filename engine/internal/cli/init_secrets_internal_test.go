package cli

import (
	"bytes"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// The value was written, so a lock that stayed behind is told and stops nothing.
func TestInitSecrets_ALockThatStayedBehindIsAWarning(t *testing.T) {
	t.Parallel()
	var said bytes.Buffer
	env := &Env{Out: &Output{Err: &said}}
	require.NoError(t, warnOfLeftLock(env, &secrets.LockLeftError{Name: "SESSION_SECRET", File: "generated.env.lock", Err: errors.New("refused")}))
	require.Contains(t, said.String(), "SESSION_SECRET was written to generated.env, but the lock file generated.env.lock could not be removed")

	said.Reset()
	failed := errors.New("the disk is full")
	require.ErrorIs(t, warnOfLeftLock(env, failed), failed)
	require.NoError(t, warnOfLeftLock(env, nil))
	require.Empty(t, said.String())
}
