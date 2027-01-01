// Package local runs an environment as a set of Docker containers.
//
// The containment story here is worth stating plainly, because it is the half
// of the product people are trusting. Every environment gets its own network,
// and until the policy sidecar exists that network has no route out at all:
// IP masquerading is off, so a packet leaving a container carries an address
// nothing upstream will route a reply to. That is blunt. It is not the
// per host policy the manifest describes, and it is not presented as one. What
// it is, is real: a service in this environment cannot email a customer,
// cannot charge a card, and cannot write to a production analytics stream,
// which are the three things that make people afraid of preview environments.
//
// Everything is labelled before it is created. The journal callback runs
// first, so an interrupt between the record and the create leaves a record
// pointing at nothing, which teardown handles, rather than a container nothing
// remembers, which it cannot.
package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/envcert"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// DatabaseAlias is the hostname the database answers to inside an environment.
//
// A fixed name rather than a generated one, because it appears in the
// connection string every service receives and in every log line that mentions
// the database, and a name that changes per environment makes two runs
// impossible to compare.
const DatabaseAlias = "db"

// Runtime places containers on the local Docker daemon.
type Runtime struct {
	cli      *client.Client
	clock    clock.Clock
	ports    *dockerutil.PortAllocator
	redactor *redact.Redactor
	// getenv reads the environment, so a test can name a sidecar image or move
	// a timeout without moving the process's. Nil reads the process
	// environment.
	getenv func(string) string
	// readyTimeout bounds how long a service may take to answer.
	readyTimeout time.Duration
	// ttl is how long an environment this runtime creates may live.
	ttl time.Duration
	// owner is the checkout this runtime works for.
	owner *dockerutil.Owner
	// portsMu guards the map of published ports one Up shares among the
	// services it starts at the same time. See publicPort.
	portsMu sync.Mutex
}

// Options configure the runtime.
type Options struct {
	Clock    clock.Clock
	Redactor *redact.Redactor
	// Getenv reads the environment, so that a test can move the port range
	// without moving the process's. Nil reads the process environment.
	Getenv func(string) string
	// PortFrom is where published ports are allocated. Zero resolves
	// AF_PORT_RANGE_START, and the default under that.
	PortFrom int
	// ReadyTimeout bounds a readiness wait. Zero uses the default.
	ReadyTimeout time.Duration
	// TTL is runtime.ttl from the manifest: how long an environment created
	// by this runtime may live before the reaper removes it.
	//
	// Held on the runtime rather than passed on EnvSpec because the network is
	// created before the spec is assembled, and a network with no expiry
	// outlives every container that was on it. Zero stamps no expiry, which is
	// what a caller inventorying a machine gets: nothing it creates has a
	// lifetime, because it creates nothing.
	TTL time.Duration
	// Owner is the checkout this runtime works for. It is written on every
	// resource, and nothing of another checkout is removed or used. Nil is for a
	// caller that works on the whole machine.
	Owner *dockerutil.Owner
}

// PublishedPortOffset separates the runtime's published ports from the database
// provider's, which allocates from the base itself. The allocator searches a
// span of 2000 from wherever it starts, so anything smaller would let the two
// ranges meet.
const PublishedPortOffset = 3000

// DefaultReadyTimeout is long enough for a framework that compiles on first
// request and short enough that a service which will never answer is reported
// rather than waited on.
const DefaultReadyTimeout = 3 * time.Minute

// runtimeProbeWait bounds the initial probe of the Docker daemon in Down.
// A daemon that accepts and never answers would make the label sweep wait
// forever. This probe turns an unbounded wait into a bounded one. Tests can
// shorten it by setting this variable.
var runtimeProbeWait = 10 * time.Second

// New returns a runtime talking to the local Docker daemon.
func New(opts Options) (*Runtime, error) {
	cli, err := dockerutil.Client()
	if err != nil {
		return nil, err
	}
	if opts.Clock == nil {
		opts.Clock = clock.New()
	}
	if opts.Redactor == nil {
		opts.Redactor = redact.New()
	}
	if opts.ReadyTimeout <= 0 {
		opts.ReadyTimeout = DefaultReadyTimeout
	}
	if opts.PortFrom <= 0 {
		from, err := dockerutil.PortRangeFrom(opts.Getenv)
		if err != nil {
			return nil, err
		}
		// Above the database provider's range, so the two cannot argue over a
		// port and produce a failure that looks like a race because it is one.
		// Moving the base moves both together, which is what keeps that true
		// for a user who moved it.
		opts.PortFrom = from + PublishedPortOffset
	}
	return &Runtime{
		cli: cli, clock: opts.Clock, redactor: opts.Redactor, getenv: opts.Getenv,
		ports:        dockerutil.NewPortAllocator(opts.PortFrom, cli.ContainerList),
		readyTimeout: opts.ReadyTimeout,
		ttl:          opts.TTL,
		owner:        opts.Owner,
	}, nil
}

