package insights_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// These tests prove the applier that exists for Rails, Django, Alembic and
// Knex: the tools whose migrations are not SQL anybody else can read, and
// which therefore have to be run by their own tool inside the service's image.
//
// The migrate command here is psql rather than a Rails app, deliberately. What
// has to be proved is the mechanism, and a Rails image would prove the same
// mechanism while taking ten minutes to build and dragging a Ruby toolchain
// into this repository's test suite. The image is real, the command is real,
// the network is real and the database is real.

// skipOrFail decides what a missing daemon means.
//
// On a laptop with no Docker it means skip: that machine has not found a bug.
// On a machine that was SUPPOSED to have one it means fail, because `go test`
// prints nothing for a skip and the package reports ok having examined
// nothing. That state is invisible by default and it is the one worth being
// loud about: this suite went green in CI for a run in which it had skipped
// every assertion that needed a real server.
func skipOrFail(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv("AF_REQUIRE_DOCKER") != "" {
		t.Fatalf("AF_REQUIRE_DOCKER is set, so this cannot be skipped: "+format, args...)
	}
	t.Skipf("skipped: "+format, args...)
}

// dockerBranch is a Postgres container standing in for a provider's branch.
type dockerBranch struct {
	cli  *client.Client
	id   string
	name string
	url  secrets.Value
}

// AttachToNetwork makes dockerBranch an insights.Attachable, the same shape
// the Docker database provider satisfies. Go matches interfaces structurally,
// so this is the contract the real provider is held to and not a parallel one.
func (b *dockerBranch) AttachToNetwork(
	ctx context.Context, ref, networkID, alias string,
) (int, error) {
	_, err := b.cli.NetworkConnect(ctx, networkID, client.NetworkConnectOptions{
		Container: ref,
		EndpointConfig: &network.EndpointSettings{
			Aliases: []string{alias},
		},
	})
	return 5432, err
}

func requireBranchContainer(t *testing.T, name string) *dockerBranch {
	t.Helper()
	if os.Getenv("AF_SKIP_DOCKER") != "" {
		t.Skip("skipped: AF_SKIP_DOCKER is set")
	}
	cli, err := dockerutil.Client()
	if err != nil {
		skipOrFail(t, "no Docker daemon is reachable: %v", err)
	}
	// Registered first so that it runs LAST, because t.Cleanup is LIFO and
	// every other cleanup here and in waitForBranch talks to this client.
	//
	// This used to be returned as a stop function the tests called with
	// `defer`, which put it in the wrong order by construction: a deferred
	// call in a test body runs BEFORE any t.Cleanup, so the client was closed
	// and waitForBranch's cleanup then asked it to disconnect and remove a
	// network. Those calls dial again, and nothing closes what they dial: a
	// connection per test outliving the process, reported by the leak detector
	// as net/http readLoop and writeLoop pairs with no frame from this
	// repository in them.
	t.Cleanup(func() { _ = cli.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel)

	full := "af-lane6-" + name
	_ = dockerutil.RemoveContainer(ctx, cli, full)
	created, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image: "postgres:17-alpine",
			Env: []string{
				"POSTGRES_PASSWORD=test", "POSTGRES_USER=postgres", "POSTGRES_DB=postgres",
			},
			Labels: dockerutil.Managed("test", name, time.Now().UTC()),
		},
		HostConfig: &container.HostConfig{RestartPolicy: container.RestartPolicy{Name: "no"}},
		Name:       full,
	})
	if err != nil {
		skipOrFail(t, "the branch container could not be created: %v", err)
	}
	t.Cleanup(func() {
		c, done := context.WithTimeout(context.Background(), 2*time.Minute)
		defer done()
		_ = dockerutil.RemoveContainer(c, cli, created.ID)
	})
	if _, err := cli.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		skipOrFail(t, "the branch container could not be started: %v", err)
	}

	b := &dockerBranch{cli: cli, id: created.ID, name: full}
	// The container publishes no port, because nothing outside a container
	// needs to reach it: that is the point of the sealed network. The applier
	// rewrites the host anyway, so the string only has to carry the
	// credential and the database name.
	b.url = secrets.New("postgres://postgres:test@127.0.0.1:1/postgres?sslmode=disable")
	return b
}

