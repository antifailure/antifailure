package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/antifailure/antifailure/engine/internal/datastore"
	"github.com/antifailure/antifailure/engine/internal/secrets"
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
type LocalServerOptions datastore.LocalServerOptions

var localServer = datastore.ServerSpec{
	Engine: engineName, Image: LocalServerImage, Port: localServerPort,
	PasswordVariable: passwordVariable, Missing: ErrNoLocalServer,
	Env: []string{"CLICKHOUSE_DB=default", "CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1"},
	Cmd: []string{"--", enginesNeedAGrant},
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
	if opts.Name == "" {
		opts.Name = LocalServerName
	}
	if opts.Ready <= 0 {
		opts.Ready = DefaultReadyTimeout
	}
	fresh, err := localServer.Ensure(ctx, datastore.LocalServerOptions(opts))
	if err != nil {
		return LocalServer{}, err
	}
	url := secrets.New(fmt.Sprintf("http://default:%s@127.0.0.1:%d/default",
		fresh.Password.Reveal(), fresh.Port))

	if fresh.Started && opts.Progress != nil {
		opts.Progress("waiting for the local ClickHouse to accept queries")
	}
	if err := waitReady(ctx, url, opts.Ready); err != nil {
		return LocalServer{}, err
	}
	server := LocalServer{URL: url, ContainerRef: fresh.ID, Started: fresh.Started, Public: fresh.Public}
	switch {
	case fresh.Public:
		server.Warning = datastore.PublicWarning("ClickHouse", opts.Name)
	case !slices.Contains(fresh.Cmd, enginesNeedAGrant):
		server.Warning = datastore.EngineWarning(opts.Name)
	}
	return server, nil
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
	return localServer.AttachToNetwork(ctx, ref, networkID, alias)
}