// managed is the label set for one resource this runtime is about to create.
//
// Every create site goes through it, so that the expiry cannot be stamped on
// three kinds of resource and forgotten on the fourth. A network without one
// is the case that matters: it is the last thing left when the containers are
// gone, and nothing would ever collect it.
//
// An empty environment id means the resource belongs to the machine rather
// than to any environment, which is the sidecar and forwarder images. Those
// are shared by every environment on the daemon and are not something one
// environment's lifetime may destroy.
func (r *Runtime) managed(kind, envID string) map[string]string {
	now := r.clock.Now()
	if envID == "" {
		return dockerutil.Managed(kind, envID, now)
	}
	if r.ttl <= 0 {
		return r.owner.Mark(dockerutil.Managed(kind, envID, now))
	}
	return r.owner.Mark(dockerutil.ManagedUntil(kind, envID, now, now.Add(r.ttl)))
}

// Name identifies the runtime.
func (r *Runtime) Name() string { return "local" }

// Capabilities declares what this runtime can do.
//
// All three are true, which is what makes it the reference: it is the runtime
// the other one is compared against, so a behavior it skipped would be a
// behavior nothing had ever run.
func (r *Runtime) Capabilities() provider.RuntimeCaps {
	return provider.RuntimeCaps{
		// Every web service gets a forwarder publishing a port on the host,
		// so the URL Status reports is reachable from the machine that ran af.
		Ingress: true,
		Logs:    true,
		// The database provider's branches are containers on this same
		// daemon, so they can be joined to the environment's network.
		AttachesLocalDatabase: true,
	}
}

// Close releases the daemon connection.
func (r *Runtime) Close() error { return r.cli.Close() }

// Attachable is implemented by a database provider whose branches are local
// containers, and which therefore have to join the environment's network to be
// reachable from a service.
//
// A cloud provider does not implement it: its connection string already works
// from anywhere, and there is nothing to attach.
type Attachable interface {
	// AttachToNetwork connects a branch's container to a network under an
	// alias, and reports the port it listens on inside that network.
	AttachToNetwork(ctx context.Context, ref, networkID, alias string) (int, error)
}

