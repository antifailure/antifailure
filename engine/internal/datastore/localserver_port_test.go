package datastore_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

// Two runs want the server at once. The start of the first fails because its port is
// taken, and the second starts the same container as soon as the port is free. The first
// then leaves it alone and uses it as well.
func TestLocalServerThatAnotherRunStartedIsKept(t *testing.T) {
	const ready = 2 * time.Second
	for name, ensure := range map[string]func(context.Context) error{
		"mysql": func(ctx context.Context) error {
			_, err := mysql.EnsureLocalServer(ctx, mysql.LocalServerOptions{Name: "test-db", PortFrom: 42000, Ready: ready})
			return err
		},
		"clickhouse": func(ctx context.Context) error {
			_, err := clickhouse.EnsureLocalServer(ctx, clickhouse.LocalServerOptions{Name: "test-db", PortFrom: 42000, Ready: ready})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			var creates, removals atomic.Int32
			var running atomic.Bool
			say := func(code int, body string) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(code)
					_, _ = w.Write([]byte(body))
				}
			}
			fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
				"GET /images/*":        say(http.StatusOK, `{"Id":"sha256:fake"}`),
				"GET /containers/json": say(http.StatusOK, `[]`),
				"GET /containers/test-db/json": func(w http.ResponseWriter, r *http.Request) {
					if !running.Load() {
						say(http.StatusNotFound, `{"message":"No such container: test-db"}`)(w, r)
						return
					}
					say(http.StatusOK, `{"Id":"c1","Config":{"Labels":{"dev.antifailure.managed":"true"},
						"Env":["MYSQL_ROOT_PASSWORD=x","CLICKHOUSE_PASSWORD=x"]},"State":{"Running":true},
						"NetworkSettings":{"Ports":{"1/tcp":[{"HostIp":"127.0.0.1","HostPort":"1"}]}}}`)(w, r)
				},
				"POST /containers/create": func(w http.ResponseWriter, r *http.Request) {
					checkServerConfig(t, name, r)
					creates.Add(1)
					say(http.StatusCreated, `{"Id":"c1","Warnings":[]}`)(w, r)
				},
				"POST /containers/c1/start": func(w http.ResponseWriter, r *http.Request) {
					running.Store(true)
					say(http.StatusInternalServerError, `{"message":"bind: address already in use"}`)(w, r)
				},
				"GET /containers/c1/json": say(http.StatusOK, `{"Id":"c1","State":{"StartedAt":"0001-01-01T00:00:00Z"}}`),
				"DELETE /containers/c1": func(w http.ResponseWriter, r *http.Request) {
					if force := r.URL.Query().Get("force"); running.Load() && force != "1" && force != "true" {
						say(http.StatusConflict, `{"message":"container is running: stop the container before removing or force remove"}`)(w, r)
						return
					}
					removals.Add(1)
					running.Store(false)
					w.WriteHeader(http.StatusNoContent)
				},
			}, fakes.BehaviorAnswer)
			// Nothing listens behind the port, so a run that came to use the server ends here.
			require.ErrorContains(t, ensure(t.Context()), "did not answer within "+ready.String())
			require.Zero(t, removals.Load(), "a server that another run had started was removed")
			require.EqualValues(t, 1, creates.Load())
		})
	}
}

func checkServerConfig(t *testing.T, name string, r *http.Request) {
	t.Helper()
	var body struct {
		Image      string
		Env, Cmd   []string
		Labels     map[string]string
		HostConfig struct {
			PortBindings map[string][]struct{ HostIP string }
		}
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Error(err)
		return
	}
	image, port, password := mysql.LocalServerImage, "3306/tcp", "MYSQL_ROOT_PASSWORD="
	if name == "clickhouse" {
		image, port, password = clickhouse.LocalServerImage, "8123/tcp", "CLICKHOUSE_PASSWORD="
		if !slices.Contains(body.Cmd, "--access_control_improvements.table_engines_require_grant=true") ||
			!slices.Contains(body.Env, "CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1") {
			t.Error("missing ClickHouse access settings")
		}
	} else if !slices.Contains(body.Cmd, "--log-bin-trust-function-creators=1") {
		t.Error("missing MySQL function creation setting")
	}
	bindings := body.HostConfig.PortBindings[port]
	if body.Image != image || body.Labels[dockerutil.LabelKind] != name+"-server" ||
		len(bindings) != 1 || bindings[0].HostIP != "127.0.0.1" {
		t.Errorf("wrong image, label or loopback binding for %s", name)
	}
	if len(body.Env) == 0 || !strings.HasPrefix(body.Env[0], password) || body.Env[0] == password {
		t.Errorf("missing admin password for %s", name)
	}
}

