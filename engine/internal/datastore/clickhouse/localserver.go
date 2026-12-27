package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	dockerclient "github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/datastore"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// The ClickHouse the engine runs when a manifest names no server, which is the
// case a developer with no ClickHouse account is in.
//
// ONE container per machine, long lived, shared by every environment and every
// golden. That is the opposite of the Postgres provider's model, where a
// branch is a container, and the difference is the store rather than a
// preference: a ClickHouse image is most of a gigabyte and starting one takes
// the better part of a minute under load, while creating a database on a
// running one and attaching a golden's partitions to it takes milliseconds.
// A container per branch would spend a minute of startup to reach a store that
// answers in milliseconds, and a committed image per golden would spend a
// gigabyte to hold a hundred megabytes of events.

// LocalServerImage is the server the engine runs.
//
// Pinned to a minor version rather than to latest, because the type
// vocabulary, the statement grammar and the EXCHANGE TABLES this depends on
// are claims about a version, and "whatever was newest that morning" is not a
// version anybody can reproduce. It is the same image the masking dialect's
// live tests are written against.
const LocalServerImage = "clickhouse/clickhouse-server:25.3-alpine"

// LocalServerName is the container. One name, so a second engine process finds
// the first one's server rather than starting a second.
const LocalServerName = "af-clickhouse"

// passwordVariable holds the admin password in the container's settings.
const passwordVariable = "CLICKHOUSE_PASSWORD"

// enginesNeedAGrant makes the server ask for a right before it makes a table of
// some engine. The rights to a database alone do not keep every kind of table
// inside it.
const enginesNeedAGrant = "--access_control_improvements.table_engines_require_grant=true"

// localServerPort is the HTTP port inside the container.
const localServerPort = 8123

// LocalServer is a managed ClickHouse on this machine.
type LocalServer struct {
	// URL is the admin connection to it.
	URL secrets.Value
	// ContainerRef is the container, which is what a runtime attaches to an
	// environment's network so that a service can reach the store by name.
	ContainerRef string
	// Started reports whether this call created the container, which is what
	// a progress line says out loud: the first refresh on a machine waits for
	// a server to come up and every one after it does not.
	Started bool
	// Public reports a server that an older af made. Everybody knows its admin
	// password.
	Public bool
	// Warning says how a server that an older af made can be misused, and is
	// empty for any other.
	Warning string
}

// LocalServerOptions configure EnsureLocalServer.
type LocalServerOptions struct {
	// Name is the container. Empty uses LocalServerName, and only a test that
	// needs a server of its own sets it.
	Name string
	// PortFrom is where to start allocating the published port. Zero resolves
	// AF_PORT_RANGE_START and the default under it.
	PortFrom int
	// Getenv reads the environment, so a test can move the port range without
	// moving the process's.
	Getenv func(string) string
	// Ready bounds the wait for the server to answer. Zero uses
	// DefaultReadyTimeout.
	Ready time.Duration
	// Progress receives a line while the server starts, and may be nil.
	Progress func(string)
	// OnlyIfPresent asks for the server that is already there and refuses to
	// start one, answering ErrNoLocalServer when there is none.
	//
	// A teardown sets it. Starting a ClickHouse in order to drop databases
	// that went away with the container it was in is a minute of waiting to
	// remove nothing, and `af down` on a machine whose containers were pruned
	// would do it every time.
	OnlyIfPresent bool
}

// ErrNoLocalServer is returned when OnlyIfPresent is set and the machine has
// no managed ClickHouse. Everything it held went with it, so a caller tearing
// down treats it as nothing to remove rather than as a failure.
var ErrNoLocalServer = errors.New("datastore.clickhouse: there is no managed ClickHouse on this machine")

// DefaultReadyTimeout is how long a first start is given.
//
// Three minutes, and that is not padding. A cold ClickHouse on a loaded
// machine took eighty seconds to answer its first query while this was being
// written, on a laptop running four other test suites, and a timeout that
// expires under load produces a skip or a failure that names the timeout
// rather than the load.
const DefaultReadyTimeout = 3 * time.Minute

