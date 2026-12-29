package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/envcert"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/proxyimage"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// containerName is deterministic, so a second run finds the container the
// first one made rather than starting a duplicate that fights it for the port.
//
// The first instance keeps the name it has always had and only the second and
// later carry an ordinal. That asymmetry is deliberate. Reuse is keyed on the
// name: an environment created before instance counts were honoured holds a
// container called af-svc-<env>-<service>, and renaming the first instance
// would leave that container running, unrecognised by the next Up, holding the
// same network alias as the container that replaced it. Two processes behind
// one name is the exact failure this whole lane exists to make visible, and
// shipping it as an upgrade artefact would be absurd.
func containerName(envID, service string, ordinal int) string {
	name := "af-svc-" + envID + "-" + service
	if ordinal <= 1 {
		return name
	}
	return name + "-" + strconv.Itoa(ordinal)
}

// migrateService runs a service's schema migration, once, before its containers start.
//
// The migration runs ONCE. It is the schema change the service needs, not
// something each copy of the service does for itself, and three containers
// racing the same migration is a failure people have shipped to production
// often enough that it is one of the bugs this field exists to reproduce, not
// one to reproduce inside the runtime.
//
// The scheduler runs this on its own goroutine and holds it back until every
// earlier service's migration has finished, so the schema moves in the order
// the serial start moved it. A service with no migration returns a zero value
// and no error.
func (r *Runtime) migrateService(
	ctx context.Context,
	spec provider.EnvSpec,
	s provider.ServiceSpec,
	nets networks,
	proxyIP string,
	journal func(string, string) error,
	progress func(string),
) (provider.RunningService, error) {
	if s.Migrate == "" {
		return provider.RunningService{}, nil
	}
	progress(fmt.Sprintf("%s: running migrations", s.Name))
	// The migration gets its own connection string when the provider
	// offers a pooled one, because a migration must not go through a
	// transaction pooler. Everything else about the container is the same,
	// so this is the spec with one field swapped rather than a second path.
	migrateSpec := spec
	if !spec.MigrationDatabaseURL.IsZero() {
		migrateSpec.DatabaseURL = spec.MigrationDatabaseURL
	}
	if err := spec.RunMigration(ctx, s, func(cmd string) error {
		if cmd == s.CreateIfEmpty {
			return r.runOnceAs(ctx, migrateSpec, s, nets, proxyIP, cmd, s.Name+"-create", s.Name+" table creation", []string{s.Name}, journal)
		}
		return r.runOnce(ctx, migrateSpec, s, nets, proxyIP, cmd, journal)
	}); err != nil {
		return provider.RunningService{
			Name: s.Name, Kind: s.Kind, State: "migration failed", Detail: err.Error(),
		}, err
	}
	return provider.RunningService{}, nil
}

// launchService creates, starts, and waits for every instance of one service.
//
// One ingress, N containers. Each of those counts is a decision rather than an
// accident of the loop. The migration is not here: migrateService runs it
// first, once, and every instance of this service starts on the schema it made.
//
// The ingress is ONE forwarder for the service, not one per instance. It
// forwards to the service's name, which every instance answers to, and it
// dials that name per connection, so requests spread across the instances the
// way a load balancer would. That is what makes a sticky session assumption
// visible: the second request lands somewhere else.
//
// Readiness waits for EVERY instance. Reporting a service ready when one of
// three has answered is the same lie as reporting three when one is running,
// and a dependant that starts on it races the two that are still coming up.
//
// The limit of that, stated rather than left to be discovered: what is checked
// per instance is that the container is still running, and what is checked
// once is that the service answers on its published port. The only address the
// host can reach is the one forwarder, and a request to it lands on whichever
// instance the resolver picked, so an instance that is running and not
// listening is not distinguished here. The cluster runtime has no such
// limit, because a readiness probe is evaluated per pod. Closing it here needs
// a probe that runs inside the environment and addresses one container, which
// is a bigger change than this and belongs with whoever wants it.
func (r *Runtime) launchService(
	ctx context.Context,
	spec provider.EnvSpec,
	s provider.ServiceSpec,
	nets networks,
	proxyIP string,
	journal func(string, string) error,
	progress func(string),
	peers []startupPeer,
) (provider.RunningService, error) {
	want := s.Instances()
	running := provider.RunningService{Name: s.Name, Kind: s.Kind}

	ids := make([]string, 0, want)
	for ordinal := 1; ordinal <= want; ordinal++ {
		id, err := r.startInstance(ctx, spec, s, nets, proxyIP, ordinal, want, journal, progress)
		if id != "" {
			// Kept even when this instance failed. startInstance returns the
			// container it created alongside the error that stopped it from
			// starting, and that container holds the only explanation of why:
			// dropping the id would leave the failure findable only by label
			// and its logs unread.
			ids = append(ids, id)
			if err == nil {
				peer, cpu, memory := r.startupInfo(ctx, id, nets.inner)
				peers[ordinal-1] = peer
				if peer.ip != "" {
					running.GatewayPeers = append(running.GatewayPeers, peer.ip)
				}
				if ordinal == 1 {
					running.CPUMillis, running.MemoryBytes = cpu, memory
				}
			}
		}
		if err != nil {
			// Reported with the instances that did come up rather than with
			// none. Teardown finds them by label either way, and the ones
			// that started are the evidence for why the one that did not
			// failed.
			running.Instances = len(ids)
			if len(ids) > 0 {
				running.ContainerID = ids[0]
			}
			return running, err
		}
	}
	// The first instance, because RunningService names one container and this
	// is the one whose name has no ordinal on it. Logs read every instance by
	// label rather than through this field.
	running.ContainerID = ids[0]
	running.Instances = want
	running.State = "running"

	// The service itself is on a network with no route out, which is also a
	// network the host cannot publish a port from. A forwarder on both sides
	// is what makes it reachable without giving the service a way out. Up
	// started it before this service was created, so this reads the port it
	// already holds, and starts one only for a caller that published nothing.
	hostPort := 0
	if s.Kind == "web" && s.Port > 0 {
		p, ingressErr := r.startIngress(ctx, spec, s, nets, journal)
		if ingressErr != nil {
			return running, ingressErr
		}
		hostPort = p
		running.URL = fmt.Sprintf("http://127.0.0.1:%d", hostPort)
	}

	// A cron service is invoked on a schedule rather than run continuously, so
	// waiting for it to answer would wait forever.
	if s.Kind == "cron" {
		running.Ready = true
		progress(fmt.Sprintf("%s: ready (invoked on a schedule)", s.Name))
		return running, nil
	}

	timeout := s.HealthTimeout
	if timeout <= 0 {
		timeout = r.readyTimeout
	}
	checking := r.clock.Now()
	for i, id := range ids {
		if err := r.waitReady(ctx, s, id, hostPort, timeout, progress); err != nil {
			running.State, running.URL = "not ready", ""
			running.Detail = r.lastLogLines(ctx, id)
			return running, r.explainStop(ctx, spec.EnvID, s, peers[i], running.Detail, err)
		}
	}
	running.HealthWait = r.clock.Since(checking)
	running.Ready = true
	switch {
	case running.URL != "" && want > 1:
		progress(fmt.Sprintf("%s: listening at %s, %d instances", s.Name, running.URL, want))
	case running.URL != "":
		progress(fmt.Sprintf("%s: listening at %s", s.Name, running.URL))
	case want > 1:
		progress(fmt.Sprintf("%s: ready, %d instances", s.Name, want))
	default:
		progress(fmt.Sprintf("%s: ready", s.Name))
	}
	return running, nil
}

