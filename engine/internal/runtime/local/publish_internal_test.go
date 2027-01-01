package local

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/stretchr/testify/require"
)

// forwarderDaemon is a daemon that knows forwarders and nothing else.
//
// It refuses the first refusals starts the way a real one refuses a host port
// somebody else holds, and after that it starts what it is asked to and
// answers an inspect by name with the port it bound. Every call is written
// down, because what these tests are about is the order.
type forwarderDaemon struct {
	mu       sync.Mutex
	refusals int
	calls    []string
	// asked is the host port of each create, in order.
	asked []string
	// held is the container that was started, by the name it was created
	// under, with the host port it holds.
	held map[string]string
	// created is every container made, by id, with its name and host port.
	created map[string][2]string
	labels  map[string]string
	// cmds is the command line of each create, in order.
	cmds        [][]string
	entrypoints [][]string
}

func newForwarderDaemon(t *testing.T, refusals int) *forwarderDaemon {
	t.Helper()
	d := &forwarderDaemon{
		refusals: refusals,
		held:     map[string]string{},
		created:  map[string][2]string{},
		labels:   dockerutil.Managed(dockerutil.KindSidecar, "shop-main-1a2b3c", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
	}
	fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /containers/*":        d.inspect,
		"GET /networks/*":          d.network,
		"POST /containers/create*": d.create,
		"POST /containers/*":       d.start,
		"POST /networks/*":         d.connect,
		"DELETE /containers/*":     d.remove,
	}, fakes.BehaviorAnswer)
	return d
}

func (d *forwarderDaemon) note(format string, args ...any) {
	d.calls = append(d.calls, fmt.Sprintf(format, args...))
}

func (d *forwarderDaemon) refuse(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": message})
}

// ref is the last path segment before /json, /start and the like.
func ref(path, suffix string) string {
	path = strings.TrimSuffix(path, suffix)
	return path[strings.LastIndex(path, "/")+1:]
}

func (d *forwarderDaemon) inspect(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	who := ref(r.URL.Path, "/json")
	port, running := d.held[who]
	if c, ok := d.created[who]; ok && !running {
		// By id, which is how a failed attempt is looked up before it is
		// removed. It was never started, so it publishes nothing.
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id": who, "Name": "/" + c[0],
			"Config": map[string]any{"Labels": d.labels},
		})
		return
	}
	if !running {
		d.refuse(w, http.StatusNotFound, "No such container: "+who)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"Id": who, "Name": "/" + who,
		"Config": map[string]any{"Labels": d.labels},
		"NetworkSettings": map[string]any{"Ports": map[string]any{
			"8080/tcp": []map[string]string{{"HostIp": "127.0.0.1", "HostPort": port}},
		}},
	})
}

// network answers an inspect of the environment's inner network with its
// address range.
func (d *forwarderDaemon) network(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"Id": ref(r.URL.Path, ""), "Name": ref(r.URL.Path, ""),
		"IPAM": map[string]any{"Config": []map[string]string{{"Subnet": "10.89.0.0/24"}}},
	})
}

func (d *forwarderDaemon) create(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var body struct {
		Cmd        []string
		Entrypoint []string
		HostConfig struct {
			PortBindings map[string][]struct{ HostPort string }
		}
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	port := ""
	for _, bindings := range body.HostConfig.PortBindings {
		for _, b := range bindings {
			port = b.HostPort
		}
	}
	name := r.URL.Query().Get("name")
	id := fmt.Sprintf("c%d", len(d.created)+1)
	d.created[id] = [2]string{name, port}
	d.asked = append(d.asked, port)
	d.cmds = append(d.cmds, body.Cmd)
	d.entrypoints = append(d.entrypoints, body.Entrypoint)
	d.note("create %s on %s", name, port)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]string{"Id": id})
}

func (d *forwarderDaemon) connect(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func (d *forwarderDaemon) start(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	id := ref(r.URL.Path, "/start")
	c := d.created[id]
	if d.refusals > 0 {
		d.refusals--
		d.note("refuse %s", c[1])
		// Word for word what a daemon says when another container holds the
		// host port.
		d.refuse(w, http.StatusInternalServerError,
			"driver failed programming external connectivity on endpoint "+c[0]+
				": Bind for 127.0.0.1:"+c[1]+" failed: port is already allocated")
		return
	}
	d.held[c[0]] = c[1]
	d.note("bind %s", c[1])
	w.WriteHeader(http.StatusNoContent)
}

func (d *forwarderDaemon) remove(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.created, ref(r.URL.Path, ""))
	w.WriteHeader(http.StatusNoContent)
}

func runtimeForPublishing(t *testing.T) *Runtime {
	t.Helper()
	r, err := New(Options{Clock: clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func told(t *testing.T, r *Runtime, spec provider.EnvSpec, s provider.ServiceSpec, name string) string {
	t.Helper()
	for _, kv := range r.envList(spec, s) {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	t.Fatalf("the service is not told %s at all", name)
	return ""
}

// The whole point of publishing first: when the port a service was going to
// get is taken by the time the daemon binds it, the service has not been told
// anything yet, so what it is told is the port that answers.
//
// Before, the service was created with the port that had been reserved, the
// bind came after it had started, and a bind that lost was moved while the
// service kept the first number. Two environments started in the same minute
// reserved the same lowest free port, and the one that lost mailed sign in
// links that opened the other one.
func TestPublishServices_AServiceIsToldThePortThatWasBoundAndNotTheOneThatWasLost(t *testing.T) {
	d := newForwarderDaemon(t, 1)
	r := runtimeForPublishing(t)

	web := provider.ServiceSpec{Name: "web", Kind: "web", Port: 8080}
	spec := provider.EnvSpec{EnvID: "shop-main-1a2b3c", Services: []provider.ServiceSpec{web}}
	nets := networks{inner: "inner", edge: "edge"}

	err := r.publishServices(context.Background(), &spec, spec.Services, nets,
		func(string, string) error { return nil })
	require.NoError(t, err, "a port lost before the bind is retried, not reported")

	require.Len(t, d.asked, 2, "one attempt that lost and one that held: %v", d.calls)
	lost, bound := d.asked[0], d.asked[1]
	require.NotEqual(t, lost, bound, "the retry has to ask for a different port")
	require.Equal(t, []string{
		"create af-ing-shop-main-1a2b3c-web on " + lost,
		"refuse " + lost,
		"create af-ing-shop-main-1a2b3c-web on " + bound,
		"bind " + bound,
	}, d.calls)

	// What a service created now reads, in both variables an application
	// builds a link from.
	answers := "http://127.0.0.1:" + bound
	require.Equal(t, answers, told(t, r, spec, web, "AF_PUBLIC_URL"))
	require.Equal(t, answers, told(t, r, spec, web, "AF_ENV_URL"))
	require.Equal(t, answers, told(t, r, spec, web, "PUBLIC_URL"))
	require.Equal(t, answers, told(t, r, spec, web, "BASE_URL"))
	require.Equal(t, answers, r.environmentURL(spec),
		"the address af up prints is the one the service was told")
}

// A second service is told the first one's address as the environment's, so
// the first one's has to be settled before the second is created too. Here the
// web application loses its port and the API, which mails the link, must name
// the port the web application ended on.
func TestPublishServices_EveryServiceIsToldTheEnvironmentsAddressAfterALostPort(t *testing.T) {
	d := newForwarderDaemon(t, 1)
	r := runtimeForPublishing(t)

	web := provider.ServiceSpec{Name: "web", Kind: "web", Port: 8080}
	api := provider.ServiceSpec{Name: "api", Kind: "web", Port: 8080}
	worker := provider.ServiceSpec{Name: "worker", Kind: "worker"}
	spec := provider.EnvSpec{EnvID: "shop-main-1a2b3c", Services: []provider.ServiceSpec{web, api, worker}}

	err := r.publishServices(context.Background(), &spec, spec.Services, networks{inner: "inner", edge: "edge"},
		func(string, string) error { return nil })
	require.NoError(t, err)

	require.Len(t, d.asked, 3, "web twice, api once, and nothing for a worker: %v", d.calls)
	webAnswers := "http://127.0.0.1:" + d.held["af-ing-shop-main-1a2b3c-web"]
	apiAnswers := "http://127.0.0.1:" + d.held["af-ing-shop-main-1a2b3c-api"]
	require.NotEqual(t, webAnswers, apiAnswers)
	require.NotContains(t, []string{webAnswers, apiAnswers}, "http://127.0.0.1:"+d.asked[0],
		"nobody is told the port that was lost")

	require.Equal(t, webAnswers, told(t, r, spec, api, "AF_ENV_URL"),
		"the API mails a link to the application a person opens")
	require.Equal(t, apiAnswers, told(t, r, spec, api, "AF_PUBLIC_URL"))
	require.Equal(t, webAnswers, told(t, r, spec, worker, "AF_ENV_URL"))
}

// launchService asks for the forwarder again once the service is up. It has to
// find the one that is there and keep its port: a second forwarder would move
// the address after the service had been told it, which is the defect over
// again.
func TestStartIngress_AskedAgainItKeepsThePortThatIsAlreadyPublished(t *testing.T) {
	d := newForwarderDaemon(t, 0)
	r := runtimeForPublishing(t)

	web := provider.ServiceSpec{Name: "web", Kind: "web", Port: 8080}
	spec := provider.EnvSpec{EnvID: "shop-main-1a2b3c", Services: []provider.ServiceSpec{web}}
	nets := networks{inner: "inner", edge: "edge"}
	journal := func(string, string) error { return nil }

	require.NoError(t, r.publishServices(context.Background(), &spec, spec.Services, nets, journal))
	require.Len(t, d.asked, 1)

	again, err := r.startIngress(context.Background(), spec, web, nets, journal)
	require.NoError(t, err)
	require.Equal(t, d.asked[0], fmt.Sprint(again))
	require.Len(t, d.asked, 1, "nothing new is created for a service that is already published: %v", d.calls)

	// And a second Up, which starts from a specification that reserved
	// nothing, addresses the same environment.
	fresh := provider.EnvSpec{EnvID: "shop-main-1a2b3c", Services: []provider.ServiceSpec{web}}
	require.NoError(t, r.publishServices(context.Background(), &fresh, fresh.Services, nets, journal))
	require.Len(t, d.asked, 1)
	require.Equal(t, "http://127.0.0.1:"+d.asked[0], told(t, r, fresh, web, "AF_PUBLIC_URL"))
}

// A caller that reserved a port of its own is still moved off it when it is
// taken, and its own record is corrected, which the callers that read the map
// after Up depend on.
func TestPublishServices_APortTheCallerReservedIsCorrectedInPlace(t *testing.T) {
	d := newForwarderDaemon(t, 1)
	r := runtimeForPublishing(t)

	web := provider.ServiceSpec{Name: "web", Kind: "web", Port: 8080}
	reserved := map[string]int{"web": 40123}
	spec := provider.EnvSpec{EnvID: "shop-main-1a2b3c", PublicPorts: reserved, Services: []provider.ServiceSpec{web}}

	err := r.publishServices(context.Background(), &spec, spec.Services, networks{inner: "inner", edge: "edge"},
		func(string, string) error { return nil })
	require.NoError(t, err)

	require.Equal(t, "40123", d.asked[0], "the reserved port is tried first")
	require.NotEqual(t, "40123", d.asked[1])
	require.Equal(t, d.asked[1], fmt.Sprint(reserved["web"]))
}

// Three lost ports in a row is not a race, and it is reported with the
// daemon's own words instead of being retried for ever.
func TestPublishServices_APortThatIsNeverFreeIsReportedAndNothingIsToldIt(t *testing.T) {
	d := newForwarderDaemon(t, dockerutil.PortRetries+1)
	r := runtimeForPublishing(t)

	web := provider.ServiceSpec{Name: "web", Kind: "web", Port: 8080}
	spec := provider.EnvSpec{EnvID: "shop-main-1a2b3c", Services: []provider.ServiceSpec{web}}

	err := r.publishServices(context.Background(), &spec, spec.Services, networks{inner: "inner", edge: "edge"},
		func(string, string) error { return nil })
	require.Error(t, err)
	require.True(t, dockerutil.IsPortTaken(err), "%v", err)
	require.Len(t, d.asked, dockerutil.PortRetries+1)
	require.Empty(t, d.created, "every attempt that lost is removed")
	require.Empty(t, spec.PublicPorts, "a port nobody holds is not recorded as the service's")
}

// The forwarder is bound before its service exists, so for the whole of the
// service's build and migrations the service's name is unknown inside the
// environment. It is started knowing the environment's network, so that in
// that window it closes a connection rather than looking the name up through
// the host's resolvers and relaying to whatever answers there.
func TestPublishServices_TheForwarderIsToldToDialOnlyInsideTheEnvironmentsNetwork(t *testing.T) {
	d := newForwarderDaemon(t, 0)
	r := runtimeForPublishing(t)

	web := provider.ServiceSpec{Name: "web", Kind: "web", Port: 8080}
	spec := provider.EnvSpec{EnvID: "shop-main-1a2b3c", Services: []provider.ServiceSpec{web}}
	nets := networks{inner: "inner", edge: "edge"}
	journal := func(string, string) error { return nil }

	require.NoError(t, r.publishServices(context.Background(), &spec, spec.Services, nets, journal))
	require.Len(t, d.cmds, 1, "%v", d.calls)
	cmd := strings.Join(d.cmds[0], " ")
	require.Contains(t, cmd, "-forward-to web:8080")
	require.Contains(t, cmd, "-forward-within 10.89.0.0/24",
		"the forwarder may dial a name resolved outside the environment before its service exists")
}

func TestCreateKeepsImageArgs(t *testing.T) {
	d := newForwarderDaemon(t, 0)
	r := runtimeForPublishing(t)
	s := provider.ServiceSpec{Name: "db", Image: "db:1", Args: []string{"start-single-node", "a b", "$PORT", ""}}
	spec := provider.EnvSpec{EnvID: "shop-main-1a2b3c"}
	for _, override := range []string{"", "apply"} {
		_, err := r.create(t.Context(), spec, s, networks{inner: "inner"}, "10.0.0.2", "db", override, "", nil)
		require.NoError(t, err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	require.Equal(t, [][]string{s.Args, {"apply"}}, d.cmds)
	require.Nil(t, d.entrypoints[0])
	require.Equal(t, []string{""}, d.entrypoints[1])
	before := r.serviceFingerprint(spec, s, "", "")
	s.Args[1] = "other"
	require.NotEqual(t, before, r.serviceFingerprint(spec, s, "", ""))
}

func TestServerAndMigrationWithoutAShell(t *testing.T) {
	d := newForwarderDaemon(t, 0)
	r := runtimeForPublishing(t)
	s := provider.ServiceSpec{Name: "web", Image: "reader", Command: "reader -serve", Migrate: "reader -migrate", CreateIfEmpty: "./create db"}
	for _, override := range []string{"", s.CreateIfEmpty, s.Migrate, "reader $MODE"} {
		_, err := r.create(t.Context(), provider.EnvSpec{EnvID: "reader"}, s, networks{inner: "inner"}, "10.0.0.2", "web", override, "", nil)
		require.NoError(t, err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	require.Equal(t, [][]string{{"reader", "-serve"}, {"./create", "db"}, {"reader", "-migrate"}, {"/bin/sh", "-c", "reader $MODE"}}, d.cmds)
	for _, entry := range d.entrypoints {
		require.Equal(t, []string{""}, entry)
	}
}