// Up brings an environment up.
func (r *Runtime) Up(ctx context.Context, spec provider.EnvSpec) (provider.Env, error) {
	if spec.EnvID == "" {
		return provider.Env{}, aferrors.Coded(aferrors.AFRUN040, "detail", "the environment has no id")
	}
	databaseRoutes, err := provider.ResolveDatabaseRoutes(ctx, spec.DatabaseRoutes)
	if err != nil {
		return provider.Env{}, aferrors.Wrap(err, aferrors.AFRUN040, "detail", "the database route cannot be used: "+err.Error())
	}
	spec.DatabaseRoutes = databaseRoutes
	journal := spec.Journal
	if journal == nil {
		journal = func(string, string) error { return nil }
	}
	progress := spec.Progress
	if progress == nil {
		progress = func(string) {}
	}

	// Before the network, so that an environment this machine cannot hold
	// leaves nothing behind at all. A refusal after the first create is a
	// refusal plus something for af down to find.
	if err := r.checkCapacity(ctx, spec); err != nil {
		return provider.Env{}, err
	}
	// The daemon does not fetch an image when it creates a container. What a
	// build made is here already. A ready made one, a mail catcher for example,
	// has to be downloaded on a computer that has never run it.
	spec.Services = slices.Clone(spec.Services)
	for i, s := range spec.Services {
		if s.SkipReason != "" {
			continue
		}
		if err := r.ensureImageByRef(ctx, s.Image, s.Name, progress); err != nil {
			if s.Optional && ctx.Err() == nil {
				spec.Services[i].SkipReason = "could not get image " + s.Image
				if cause := errors.Unwrap(err); cause != nil {
					spec.Services[i].SkipReason += ": " + cause.Error()
				}
				continue
			}
			return provider.Env{}, err
		}
	}

	nets, err := r.ensureNetworks(ctx, spec.EnvID, journal)
	if err != nil {
		return provider.Env{}, err
	}
	env := provider.Env{
		EnvID: spec.EnvID, NetworkID: nets.inner, CreatedAt: r.clock.Now().UTC(),
	}

	order, err := startOrder(spec.Services)
	if err != nil {
		return env, err
	}
	names := make([]string, 0, len(order))
	for _, s := range order {
		names = append(names, s.Name)
	}
	// The sidecar starts before any service, for two reasons. A service that
	// makes an outbound call the instant it starts would otherwise get a
	// connection refused that looks exactly like a blocked host and is not
	// one. And every service is pointed at the sidecar for DNS, so its
	// address has to exist before any of them are created.
	var ca *envcert.Authority
	if spec.CACertPEM != "" {
		ca = &envcert.Authority{CertPEM: spec.CACertPEM, KeyPEM: spec.CAKeyPEM}
	}
	// Before the sidecar, so that the sidecar reporting ready means every
	// address an outbound call can be answered from already resolves. Resolves,
	// not answers: this returns when the containers are started, and waiting
	// for the servers inside them to accept a connection is a separate step
	// below, because the thing that can dial them is the sidecar.
	if err := r.startEmulators(ctx, spec.EnvID, spec.Emulators, nets, journal, progress); err != nil {
		return env, err
	}
	proxyIP, err := r.startProxy(ctx, spec, names, ca, nets, journal, progress)
	if err != nil {
		return env, err
	}
	env.ProxyReady = true
	// After the sidecar, because the sidecar is the only container on the inner
	// network this process can reach, so it is what dials. Before any service,
	// because the service is who the 502 was served to: an application that
	// starts while the emulator's port is still closed gets one from the
	// sidecar on its first call, and it is indistinguishable from the refusal
	// for an emulator this environment is not running at all.
	if err := r.waitEmulatorsReady(ctx, spec.EnvID, spec.Emulators, progress); err != nil {
		// The environment is gone if the teardown worked, so what comes back
		// carries the id and nothing else. Reporting the network and a ready
		// sidecar here would name two things that no longer exist.
		return provider.Env{EnvID: spec.EnvID}, r.tearDownAfterEmulator(ctx, spec.EnvID, err)
	}
	// After the emulators are listening, because this talks to them, and
	// BEFORE any service, because the service is who a missing bucket is
	// served to. An application that reads its own bucket on startup is the
	// case this closes, and seeding after it had started would be seeding
	// after it had already failed.
	r.seedCloudResources(ctx, spec, nets, journal, progress)
	if err := r.publishServices(ctx, &spec, order, nets, journal); err != nil {
		return env, err
	}
	// Services start at the same time wherever their dependencies and the
	// schema order allow it, which is what makes a stack come up in the time of
	// its slowest service rather than the sum of all of them. The rules are in
	// runScheduled.
	items := make([]schedItem, len(order))
	index := make(map[string]int, len(order))
	for i, s := range order {
		index[s.Name] = i
		items[i] = schedItem{Name: s.Name, DependsOn: s.DependsOn, HasMigration: s.Migrate != ""}
	}
	// Each step writes only its own index, and runScheduled does not return
	// until every step has finished, so reading the slots below needs no lock.
	results := make([]provider.RunningService, len(order))
	reported := make([]bool, len(order))
	peers := make([][]startupPeer, len(order))
	// The scheduler waits for each dependency before either callback.
	// Its result is then final, even if it did not start.
	skip := func(i int) bool {
		svc := order[i]
		if !svc.Optional {
			return false
		}
		reason := svc.SkipReason
		for _, name := range svc.DependsOn {
			if results[index[name]].State == provider.NotStarted {
				reason = "needs " + name + ", which did not start"
				break
			}
		}
		if reason != "" {
			results[i], reported[i] = svc.Skipped(reason), true
		}
		return results[i].State == provider.NotStarted
	}
	finish := func(i int, err error) error {
		if err != nil && order[i].Optional && ctx.Err() == nil {
			reason := err.Error()
			var coded *aferrors.Error
			if aferrors.As(err, &coded) {
				reason = coded.Message()
				if coded.Fields["blocked_host"] != "" {
					reason += " " + coded.NextStep()
				}
				if coded.Code() == aferrors.AFRUN040 {
					reason = coded.Fields["detail"]
				}
			}
			results[i], reported[i] = order[i].Skipped(reason), true
			return nil
		}
		return err
	}
	_, startErr := runScheduled(ctx, items, schedFuncs{
		Migrate: func(ctx context.Context, i int) error {
			if skip(i) {
				return nil
			}
			failed, err := r.migrateService(ctx, spec, order[i], nets, proxyIP, journal, progress)
			if err != nil {
				results[i], reported[i] = failed, true
			}
			return finish(i, err)
		},
		Launch: func(ctx context.Context, i int) error {
			if skip(i) {
				return nil
			}
			peers[i] = make([]startupPeer, order[i].Instances())
			running, err := r.launchService(ctx, spec, order[i], nets, proxyIP, journal, progress, peers[i])
			results[i], reported[i] = running, true
			return finish(i, err)
		},
	})
	// A worker passes its initial check as soon as the process exists.
	// It can still exit while the web service is starting.
	if startErr == nil {
		for i, svc := range order {
			if !results[i].Ready || svc.Kind != "worker" {
				continue
			}
			for _, peer := range peers[i] {
				if _, err := r.confirmStillRunning(ctx, svc, peer.id); err != nil {
					detail := r.lastLogLines(ctx, peer.id)
					results[i].Ready, results[i].State, results[i].Detail = false, "exited", detail
					if err := finish(i, r.explainStop(ctx, spec.EnvID, svc, peer, detail, err)); err != nil && startErr == nil {
						startErr = err
					}
					break
				}
			}
		}
	}
	// Assembled in the dependency order, as the serial start did, so the list
	// says the same thing whichever way the services raced. A service that was
	// never reached is not in it, because nothing was started for it.
	for i := range order {
		if reported[i] {
			env.Services = append(env.Services, results[i])
		}
	}
	if err := r.removeSkipped(ctx, spec.EnvID, env.Services); err != nil && startErr == nil {
		return env, err
	}
	if startErr != nil {
		// Returned with what came up so far, not with nothing. The
		// containers that started are the evidence, and teardown finds
		// them by label whether or not this function reports them.
		return env, startErr
	}
	// Every service is up, so every store a stance job talks to is listening.
	//
	// Here rather than beside the service that runs it: a rebuild reads one
	// store and writes another, and a topic creation needs a broker that has
	// finished starting. Ordering it against a single service would be
	// guessing which of the two it meant.
	if err := r.runStanceJobs(ctx, spec, nets, proxyIP, journal, progress); err != nil {
		return env, err
	}

	// Back into the order the manifest declares, not the order they started
	// in.
	//
	// `order` is a dependency sort, so a web application that depends on an
	// API starts second and would be listed second. Env.URL returns the first
	// web service, which then meant `af up` printed the API's address and the
	// agents drove the API with a browser: six workflows blocked on a login
	// form that was never going to be there, and the message was a Playwright
	// timeout about a label.
	//
	// Start order is an implementation detail of bringing things up. The
	// manifest is where the author says which service the product is, and
	// every reader of this list wants that order: the status table, the
	// pull request comment, and the address a person opens.
	sortByManifestOrder(env.Services, spec.Services)
	return env, nil
}

