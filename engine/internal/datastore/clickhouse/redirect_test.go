package clickhouse

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// Each request carries the user, the password and the statement, and ClickHouse
// answers a query itself. The engine picks the image, so this guards against a
// wrong address and not against the code under test.
func TestARedirectIsNotFollowedToAnotherServer(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	db := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer db.Close()

	c, err := parseURL(secrets.New(strings.Replace(db.URL, "http://", "http://u:p@", 1) + "/app"))
	require.NoError(t, err)
	require.Error(t, c.exec(context.Background(), "SELECT 1", nil))
	require.Zero(t, elsewhere.Load(), "another server was asked")
}
