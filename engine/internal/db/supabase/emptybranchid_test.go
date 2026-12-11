package supabase

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// The personas step asked for GET /v1/branches/ with no id and Supabase
// answered 404 "Cannot GET". No call built from an empty branch id may leave
// the process, whichever method it is.
func TestNoRequestIsBuiltFromAnEmptyBranchID(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Key: secrets.New("sbp_test"), ProjectRef: "proj"}
	ctx := context.Background()

	_, err := c.GetDetail(ctx, "")
	require.Error(t, err)
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB049))
	require.Error(t, c.DeleteBranch(ctx, ""))
	require.Error(t, c.Rename(ctx, "", "x"))
	require.Error(t, c.SetPersistent(ctx, "", true))
	_, err = c.WaitReady(ctx, "")
	require.Error(t, err)
	require.Zero(t, atomic.LoadInt32(&hits), "nothing was sent")

	for path, want := range map[string]bool{
		"/branches/":           true,
		"/branches//extra":     true,
		"/branches/?x=1":       true,
		"/branches/abc":        false,
		"/branches/abc/push":   false,
		"/projects/p/branches": false,
		"/projects/p/api-keys": false,
	} {
		require.Equal(t, want, emptyBranchID(path), path)
	}
}
