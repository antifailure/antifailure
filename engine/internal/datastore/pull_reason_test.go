package datastore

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

var testServer = ServerSpec{Engine: "mysql", Image: "acme/db:17", Port: 3306, PasswordVariable: "MYSQL_ROOT_PASSWORD"}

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
	require.EqualError(t, testServer.ensureImage(context.Background(), cli), "datastore.mysql: pull acme/db:17: toomanyrequests: slow down")
}

// An image that no registry has is said at once. Only a name that another af has
// taken is worth waiting for.
func TestOnlyAnotherAfIsWaitedFor(t *testing.T) {
	taken := false
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case taken && strings.HasSuffix(r.URL.Path, "/containers/create"):
			w.WriteHeader(http.StatusConflict)
		case taken && strings.Contains(r.URL.Path, "/images/"):
			_, _ = io.WriteString(w, "{}")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer daemon.Close()
	cli, err := client.New(client.WithHost(daemon.URL), client.WithAPIVersion("1.44"))
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	find := func() error {
		_, err := testServer.findOrCreate(context.Background(), cli, LocalServerOptions{Name: "af-test", PortFrom: 52000})
		return err
	}
	err = find()
	require.Error(t, err)
	require.NotErrorIs(t, err, errOther)
	taken = true
	require.ErrorIs(t, find(), errOther)
}