// startInstance creates and starts one instance of a service and returns its
// container id.
func (r *Runtime) startInstance(
	ctx context.Context,
	spec provider.EnvSpec,
	s provider.ServiceSpec,
	nets networks,
	proxyIP string,
	ordinal, want int,
	journal func(string, string) error,
	progress func(string),
) (string, error) {
	name := containerName(spec.EnvID, s.Name, ordinal)
	if err := journal(kindContainer, name); err != nil {
		return "", err
	}
	// A container left by an interrupted run holds the name. Reusing a running
	// one keeps Up idempotent; replacing a stopped one is what makes a second
	// Up after a crash work rather than fail on a name conflict.
	//
	// Reused only when it runs the image this Up would start. The image
	// reference carries a digest of the build context, so a tree edited since
	// the container started names a different image, and a container from
	// the old one kept answering every probe with the old code while `af up`
	// printed ready. A fix was rehearsed that way against the build it was
	// fixing, and the rehearsal passed. The comparison is on image IDs rather
	// than tags, because --rebuild produces a new image under the same tag.
	//
	// The reused container also used to return here, ready, with no URL and
	// without the ingress being looked up, so a repeat Up printed a service
	// with no address. It now takes the same path as a fresh one from the
	// ingress onwards.
	var id string
	fingerprint := r.serviceFingerprint(spec, s, proxyIP, "")
	if existing, err := r.cli.ContainerInspect(ctx, name, client.ContainerInspectOptions{}); err == nil {
		if err := r.checkExisting(ctx, existing.Container); err != nil {
			return "", err
		}
		switch {
		case existing.Container.State != nil && existing.Container.State.Running && r.runsImage(ctx, existing.Container, s.Image) &&
			existing.Container.Config != nil && existing.Container.Config.Labels[configurationLabel] == fingerprint:
			id = existing.Container.ID
		case existing.Container.State != nil && existing.Container.State.Running:
			progress(fmt.Sprintf("%s: replacing the running container because its image or configuration changed", instanceLabel(s.Name, ordinal, want)))
			fallthrough
		default:
			if rmErr := dockerutil.RemoveContainer(ctx, r.cli, existing.Container.ID); rmErr != nil {
				return "", rmErr
			}
		}
	}
	if id != "" {
		return id, nil
	}

	created, err := r.create(ctx, spec, s, nets, proxyIP, name, "", "", []string{s.Name})
	if err != nil {
		return "", err
	}
	if err := r.installCA(ctx, created, spec); err != nil {
		return created, err
	}
	if _, err := r.cli.ContainerStart(ctx, created, client.ContainerStartOptions{}); err != nil {
		return created, startupDiagnostic(aferrors.Wrap(err, aferrors.AFRUN040,
			"detail", fmt.Sprintf("starting %s: %v", instanceLabel(s.Name, ordinal, want), err)), err.Error())
	}
	return created, nil
}

// instanceLabel names a service in a message, and names the instance too when
// there is more than one of it.
//
// A message reading "worker: failed to start" is a whole service down; the
// same message when two of the three came up is a different situation, and a
// reader who cannot tell them apart looks in the wrong place first.
func instanceLabel(service string, ordinal, want int) string {
	if want <= 1 {
		return service
	}
	return fmt.Sprintf("%s instance %d of %d", service, ordinal, want)
}

// runsImage reports whether a container runs the image ref names now.
//
// By image ID, resolved through the daemon, so that a rebuilt image under an
// unchanged tag reads as a change. When the reference cannot be resolved the
// answer is false: the container is then replaced and the create that follows
// says why the image is missing, which is a better message than a stale
// container reported ready.
func (r *Runtime) runsImage(ctx context.Context, existing container.InspectResponse, ref string) bool {
	if ref == "" {
		return false
	}
	img, err := r.cli.ImageInspect(ctx, ref)
	if err != nil {
		return false
	}
	return img.ID != "" && img.ID == existing.Image
}

