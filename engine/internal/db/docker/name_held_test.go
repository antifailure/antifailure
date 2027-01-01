package docker

import (
	"context"
	"fmt"
	"io"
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
)

// nameDaemon keeps the one name a branch asks for, the way a daemon does: a create meets
// whatever holds it, and only a removal gives it back.
type nameDaemon struct {
	refused int    // how many starts meet a taken port
	broken  int    // how many removals fail
	unfit   bool   // the container takes no files
	wont    bool   // the container does not start, whatever its port
	slow    int    // how many creates still meet a removed container; -1 is every one
	lose    bool   // the first create works and its answer is lost
	other   string // a container of somebody else that takes the name just before the second create

	met func() // runs when a create has met a taken name

	mu       sync.Mutex
	holder   string // whose the name is
	listed   bool   // whether the holder can be seen, or only its name is left
	creates  int
	made     int
	removals []string
}

func (d *nameDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	d.mu.Lock()
	defer d.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	say := func(status int, body string) { w.WriteHeader(status); _, _ = w.Write([]byte(body)) }
	_, ref, _ := strings.Cut(strings.TrimSuffix(r.URL.Path, "/json"), "/containers/")
	seen := d.listed && (ref == "one" || ref == d.holder)
	switch {
	case strings.HasSuffix(r.URL.Path, "/containers/json"):
		say(http.StatusOK, `[]`)
	case strings.Contains(r.URL.Path, "/images/"):
		say(http.StatusOK, `{"Id":"sha256:1","Config":{}}`)
	case strings.HasSuffix(r.URL.Path, "/containers/create"):
		d.creates++
		if !d.listed && d.slow == 0 {
			d.holder = ""
		}
		if d.other != "" && d.creates == 2 {
			d.holder, d.listed = d.other, true
		}
		if d.holder != "" {
			if !d.listed && d.slow > 0 {
				d.slow--
			}
			say(http.StatusConflict, fmt.Sprintf(`{"message":"Conflict. The container name \"/one\" is already in use by container \"%s\"."}`, d.holder))
			if d.met != nil {
				d.met()
			}
			return
		}
		d.made++
		d.holder, d.listed = strings.Repeat(fmt.Sprint(d.made), 64), true
		if d.lose && d.made == 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		say(http.StatusCreated, `{"Id":"`+d.holder+`"}`)
	case strings.HasSuffix(r.URL.Path, "/archive"):
		if d.unfit {
			say(http.StatusInternalServerError, `{"message":"no room for a file"}`)
			return
		}
		say(http.StatusOK, ``)
	case strings.HasSuffix(r.URL.Path, "/start"):
		if d.wont {
			say(http.StatusInternalServerError, `{"message":"exec format error"}`)
			return
		}
		if d.refused > 0 {
			d.refused--
			say(http.StatusInternalServerError, `{"message":"Bind for 127.0.0.1:42000 failed: port is already allocated"}`)
			return
		}
		say(http.StatusNoContent, ``)
	case !seen:
		say(http.StatusNotFound, `{"message":"No such container"}`)
	case r.Method == http.MethodDelete:
		d.removals = append(d.removals, d.holder)
		if d.broken > 0 {
			d.broken--
			say(http.StatusInternalServerError, `{"message":"cannot remove container: device or resource busy"}`)
			return
		}
		d.listed = false
		if d.slow != 0 {
			say(http.StatusConflict, `{"message":"removal of container one is already in progress"}`)
			return
		}
		d.holder = ""
		say(http.StatusNoContent, ``)
	default:
		say(http.StatusOK, `{"Id":"`+d.holder+`","Name":"/one","Config":{}}`)
	}
}

