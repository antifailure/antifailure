package local

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// oneShotDaemon is a daemon holding the containers a one shot command meets:
// possibly one left under the command's name by an earlier run, and the one
// this run creates. It answers the way Docker does where that matters here: a
// create under a name that is already taken is refused, and so is the removal
// of a running container that is not forced.
type oneShotDaemon struct {
	mu sync.Mutex
	// byID holds the labels of every container the daemon has, by identifier.
	// names says which container holds each name, and running which of them
	// are running.
	byID    map[string]map[string]string
	names   map[string]string
	running map[string]bool
	// copyFails makes the copy of a file into a container fail, and
	// removeFails makes every removal fail.
	copyFails   bool
	removeFails bool
	created     []string
	// createdLabels keeps what each create asked for, past the removal.
	createdLabels map[string]map[string]string
	removed       []string
	started       []string
}

func newOneShotDaemon(t *testing.T) *oneShotDaemon {
	t.Helper()
	d := &oneShotDaemon{
		byID: map[string]map[string]string{}, names: map[string]string{}, running: map[string]bool{},
		createdLabels: map[string]map[string]string{},
	}
	respond := func(w http.ResponseWriter, status int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	// find resolves the identifier or the name in a container path.
	find := func(ref string) (string, bool) {
		if _, ok := d.byID[ref]; ok {
			return ref, true
		}
		id, ok := d.names[ref]
		return id, ok
	}
	fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"POST /containers/create*": func(w http.ResponseWriter, r *http.Request) {
			d.mu.Lock()
			defer d.mu.Unlock()
			name := r.URL.Query().Get("name")
			if holder, taken := d.names[name]; taken {
				respond(w, http.StatusConflict, map[string]string{"message": "Conflict. The container name \"/" +
					name + "\" is already in use by container \"" + holder + "\". You have to remove (or rename) " +
					"that container to be able to reuse that name."})
				return
			}
			var body struct {
				Labels map[string]string
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			// Not a word that begins with create, which is the route above.
			id := "this-run"
			d.byID[id] = body.Labels
			d.createdLabels[id] = body.Labels
			d.names[name] = id
			d.created = append(d.created, name)
			respond(w, http.StatusCreated, map[string]string{"Id": id})
		},
		"GET /containers/*": func(w http.ResponseWriter, r *http.Request) {
			d.mu.Lock()
			defer d.mu.Unlock()
			ref := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/v1.47"), "/containers/"), "/json")
			id, ok := find(ref)
			if !ok {
				respond(w, http.StatusNotFound, map[string]string{"message": "No such container: " + ref})
				return
			}
			status := "exited"
			if d.running[id] {
				status = "running"
			}
			respond(w, http.StatusOK, map[string]any{
				"Id":     id,
				"Config": map[string]any{"Labels": d.byID[id]},
				"State":  map[string]any{"Running": d.running[id], "Status": status},
			})
		},
		"DELETE /containers/*": func(w http.ResponseWriter, r *http.Request) {
			d.mu.Lock()
			defer d.mu.Unlock()
			ref := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/v1.47"), "/containers/")
			id, ok := find(ref)
			if !ok {
				respond(w, http.StatusNotFound, map[string]string{"message": "No such container: " + ref})
				return
			}
			if d.removeFails {
				respond(w, http.StatusInternalServerError, map[string]string{"message": "driver failed to remove root filesystem"})
				return
			}
			if d.running[id] && r.URL.Query().Get("force") != "1" {
				respond(w, http.StatusConflict, map[string]string{"message": "You cannot remove a running container " +
					id + ". Stop the container before attempting removal or force remove"})
				return
			}
			delete(d.byID, id)
			delete(d.running, id)
			for name, held := range d.names {
				if held == id {
					delete(d.names, name)
				}
			}
			d.removed = append(d.removed, id)
			w.WriteHeader(http.StatusNoContent)
		},
		"PUT /containers/*": func(w http.ResponseWriter, _ *http.Request) {
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.copyFails {
				respond(w, http.StatusInternalServerError, map[string]string{"message": "no space left on device"})
				return
			}
			w.WriteHeader(http.StatusOK)
		},
		"POST /containers/*": func(w http.ResponseWriter, r *http.Request) {
			d.mu.Lock()
			defer d.mu.Unlock()
			path := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/v1.47"), "/containers/")
			switch {
			case strings.HasSuffix(path, "/start"):
				d.started = append(d.started, strings.TrimSuffix(path, "/start"))
				w.WriteHeader(http.StatusNoContent)
			case strings.HasSuffix(path, "/wait"):
				respond(w, http.StatusOK, map[string]int{"StatusCode": 0})
			default:
				respond(w, http.StatusNotFound, map[string]string{"message": "not a route this daemon has"})
			}
		},
	}, fakes.BehaviorAnswer)
	return d
}