// create makes a container without starting it.
//
// oneShot is the name suffix of a command that runs to completion, and empty
// for a service's own container. It is recorded as oneShotLabel, so that the
// next run can tell a container this one left behind from a service that
// happens to hold the same name.
func (r *Runtime) create(
	ctx context.Context,
	spec provider.EnvSpec,
	s provider.ServiceSpec,
	nets networks,
	proxyIP string,
	name string,
	overrideCmd string,
	oneShot string,
	aliases []string,
) (string, error) {
	labels := r.managed(dockerutil.KindService, spec.EnvID)
	labels[dockerutil.LabelService] = s.Name
	if oneShot != "" {
		labels[oneShotLabel] = oneShot
	}
	labels[dockerutil.LabelServiceKind] = s.Kind
	labels[checkEnvLabel] = checkEnvNames(spec, s)
	labels[configurationLabel] = r.serviceFingerprint(spec, s, proxyIP, overrideCmd)

	cfg := &container.Config{
		Image:  s.Image,
		Labels: labels,
		Env:    r.envList(spec, s),
	}
	switch {
	case overrideCmd != "":
		cfg.Cmd = []string{"/bin/sh", "-c", overrideCmd}
		// A migration must not inherit an entrypoint that starts the server,
		// or it runs the application instead of the migration and reports
		// success when it is killed.
		cfg.Entrypoint = []string{}
	case s.Command != "":
		cfg.Cmd = []string{"/bin/sh", "-c", s.Command}
		cfg.Entrypoint = []string{}
	default:
		cfg.Cmd = s.Args
	}

	// The sidecar address arrives as a string and HostConfig takes a
	// netip.Addr. Parsing it here fails the create rather than dropping the DNS
	// entry, which would let a service resolve past the sidecar and out of the
	// environment.
	dnsAddr, err := netip.ParseAddr(proxyIP)
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040,
			"detail", "the sidecar address is not a valid IP: "+proxyIP)
	}
	host := &container.HostConfig{
		// Every name this service looks up that is not inside the environment
		// resolves to the sidecar, which then decides whether the connection
		// that follows happens. This is what makes the policy apply to every
		// client rather than to the ones that read their proxy variables:
		// Node ignores them entirely, and a great many SDKs bundle a client
		// that does the same.
		DNS: []netip.Addr{dnsAddr},
		// Restart is deliberately off. A service that crash loops must be
		// visible as a crash loop, not hidden behind a runtime that keeps
		// starting it until the readiness wait times out with no explanation.
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
		// The size the manifest asked for, as the daemon's own cpu and memory
		// constraint.
		//
		// There is no scheduler here to reserve anything, so the single value
		// schema.Resources carries is applied as the cap alone: a container
		// with NanoCPUs set gets that share of the machine under contention
		// and no more, and one with Memory set is killed rather than allowed
		// to take the machine down with it. That is the half of the promise
		// this runtime can keep, and it is the half that matters on a laptop,
		// where the failure being reproduced is one environment starving
		// another.
		//
		// Zero is Docker's own word for unconstrained, so a manifest that
		// named no size produces exactly the container it produced before this
		// key was honoured.
		Resources: container.Resources{
			NanoCPUs: s.CPUMillis * 1_000_000,
			Memory:   s.MemoryBytes,
		},
	}

	// The service name resolves inside the environment, so a manifest can say
	// http://worker:8080 and mean it.
	//
	// A one shot job passes NONE, and that is not tidiness. A stance job runs
	// in the store's own image, so a broker's topic creation would otherwise
	// carry the alias the broker itself answers to, and for the seconds it
	// lives the name would resolve to two containers: the resolver would hand
	// the job's own connection to whichever it picked, and a topic created
	// against a container that is exiting is a topic nobody has. Two
	// containers behind one name is the failure this runtime already refuses
	// everywhere else.
	netCfg := &network.NetworkingConfig{
		EndpointsConfig: map[string]*network.EndpointSettings{
			nets.inner: {Aliases: aliases},
		},
	}

	resp, err := r.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config:           cfg,
		HostConfig:       host,
		NetworkingConfig: netCfg,
		Name:             name,
	})
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040,
			"detail", fmt.Sprintf("creating %s: %v", s.Name, err))
	}
	// A service is never attached to the outer network. The sidecar is the
	// only container in the environment with a route out, which is what makes
	// the policy an enforcement rather than a request: a service that ignores
	// its proxy variables has nowhere to send the packet.
	return resp.ID, nil
}

// ingressName is deterministic for the same reason every other name here is.
func ingressName(envID, service string) string {
	return "af-ing-" + envID + "-" + service
}