// A branch keeps its name when its port is taken, so the next attempt can meet the
// container of the one before.
func TestStart_ABranchThatMeetsItsOwnName(t *testing.T) {
	first, second := strings.Repeat("1", 64), strings.Repeat("2", 64)
	for _, tc := range []struct {
		name     string
		daemon   *nameDaemon
		creates  int
		removals []string
		got      string
		fails    []string
		silent   string // what the message must not say
	}{
		{name: "the removal works", daemon: &nameDaemon{refused: 1},
			creates: 2, removals: []string{first}, got: second},
		{name: "the removal fails once", daemon: &nameDaemon{refused: 1, broken: 1},
			creates: 2, removals: []string{first, first}, got: second},
		{name: "the removal always fails", daemon: &nameDaemon{refused: 1, broken: 99},
			creates: 1, removals: []string{first, first},
			fails: []string{"port is already allocated", "could not be removed", "device or resource busy"}},
		{name: "it does not start and stays", daemon: &nameDaemon{wont: true, broken: 99},
			creates: 1, removals: []string{first},
			fails: []string{"exec format error", "could not be removed", "device or resource busy"}},
		{name: "it takes no files and stays", daemon: &nameDaemon{unfit: true, broken: 99},
			creates: 1, removals: []string{first},
			fails: []string{"no room for a file", "could not be removed", "device or resource busy"}},
		{name: "every port is taken", daemon: &nameDaemon{refused: 99},
			creates: 4, fails: []string{"port is already allocated"}, silent: "could not be removed",
			removals: []string{first, second, strings.Repeat("3", 64), strings.Repeat("4", 64)}},
		{name: "the container is gone before its name", daemon: &nameDaemon{refused: 1, slow: 3},
			creates: 5, removals: []string{first}, got: second},
		{name: "the name never comes back", daemon: &nameDaemon{refused: 1, slow: -1},
			creates: -1, removals: []string{first}, fails: []string{"of the attempt before", "already in use", first}},
		{name: "somebody else took the name", daemon: &nameDaemon{refused: 1, other: strings.Repeat("e", 64)},
			creates: 2, removals: []string{first}, silent: "of the attempt before",
			fails: []string{"create the container one", "already in use by container", strings.Repeat("e", 64)}},
		{name: "the answer to the create is lost", daemon: &nameDaemon{lose: true},
			creates: 1, fails: []string{"create the container one", "error during connect"}, silent: "already in use"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setSettleVars(t, 5*time.Millisecond, 300*time.Millisecond)
			d := tc.daemon
			srv := httptest.NewServer(d)
			defer srv.Close()
			cli, err := client.New(client.WithHost(srv.URL), client.WithAPIVersion("1.47"))
			require.NoError(t, err)
			defer func() { _ = cli.Close() }()
			p := &Provider{cli: cli, clock: clock.New(), ports: dockerutil.NewPortAllocator(42000, cli.ContainerList)}

			got, err := p.start(context.Background(), "one", "postgres:17", map[string]string{LabelKind: "branch"}, nil, nil)
			d.mu.Lock()
			defer d.mu.Unlock()
			require.Equal(t, tc.removals, d.removals)
			if tc.creates >= 0 {
				require.Equal(t, tc.creates, d.creates)
			}
			if tc.fails == nil {
				require.NoError(t, err)
				require.Equal(t, tc.got, got.id)
				return
			}
			for _, part := range tc.fails {
				require.ErrorContains(t, err, part)
			}
			if tc.silent != "" {
				require.NotContains(t, err.Error(), tc.silent)
			}
		})
	}
}

// Nobody waits for a name after an interrupt, and what holds it is left alone.
func TestStart_AnInterruptEndsTheWaitForItsOwnName(t *testing.T) {
	setSettleVars(t, 4*time.Second, 20*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The answer has reached the start by then, and the next try is seconds away.
	d := &nameDaemon{refused: 1, slow: -1, met: func() { time.AfterFunc(50*time.Millisecond, cancel) }}
	srv := httptest.NewServer(d)
	defer srv.Close()
	cli, err := client.New(client.WithHost(srv.URL), client.WithAPIVersion("1.47"))
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	p := &Provider{cli: cli, clock: clock.New(), ports: dockerutil.NewPortAllocator(42000, cli.ContainerList)}

	began := time.Now()
	_, err = p.start(ctx, "one", "postgres:17", map[string]string{LabelKind: "branch"}, nil, nil)
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, time.Since(began), 2*time.Second)
	d.mu.Lock()
	defer d.mu.Unlock()
	require.Equal(t, 2, d.creates)
	require.Len(t, d.removals, 1)
}
