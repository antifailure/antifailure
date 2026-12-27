package datastore

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPasswordsOfAServerAndItsUsers(t *testing.T) {
	one, err := NewPassword()
	require.NoError(t, err)
	two, err := NewPassword()
	require.NoError(t, err)
	require.Len(t, one, 48)
	require.NotEqual(t, one, two)

	got, public, err := Password([]string{"OTHER=x", "PW=" + one}, "PW")
	require.NoError(t, err)
	require.Equal(t, one, got)
	require.False(t, public)
	_, public, err = Password([]string{"PW=antifailure-local-only"}, "PW")
	require.NoError(t, err)
	require.True(t, public)
	for _, none := range [][]string{nil, {"PW="}, {"PWD=x"}} {
		_, _, err = Password(none, "PW")
		require.ErrorContains(t, err, "PW")
	}

	user := UserPassword(one, "af_env_a")
	require.Equal(t, user, UserPassword(one, "af_env_a"))
	require.NotEqual(t, user, UserPassword(one, "af_env_b"))
	require.NotEqual(t, user, UserPassword(two, "af_env_a"))
	require.NotContains(t, user, one)
}