// startIngress publishes a service on the host's loopback.
//
// Up calls it for every web service before it creates the first one, because
// a service is told its own address when it is created, and the only address
// that can be promised is one the daemon has already bound. The allocator says
// a port was free when it looked. Anything else on the machine can take it
// before the bind, which is the half of the race the allocator cannot close
// and this loop is the other half of. A conflict is retried on a fresh port
// rather than reported, because the situation is transient by construction and
// reporting it turns a port bump into a failed `af up`. Anything that is not a
// conflict, a permission refusal or an unreachable daemon, surfaces on the
// first attempt rather than being retried into a longer wait for the same
// answer.
//
// A retry moves the address, and that is harmless only while nobody has been
// told the old one. The bind used to come after the service had been built and
// started, so a port lost in that time stayed in AF_PUBLIC_URL and AF_ENV_URL
// inside every container already created. Two environments starting in the
// same minute both reserved the lowest free port, and the one that lost mailed
// sign in links that opened the other.
//
// Asked again for a service that is already published, it finds the forwarder
// and answers with the port it holds. That is how launchService learns the
// address, and how a second Up addresses the same environment.
func (r *Runtime) startIngress(
	ctx context.Context,
	spec provider.EnvSpec,
	s provider.ServiceSpec,
	nets networks,
	journal func(string, string) error,
) (int, error) {
	name := ingressName(spec.EnvID, s.Name)
	if err := journal(kindContainer, name); err != nil {
		return 0, err
	}
	if existing, err := r.cli.ContainerInspect(ctx, name, client.ContainerInspectOptions{}); err == nil {
		if err := r.checkExisting(ctx, existing.Container); err != nil {
			return 0, err
		}
		if p, ok := publishedPort(existing.Container.NetworkSettings.Ports); ok {
			// A previous up may have corrected the port for that run.
			if cfg := existing.Container.Config; cfg != nil && cfg.Image == proxyimage.Tag() && dockerutil.IsOurs(cfg.Labels) {
				if err := r.forwardPort(ctx, existing.Container.ID, s.Port); err != nil {
					return 0, err
				}
			}
			return p, nil
		}
		if rmErr := dockerutil.RemoveContainer(ctx, r.cli, existing.Container.ID); rmErr != nil {
			return 0, rmErr
		}
	}

	// The forwarder is bound before its service exists, so it is told the
	// environment's network and dials nothing outside it. Without that, a
	// connection made while the service is still being built would look the
	// name up through the host's resolvers, search domains and all.
	within, err := r.networkSubnet(ctx, nets.inner)
	if err != nil {
		return 0, err
	}

	// Falling back to allocating one here keeps a caller that did not reserve
	// working.
	hostPort, reserved := r.publicPort(spec, s.Name)
	for attempt := 0; ; attempt++ {
		if !reserved {
			var err error
			hostPort, err = r.ports.Free()
			if err != nil {
				return 0, err
			}
		}
		err := r.createIngress(ctx, spec, s, nets, name, hostPort, within)
		if err == nil {
			// Written back so that the caller's own record of the address, and
			// every service created after this one, name the port the daemon
			// actually bound rather than the one that was asked for.
			r.setPublicPort(spec, s.Name, hostPort)
			return hostPort, nil
		}
		if !dockerutil.IsPortTaken(err) {
			r.ports.Release(hostPort)
			return 0, err
		}
		// Not released: something else on the machine holds it, so handing it
		// out again is the one thing that cannot work. The next attempt asks
		// the allocator for a port it has not handed out and the kernel says
		// nothing is listening on.
		if attempt >= dockerutil.PortRetries {
			return 0, err
		}
		reserved = false
	}
}

// createIngress makes one attempt to publish a service on hostPort.
//
// The order is load bearing: the container is created on the edge network with
// the port binding, then attached to the inner network, and only then started.
// Started first, the forwarder would accept a connection it has no route to the
// service to deliver, and the client would read a closed connection that looks
// exactly like a service that never came up.
//
// A failed attempt leaves nothing behind, because the name is deterministic and
// the next attempt's create would collide with the container this one made.
func (r *Runtime) createIngress(
	ctx context.Context,
	spec provider.EnvSpec,
	s provider.ServiceSpec,
	nets networks,
	name string,
	hostPort int,
	within string,
) error {
	port, err := network.ParsePort(strconv.Itoa(s.Port) + "/tcp")
	if err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	labels := r.managed(dockerutil.KindSidecar, spec.EnvID)
	labels[dockerutil.LabelService] = s.Name

	resp, err := r.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			// The sidecar's own image, which startProxy obtained before any
			// service was created, so publishing a port fetches and builds
			// nothing of its own.
			Image:        proxyimage.Tag(),
			Labels:       labels,
			Cmd:          ingressCommand(s, within),
			ExposedPorts: network.PortSet{port: struct{}{}},
		},
		HostConfig: &container.HostConfig{
			RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
			PortBindings: network.PortMap{port: []network.PortBinding{{
				// Loopback only. Publishing on every interface would put an
				// environment holding a copy of production data on whatever
				// network the laptop happens to be joined to, which for a
				// laptop is a coffee shop.
				HostIP: netip.MustParseAddr("127.0.0.1"), HostPort: strconv.Itoa(hostPort),
			}}},
		},
		NetworkingConfig: &network.NetworkingConfig{
			EndpointsConfig: map[string]*network.EndpointSettings{nets.edge: {}},
		},
		Name: name,
	})
	if err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN040,
			"detail", fmt.Sprintf("creating the forwarder for %s: %v", s.Name, err))
	}
	remove := func() {
		// Without cancellation, because the context that failed the attempt is
		// often the one that was cancelled, and a container left created holds
		// the name against every retry after it. The wait is bounded so that a
		// dead daemon does not make an interrupt wait forever.
		cleanupCtx, cancel := dockerutil.CleanupContext(ctx)
		defer cancel()
		_ = dockerutil.RemoveContainer(cleanupCtx, r.cli, resp.ID)
	}
	if _, err := r.cli.NetworkConnect(ctx, nets.inner, client.NetworkConnectOptions{
		Container:      resp.ID,
		EndpointConfig: &network.EndpointSettings{},
	}); err != nil {
		remove()
		return aferrors.Wrap(err, aferrors.AFRUN040,
			"detail", fmt.Sprintf("attaching the forwarder for %s: %v", s.Name, err))
	}
	if _, err := r.cli.ContainerStart(ctx, resp.ID, client.ContainerStartOptions{}); err != nil {
		remove()
		return aferrors.Wrap(err, aferrors.AFRUN040,
			"detail", fmt.Sprintf("starting the forwarder for %s: %v", s.Name, err))
	}
	return nil
}

// ingressCommand is the forwarder's command line: the sidecar binary in forward
// mode, accepting on the service's port and relaying to the service's name,
// at an address inside within, the environment's network, and nowhere else.
//
// The flag names are the sidecar's, and a test reads them out of the source
// this binary carries, so renaming one there fails that test rather than every
// published port at the next af up.
func ingressCommand(s provider.ServiceSpec, within string) []string {
	return []string{
		"-forward-listen", ":" + strconv.Itoa(s.Port),
		"-forward-to", net.JoinHostPort(s.Name, strconv.Itoa(s.Port)),
		"-forward-within", within,
	}
}

// publishedPort reads the host port out of a port map.
func publishedPort(ports network.PortMap) (int, bool) {
	for _, bindings := range ports {
		for _, b := range bindings {
			if n, err := strconv.Atoi(b.HostPort); err == nil && n > 0 {
				return n, true
			}
		}
	}
	return 0, false
}