func (d *oneShotDaemon) hold(name, id string, labels map[string]string, running bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.byID[id] = labels
	d.names[name] = id
	d.running[id] = running
}

// labelsOf is the labels a container was created with, kept after its removal.
func (d *oneShotDaemon) labelsOf(id string) map[string]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.createdLabels[id]
}

func (d *oneShotDaemon) failing(copyFails, removeFails bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.copyFails, d.removeFails = copyFails, removeFails
}

func (d *oneShotDaemon) seen() (created, removed, started []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.created...), append([]string(nil), d.removed...), append([]string(nil), d.started...)
}

// oneShotNow is the time on the clock these tests run under, so that nothing
// they create carries the time they happened to run at.
var oneShotNow = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

func oneShotRuntime(t *testing.T) *Runtime {
	t.Helper()
	r, err := New(Options{Clock: clock.NewFake(oneShotNow)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

var oneShotService = provider.ServiceSpec{Name: "web", Image: "example/web:1", Migrate: "migrate up"}

func noJournal(string, string) error { return nil }

// A run that is killed while its migration is running never reaches the
// removal at the end of it, so the container stays, holding a name that is the
// same on every run. The next af up then asked the daemon for that name again
// and was refused as a conflict, and went on being refused until somebody ran
// af down and gave the environment up. A service's own container has always
// been replaced in that state; the command that runs before it was not.
//
// Both commands that run this way are here, because the removal belongs to
// the path they share, and both states the container can be left in: exited,
// when the command finished after the run that started it was gone, and still
// running, when it had not.
func TestRunOnce_ReplacesTheContainerAnInterruptedRunLeftUnderItsName(t *testing.T) {
	commands := []struct {
		what   string
		suffix string
		run    func(r *Runtime, spec provider.EnvSpec) error
	}{
		{"a migration", "web-migrate", func(r *Runtime, spec provider.EnvSpec) error {
			return r.runOnce(context.Background(), spec, oneShotService,
				networks{inner: "inner"}, "10.0.0.2", "migrate up", noJournal)
		}},
		{"a stance command", provider.StanceJobName("search"), func(r *Runtime, spec provider.EnvSpec) error {
			return r.runOnceAs(context.Background(), spec, oneShotService,
				networks{inner: "inner"}, "10.0.0.2", "reindex", provider.StanceJobName("search"),
				"the search datastore's rebuild stance", nil, noJournal)
		}},
	}
	// What a leftover carries: this release marks the container with the
	// command it runs, and an earlier one only with the service that owns it.
	leftovers := []struct {
		by     string
		labels func(suffix string) map[string]string
	}{
		{"this release", func(suffix string) map[string]string {
			l := dockerutil.Managed(dockerutil.KindService, "env-left", oneShotNow)
			l[dockerutil.LabelService] = oneShotService.Name
			l[oneShotLabel] = suffix
			return l
		}},
		{"an earlier release", func(string) map[string]string {
			l := dockerutil.Managed(dockerutil.KindService, "env-left", oneShotNow)
			l[dockerutil.LabelService] = oneShotService.Name
			return l
		}},
	}
	for _, command := range commands {
		for _, leftover := range leftovers {
			for _, running := range []bool{false, true} {
				state := "exited"
				if running {
					state = "still running"
				}
				t.Run(command.what+", left "+state+" by "+leftover.by, func(t *testing.T) {
					d := newOneShotDaemon(t)
					r := oneShotRuntime(t)
					name := containerName("env-left", command.suffix, 1)
					d.hold(name, "left-behind", leftover.labels(command.suffix), running)

					err := command.run(r, provider.EnvSpec{EnvID: "env-left"})
					require.NoError(t, err, "the command must run again after the run before it was interrupted")

					created, removed, started := d.seen()
					require.Equal(t, []string{name}, created)
					require.Equal(t, []string{"left-behind", "this-run"}, removed,
						"the container left behind goes first, and the one this run made goes when its command has finished")
					require.Equal(t, []string{"this-run"}, started)
					require.Equal(t, command.suffix, d.labelsOf("this-run")[oneShotLabel],
						"the container this run made must say which command it runs, or the next run cannot remove it")
				})
			}
		}
	}
}

// The name is a request and the label is the fact. A container somebody else
// made under the same name is theirs, so it is neither removed nor run over,
// and the refusal names it and says what to do about it.
func TestRunOnce_RefusesANameHeldByAContainerAntifailureDidNotMake(t *testing.T) {
	d := newOneShotDaemon(t)
	r := oneShotRuntime(t)
	name := containerName("env-theirs", "web-migrate", 1)
	d.hold(name, "somebody-elses", map[string]string{"com.example": "theirs"}, true)

	err := r.runOnce(context.Background(), provider.EnvSpec{EnvID: "env-theirs"}, oneShotService,
		networks{inner: "inner"}, "10.0.0.2", "migrate up", noJournal)
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN040))
	require.ErrorIs(t, err, dockerutil.ErrNotOurs)
	require.ErrorContains(t, err, "a container Antifailure did not create is already called "+name)
	require.ErrorContains(t, err, "rename or remove that container")

	created, removed, started := d.seen()
	require.Empty(t, created, "a create was sent for a name somebody else's container holds")
	require.Empty(t, removed, "a container this engine did not create was removed")
	require.Empty(t, started)
}

// A leftover that cannot be removed stops the run there, with the daemon's
// reason and the container's name, rather than going on to a create the
// daemon can only refuse as a conflict.
func TestRunOnce_StopsWhenTheContainerAnEarlierRunLeftCannotBeRemoved(t *testing.T) {
	d := newOneShotDaemon(t)
	d.failing(false, true)
	r := oneShotRuntime(t)
	name := containerName("env-stuck", "web-migrate", 1)
	stuck := dockerutil.Managed(dockerutil.KindService, "env-stuck", oneShotNow)
	stuck[oneShotLabel] = "web-migrate"
	d.hold(name, "left-behind", stuck, false)

	err := r.runOnce(context.Background(), provider.EnvSpec{EnvID: "env-stuck"}, oneShotService,
		networks{inner: "inner"}, "10.0.0.2", "migrate up", noJournal)
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN040))
	require.ErrorContains(t, err, "removing "+name+", which an earlier run left behind")
	require.ErrorContains(t, err, "driver failed to remove root filesystem")

	created, _, started := d.seen()
	require.Empty(t, created)
	require.Empty(t, started)
}