// waitForBranch blocks until Postgres inside the container answers, asked from
// a throwaway container on a network with it, since there is no published
// port to poll from here.
func waitForBranch(t *testing.T, b *dockerBranch) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	probe, err := b.cli.NetworkCreate(ctx, b.name+"-probe", client.NetworkCreateOptions{
		Driver: "bridge", Internal: true,
		Labels: dockerutil.Managed("test", "probe", time.Now().UTC()),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		c, done := context.WithTimeout(context.Background(), time.Minute)
		defer done()
		_, _ = b.cli.NetworkDisconnect(c, probe.ID, client.NetworkDisconnectOptions{
			Container: b.id,
			Force:     true,
		})
		_, _ = b.cli.NetworkRemove(c, probe.ID, client.NetworkRemoveOptions{})
	})
	_, err = b.AttachToNetwork(ctx, b.id, probe.ID, "db")
	require.NoError(t, err)

	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		if code, _ := runOnNetwork(ctx, b.cli, probe.ID,
			"until pg_isready -h db -U postgres -q; do sleep 1; done"); code == 0 {
			return probe.ID
		}
		select {
		case <-ctx.Done():
			skipOrFail(t, "the branch container never became ready")
		case <-time.After(3 * time.Second):
		}
	}
	skipOrFail(t, "the branch container never became ready")
	return ""
}

// runOnNetwork runs one command in a throwaway container on a network and
// returns its exit code and output.
func runOnNetwork(
	ctx context.Context, cli *client.Client, netID, command string,
) (int64, string) {
	created, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image: "postgres:17-alpine",
			Cmd:   []string{"sh", "-lc", command},
			Env:   []string{"PGPASSWORD=test"},
		},
		HostConfig: &container.HostConfig{NetworkMode: container.NetworkMode(netID)},
	})
	if err != nil {
		return -1, err.Error()
	}
	defer func() {
		c, done := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer done()
		_ = dockerutil.RemoveContainer(c, cli, created.ID)
	}()
	if _, err := cli.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		return -1, err.Error()
	}
	code, err := dockerutil.AwaitExit(ctx, cli, created.ID)
	if err != nil {
		return -1, fmt.Sprint(err)
	}
	return code, ""
}

func TestContainerApplier_RunsTheProjectsOwnMigrateCommandInItsImage(t *testing.T) {
	b := requireBranchContainer(t, "applier")
	probeNet := waitForBranch(t, b)
	ctx := context.Background()

	// The schema the migration will change, loaded the same way anything else
	// on this network reaches the database.
	code, out := runOnNetwork(ctx, b.cli, probeNet,
		`psql -h db -U postgres -d postgres -v ON_ERROR_STOP=1 `+
			`-c "CREATE TABLE orders (id bigserial primary key, total_cents int not null)"`)
	require.Zero(t, code, out)

	applier := &insights.ContainerApplier{
		Image:       "postgres:17-alpine",
		Command:     `psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -c "ALTER TABLE orders ADD COLUMN currency text"`,
		EnvID:       "lane6applier",
		Database:    b,
		DatabaseRef: b.id,
	}
	_, err := applier.Apply(ctx, b.url, nil)
	require.NoError(t, err)

	// It really ran, against the real database.
	code, out = runOnNetwork(ctx, b.cli, probeNet,
		`psql -h db -U postgres -d postgres -tAc `+
			`"SELECT count(*) FROM information_schema.columns `+
			`WHERE table_name='orders' AND column_name='currency'" | grep -qx 1`)
	require.Zero(t, code, out)
}

func TestContainerApplier_ReportsTheToolsOwnOutputWhenItFails(t *testing.T) {
	b := requireBranchContainer(t, "applierfail")
	waitForBranch(t, b)

	// A migration tool explains its failure far better than an exit code
	// does, and discarding that in favour of "exit 1" would make the report
	// useless in exactly the case it exists for.
	applier := &insights.ContainerApplier{
		Image:       "postgres:17-alpine",
		Command:     `psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -c "ALTER TABLE nothing_here ADD COLUMN x text"`,
		EnvID:       "lane6applierfail",
		Database:    b,
		DatabaseRef: b.id,
	}
	_, err := applier.Apply(context.Background(), b.url, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "nothing_here",
		"the tool's own message is the finding, not the exit code")
}