// EnsureLocalServer returns the machine's ClickHouse, starting it if it is not
// already there.
//
// Idempotent by container name. A container that exists and is running is
// reused, one that exists and is stopped is started, and one that is there
// under a name this did not create is refused rather than adopted: a server
// somebody else's tooling manages is not one to put a copy of production into.
func EnsureLocalServer(ctx context.Context, opts LocalServerOptions) (LocalServer, error) {
	progress := opts.Progress
	if progress == nil {
		progress = func(string) {}
	}
	if opts.Name == "" {
		opts.Name = LocalServerName
	}
	if opts.Ready <= 0 {
		opts.Ready = DefaultReadyTimeout
	}
	cli, err := dockerutil.Client()
	if err != nil {
		return LocalServer{}, err
	}
	defer func() { _ = cli.Close() }()

	started, err := findOrCreate(ctx, cli, opts, progress)
	// Another af makes it at the same moment. Until Docker has copied the image
	// for it, which takes long on a busy disk, the name is taken and nothing has
	// it. Or that af took it away again, to try another port.
	for end := time.Now().Add(opts.Ready); errors.Is(err, errOther) && time.Now().Before(end); {
		select {
		case <-ctx.Done():
			return LocalServer{}, ctx.Err()
		case <-time.After(time.Second):
		}
		started, err = findOrCreate(ctx, cli, opts, progress)
	}
	if err != nil {
		return LocalServer{}, err
	}

	// Read back rather than remembered, because a container that already
	// existed was published on a port this process did not choose.
	fresh, err := cli.ContainerInspect(ctx, opts.Name, dockerclient.ContainerInspectOptions{})
	if err != nil {
		return LocalServer{}, fmt.Errorf(
			"datastore.clickhouse: inspecting the %s container: %w", opts.Name, err)
	}
	port, err := publishedPort(fresh.Container.NetworkSettings.Ports)
	if err != nil {
		return LocalServer{}, err
	}
	var settings, command []string
	if fresh.Container.Config != nil {
		settings, command = fresh.Container.Config.Env, fresh.Container.Config.Cmd
	}
	password, public, err := datastore.Password(settings, passwordVariable)
	if err != nil {
		return LocalServer{}, err
	}
	url := secrets.New(fmt.Sprintf("http://default:%s@127.0.0.1:%d/default",
		password, port))

	if started {
		progress("waiting for the local ClickHouse to accept queries")
	}
	if err := waitReady(ctx, url, opts.Ready); err != nil {
		return LocalServer{}, err
	}
	server := LocalServer{URL: url, ContainerRef: fresh.Container.ID, Started: started, Public: public}
	switch {
	case public:
		server.Warning = datastore.PublicWarning("ClickHouse", opts.Name)
	case !slices.Contains(command, enginesNeedAGrant):
		server.Warning = datastore.EngineWarning(opts.Name)
	}
	return server, nil
}

// errOther says that another af is making the container, or took it away. An image
// that cannot be found is not that, and waiting would not bring it.
var errOther = errors.New("another af has it")

// findOrCreate makes sure that the container runs, and reports whether it had to
// be started.
func findOrCreate(
	ctx context.Context, cli *dockerclient.Client, opts LocalServerOptions, progress func(string),
) (started bool, err error) {
	insp, err := cli.ContainerInspect(ctx, opts.Name, dockerclient.ContainerInspectOptions{})
	switch {
	case err == nil:
		if insp.Container.Config == nil || !dockerutil.IsOurs(insp.Container.Config.Labels) {
			return false, fmt.Errorf(
				"datastore.clickhouse: a container called %s exists and Antifailure did not "+
					"create it, so this will not use it; rename it or remove it",
				opts.Name)
		}
		if insp.Container.State == nil || !insp.Container.State.Running {
			if _, err := cli.ContainerStart(ctx, insp.Container.ID, dockerclient.ContainerStartOptions{}); err != nil {
				if cerrdefs.IsNotFound(err) || cerrdefs.IsConflict(err) {
					err = errors.Join(errOther, err)
				}
				return false, fmt.Errorf(
					"datastore.clickhouse: starting the existing %s container: %w",
					opts.Name, err)
			}
			return true, nil
		}
	case cerrdefs.IsNotFound(err):
		if opts.OnlyIfPresent {
			return false, ErrNoLocalServer
		}
		if err := createLocalServer(ctx, cli, opts); err != nil {
			if cerrdefs.IsConflict(err) {
				err = errors.Join(errOther, err)
			}
			return false, err
		}
		return true, nil
	default:
		return false, fmt.Errorf(
			"datastore.clickhouse: inspecting the %s container: %w", opts.Name, err)
	}
	return false, nil
}

