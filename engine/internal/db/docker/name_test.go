package docker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Two copies that are built beside each other read the same time on a machine whose clock
// moves in steps. With one name the second takes the container of the first away, or fails.
func TestRefreshGolden_TwoAtTheSameMomentHaveTwoNames(t *testing.T) {
	var mu sync.Mutex
	var names []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			_, _ = w.Write([]byte(`[]`))
		case strings.Contains(r.URL.Path, "/images/"):
			_, _ = w.Write([]byte(`{"Id":"sha256:1","Config":{}}`))
		case strings.HasSuffix(r.URL.Path, "/containers/create"):
			mu.Lock()
			names = append(names, r.URL.Query().Get("name"))
			mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"far enough"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"No such container"}`))
		}
	}))
	defer srv.Close()
	cli, err := client.New(client.WithHost(srv.URL), client.WithAPIVersion("1.47"))
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()

	p := &Provider{
		cli: cli, clock: clock.NewFake(time.Date(2026, 12, 29, 23, 12, 0, 0, time.UTC)),
		version: 17, ports: dockerutil.NewPortAllocator(42000, cli.ContainerList),
	}
	ended := make(chan error, 2)
	for range cap(ended) {
		go func() {
			_, err := p.RefreshGolden(context.Background(), provider.GoldenSpec{Version: 17})
			ended <- err
		}()
	}
	for range cap(ended) {
		require.ErrorContains(t, <-ended, "far enough")
	}
	require.Len(t, names, 2)
	require.NotEqual(t, names[0], names[1])
}

// Whatever holds the name or the port, a candidate gets another try under a name that
// nothing holds. A branch is found by its name, so it keeps it.
func TestStart_AnotherAttemptOfACandidateHasAnotherName(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		create     int // how many creates meet a taken name
		start      int // how many starts meet a taken port
		want       []string
		fails      string
	}{
		{name: "the name is taken", kind: "candidate", create: 1, want: []string{"one", "one-again-1"}},
		{name: "the port is taken", kind: "candidate", start: 2, want: []string{"one", "one-again-1", "one-again-2"}},
		{name: "every name is taken", kind: "candidate", create: 99,
			want: []string{"one", "one-again-1", "one-again-2", "one-again-3"}, fails: "already in use"},
		{name: "a branch and the port", kind: "branch", start: 1, want: []string{"one", "one"}},
		{name: "a branch and the name", kind: "branch", create: 1, want: []string{"one"}, fails: "already in use"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var names []string
			started := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				say := func(status int, body string) { w.WriteHeader(status); _, _ = w.Write([]byte(body)) }
				switch {
				case strings.HasSuffix(r.URL.Path, "/containers/json"):
					say(http.StatusOK, `[]`)
				case strings.Contains(r.URL.Path, "/images/"):
					say(http.StatusOK, `{"Id":"sha256:1","Config":{}}`)
				case strings.HasSuffix(r.URL.Path, "/containers/create"):
					names = append(names, r.URL.Query().Get("name"))
					if len(names) <= tc.create {
						say(http.StatusConflict, `{"message":"Conflict. The container name is already in use by container 1"}`)
						return
					}
					say(http.StatusCreated, `{"Id":"made"}`)
				case strings.HasSuffix(r.URL.Path, "/archive"):
					say(http.StatusOK, ``)
				case strings.HasSuffix(r.URL.Path, "/start"):
					if started++; started <= tc.start {
						say(http.StatusInternalServerError, `{"message":"driver failed: Bind for 127.0.0.1:42000 failed: port is already allocated"}`)
						return
					}
					say(http.StatusNoContent, ``)
				default:
					say(http.StatusNotFound, `{"message":"No such container"}`)
				}
			}))
			defer srv.Close()
			cli, err := client.New(client.WithHost(srv.URL), client.WithAPIVersion("1.47"))
			require.NoError(t, err)
			defer func() { _ = cli.Close() }()
			p := &Provider{cli: cli, clock: clock.New(), ports: dockerutil.NewPortAllocator(42000, cli.ContainerList)}

			got, err := p.start(context.Background(), "one", "postgres:17", map[string]string{LabelKind: tc.kind}, nil, nil)
			require.Equal(t, tc.want, names)
			if tc.fails != "" {
				require.ErrorContains(t, err, tc.fails)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want[len(tc.want)-1], got.name)
		})
	}
}