// The container exists from the moment it is created, not from the moment it
// starts. A certificate that could not be copied into it returned before the
// removal was arranged, so the container stayed, created and never started,
// under the name the next run needs.
func TestRunOnce_RemovesItsContainerWhenTheCertificateCannotBeCopiedIn(t *testing.T) {
	d := newOneShotDaemon(t)
	d.failing(true, false)
	r := oneShotRuntime(t)

	err := r.runOnce(context.Background(),
		provider.EnvSpec{EnvID: "env-copy", CACertPEM: "-----BEGIN CERTIFICATE-----\n"},
		oneShotService, networks{inner: "inner"}, "10.0.0.2", "migrate up", noJournal)
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN040))

	_, removed, started := d.seen()
	require.Equal(t, []string{"this-run"}, removed, "the container that was created and never started was left behind")
	require.Empty(t, started)
}

// The one shot name is the name a service of the same environment gets when
// it is called <service>-migrate or <store>-stance, and nothing in the
// manifest reserves those names. A running service under that name carries
// the Antifailure label too, so the label alone is no proof that an earlier
// run left the container behind. Such a service is left alone, and the run
// stops loudly, as the create's name conflict always made it stop.
func TestRunOnce_LeavesAServiceThatHoldsTheNameAlone(t *testing.T) {
	commands := []struct {
		what   string
		suffix string
		run    func(r *Runtime, spec provider.EnvSpec) error
	}{
		{"a migration", "web-migrate", func(r *Runtime, spec provider.EnvSpec) error {
			return r.runOnce(context.Background(), spec, oneShotService,
				networks{inner: "inner"}, "10.0.0.2", "migrate up", noJournal)
		}},
		{"a stance command", provider.StanceJobName("search"), func(r *Runtime, spec provider.EnvSpec) error {
			return r.runOnceAs(context.Background(), spec, oneShotService,
				networks{inner: "inner"}, "10.0.0.2", "reindex", provider.StanceJobName("search"),
				"the search datastore's rebuild stance", nil, noJournal)
		}},
	}
	for _, command := range commands {
		t.Run(command.what, func(t *testing.T) {
			d := newOneShotDaemon(t)
			r := oneShotRuntime(t)
			name := containerName("env-svc", command.suffix, 1)
			labels := dockerutil.Managed(dockerutil.KindService, "env-svc", oneShotNow)
			labels[dockerutil.LabelService] = command.suffix
			d.hold(name, "a-running-service", labels, true)

			err := command.run(r, provider.EnvSpec{EnvID: "env-svc"})
			require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN040))
			require.ErrorContains(t, err, name)

			created, removed, started := d.seen()
			require.Empty(t, removed, "a running service of the environment was removed")
			require.Empty(t, created)
			require.Empty(t, started)
		})
	}
}