// One run removes the server that it could not start, while another run, which found it
// there and on no network, is about to use it. Whichever question of the other run meets
// the removal, that run starts over and makes a server of its own.
func TestLocalServerThatIsBeingRemovedIsMadeAnew(t *testing.T) {
	const id = "c1"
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
		// The questions about the container in their order, and what Docker says to each
		// one while the container is being removed. It answers a look as before.
		for n, step := range []struct {
			what, removing string
			code           int
		}{
			{what: "look before the connect"},
			{"connect before the start", "Container c1 is marked for removal and cannot be connected or disconnected to the network", 500},
			{"start", "container is marked for removal and cannot be started", 409},
			{what: "look after the start"},
			{"connect after the start", "Container c1 is marked for removal and cannot be connected or disconnected to the network", 500},
		} {
			for when, answer := range map[string]struct {
				code    int
				message string
			}{
				"being removed": {step.code, step.removing},
				"gone":          {http.StatusNotFound, "No such container: " + id},
			} {
				if answer.code == 0 {
					continue
				}
				t.Run(name+"/"+step.what+"/"+when, func(t *testing.T) {
					var asked, creates atomic.Int32
					var gone atomic.Bool
					say := func(w http.ResponseWriter, code int, message string) {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(code)
						_, _ = w.Write([]byte(`{"message":"` + message + `"}`))
					}
					// ask counts a question, and says whether the removal answered it.
					ask := func(w http.ResponseWriter) bool {
						if int(asked.Add(1))-1 != n {
							return false
						}
						gone.Store(true)
						say(w, answer.code, answer.message)
						return true
					}
					look := func(w http.ResponseWriter) {
						_, _ = w.Write([]byte(`{"Id":"c1","Config":{"Labels":{"dev.antifailure.managed":"true"}},
							"State":{"Running":false},"HostConfig":{"NetworkMode":"bridge"},"NetworkSettings":{"Networks":{}}}`))
					}
					fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
						"GET /images/*":        func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"Id":"sha256:fake"}`)) },
						"GET /containers/json": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`[]`)) },
						"GET /containers/test-db/json": func(w http.ResponseWriter, _ *http.Request) {
							if gone.Load() {
								say(w, http.StatusNotFound, "No such container: test-db")
								return
							}
							look(w)
						},
						"GET /containers/c1/json": func(w http.ResponseWriter, _ *http.Request) {
							if !ask(w) {
								look(w)
							}
						},
						"POST /networks/bridge/connect": func(w http.ResponseWriter, _ *http.Request) {
							if !ask(w) {
								w.WriteHeader(http.StatusOK)
							}
						},
						"POST /containers/c1/start": func(w http.ResponseWriter, _ *http.Request) {
							if !ask(w) {
								w.WriteHeader(http.StatusNoContent)
							}
						},
						"POST /containers/create": func(w http.ResponseWriter, _ *http.Request) {
							creates.Add(1)
							say(w, http.StatusInternalServerError, "this daemon creates nothing")
						},
					}, fakes.BehaviorAnswer)
					require.ErrorContains(t, ensure(t.Context()), "this daemon creates nothing")
					require.EqualValues(t, n+1, asked.Load(), "the removal met another question")
					require.EqualValues(t, 1, creates.Load())
				})
			}
		}
	}
}