func createLocalServer(
	ctx context.Context, cli *dockerclient.Client, opts LocalServerOptions,
) error {
	if err := ensureImage(ctx, cli, LocalServerImage); err != nil {
		return err
	}
	from := opts.PortFrom
	if from == 0 {
		resolved, err := dockerutil.PortRangeFrom(opts.Getenv)
		if err != nil {
			return err
		}
		from = resolved
	}

	// A port that was free when it was probed and taken when it was bound.
	//
	// The allocator asks the kernel whether it can listen on a port before
	// handing it out, which is not a lock: anything else on the machine can
	// take the port in the gap before the daemon binds it. CI runs every engine
	// package against one daemon, and they all allocate from the same start, so
	// that gap was hit on main twice in twenty five runs, 0d94f648 and 67fcf2d7,
	// each time as "Bind for 127.0.0.1:43000 failed: port is already allocated".
	//
	// Retried here, which the Postgres provider already did and this fixture
	// never did. ONE allocator for every attempt, because the allocator is what
	// remembers the port that lost: a fresh one per attempt probes the same
	// number, the kernel says it is free again, and every retry loses the same
	// race to the same holder.
	ports := dockerutil.NewPortAllocator(from)
	for attempt := 0; ; attempt++ {
		port, err := ports.Free()
		if err != nil {
			return err
		}
		err = startLocalServerOn(ctx, cli, opts.Name, port)
		if err == nil {
			return nil
		}
		if !dockerutil.IsPortTaken(err) || attempt >= dockerutil.PortRetries {
			return err
		}
	}
}

// startLocalServerOn makes one attempt to create and start the server
// published on port.
//
// A failed attempt leaves NOTHING behind, and that is the half of the fix that
// mattered more than the retry. The container name is fixed, and a container
// that was created and could not start keeps the port it was created with, so
// every later EnsureLocalServer found it, took the path that starts a stopped
// server, and failed on the same dead port. One lost race failed all ten live
// tests in the package, and a retry alone would not have helped, because the
// next create collides with the name the failed one is still holding.
func startLocalServerOn(ctx context.Context, cli *dockerclient.Client, name string, port int) error {
	password, err := datastore.NewPassword()
	if err != nil {
		return err
	}
	httpPort := network.MustParsePort(strconv.Itoa(localServerPort) + "/tcp")
	resp, err := cli.ContainerCreate(ctx, dockerclient.ContainerCreateOptions{
		Config: &container.Config{
			Image: LocalServerImage,
			// Labelled as ours, and that is not cosmetic: dockerutil refuses
			// to remove a container it cannot see a label on, so an
			// unlabelled one is created, used, and then left running forever.
			Labels: dockerutil.Managed("clickhouse-server", "", time.Now()),
			Env: []string{
				"CLICKHOUSE_PASSWORD=" + password,
				"CLICKHOUSE_DB=default",
				// Lets the admin make a user for each environment.
				"CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1",
			},
			Cmd:          []string{"--", enginesNeedAGrant},
			ExposedPorts: network.PortSet{httpPort: struct{}{}},
		},
		HostConfig: &container.HostConfig{
			PortBindings: network.PortMap{httpPort: []network.PortBinding{{
				// Loopback only, which keeps other machines out. It does not
				// keep other containers out: the password does.
				HostIP: netip.MustParseAddr("127.0.0.1"), HostPort: strconv.Itoa(port),
			}}},
			RestartPolicy: container.RestartPolicy{Name: "unless-stopped"},
		},
		Name: name,
	})
	if err != nil {
		return fmt.Errorf(
			"datastore.clickhouse: creating the %s container: %w", name, err)
	}
	if _, err := cli.ContainerStart(ctx, resp.ID, dockerclient.ContainerStartOptions{}); err != nil {
		startErr := fmt.Errorf(
			"datastore.clickhouse: starting the %s container: %w", name, err)
		// Without cancellation, because the most common reason a start fails
		// is a caller's deadline, and that is exactly when the container must
		// still go. Volumes with it: the image declares one for its data
		// directory, and a server that never started wrote nothing into it.
		// The wait is bounded so that a dead daemon does not make an interrupt
		// wait forever.
		cleanupCtx, cancel := dockerutil.CleanupContext(ctx)
		defer cancel()
		_, rmErr := cli.ContainerRemove(cleanupCtx, resp.ID,
			dockerclient.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		if rmErr != nil && !cerrdefs.IsNotFound(rmErr) {
			return errors.Join(startErr, fmt.Errorf(
				"datastore.clickhouse: removing the %s container that did not start, "+
					"so its name is still taken: %w", name, rmErr))
		}
		return startErr
	}
	return nil
}

// ensureImage pulls the server image when it is not already present.
func ensureImage(ctx context.Context, cli *dockerclient.Client, ref string) error {
	if _, err := cli.ImageInspect(ctx, ref); err == nil {
		return nil
	}
	if err := airgap.CheckImage(airgap.SiteImagePull, ref); err != nil {
		return fmt.Errorf("datastore.clickhouse: %s is not present locally and cannot be pulled: %w", ref, err)
	}
	if err := dockerutil.PullImage(ctx, cli, ref, nil); err != nil {
		return fmt.Errorf("datastore.clickhouse: pull %s: %w", ref, err)
	}
	if _, err := cli.ImageInspect(ctx, ref); err != nil {
		return fmt.Errorf("datastore.clickhouse: %s is not present after pulling it: %w", ref, err)
	}
	return nil
}

// waitReady polls until the server answers a query.
func waitReady(ctx context.Context, url secrets.Value, within time.Duration) error {
	c, err := parseURL(url)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(within)
	var last error
	for {
		probe, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, last = c.value(probe, "SELECT toString(1)", nil)
		cancel()
		if last == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf(
				"datastore.clickhouse: the local ClickHouse did not answer within %s: %w",
				within, last)
		}
		time.Sleep(time.Second)
	}
}