// publicPort reads the port a service was given.
//
// The map is shared by every service start in one Up, and those starts run at
// the same time, so every read and write goes through the runtime's lock. A
// map read during a write is a fatal error in Go, not a stale answer, so this
// is not optional even though each service touches only its own key.
func (r *Runtime) publicPort(spec provider.EnvSpec, name string) (int, bool) {
	r.portsMu.Lock()
	defer r.portsMu.Unlock()
	p, ok := spec.PublicPorts[name]
	return p, ok
}

// setPublicPort records the port a service was bound to, so that the services
// started after it are told the address that really answers. A nil map has
// nothing reserved in it, so there is nothing to keep in step and it is left
// alone.
func (r *Runtime) setPublicPort(spec provider.EnvSpec, name string, p int) {
	r.portsMu.Lock()
	defer r.portsMu.Unlock()
	if spec.PublicPorts != nil {
		spec.PublicPorts[name] = p
	}
}

// envList builds the environment a service receives.
//
// The order is fixed by sorting, so that two runs produce identical container
// configurations and a diff between them means something.
func (r *Runtime) envList(spec provider.EnvSpec, s provider.ServiceSpec) []string {
	vars := map[string]string{}
	if raw := spec.DatabaseURL.Reveal(); raw != "" {
		vars["DATABASE_URL"] = raw
	}
	// The address this service answers on from outside the environment.
	//
	// An application that emails a link, redirects through OAuth, or registers
	// a webhook callback has to build an absolute URL, and the only address
	// that works from a browser is the one the runtime published. Nothing told
	// it before this, so every such application sent a link to its own
	// container port.
	if p, ok := r.publicPort(spec, s.Name); ok && p > 0 {
		public := fmt.Sprintf("http://127.0.0.1:%d", p)
		vars["AF_PUBLIC_URL"] = public
		// The conventional names too, because most frameworks already read
		// one of them and an application that does needs no change at all.
		vars["PUBLIC_URL"] = public
		vars["BASE_URL"] = public
		for _, name := range s.PublicURLNames {
			vars[name] = public
		}
	}
	// The environment's own address, which is a different question from this
	// service's.
	//
	// A link in an email has to land on the application a person opens, and
	// the service that sends it is usually not that application: here the API
	// mails the sign in link and the web application serves the page it lands
	// on. Every container gets the same answer, which is the address `af up`
	// prints and a pull request comment links to.
	if url := r.environmentURL(spec); url != "" {
		vars["AF_ENV_URL"] = url
	}
	if s.Port > 0 {
		vars["PORT"] = strconv.Itoa(s.Port)
		// Binding to loopback inside a container makes the service
		// unreachable from anywhere, including the readiness check, and it is
		// the single most common reason a container looks healthy and answers
		// nothing.
		vars["HOST"] = "0.0.0.0"
	}
	// Every outbound request goes through the sidecar. The variables are what
	// a well behaved library reads; the network underneath is what makes it
	// true for the others, since the inner network has no route out and a
	// service that ignores these has nowhere to send the packet.
	proxyURL := fmt.Sprintf("http://%s:%d", ProxyAlias, ProxyPort)
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		vars[k] = proxyURL
	}
	// Traffic inside the environment must not be sent to the proxy: a service
	// calling another service, or the database, is not egress, and routing it
	// through the sidecar would make every internal call a policy decision.
	//
	// That is what this list is for, and for a long time it did not contain
	// the services. It named localhost, the database and the sidecar, so a
	// manifest that said http://api:3000 from one service to another had that
	// request sent to the proxy and decided against the egress policy, which
	// on any environment with the usual default refused it. The decision log
	// then showed a blocked request to a host called "api", which reads as
	// the environment being broken rather than as a variable being short.
	// Nothing caught it because nothing had two services talking to each
	// other until the runtime conformance suite did.
	internal := []string{"localhost", "127.0.0.1", "::1", DatabaseAlias, ProxyAlias}
	for _, other := range spec.Services {
		if other.Name != "" {
			internal = append(internal, other.Name)
		}
	}
	// And the stores the environment provides, for exactly the reason the
	// services are here. A datastore is not a service and is not the database,
	// so it was in neither list, and the one address a manifest declaring a
	// masked ClickHouse most wants to reach was the one the policy refused.
	internal = append(internal, spec.Datastores...)
	noProxy := strings.Join(internal, ",")
	vars["NO_PROXY"] = noProxy
	vars["no_proxy"] = noProxy

	if spec.CACertPEM != "" {
		// There is no single way to point a runtime at a certificate, which is
		// the whole problem: Node reads one variable, Python's requests reads
		// another, Go reads a third, and each ignores the rest. Setting only
		// one is invisible until a request fails for a reason that looks
		// nothing like a certificate.
		for k, v := range envcert.TrustEnv() {
			vars[k] = v
		}
	}

	vars["AF_ENV_ID"] = spec.EnvID
	vars["AF_SERVICE"] = s.Name
	// An application that behaves differently in a preview environment can
	// read this. It is deliberately not NODE_ENV or anything a framework
	// already means something by.
	vars["ANTIFAILURE"] = "1"
	// A service's own name resolves inside the environment, so a call from web
	// to worker is internal and must not be proxied either.
	for _, peer := range spec.Services {
		vars["NO_PROXY"] += "," + peer.Name
		vars["no_proxy"] += "," + peer.Name
	}

	// Last, so that a manifest can override anything above it. Somebody who
	// sets HTTP_PROXY themselves has a reason, and silently winning over them
	// would be the kind of surprise that costs an afternoon.
	for k, v := range s.Env {
		vars[k] = v.Reveal()
	}

	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+vars[k])
	}
	return out
}

