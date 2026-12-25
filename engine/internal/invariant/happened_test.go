package invariant

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// What was seen during the workflows stays seen. A database that is gone
// afterwards must not turn it into "not known".
func TestSettle_DoesNotAskAgainForWhatAlreadyHappened(t *testing.T) {
	exp := ExpectAnyRow([]schema.Invariant{{Name: "refunded", SQL: "SELECT 1"}})
	exp[0].Met = true
	fc := &fakeConnector{connectErr: func(int) error { return errors.New("connection refused") }}
	got := Settle(t.Context(), fc.connect, exp, Options{})[0]
	require.True(t, got.Met)
	require.NoError(t, got.Err)
	require.Zero(t, fc.connects)

	exp[0].Met = false
	require.ErrorContains(t, Settle(t.Context(), fc.connect, exp, Options{})[0].Err, "connection refused")
}