// StopServices removes the containers of an app copy's services and keeps its networks,
// its gateway and its addresses, for a start that replaces the database under them.
func (r *Runtime) StopServices(ctx context.Context, envID string) error {
	list, err := r.cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: dockerutil.EnvFilter(envID)})
	if err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	for _, c := range list.Items {
		if c.Labels[dockerutil.LabelKind] != dockerutil.KindService {
			continue
		}
		if err := r.owner.Check(ctx, c.Labels, "container "+dockerutil.FirstName(c.Names)); err != nil {
			return err
		}
		if err := dockerutil.RemoveContainer(ctx, r.cli, c.ID); err != nil {
			return err
		}
	}
	return nil
}

// removeSkipped removes every copy and its port forwarder, including
// any left by an earlier start of the same branch.
func (r *Runtime) removeSkipped(ctx context.Context, id string, services []provider.RunningService) error {
	missing := map[string]bool{}
	for _, s := range services {
		if s.State == provider.NotStarted {
			missing[s.Name] = true
		}
	}
	if len(missing) == 0 {
		return nil
	}
	list, err := r.cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: dockerutil.EnvFilter(id)})
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range list.Items {
		kind := c.Labels[dockerutil.LabelKind]
		name := c.Labels[dockerutil.LabelService]
		forwarder := kind == dockerutil.KindSidecar && slices.Contains(c.Names, "/"+ingressName(id, name))
		if missing[name] && (kind == dockerutil.KindService || forwarder) {
			errs = append(errs, dockerutil.RemoveContainer(ctx, r.cli, c.ID))
		}
	}
	return errors.Join(errs...)
}

// publishServices binds the host port of every web service, before any service
// is created, and records each one where a service reads its own address from.
//
// Published before anything starts, and not only reserved. A service is told
// its own public address when it is created, so the address has to be settled
// before the first one is. Reserving a port settles nothing: the allocator can
// say only that nothing was listening when it looked, and the daemon used to
// bind the port after the service had been built and started, which is long
// enough for an environment starting beside this one to reserve the same
// number. The one that lost was moved to a fresh port and its containers kept
// the address they had been told. Its application built sign in links from
// that address, the links opened the other environment, and every workflow
// that signs in came back unverified. Bound here, a lost port is retried while
// nobody has been told anything.
//
// The forwarder dials the service afresh for every connection, so it does not
// need the service to exist yet. Until the service listens, a connection to
// the port is accepted and closed, which is what a client reads as the service
// not being up, and it is not.
func (r *Runtime) publishServices(
	ctx context.Context,
	spec *provider.EnvSpec,
	order []provider.ServiceSpec,
	nets networks,
	journal func(string, string) error,
) error {
	if spec.PublicPorts == nil {
		spec.PublicPorts = map[string]int{}
	}
	for i, s := range order {
		if s.SkipReason != "" || s.Kind != "web" || s.Port <= 0 {
			continue
		}
		// A forwarder left by an earlier run is found by startIngress and
		// keeps its port, which is what makes a second Up address the same
		// environment rather than a new one. Written back here because that
		// path answers with the port and records nothing.
		p, err := r.startIngress(ctx, *spec, s, nets, journal)
		if err != nil {
			if s.Optional && ctx.Err() == nil {
				order[i].SkipReason = err.Error()
				continue
			}
			return err
		}
		r.setPublicPort(*spec, s.Name, p)
	}
	return nil
}

// runStanceJobs brings every declared datastore to the state its stance asks
// for, once every service is up.
//
// A failure here fails the environment, and that is the whole reason the jobs
// exist. A broker with no topics and a search index nobody built look exactly
// like a working twin: the containers are running, the report says the
// manifest declared them, and the first thing that reads either one gets
// nothing. That is the same failure as a blank ClickHouse in an analytics
// product's twin, one store further out, so it is refused in the same way
// rather than logged.
func (r *Runtime) runStanceJobs(
	ctx context.Context,
	spec provider.EnvSpec,
	nets networks,
	proxyIP string,
	journal func(string, string) error,
	progress func(string),
) error {
	for _, job := range spec.StanceJobs {
		s, ok := serviceNamed(spec.Services, job.Service)
		if !ok {
			// Named and not running. The manifest's own validation refuses a
			// rebuild naming a service that does not exist, so reaching here
			// means the service was dropped between the two, and saying which
			// store is now unrealizable beats a container create that fails
			// on a missing image.
			return aferrors.Coded(aferrors.AFRUN040, "detail", fmt.Sprintf(
				"the %s datastore declares the stance %s, whose command runs in the image of "+
					"a service called %s, and this environment is not running one",
				job.Store, job.Stance, job.Service))
		}
		progress(fmt.Sprintf("%s: %s", job.Store, job.Line()))
		if err := r.runOnceAs(ctx, spec, s, nets, proxyIP, job.Command,
			provider.StanceJobName(job.Store),
			"the "+job.Store+" datastore's "+job.Stance+" stance",
			nil, journal); err != nil {
			return err
		}
	}
	return nil
}

