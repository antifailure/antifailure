package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// A container's password is its own, so two calls must not return the same
// value. A generator that returned a constant would reopen the hole this
// closed: one leaked address would open every neighbour with one known word.
func TestNewContainerPasswordIsFreshEachTime(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 64; i++ {
		pw, err := newContainerPassword()
		if err != nil {
			t.Fatalf("newContainerPassword: %v", err)
		}
		if pw == "" {
			t.Fatal("newContainerPassword returned an empty password")
		}
		if seen[pw] {
			t.Fatalf("newContainerPassword repeated a value after %d calls", i)
		}
		seen[pw] = true
	}
}

// ConnString recovers a container's password from the environment it was
// started with, so the reader has to find POSTGRES_PASSWORD among the other
// variables and return exactly its value, and report honestly when it is
// absent rather than hand back an empty password that would connect as no one.
func TestPasswordFromContainer(t *testing.T) {
	t.Run("reads the value after the prefix", func(t *testing.T) {
		env := []string{
			"PGDATA=/var/lib/antifailure/pgdata",
			"POSTGRES_USER=antifailure",
			"POSTGRES_PASSWORD=deadbeefcafe",
			"POSTGRES_DB=antifailure",
		}
		got, ok := passwordFromContainer(&container.Config{Env: env})
		if !ok {
			t.Fatal("passwordFromContainer did not find a password that was present")
		}
		if got != "deadbeefcafe" {
			t.Fatalf("passwordFromContainer = %q, want %q", got, "deadbeefcafe")
		}
	})

	t.Run("reports absence rather than an empty value", func(t *testing.T) {
		env := []string{"POSTGRES_USER=antifailure", "POSTGRES_PASSWORD="}
		if got, ok := passwordFromContainer(&container.Config{Env: env}); ok {
			t.Fatalf("passwordFromContainer found %q in an environment with no password", got)
		}
	})

	t.Run("does not match a variable that merely contains the name", func(t *testing.T) {
		env := []string{"NOT_THE_POSTGRES_PASSWORD_VAR=x", "POSTGRES_PASSWORD=real"}
		got, ok := passwordFromContainer(&container.Config{Env: env})
		if !ok || got != "real" {
			t.Fatalf("passwordFromContainer = %q,%v, want %q,true", got, ok, "real")
		}
	})
}

// Nobody comes in from the network before the role has its own password.
func TestPasswordComesBeforeAnyRuleForTheNetwork(t *testing.T) {
	for _, line := range strings.Split(strings.TrimSpace(hbaClosed), "\n") {
		f := strings.Fields(line)
		if f[0] != "local" && f[3] != "127.0.0.1/32" && f[3] != "::1/128" {
			t.Errorf("a server starts with a rule that lets the network in: %s", line)
		}
	}
}

// A branch of an older release runs with its own rules, and may ask for a
// password on the socket. It is somebody's running database, so it is left
// alone and not refused.
func TestAdoptPasswordLeavesABranchOfAnOlderReleaseAlone(t *testing.T) {
	cmd := []string{"postgres", "-c", "shared_preload_libraries=pg_stat_statements"}
	fd := fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /containers/c1/json": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "c1", "Name": "/af-db-env_old", "Config": map[string]any{
				"Cmd": cmd,
				"Env": []string{"POSTGRES_PASSWORD=antifailure-local-only"},
			}})
		},
	}, fakes.BehaviorAnswer)
	p, err := New(Options{Version: 17, Clock: clock.New()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	require.NoError(t, p.adoptPassword(context.Background(), "c1"))
	require.Contains(t, strings.Join(fd.Requests(), "\n"), "GET /containers/c1/json")

	// Left alone, and not in silence.
	said, open := p.BranchWarning(context.Background(), provider.Branch{ProviderRef: "c1"})
	require.True(t, open)
	for _, want := range []string{"af-db-env_old", "Other containers on its Docker networks can open it", "'af down' and then 'af up'"} {
		require.Contains(t, said, want)
	}
	cmd = append(cmd, "-c", hbaSetting)
	said, open = p.BranchWarning(context.Background(), provider.Branch{ProviderRef: "c1"})
	require.Empty(t, said)
	require.False(t, open)
}

// The container is removed, so the error is all that is left of why it stopped.
// What the server wrote stays out of it, because that can quote data.
func TestAServerThatStoppedSaysHow(t *testing.T) {
	state := map[string]any{}
	fd := fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /containers/c1/json": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "c1", "State": state})
		},
	}, fakes.BehaviorHang)
	p, err := New(Options{Version: 17, Clock: clock.New()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	state["Running"] = true
	require.NoError(t, p.stopped(context.Background(), "c1"))
	state["Running"], state["ExitCode"] = false, 3
	require.ErrorIs(t, p.stopped(context.Background(), "c1"), errPostmasterGone)
	require.ErrorContains(t, p.stopped(context.Background(), "c1"), "with exit code 3")
	state["OOMKilled"] = true
	require.ErrorContains(t, p.stopped(context.Background(), "c1"), "more memory than it may have")
	require.NotContains(t, strings.Join(fd.Requests(), "\n"), "/logs")
}

// sleeper is a clock that passes the time at once and remembers every wait.
type sleeper struct {
	clock.Real
	now   time.Time
	slept []time.Duration
}

func (s *sleeper) Now() time.Time { return s.now }
func (s *sleeper) Sleep(ctx context.Context, d time.Duration) error {
	s.now, s.slept = s.now.Add(d), append(s.slept, d)
	return ctx.Err()
}

// A server that is a moment late costs a moment, and one that needs long still gets
// the whole time.
func TestAServerIsAskedAgainSoonAndForTheWholeTime(t *testing.T) {
	fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /containers/c1/json": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "c1", "State": map[string]any{"Running": true}})
		},
		"POST /containers/c1/exec": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		},
	}, fakes.BehaviorAnswer)
	c := &sleeper{now: time.Unix(0, 0)}
	p, err := New(Options{Version: 17, Clock: c})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	require.Error(t, p.ownPassword(context.Background(), "c1", "x"))
	const ms = time.Millisecond
	require.Greater(t, len(c.slept), 6)
	require.Equal(t, []time.Duration{20 * ms, 40 * ms, 80 * ms, 160 * ms, 250 * ms, 250 * ms}, c.slept[:6])
	waited := c.now.Sub(time.Unix(0, 0))
	require.GreaterOrEqual(t, waited, readyTimeout)
	require.Less(t, waited, readyTimeout+250*ms)
}
