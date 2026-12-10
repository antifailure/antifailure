package supabase

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// TestDeleteBranch_ClearsPersistenceBeforeTheFirstDelete asserts the exact
// order GET, PATCH with body persistent false, DELETE, and that the DELETE was
// never sent while the branch was still persistent (the fake answers a DELETE
// of a persistent branch with 422, so a DELETE sent first would show up as an
// extra call).
func TestDeleteBranch_ClearsPersistenceBeforeTheFirstDelete(t *testing.T) {
	f := newFakeAPI(t)
	f.persist["br1"] = true
	srv := f.serve()

	require.NoError(t, f.client(srv).DeleteBranch(context.Background(), "br1"))

	// The order must be: GET (refuseParent), PATCH (clear persistence), DELETE.
	require.Equal(t, []string{
		"GET /branches/br1",
		"PATCH /branches/br1",
		"DELETE /branches/br1",
	}, f.calls)
	require.True(t, f.deleted["br1"])
}

// TestDeleteBranch_AlreadyGoneAfterThePatchIsSuccess tests that when the PATCH
// answers 404 (branch already gone), we return nil without sending a DELETE.
func TestDeleteBranch_AlreadyGoneAfterThePatchIsSuccess(t *testing.T) {
	f := newFakeAPI(t)
	// Script the PATCH to return 404
	f.script["PATCH /branches/br1"] = []scripted{
		{http.StatusNotFound, `{"message":"Not Found"}`},
	}
	srv := f.serve()

	require.NoError(t, f.client(srv).DeleteBranch(context.Background(), "br1"))

	// The order must be: GET (refuseParent), PATCH, then stop (no DELETE).
	require.Equal(t, []string{
		"GET /branches/br1",
		"PATCH /branches/br1",
	}, f.calls)
	require.False(t, f.deleted["br1"])
}

// TestDeleteBranch_FallsBackOnceWhenDeleteStillSaysPersistent tests the
// fallback path: script the fake so the DELETE answers the persistent 422 once
// more after the PATCH. Result calls: GET, PATCH, DELETE, PATCH, DELETE and
// success. And when the second DELETE also refuses, the error is returned and
// there are exactly those five calls (no loop).
func TestDeleteBranch_FallsBackOnceWhenDeleteStillSaysPersistent(t *testing.T) {
	t.Run("fallback succeeds on second attempt", func(t *testing.T) {
		f := newFakeAPI(t)
		f.persist["br1"] = true
		// Script the DELETE to return 422 on first call, then 200 on second.
		// Also script the PATCHes to succeed (the fake's normal handler would
		// also work, but we script to be explicit about the sequence).
		f.script["DELETE /branches/br1"] = []scripted{
			{http.StatusUnprocessableEntity, `{"message":"Cannot delete persistent branch."}`},
			{http.StatusOK, `{"message":"ok"}`},
		}
		srv := f.serve()

		require.NoError(t, f.client(srv).DeleteBranch(context.Background(), "br1"))

		// Order: GET, PATCH, DELETE (fails), PATCH, DELETE (succeeds)
		require.Equal(t, []string{
			"GET /branches/br1",
			"PATCH /branches/br1",
			"DELETE /branches/br1",
			"PATCH /branches/br1",
			"DELETE /branches/br1",
		}, f.calls)
		// The fake's deleted map is only updated by the normal handler, not by
		// scripted responses, so we don't assert on f.deleted here.
	})

	t.Run("fallback fails on second attempt, returns error, no loop", func(t *testing.T) {
		f := newFakeAPI(t)
		f.persist["br1"] = true
		// Script both DELETEs to return 422 persistent
		f.script["DELETE /branches/br1"] = []scripted{
			{http.StatusUnprocessableEntity, `{"message":"Cannot delete persistent branch."}`},
			{http.StatusUnprocessableEntity, `{"message":"Cannot delete persistent branch."}`},
		}
		srv := f.serve()

		err := f.client(srv).DeleteBranch(context.Background(), "br1")

		require.Error(t, err)
		require.Contains(t, err.Error(), "Cannot delete persistent branch")
		// Exactly 5 calls: GET, PATCH, DELETE, PATCH, DELETE (no loop)
		require.Equal(t, []string{
			"GET /branches/br1",
			"PATCH /branches/br1",
			"DELETE /branches/br1",
			"PATCH /branches/br1",
			"DELETE /branches/br1",
		}, f.calls)
	})
}

// TestDeleteBranch_NeverSendsAPatchForTheDefaultBranch tests that using the
// projectAPI fake with the default row, DeleteBranch returns AF-DB-048 and the
// recorded calls contain no PATCH and no DELETE.
func TestDeleteBranch_NeverSendsAPatchForTheDefaultBranch(t *testing.T) {
	f, p := newProjectAPI(t)
	f.seed(production("main"))

	err := p.client.DeleteBranch(context.Background(), "default-row")

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
	// No PATCH, no DELETE - only the initial GET from refuseParent
	require.Equal(t, []string{
		"GET /branches/default-row",
	}, f.recorded())
}

// TestDeleteBranch_DefaultBranchViaProjectRefSendsNothing tests that when the
// project reference is used as the branch id, nothing is sent (not even the
// read).
func TestDeleteBranch_DefaultBranchViaProjectRefSendsNothing(t *testing.T) {
	f, p := newProjectAPI(t)
	f.seed(production("main"))

	err := p.client.DeleteBranch(context.Background(), "proj")

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
	require.Empty(t, f.recorded())
}

// TestDeleteBranch_NonPersistentBranchDeletesInOneCall tests that a branch
// that is not persistent (should not happen in practice) is deleted with a
// single DELETE after the read.
func TestDeleteBranch_NonPersistentBranchDeletesInOneCall(t *testing.T) {
	f := newFakeAPI(t)
	// Don't set persist["br1"] = true, so it defaults to false
	srv := f.serve()

	require.NoError(t, f.client(srv).DeleteBranch(context.Background(), "br1"))

	require.Equal(t, []string{
		"GET /branches/br1",
		"PATCH /branches/br1", // Still sends PATCH false (idempotent)
		"DELETE /branches/br1",
	}, f.calls)
	require.True(t, f.deleted["br1"])
}

// TestDeleteBranch_PATCHFailsWithNon404ReturnsWrappedError tests that when
// the initial PATCH fails with something other than 404, the error is wrapped.
func TestDeleteBranch_PATCHFailsWithNon404ReturnsWrappedError(t *testing.T) {
	f := newFakeAPI(t)
	// Script the PATCH to return a 500. The client retries 4 times by default,
	// so provide 4 scripted responses.
	f.script["PATCH /branches/br1"] = []scripted{
		{http.StatusInternalServerError, `{"message":"internal error"}`},
		{http.StatusInternalServerError, `{"message":"internal error"}`},
		{http.StatusInternalServerError, `{"message":"internal error"}`},
		{http.StatusInternalServerError, `{"message":"internal error"}`},
	}
	srv := f.serve()

	err := f.client(srv).DeleteBranch(context.Background(), "br1")

	require.Error(t, err)
	require.Contains(t, err.Error(), "supabase: clear persistence before deleting branch br1")
	require.Contains(t, err.Error(), "internal error")
	// GET + 4 PATCH retries
	require.Equal(t, []string{
		"GET /branches/br1",
		"PATCH /branches/br1",
		"PATCH /branches/br1",
		"PATCH /branches/br1",
		"PATCH /branches/br1",
	}, f.calls)
}