// serviceNamed finds one service in a spec.
func serviceNamed(services []provider.ServiceSpec, name string) (provider.ServiceSpec, bool) {
	for _, s := range services {
		if s.Name == name {
			return s, true
		}
	}
	return provider.ServiceSpec{}, false
}

// sortByManifestOrder puts running services back into the order they were
// declared in.
func sortByManifestOrder(running []provider.RunningService, declared []provider.ServiceSpec) {
	position := make(map[string]int, len(declared))
	for i, s := range declared {
		position[s.Name] = i
	}
	sort.SliceStable(running, func(i, j int) bool {
		pi, oki := position[running[i].Name]
		pj, okj := position[running[j].Name]
		switch {
		case oki && okj:
			return pi < pj
		case oki:
			return true
		case okj:
			return false
		}
		// Neither is declared, which cannot happen from Up and can from a
		// Status of an environment whose manifest has changed. Leaving them
		// in the order they were found is better than inventing one.
		return false
	})
}

// AttachDatabase connects a branch container to the environment network and
// returns the connection string a service should use.
//
// The provider's own connection string points at the host's loopback address,
// which is not where the database is from inside a container. Rewriting the
// host and port rather than asking the provider for a second form keeps the
// provider interface honest: it has no idea this environment exists.
func (r *Runtime) AttachDatabase(ctx context.Context, db Attachable, ref, networkID string, hostURL secrets.Value) (secrets.Value, error) {
	return r.AttachStore(ctx, db, ref, networkID, DatabaseAlias, hostURL)
}

// AttachStore is the same move for a store that is not the primary database.
//
// The alias is the caller's rather than DatabaseAlias, because an environment
// can hold several stores and each one is reached by its own name: an
// application configured to talk to a ClickHouse called events finds it at
// events, with nothing changed. AttachDatabase is this function with the
// database's alias, so there is one implementation of the rewrite rather than
// two that agree until somebody edits one.
func (r *Runtime) AttachStore(
	ctx context.Context, store Attachable, ref, networkID, alias string, hostURL secrets.Value,
) (secrets.Value, error) {
	port, err := store.AttachToNetwork(ctx, ref, networkID, alias)
	if err != nil {
		return secrets.Value{}, err
	}
	rewritten, err := rewriteHost(hostURL.Reveal(), alias, port)
	if err != nil {
		return secrets.Value{}, err
	}
	return secrets.New(rewritten), nil
}

// rewriteHost replaces the host and port of a connection URL.
func rewriteHost(raw, host string, port int) (string, error) {
	// secret.ParseURL, because AF-RUN-040 prints its cause and this is a
	// connection string: url.Parse's error would quote it, password included.
	u, err := secret.ParseURL(raw)
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040,
			"detail", "the database connection string is not a URL")
	}
	u.Host = net.JoinHostPort(host, strconv.Itoa(port))
	return u.String(), nil
}