// The decision on its own, for the holders the daemon tests above do not
// reach: another environment's container, a sidecar, a service that owns the
// command and has the suffix as its own name, and a one shot container of a
// different command.
func TestLeftoverOneShot(t *testing.T) {
	managed := func(kind, env string, extra ...string) map[string]string {
		l := dockerutil.Managed(kind, env, oneShotNow)
		for i := 0; i+1 < len(extra); i += 2 {
			l[extra[i]] = extra[i+1]
		}
		return l
	}
	cases := []struct {
		what   string
		labels map[string]string
		owner  string
		want   bool
	}{
		{"marked by this command", managed(dockerutil.KindService, "e", oneShotLabel, "web-migrate"), "web", true},
		{"left by an earlier release", managed(dockerutil.KindService, "e", dockerutil.LabelService, "web"), "web", true},
		{"the service called web-migrate", managed(dockerutil.KindService, "e", dockerutil.LabelService, "web-migrate"), "web", false},
		{"marked by another command", managed(dockerutil.KindService, "e", oneShotLabel, "api-migrate"), "web", false},
		{"another environment's", managed(dockerutil.KindService, "other", oneShotLabel, "web-migrate"), "web", false},
		{"a sidecar", managed(dockerutil.KindSidecar, "e", dockerutil.LabelService, "web"), "web", false},
		{"not Antifailure's", map[string]string{dockerutil.LabelService: "web"}, "web", false},
		{"no labels", nil, "web", false},
		{"the owner is the suffix", managed(dockerutil.KindService, "e", dockerutil.LabelService, "web-migrate"), "web-migrate", false},
	}
	for _, c := range cases {
		t.Run(c.what, func(t *testing.T) {
			require.Equal(t, c.want, leftoverOneShot(c.labels, "e", c.owner, "web-migrate"))
		})
	}
}
