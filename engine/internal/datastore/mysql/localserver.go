package mysql

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/antifailure/antifailure/engine/internal/datastore"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// The MySQL a golden lives on.
//
// The same arrangement the ClickHouse provider has and for the same reasons: one
// labelled container per machine, started the first time a manifest declares a
// MySQL datastore, holding every golden and every branch as databases, reached
// on loopback only and attached to an environment's network under the store's
// name when the environment comes up.

// LocalServerImage is the MySQL this provider runs. The 8.4 line is MySQL's
// long term support release.
const LocalServerImage = "mysql:8.4"

// LocalServerName is the container's name, which is how a second `af up`
// finds the first one's server.
const LocalServerName = "af-mysql"

// passwordVariable holds the admin password in the container's settings.
const passwordVariable = "MYSQL_ROOT_PASSWORD"

// localServerPort is the port MySQL listens on inside the container.
const localServerPort = 3306

// LocalServer is a running local MySQL.
type LocalServer struct {
	// URL is root's address on this machine, with no database.
	URL secrets.Value
	// ContainerRef is the container, for attaching it to a network.
	ContainerRef string
	// Started reports that this call started it.
	Started bool
	// Public reports a server that an older af made. Everybody knows its admin
	// password, and Warning says so.
	Public  bool
	Warning string
}

// LocalServerOptions configure EnsureLocalServer.
type LocalServerOptions datastore.LocalServerOptions

var localServer = datastore.ServerSpec{
	Engine: engineName, Image: LocalServerImage, Port: localServerPort,
	PasswordVariable: passwordVariable, Missing: ErrNoLocalServer,
	CreateMessage: "starting a local MySQL for the datastores that hold one",
	// The server's own defaults, written down so that a later image
	// whose defaults moved does not change what a golden is: utf8mb4
	// for a database that does not name a character set, and table
	// names compared as they are spelled, which is what production on
	// Linux does.
	Cmd: []string{
		"--character-set-server=utf8mb4",
		"--collation-server=utf8mb4_0900_ai_ci",
		"--lower-case-table-names=0",
		"--skip-name-resolve",
		// An environment's user is no superuser, and without this the
		// server refuses it every trigger and function of a migration.
		"--log-bin-trust-function-creators=1",
	},
}

// ErrNoLocalServer is OnlyIfPresent finding nothing.
var ErrNoLocalServer = errors.New("datastore.mysql: there is no managed MySQL on this machine")

// DefaultReadyTimeout is how long a server is given to answer. The first start
// initialises a data directory, which takes most of a minute on a laptop.
const DefaultReadyTimeout = 3 * time.Minute

// EnsureLocalServer returns the machine's MySQL, starting it when it is not
// running and creating it when it does not exist.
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
	url := secrets.New(fmt.Sprintf("mysql://root:%s@127.0.0.1:%d/", fresh.Password.Reveal(), fresh.Port))

	if fresh.Started && opts.Progress != nil {
		opts.Progress("waiting for the local MySQL to accept connections")
	}
	if err := waitReady(ctx, url, opts.Ready); err != nil {
		return LocalServer{}, err
	}
	server := LocalServer{URL: url, ContainerRef: fresh.ID, Started: fresh.Started, Public: fresh.Public}
	if fresh.Public {
		server.Warning = datastore.PublicWarning("MySQL", opts.Name)
	}
	return server, nil
}

// waitReady polls until the server completes a query.
//
// A fresh MySQL container starts a temporary server to initialise its data
// directory, stops it, and starts the real one, and the temporary server
// listens only on a socket. So a connection that succeeds is the real server,
// and one refused in between is waited through rather than reported.
func waitReady(ctx context.Context, url secrets.Value, within time.Duration) error {
	s, err := parseURL(url)
	if err != nil {
		return err
	}
	db, err := s.open(sessionPlain)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	deadline := time.Now().Add(within)
	var last error
	for {
		probe, cancel := context.WithTimeout(ctx, 10*time.Second)
		last = ping(probe, db)
		cancel()
		if last == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("datastore.mysql: the local MySQL did not answer within %s: %w",
				within, last)
		}
		time.Sleep(time.Second)
	}
}

// AttachToNetwork connects the server to an environment's network under the
// store's name, and reports the port it listens on there. It is what lets a
// service reach the branch as name:3306.
func (s *LocalServer) AttachToNetwork(ctx context.Context, ref, networkID, alias string) (int, error) {
	if ref == "" {
		ref = s.ContainerRef
	}
	return localServer.AttachToNetwork(ctx, ref, networkID, alias)
}
