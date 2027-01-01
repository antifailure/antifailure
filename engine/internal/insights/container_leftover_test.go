package insights_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// unattached is a database that cannot be put on the network, so Apply ends there.
type unattached struct{ stop context.CancelFunc }

func (u unattached) AttachToNetwork(context.Context, string, string, string) (int, error) {
	if u.stop != nil {
		u.stop()
	}
	return 0, errors.New("no such container")
}

// A run that was killed leaves its network, and Docker refuses a second one of that name. It
// goes when the lock of the folder proves that nobody uses it. Otherwise a run that is still
// going would lose its database.
func TestANetworkOfAnEarlierRunIsOnlyRemovedWhenNobodyCanUseIt(t *testing.T) {
	cleared := []string{"disconnect old", "delete old", "create", "delete new"}
	for name, c := range map[string]struct {
		env, owner  string
		alone, stop bool
		want        []string
	}{
		"our own": {env: "shop", owner: "mine", alone: true, want: cleared},
		// A run that is stopped while it attaches the database leaves nothing either.
		"stopped":                          {env: "shop", owner: "mine", alone: true, stop: true, want: cleared},
		"another job of the same project":  {env: "shop", owner: "mine"},
		"a computer that shares Docker":    {env: "shop", owner: "elsewhere", alone: true},
		"an older af, which wrote no name": {env: "shop", alone: true},
		"another environment":              {env: "another", owner: "mine", alone: true},
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var did []string
			gone := false
			note := func(s string) { mu.Lock(); did = append(did, s); mu.Unlock() }
			labels := dockerutil.Managed("rehearsal", c.env, time.Unix(0, 0))
			if c.owner != "" {
				labels[dockerutil.LabelOwner] = c.owner
			}
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Api-Version", "1.47")
				path := q.URL.Path[strings.LastIndex(q.URL.Path, "/")+1:]
				switch {
				case strings.HasSuffix(q.URL.Path, "/_ping"):
				case strings.HasSuffix(q.URL.Path, "/networks/create"):
					if !gone {
						http.Error(w, `{"message":"network with name af-rehearse-shop already exists"}`, http.StatusConflict)
						return
					}
					note("create")
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(`{"Id":"new"}`))
				case strings.HasSuffix(q.URL.Path, "/disconnect"):
					note("disconnect old")
				case q.Method == http.MethodDelete:
					note("delete " + path)
					gone = gone || path == "old"
					w.WriteHeader(http.StatusNoContent)
				case strings.Contains(q.URL.Path, "/networks/") && !gone:
					_ = json.NewEncoder(w).Encode(map[string]any{"Id": "old", "Name": "af-rehearse-shop", "Labels": labels,
						"Containers": map[string]any{"1": map[string]any{"Name": "shop-db"}, "2": map[string]any{"Name": "af-rehearse-shop"}}})
				default:
					http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
				}
			}))
			defer daemon.Close()
			t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(daemon.URL, "http://"))

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			database := unattached{}
			if c.stop {
				database.stop = cancel
			}
			a := &insights.ContainerApplier{Image: "shop", Command: "migrate", EnvID: "shop", Database: database, DatabaseRef: "db",
				Owner: &dockerutil.Owner{Hash: "mine"}, Alone: c.alone}
			_, err := a.Apply(ctx, secrets.New("postgres://u:p@127.0.0.1/shop"), nil)
			require.Error(t, err)
			fault, said := insights.MigrationStopped(err)
			require.False(t, fault, "the migration did not run")
			if c.want == nil {
				require.Empty(t, did, "a run that is still going lost something")
				require.Contains(t, said, "another run may be using it")
				require.Contains(t, said, "docker network disconnect -f af-rehearse-shop shop-db && docker rm -f af-rehearse-shop && docker network rm af-rehearse-shop")
				return
			}
			require.ErrorContains(t, err, "attach the branch")
			require.ElementsMatch(t, append([]string{"disconnect old"}, c.want...), did)
		})
	}
}
