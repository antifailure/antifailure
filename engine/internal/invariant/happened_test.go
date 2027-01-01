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

func TestWriteEvidence(t *testing.T) {
	e := Expected{Invariant: schema.Invariant{SQL: "SELECT private"}, before: &before{count: 3, digests: []int64{2, 1, 2}}, Met: true, after: &before{count: 2, digests: []int64{1, 2}}}
	saved := e.Evidence()
	require.NotContains(t, saved.Definition, "private")
	require.NotContains(t, saved.Observed, "private")
	e.after.digests[0], e.after.digests[1] = e.after.digests[1], e.after.digests[0]
	e.before.digests = []int64{1, 2, 2}
	require.Equal(t, saved, e.Evidence())
	e.before.digests[2] = 1
	require.NotEqual(t, saved.Before, e.Evidence().Before)
	e.after.digests[1] = 3
	require.NotEqual(t, saved.Observed, e.Evidence().Observed)
	e.Invariant.SQL += " WHERE true"
	require.NotEqual(t, saved.Definition, e.Evidence().Definition)
	e.before = &before{count: maxDigests + 1}
	require.Equal(t, "count-only:20001", e.Evidence().Before)
}