// installCA writes the environment certificate into a container before it
// starts, so that the runtime finds it at the path the variables name.
func (r *Runtime) installCA(ctx context.Context, id string, spec provider.EnvSpec) error {
	// World readable, because a certificate authority's certificate is public
	// by construction and the service does not run as root. Copying it in at
	// 0600 produced a container whose runtime could see the file, could not
	// open it, and reported a self-signed certificate error that pointed
	// nowhere near the permissions.
	if spec.CACertPEM != "" {
		if err := r.copyInto(ctx, id, envcert.BundlePath, 0o644, []byte(spec.CACertPEM)); err != nil {
			return err
		}
	}
	if spec.DatabaseCACertPEM != "" {
		return r.copyInto(ctx, id, provider.DatabaseTrustBundlePath, 0o644, []byte(spec.DatabaseCACertPEM))
	}
	return nil
}

// runOnce runs a command to completion in a throwaway container.
//
// Migrations use it. The container is removed whether the command succeeded or
// not, but its output is read first, because the output is the only thing that
// explains a failed migration.
func (r *Runtime) runOnce(
	ctx context.Context,
	spec provider.EnvSpec,
	s provider.ServiceSpec,
	nets networks,
	proxyIP string,
	command string,
	journal func(string, string) error,
) error {
	return r.runOnceAs(ctx, spec, s, nets, proxyIP, command,
		s.Name+"-migrate", s.Name+" migration", []string{s.Name}, journal)
}

// runOnceAs is runOnce with the name and the words it fails in.
//
// The suffix is part of the container's name and the role is what a failure
// calls the thing that failed. They are arguments rather than constants
// because a migration is no longer the only command an environment runs to
// completion: a datastore's stance can be a rebuild or a topic creation, and
// naming either of those "migration" in the container list and in the error
// sends somebody to look at their schema.
func (r *Runtime) runOnceAs(
	ctx context.Context,
	spec provider.EnvSpec,
	s provider.ServiceSpec,
	nets networks,
	proxyIP string,
	command string,
	suffix string,
	role string,
	aliases []string,
	journal func(string, string) error,
) error {
	name := containerName(spec.EnvID, suffix, 1)
	if err := journal(kindContainer, name); err != nil {
		return err
	}
	// A run that was killed while this command ran never reached the removal
	// below, and one whose removal was cut short did not finish it, so the
	// container is still there holding the name, which is the same on every
	// run. The create would be refused as a conflict, on this af up and on
	// every one after it until somebody ran af down. startInstance replaces a
	// container an interrupted run left for exactly this reason, and a command
	// that runs to completion has nothing worth reusing, so whatever holds the
	// name goes, running or not, when it is provably one of these commands'
	// containers: a run that was killed outright can leave the command still
	// running in it. Anything else holding the name stops the run, as the
	// create's conflict always did, because the name is also what a service
	// called <service>-migrate or <store>-stance gets, and a running service
	// is not ours to delete. Through dockerutil, so a container this engine did
	// not label is refused rather than removed.
	//
	// The messages name the container rather than the role, because a stance's
	// role already starts with "the" and a migration's does not.
	if existing, err := r.cli.ContainerInspect(ctx, name, client.ContainerInspectOptions{}); err == nil {
		var labels map[string]string
		if existing.Container.Config != nil {
			labels = existing.Container.Config.Labels
		}
		if dockerutil.IsOurs(labels) {
			if err := r.checkExisting(ctx, existing.Container); err != nil {
				return err
			}
		}
		if dockerutil.IsOurs(labels) && !leftoverOneShot(labels, spec.EnvID, s.Name, suffix) {
			return aferrors.Coded(aferrors.AFRUN040, "detail", fmt.Sprintf(
				"%s, the name this environment runs a migration or stance command under, "+
					"is already held by another Antifailure container (service %s) that no "+
					"earlier run of the command left behind, so it is left alone; rename that "+
					"service so that its name does not end in -migrate or -stance, then start "+
					"the environment again",
				name, labelOr(labels, dockerutil.LabelService, "unknown")))
		}
		if rmErr := dockerutil.RemoveContainer(ctx, r.cli, existing.Container.ID); rmErr != nil {
			detail := fmt.Sprintf("removing %s, which an earlier run left behind: %v", name, rmErr)
			if errors.Is(rmErr, dockerutil.ErrNotOurs) {
				detail = fmt.Sprintf("a container Antifailure did not create is already called %s, "+
					"the name this environment runs a migration or stance command under; "+
					"rename or remove that container, then start the environment again", name)
			}
			return aferrors.Wrap(rmErr, aferrors.AFRUN040, "detail", detail)
		}
	}
	id, err := r.create(ctx, spec, s, nets, proxyIP, name, command, suffix, aliases)
	if err != nil {
		return err
	}
	var output string
	// Arranged as soon as the container exists rather than once it has been
	// prepared: a certificate that could not be copied in used to return
	// before this, and left a container that was created and never started
	// under the name the next run needs.
	defer func() {
		// The container is removed on any exit path. The 60 second budget is
		// longer than InterruptWait, so we use CleanupContextWithin to keep
		// that bound while still allowing the full wait for ordinary failures.
		cleanupCtx, cancel := dockerutil.CleanupContextWithin(ctx, 60*time.Second)
		defer cancel()
		_ = dockerutil.RemoveContainer(cleanupCtx, r.cli, id)
	}()
	if err := r.installCA(ctx, id, spec); err != nil {
		return err
	}

	if _, err := r.cli.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return startupDiagnostic(aferrors.Wrap(err, aferrors.AFRUN040,
			"detail", fmt.Sprintf("starting the %s: %v", role, err)), err.Error())
	}
	code, waitErr := dockerutil.AwaitExit(ctx, r.cli, id)
	if waitErr != nil {
		return aferrors.Wrap(waitErr, aferrors.AFRUN040,
			"detail", fmt.Sprintf("waiting for the %s: %v", role, waitErr))
	}
	if code != 0 {
		output = r.lastLogLines(ctx, id)
		return startupDiagnostic(aferrors.Coded(aferrors.AFRUN005,
			"service", role,
			"code", strconv.FormatInt(code, 10)+"\n"+output), output)
	}
	return nil
}