// startOrder sorts services so that a dependency starts before what depends on
// it, and reports a cycle rather than deadlocking on one.
func startOrder(services []provider.ServiceSpec) ([]provider.ServiceSpec, error) {
	byName := make(map[string]provider.ServiceSpec, len(services))
	for _, s := range services {
		byName[s.Name] = s
	}
	var out []provider.ServiceSpec
	state := make(map[string]int, len(services)) // 0 unseen, 1 visiting, 2 done

	var visit func(name string, path []string) error
	visit = func(name string, path []string) error {
		switch state[name] {
		case 2:
			return nil
		case 1:
			return aferrors.Coded(aferrors.AFRUN041,
				"cycle", strings.Join(append(path, name), " -> "))
		}
		s, ok := byName[name]
		if !ok {
			return aferrors.Coded(aferrors.AFRUN042,
				"service", strings.Join(path, " -> "), "missing", name)
		}
		state[name] = 1
		deps := append([]string(nil), s.DependsOn...)
		// Sorted, so the order does not depend on how the manifest happened to
		// list them and two runs place containers the same way.
		sort.Strings(deps)
		for _, d := range deps {
			if err := visit(d, append(path, name)); err != nil {
				return err
			}
		}
		state[name] = 2
		out = append(out, s)
		return nil
	}

	// Iterated in declaration order rather than over a map, so the result is
	// the same on every run.
	for _, s := range services {
		if err := visit(s.Name, nil); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Down removes everything belonging to an environment.
func (r *Runtime) Down(ctx context.Context, envID string) (provider.Teardown, error) {
	var td provider.Teardown
	if envID == "" {
		return td, aferrors.Coded(aferrors.AFRUN040, "detail", "the environment has no id")
	}

	// First, probe the daemon with a bounded ping. A daemon that accepts and
	// never answers would make the label sweep wait forever. This turns an
	// unbounded wait into a bounded one (default 10s).
	if err := dockerutil.Alive(ctx, r.cli, runtimeProbeWait); err != nil {
		return td, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}

	containers, err := r.cli.ContainerList(ctx, client.ContainerListOptions{
		All: true, Filters: dockerutil.EnvFilter(envID),
	})
	if err != nil {
		return td, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	for _, c := range containers.Items {
		switch c.Labels[dockerutil.LabelKind] {
		// The emulator is here because the environment created it and nothing
		// else owns it. Leaving it out was a real leak found before it
		// shipped: an emulator container survived Down, stayed attached to the
		// network, and the network could then never be removed either, so
		// "the state goes away with the environment" would have been false in
		// exactly the way nobody checks.
		//
		// The network_delay helper is here because the environment created it
		// and nothing else owns it either. The fault removes each helper it
		// starts before moving on, and labels it as this environment's so that
		// a run killed between the create and that remove leaves something
		// this sweep finds. With its kind left out of this list the sweep found it
		// and skipped it, and nothing else in the engine removes one, so it
		// stayed on the daemon and af down did not name it among what it
		// could not remove.
		case dockerutil.KindService, dockerutil.KindSidecar, dockerutil.KindEmulator, dockerutil.KindNetem:
		default:
			// The database branch carries this environment's label because it
			// belongs to this environment, but the database provider owns it.
			// Removing it here would destroy a database behind the back of the
			// component responsible for it.
			continue
		}
		if err := r.owner.Check(ctx, c.Labels, "container "+dockerutil.FirstName(c.Names)); err != nil {
			td.Pending = append(td.Pending, provider.PendingResource{
				Kind: "container", ID: dockerutil.ShortID(c.ID), Reason: err.Error(),
			})
			continue
		}
		// Never stops at the first failure. A container that will not die must
		// not strand the network behind it.
		if err := dockerutil.RemoveContainer(ctx, r.cli, c.ID); err != nil {
			td.Pending = append(td.Pending, provider.PendingResource{
				Kind: "container", ID: dockerutil.ShortID(c.ID), Reason: err.Error(),
			})
			continue
		}
		td.Removed++
	}

	nets, err := r.cli.NetworkList(ctx, client.NetworkListOptions{Filters: dockerutil.EnvFilter(envID)})
	if err != nil {
		return td, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	for _, n := range nets.Items {
		if err := r.owner.Check(ctx, n.Labels, "network "+n.Name); err != nil {
			td.Pending = append(td.Pending, provider.PendingResource{
				Kind: "network", ID: n.Name, Reason: err.Error(),
			})
			continue
		}
		// Anything still attached that this teardown did not remove, such as
		// the database branch, has to be detached or Docker refuses to remove
		// the network and it is reported pending forever.
		r.disconnectForeign(ctx, n.ID)
		if _, err := r.cli.NetworkRemove(ctx, n.ID, client.NetworkRemoveOptions{}); err != nil {
			if cerrdefs.IsNotFound(err) {
				continue
			}
			td.Pending = append(td.Pending, provider.PendingResource{
				Kind: "network", ID: n.Name, Reason: err.Error(),
			})
			continue
		}
		td.Removed++
	}
	return td, nil
}

// CheckOwner refuses an environment that holds a container or a network of
// another checkout. An environment with nothing in it is refused to nobody.
func (r *Runtime) CheckOwner(ctx context.Context, envID string) error {
	if r.owner == nil {
		return nil
	}
	// Bounded for the reason Down gives: a daemon that accepts and never answers.
	if err := dockerutil.Alive(ctx, r.cli, runtimeProbeWait); err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	containers, err := r.cli.ContainerList(ctx, client.ContainerListOptions{
		All: true, Filters: dockerutil.EnvFilter(envID),
	})
	if err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	for _, c := range containers.Items {
		switch c.Labels[dockerutil.LabelKind] {
		case dockerutil.KindService, dockerutil.KindSidecar, dockerutil.KindEmulator:
			if err := r.owner.Check(ctx, c.Labels, "the environment "+envID); err != nil {
				return err
			}
		}
	}
	nets, err := r.cli.NetworkList(ctx, client.NetworkListOptions{Filters: dockerutil.EnvFilter(envID)})
	if err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	for _, n := range nets.Items {
		if err := r.owner.Check(ctx, n.Labels, "the environment "+envID); err != nil {
			return err
		}
	}
	return nil
}

// checkExisting refuses a container of another checkout under a name this
// runtime is about to use.
func (r *Runtime) checkExisting(ctx context.Context, existing container.InspectResponse) error {
	var labels map[string]string
	if existing.Config != nil {
		labels = existing.Config.Labels
	}
	return r.owner.Check(ctx, labels, "container "+strings.TrimPrefix(existing.Name, "/"))
}

// Status reports what is running for an environment.
func (r *Runtime) Status(ctx context.Context, envID string) (provider.Env, error) {
	env := provider.Env{EnvID: envID}
	containers, err := r.cli.ContainerList(ctx, client.ContainerListOptions{
		All: true, Filters: dockerutil.EnvFilter(envID),
	})
	if err != nil {
		return env, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	// The service does not publish its own port; its forwarder does. Reading
	// the port off the service container would report every web service as
	// having no address, which is the one thing status exists to tell you.
	published := map[string]int{}
	for _, c := range containers.Items {
		if c.Labels[dockerutil.LabelKind] != dockerutil.KindSidecar {
			continue
		}
		for _, p := range c.Ports {
			if p.PublicPort != 0 {
				published[c.Labels[dockerutil.LabelService]] = int(p.PublicPort)
				break
			}
		}
	}
	// One entry per service with a count on it, not one per container. A
	// service asking for three instances is one service in the manifest, and
	// reporting it three times would make af status disagree with the file
	// somebody wrote. The count is the only thing that distinguishes three
	// asked for and three running from three asked for and one running, which
	// is what this whole field exists to make visible.
	//
	// Ready is the AND across the instances, so a service with two of three
	// answering is not reported ready. Anything else means a dependant starts
	// against a service that is a third missing, which is the same bug as
	// starting against one that never came up and is harder to see.
	//
	// The containers are put in name order first. Docker lists them in
	// whatever order it likes, and the fields that describe one container,
	// the id and the state and the exit code, would otherwise name a
	// different instance on each call for no reason a reader could see. The
	// instance that is NOT running wins those fields where there is one,
	// because a service with one dead instance out of three is a report about
	// the dead one.
	sort.Slice(containers.Items, func(i, j int) bool {
		return dockerutil.FirstName(containers.Items[i].Names) < dockerutil.FirstName(containers.Items[j].Names)
	})
	byService := map[string]*provider.RunningService{}
	// Which services already have an instance that is not running, so that
	// the second dead one does not overwrite the first's report.
	troubled := map[string]bool{}
	var order []string
	for _, c := range containers.Items {
		if c.Labels[dockerutil.LabelKind] != dockerutil.KindService {
			continue
		}
		name := c.Labels[dockerutil.LabelService]
		rs, seen := byService[name]
		if !seen {
			rs = &provider.RunningService{
				Name:        name,
				ContainerID: c.ID,
				Kind:        c.Labels[dockerutil.LabelServiceKind],
				State:       string(c.State),
				Detail:      c.Status,
				Ready:       true,
			}
			// Off the daemon's record of the container rather than off the
			// manifest, which is where a cap that was accepted and never
			// applied stops looking like one that was. Once per service, on
			// the first instance: the instances of one service are created
			// from one spec, so the second inspect would ask a question whose
			// answer is already known.
			rs.CPUMillis, rs.MemoryBytes = r.appliedResources(ctx, c.ID)
			byService[name] = rs
			order = append(order, name)
		}
		rs.Instances++
		if c.State != "running" {
			if !troubled[name] {
				// The first instance that is not running takes the fields
				// that describe one container, whether or not it was the
				// first one seen.
				troubled[name] = true
				rs.ContainerID = c.ID
				rs.State = string(c.State)
				rs.Detail = c.Status
			}
			rs.Ready = false
			// The list reports the exit code only inside a human sentence, so
			// the number comes from an inspect. Anything that wanted it
			// before parsed "Exited (9) 3 seconds ago" with a regular
			// expression, which is a format Docker has never promised to
			// keep.
			if insp, err := r.cli.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{}); err == nil &&
				insp.Container.State != nil && !insp.Container.State.Running && insp.Container.State.FinishedAt != "" {
				code := insp.Container.State.ExitCode
				rs.ExitCode = &code
			}
		}
	}
	for _, name := range order {
		rs := byService[name]
		if port, ok := published[name]; ok {
			rs.URL = fmt.Sprintf("http://127.0.0.1:%d", port)
		}
		env.Services = append(env.Services, *rs)
	}
	sort.Slice(env.Services, func(i, j int) bool { return env.Services[i].Name < env.Services[j].Name })

	nets, err := r.cli.NetworkList(ctx, client.NetworkListOptions{Filters: dockerutil.EnvFilter(envID)})
	if err == nil && len(nets.Items) > 0 {
		env.NetworkID = nets.Items[0].ID
	}
	return env, nil
}

// Now is the time on the clock of the machine that runs the containers. The proxy
// writes it on each call, and a container carries it as the time it was made. Docker
// Desktop runs them in a virtual machine and DOCKER_HOST can name another computer, so
// that clock can differ from the one here by any amount.
func (r *Runtime) Now(ctx context.Context) (time.Time, error) {
	info, err := r.cli.Info(ctx, client.InfoOptions{})
	if err != nil {
		return time.Time{}, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	now, err := time.Parse(time.RFC3339Nano, info.Info.SystemTime)
	if err != nil {
		return time.Time{}, fmt.Errorf("the container runtime did not say what time it is: %w", err)
	}
	return now.UTC(), nil
}

// Inventory lists everything this runtime holds.
func (r *Runtime) Inventory(ctx context.Context) ([]provider.Resource, error) {
	var out []provider.Resource

	containers, err := r.cli.ContainerList(ctx, client.ContainerListOptions{
		All: true, Filters: dockerutil.Filter(),
	})
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	for _, c := range containers.Items {
		kind := c.Labels[dockerutil.LabelKind]
		if kind != dockerutil.KindService && kind != dockerutil.KindSidecar &&
			kind != dockerutil.KindEmulator {
			continue
		}
		out = append(out, provider.Resource{
			Kind: "container/" + kind, ID: c.ID, EnvID: c.Labels[dockerutil.LabelEnv],
			CreatedAt: time.Unix(c.Created, 0).UTC(),
			Labels: map[string]string{
				"name":    dockerutil.FirstName(c.Names),
				"service": c.Labels[dockerutil.LabelService],
				"state":   string(c.State),
				// What it was made from, so a reader can tell it from the code.
				"image": c.Image,
				// Carried through so the reaper reads one shape of resource
				// rather than talking to each runtime's own client. Empty when
				// the resource states no lifetime, which the reaper reads as
				// "leave it alone".
				"expires": c.Labels[dockerutil.LabelExpires],
				"owner":   c.Labels[dockerutil.LabelOwner],
			},
		})
	}

	nets, err := r.cli.NetworkList(ctx, client.NetworkListOptions{Filters: dockerutil.Filter()})
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	for _, n := range nets.Items {
		labels := map[string]string{
			"name":    n.Name,
			"expires": n.Labels[dockerutil.LabelExpires],
			"owner":   n.Labels[dockerutil.LabelOwner],
		}
		// How many containers are attached, so that af env prune --orphaned
		// can tell a network nothing uses from one an environment is running
		// on. Absent when the inspect failed, and absent is read as "in use":
		// a count nobody could take is never evidence that a network is empty.
		if attached, ok := r.networkEndpoints(ctx, n.ID); ok {
			labels["attached"] = strconv.Itoa(attached)
		}
		out = append(out, provider.Resource{
			Kind: "network", ID: n.ID, EnvID: n.Labels[dockerutil.LabelEnv],
			CreatedAt: n.Created.UTC(), Labels: labels,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// LogLine is one line of a service's output.
//
// An alias rather than its own type, so that this runtime satisfies
// provider.LogReader without every caller of af logs having to be rewritten
// to name the shared type.
type LogLine = provider.LogLine

// Logs returns recent output from an environment's services.
//
// Redacted on the way out rather than at the call site. A service's own log is
// the second likeliest place for a secret to surface after a build log, and
// redacting at the writer means a missed call site cannot leak.
func (r *Runtime) Logs(ctx context.Context, envID, service string, tail int) ([]LogLine, error) {
	if tail <= 0 {
		tail = 200
	}
	containers, err := r.cli.ContainerList(ctx, client.ContainerListOptions{
		All: true, Filters: dockerutil.EnvFilter(envID),
	})
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}

	var out []LogLine
	for _, c := range containers.Items {
		kind := c.Labels[dockerutil.LabelKind]
		// The sidecar is included only when it is asked for BY NAME. It is not
		// a service, so a request for all of them stays the application's log
		// and nothing else, which is what anybody reading `af logs` wants.
		//
		// Asked for by name it is the only place the reason for a refusal or a
		// 502 is written down, and until now it answered every such caller with
		// zero lines and no error. There was already one caller: the emulate
		// end to end test ends its failure message with the sidecar's log, and
		// on a real 502 it printed the word "sidecar:" followed by nothing, on
		// the one failure it existed to explain. A diagnostic that cannot fail
		// and cannot answer is worse than none, because its silence reads as
		// the sidecar having had nothing to say.
		sidecarByName := kind == dockerutil.KindSidecar && service == ProxyAlias
		if kind != dockerutil.KindService && !sidecarByName {
			continue
		}
		name := c.Labels[dockerutil.LabelService]
		if service != "" && name != service {
			continue
		}
		if !sidecarByName {
			inspected, inspectErr := r.cli.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
			if inspectErr != nil {
				return nil, fmt.Errorf("reading service configuration for log redaction: %w", inspectErr)
			}
			if inspected.Container.Config == nil {
				return nil, fmt.Errorf("missing service configuration for log redaction")
			}
			r.hideDatabasePassword(inspected.Container.Config.Env)
		}
		rc, logErr := r.cli.ContainerLogs(ctx, c.ID, client.ContainerLogsOptions{
			ShowStdout: true, ShowStderr: true, Tail: strconv.Itoa(tail),
		})
		if logErr != nil {
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(rc, 8<<20))
		_ = rc.Close()
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			continue
		}
		for _, line := range strings.Split(stripDockerLogFraming(string(body)), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			out = append(out, LogLine{Service: name, Text: r.redactor.String(line)})
		}
	}
	return out, nil
}

// The kinds this runtime journals.
//
// These are the stable strings from journal.Kind. A runtime is handed a
// journal callback taking a plain string and does not import the journal,
// which keeps the provider interface free of the engine's storage; the cost
// is that nothing in the compiler notices a runtime that invents a kind, and
// kinds are not validated anywhere either, so any string is stored happily.
//
// These two were right by luck rather than by anything checked, which stopped
// being good enough when the cluster runtime got them wrong. Naming them and
// asserting them in this package's tests is what makes the next one a
// compile-and-test problem rather than a row nothing can look up.
const (
	kindContainer = "container"
	kindNetwork   = "network"
)
