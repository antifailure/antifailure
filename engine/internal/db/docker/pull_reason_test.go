package docker

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

// The daemon accepts the pull and says further on that it failed.
func TestAPullThatFailsSaysWhatTheRegistrySaid(t *testing.T) {
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/images/create") {
			_, _ = io.WriteString(w, `{"errorDetail":{"message":"toomanyrequests: slow down"},"error":"toomanyrequests: slow down"}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer daemon.Close()
	cli, err := client.New(client.WithHost(daemon.URL), client.WithAPIVersion("1.44"))
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	require.EqualError(t, (&Provider{cli: cli}).ensureImage(context.Background(), "acme/db:17"), "db.docker: pull acme/db:17: toomanyrequests: slow down")
}