// The daemon can reject the executable or report the error in its log.
func startupDiagnostic(err error, detail string) error {
	var e *aferrors.Error
	if !aferrors.As(err, &e) {
		return err
	}
	if code, _, _ := strings.Cut(e.Fields["code"], "\n"); e.Code() == aferrors.AFRUN005 && code == "127" {
		if program := dockerutil.MissingProgram(detail); program != "" {
			e.Fields["program"] = program
			e.Entry.Message = "Service {service} could not find {program}. It exited with code {code}."
			e.Entry.NextStep = "Install the missing program in the image or change the start command."
			if program == "make" {
				e.Entry.NextStep = "Install make in the image or change the start command."
			}
			return err
		}
	}
	if !strings.Contains(detail, "exec format error") {
		return err
	}
	switch e.Code() {
	case aferrors.AFRUN005:
		e.Entry.Message = "Service {service} needs an executable for the Docker host's processor (exec format error)."
	case aferrors.AFRUN040:
		e.Fields["detail"] += ". Check that the executable matches the Docker host's processor."
	default:
		return err
	}
	e.Entry.NextStep = "Choose a compatible image or rebuild its entrypoint."
	return err
}

// oneShotLabel is stamped on the container of a command that runs to
// completion, a migration or a stance command, with the suffix its name was
// made from.
const oneShotLabel = "dev.antifailure.one-shot"

// leftoverOneShot says whether a container found under a one shot command's
// name is one that an earlier run of that same command left behind, and so is
// safe to remove, running or not.
//
// The name alone proves nothing: it is also the name of a service called
// <service>-migrate or <store>-stance in the same environment. So the
// container must belong to this environment, be of the service kind, and
// either carry oneShotLabel with this command's suffix, or, for one an
// earlier release made before that label existed, run in the image of the
// service that owns the command (owner) while not being that service. A
// service's own container always carries its own name as the service label,
// and owner is never the suffix of a name it lends, so no service matches.
func leftoverOneShot(labels map[string]string, envID, owner, suffix string) bool {
	if !dockerutil.IsOurs(labels) ||
		labels[dockerutil.LabelKind] != dockerutil.KindService ||
		labels[dockerutil.LabelEnv] != envID {
		return false
	}
	if mark, ok := labels[oneShotLabel]; ok {
		return mark == suffix
	}
	return owner != "" && owner != suffix && labels[dockerutil.LabelService] == owner
}

// labelOr is a label's value, or fallback when the container does not carry it.
func labelOr(labels map[string]string, key, fallback string) string {
	if v := labels[key]; v != "" {
		return v
	}
	return fallback
}

// Readiness is polled on a backoff. The first wait is short, because a service
// that is already listening should be reported ready as soon as it is, and the
// wait grows by half again each time up to a cap, so a slow service is not
// probed several times a second for minutes. readyReportEvery is how often the
// still waiting line appears, in clock time rather than in polls.
const (
	readyFirstWait   = 100 * time.Millisecond
	readyMaxWait     = 500 * time.Millisecond
	readyReportEvery = 10 * time.Second
)

// nextReadyWait is the wait after d: one and a half times d, capped.
func nextReadyWait(d time.Duration) time.Duration {
	next := d * 3 / 2
	if next > readyMaxWait {
		return readyMaxWait
	}
	return next
}

// waitReady blocks until the service answers, or reports why it did not.
func (r *Runtime) waitReady(
	ctx context.Context,
	s provider.ServiceSpec,
	id string,
	hostPort int,
	timeout time.Duration,
	progress func(string),
) error {
	if s.Port <= 0 || hostPort == 0 {
		// Nothing to poll from here. A worker is ready when it is running, and
		// asking for more would mean inventing a protocol the application does
		// not speak.
		_, err := r.confirmStillRunning(ctx, s, id)
		return err
	}

	deadline := r.clock.Now().Add(timeout)
	// Any status means ready, so a redirect does too. Only one to another page of
	// the service's own is followed, because that page may still be starting and
	// what runs next would measure it.
	hc, page := askers()
	wait := readyFirstWait
	lastReport := r.clock.Now()
	nextCheck := lastReport.Add(2 * time.Second)
	var previous int
	var hint, watcher string
	for {
		envID, err := r.confirmStillRunning(ctx, s, id)
		if err != nil {
			return err
		}
		if ask(ctx, hc, page, s.HealthPath, hostPort) == nil {
			// Asked again, because the service can exit between the first
			// question and the answer.
			_, err := r.confirmStillRunning(ctx, s, id)
			return err
		}
		if now := r.clock.Now(); envID != "" && !now.Before(nextCheck) && now.Before(deadline) {
			if watcher == "" {
				watcher = r.watchPorts(ctx, envID, id, deadline.Sub(now))
				if watcher != "" {
					defer r.removeContained(ctx, watcher)
				}
			}
			var raw string
			if watcher != "" {
				raw = r.listeners(ctx, watcher)
			}
			port, note := otherPort(s, raw)
			if note != "" {
				hint = note
			}
			if port != 0 && port == previous {
				ok, err := r.tryPort(ctx, envID, s, port, hostPort, hc, page)
				if err != nil {
					return err
				}
				if ok {
					if _, err := r.confirmStillRunning(ctx, s, id); err != nil {
						return err
					}
					progress(fmt.Sprintf("%s listens on %d, not on %d. Using %d. Write port: %d in antifailure.yaml to skip this check.", s.Name, port, s.Port, port, port))
					return nil
				}
			}
			previous = port
			nextCheck = r.clock.Now().Add(2 * time.Second)
		}
		// Measured on the clock, so the line means ten seconds of waiting
		// whatever the poll interval has grown to. Counting polls would make it
		// appear at a different time for every interval.
		if now := r.clock.Now(); now.Sub(lastReport) >= readyReportEvery {
			progress(fmt.Sprintf("%s: still waiting", s.Name))
			lastReport = now
		}
		if !r.clock.Now().Before(deadline) {
			health := s.HealthPath
			if health == "" {
				health = "/"
			}
			failure := aferrors.Coded(aferrors.AFRUN004,
				"service", s.Name, "timeout", timeout.Round(time.Second).String(),
				"health", health)
			if health == "/" {
				failure.Entry.Message = "Service {service} did not become ready within {timeout}. Its opening page did not answer."
				failure.Entry.NextStep = "Check the service port and its logs with af logs {service}."
			}
			if hint != "" {
				failure.Entry.Message += " " + hint
			}
			return failure
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.clock.After(wait):
		}
		wait = nextReadyWait(wait)
	}
}