// publishedPort finds the host port a container publishes.
func publishedPort(ports network.PortMap) (int, error) {
	for _, bindings := range ports {
		for _, b := range bindings {
			if n, err := strconv.Atoi(b.HostPort); err == nil && n > 0 {
				return n, nil
			}
		}
	}
	return 0, fmt.Errorf("datastore.clickhouse: the %s container publishes no port",
		LocalServerName)
}

// AttachToNetwork connects the server to an environment's network under an
// alias, and reports the port it listens on inside it.
//
// It is the same method the Postgres provider implements for the same reason:
// the connection string this hands out points at the host's loopback address,
// and a service running in a container is not on the host's loopback. It is on
// LocalServer rather than on Provider because the container belongs to the
// machine and the provider belongs to one store: two datastores on one server
// attach the same container under two names.
func (s *LocalServer) AttachToNetwork(ctx context.Context, ref, networkID, alias string) (int, error) {
	if ref == "" {
		ref = s.ContainerRef
	}
	return attachToNetwork(ctx, ref, networkID, alias)
}

func attachToNetwork(ctx context.Context, ref, networkID, alias string) (int, error) {
	cli, err := dockerutil.Client()
	if err != nil {
		return 0, err
	}
	defer func() { _ = cli.Close() }()

	insp, err := cli.ContainerInspect(ctx, ref, dockerclient.ContainerInspectOptions{})
	if err != nil {
		return 0, fmt.Errorf("datastore.clickhouse: inspecting %s: %w", ref, err)
	}
	if insp.Container.Config == nil || !dockerutil.IsOurs(insp.Container.Config.Labels) {
		return 0, fmt.Errorf("%w: container %s", dockerutil.ErrNotOurs, dockerutil.ShortID(ref))
	}
	already := false
	if insp.Container.NetworkSettings != nil {
		for id, ep := range insp.Container.NetworkSettings.Networks {
			if id == networkID || (ep != nil && ep.NetworkID == networkID) {
				already = true
				break
			}
		}
	}
	if !already {
		// Idempotent, because Up runs again on every push and reconnecting
		// would be an error every time after the first.
		_, err = cli.NetworkConnect(ctx, networkID, dockerclient.NetworkConnectOptions{
			Container: ref,
			EndpointConfig: &network.EndpointSettings{
				Aliases: []string{alias},
			},
		})
		if err != nil && !strings.Contains(err.Error(), "already exists") {
			return 0, fmt.Errorf("datastore.clickhouse: attaching %s to the environment "+
				"network: %w", dockerutil.ShortID(ref), err)
		}
	}
	// The port INSIDE the network, which is the server's own rather than the
	// published one.
	return localServerPort, nil
}