// The rehearsal runs on production's rows, so the tool can print one. A password can
// look like the start of a value, so it goes first.
func TestContainerApplier_AFailedMigrationDoesNotQuoteARow(t *testing.T) {
	b := requireBranchContainer(t, "applierquote")
	waitForBranch(t, b)
	const password = "pa$$w!rd Key (ok)=77"
	secret := redact.New()
	require.True(t, secret.Register(password))
	applier := &insights.ContainerApplier{
		Image: "postgres:17-alpine", EnvID: "lane6applierquote", Database: b, DatabaseRef: b.id, Share: func(s string) string { return redact.Log(secret.Blob(s)) },
		Env: map[string]secrets.Value{"SAID": secrets.New("with " + password)},
		Command: `echo "$SAID"; psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -c "CREATE TEMP TABLE u (email text CONSTRAINT one_each UNIQUE)" ` +
			`-c "INSERT INTO u VALUES ('zed) (it'), ('zed) (it')"`,
	}
	_, err := applier.Apply(context.Background(), b.url, nil)
	require.ErrorContains(t, err, `"one_each"`)
	require.ErrorContains(t, err, redact.LeftOut)
	require.NotContains(t, err.Error(), "zed")
	require.NotContains(t, err.Error(), "w!rd")
}

func TestContainerApplier_HasNoRouteOffTheMachine(t *testing.T) {
	b := requireBranchContainer(t, "appliersealed")
	waitForBranch(t, b)

	// The product's whole premise is that an environment has nowhere to send
	// a packet. This container holds a connection to a copy of production's
	// data, so a rehearsal that quietly ran with the internet attached would
	// be the one hole in that. The network is created internal; this is the
	// test that says so rather than the comment.
	//
	// It asserts the reachable and the unreachable in ONE command, because a
	// command that fails for the wrong reason would pass a test that only
	// checked the second half.
	applier := &insights.ContainerApplier{
		Image: "postgres:17-alpine",
		Command: `psql "$DATABASE_URL" -tAc "SELECT 1" >/dev/null || exit 3; ` +
			`if getent hosts example.com >/dev/null 2>&1; then exit 4; fi; ` +
			`if nc -z -w 3 1.1.1.1 443; then exit 5; fi; exit 0`,
		EnvID:       "lane6sealed",
		Database:    b,
		DatabaseRef: b.id,
	}
	_, err := applier.Apply(context.Background(), b.url, nil)
	require.NoError(t, err,
		"exit 3 means the database was unreachable, 4 that a public name resolved, "+
			"5 that a packet left the machine")
}

func TestContainerApplier_RefusesWithNothingToRun(t *testing.T) {
	t.Parallel()
	// A dead applier would look like a migration that rehearsed cleanly.
	_, err := (&insights.ContainerApplier{}).Apply(context.Background(), secrets.Value{}, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "no image or migrate command")
}

func TestContainerApplier_LeavesNothingBehind(t *testing.T) {
	b := requireBranchContainer(t, "applierclean")
	waitForBranch(t, b)
	ctx := context.Background()

	applier := &insights.ContainerApplier{
		Image:       "postgres:17-alpine",
		Command:     `psql "$DATABASE_URL" -tAc "SELECT 1"`,
		EnvID:       "lane6clean",
		Database:    b,
		DatabaseRef: b.id,
	}
	_, err := applier.Apply(ctx, b.url, nil)
	require.NoError(t, err)

	// A rehearsal that leaves a container holding a connection to a copy of
	// production's data is the leak this product exists to prevent.
	containers, err := b.cli.ContainerList(ctx, client.ContainerListOptions{All: true})
	require.NoError(t, err)
	for _, c := range containers.Items {
		require.NotContains(t, strings.Join(c.Names, " "), "af-rehearse-lane6clean")
	}
	nets, err := b.cli.NetworkList(ctx, client.NetworkListOptions{})
	require.NoError(t, err)
	for _, n := range nets.Items {
		require.NotEqual(t, "af-rehearse-lane6clean", n.Name)
	}
}