func askers() (hc, page *http.Client) {
	return airgap.SameOriginClient(airgap.SiteServiceProbe, 5*time.Second, 0),
		airgap.SameOriginClient(airgap.SiteServiceProbe, 5*time.Second, 5)
}

// Ask asks a service that runs already the question that a start waits for.
func Ask(ctx context.Context, healthPath string, hostPort int) error {
	hc, page := askers()
	return ask(ctx, hc, page, healthPath, hostPort)
}

// ask returns nil when the service answered, and otherwise why it did not.
//
// Any HTTP status counts, including a 500. Readiness here means the process is
// listening and routing, not that the application is healthy: a service that
// answers 500 has started, and reporting it as never having started would send
// somebody looking at the runtime instead of at their own handler.
func ask(ctx context.Context, hc, page *http.Client, healthPath string, hostPort int) error {
	path := healthPath
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	target := fmt.Sprintf("http://127.0.0.1:%d%s", hostPort, path)
	resp, err := serviceResponse(ctx, hc, page, target)
	if err != nil {
		// A service that speaks something other than HTTP still counts as
		// ready once it holds a connection, so the port is tried directly
		// before giving up on this round.
		conn, dialErr := airgap.Dial(airgap.SiteServiceProbe, "tcp",
			net.JoinHostPort("127.0.0.1", strconv.Itoa(hostPort)), 2*time.Second)
		if dialErr != nil {
			return dialErr
		}
		defer func() { _ = conn.Close() }()
		if healthPath == "" && staysOpen(conn) {
			return nil
		}
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return nil
}

// openFor is how long a connection has to stay open to count as answered.
const openFor = 250 * time.Millisecond

// staysOpen reports whether something behind the port took the connection.
//
// On Linux, Docker accepts a connection to a published port before it knows
// whether anything in the container listens, and closes it when nothing does.
// Taking the accepted connection as the answer reported a service as ready while
// it was still starting, and one that had crashed as running. A service that
// speaks first sends a byte, and one that waits for its client keeps the
// connection open.
func staysOpen(conn net.Conn) bool {
	if err := conn.SetReadDeadline(time.Now().Add(openFor)); err != nil {
		return false
	}
	n, err := conn.Read(make([]byte, 1))
	if n > 0 {
		return true
	}
	var timeout net.Error
	return errors.As(err, &timeout) && timeout.Timeout()
}

// confirmStillRunning turns a container that has already exited into an error
// naming the exit code, rather than letting the readiness loop wait out its
// whole timeout on something that will never answer.
func (r *Runtime) confirmStillRunning(ctx context.Context, s provider.ServiceSpec, id string) (string, error) {
	insp, err := r.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040,
			"detail", fmt.Sprintf("inspecting %s: %v", s.Name, err))
	}
	if insp.Container.State == nil || insp.Container.State.Running {
		if cfg := insp.Container.Config; cfg != nil {
			return cfg.Labels[dockerutil.LabelEnv], nil
		}
		return "", nil
	}
	return "", aferrors.Coded(aferrors.AFRUN005,
		"service", s.Name, "code", strconv.Itoa(insp.Container.State.ExitCode), "finished", insp.Container.State.FinishedAt)
}

// Read past the frames. The orchestrator shortens the log after redaction.
const maxLogLines = 256

// lastLogLines reads the end of a container's output, redacted.
func (r *Runtime) lastLogLines(ctx context.Context, id string) string {
	// Without cancellation so that logs can be read after a failure even when
	// the context was cancelled. The wait is bounded so that a dead daemon
	// does not make an interrupt wait forever.
	cleanupCtx, cancel := dockerutil.CleanupContext(ctx)
	defer cancel()
	rc, err := r.cli.ContainerLogs(cleanupCtx, id, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Tail: strconv.Itoa(maxLogLines),
	})
	if err != nil {
		return ""
	}
	defer func() { _ = rc.Close() }()
	body, err := io.ReadAll(io.LimitReader(rc, 256<<10))
	if err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	return r.redactor.Blob(redact.PlainText(stripDockerLogFraming(string(body))))
}

// stripDockerLogFraming removes the eight byte header Docker prefixes each log
// frame with when the container has no TTY.
//
// Without this the output is readable but carries a control character every
// few lines, which is enough to make somebody think the log itself is corrupt
// and stop reading it.
func stripDockerLogFraming(s string) string {
	var b strings.Builder
	for len(s) >= 8 {
		if s[0] > 2 {
			// Not a frame header, so the stream was not multiplexed.
			return s
		}
		n := int(s[4])<<24 | int(s[5])<<16 | int(s[6])<<8 | int(s[7])
		s = s[8:]
		if n > len(s) {
			n = len(s)
		}
		b.WriteString(s[:n])
		s = s[n:]
	}
	b.WriteString(s)
	return b.String()
}

// environmentURL is the address of the first web service the manifest declares.
//
// The same rule Env.URL uses, applied before anything is running, because the
// containers have to be told it at creation time and the running environment
// does not exist yet.
func (r *Runtime) environmentURL(spec provider.EnvSpec) string {
	for _, s := range spec.Services {
		if s.Kind != "web" || s.Port <= 0 {
			continue
		}
		if p, ok := r.publicPort(spec, s.Name); ok && p > 0 {
			return fmt.Sprintf("http://127.0.0.1:%d", p)
		}
	}
	return ""
}
