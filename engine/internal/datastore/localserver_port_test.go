package datastore_test

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/datastore/clickhouse"
	"github.com/antifailure/antifailure/engine/internal/datastore/mysql"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
)

func TestLocalServerHostPorts(t *testing.T) {
	for name, ensure := range map[string]func(context.Context) error{
		"mysql": func(ctx context.Context) error {
			_, err := mysql.EnsureLocalServer(ctx, mysql.LocalServerOptions{Name: "test-db", PortFrom: 42000})
			return err
		},
		"clickhouse": func(ctx context.Context) error {
			_, err := clickhouse.EnsureLocalServer(ctx, clickhouse.LocalServerOptions{Name: "test-db", PortFrom: 42000})
			return err
		},
	} {
		t.Run(name+"/create", func(t *testing.T) {
			d := fakes.NewDaemon(t, fakes.Held{Kind: "containers", Name: "test-other", Stopped: true,
				Labels: map[string]string{dockerutil.LabelManaged: "true", dockerutil.LabelHostPort: "42000"}})
			t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
			t.Setenv("DOCKER_API_VERSION", "1.44")
			t.Setenv("DOCKER_TLS_VERIFY", "")
			require.ErrorContains(t, ensure(t.Context()), "this daemon creates nothing")
			require.Len(t, d.Asked(), 1)
			require.Len(t, d.HostPorts(), 1)
			port := d.HostPorts()[0]
			require.NotEmpty(t, port)
			require.NotEqual(t, "42000", port)
			require.True(t, dockerutil.IsOurs(d.Asked()[0]))
			require.Equal(t, port, d.Asked()[0][dockerutil.LabelHostPort])
		})
		t.Run(name+"/restart", func(t *testing.T) {
			var starts atomic.Int32
			fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
				"GET /containers/test-db/json": func(w http.ResponseWriter, _ *http.Request) {
					_, _ = w.Write([]byte(`{"Id":"old","Config":{"Labels":{"dev.antifailure.managed":"true"}},"State":{"Running":false}}`))
				},
				"POST /containers/old/start": func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusInternalServerError)
					if starts.Add(1) == 1 {
						_, _ = w.Write([]byte(`{"message":"bind: address already in use"}`))
						return
					}
					_, _ = w.Write([]byte(`{"message":"no such image"}`))
				},
			}, fakes.BehaviorAnswer)
			require.ErrorContains(t, ensure(t.Context()), "no such image")
			require.EqualValues(t, 2, starts.Load())
		})
	}
}
