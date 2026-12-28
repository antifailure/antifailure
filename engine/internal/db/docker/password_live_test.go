package docker_test

// A branch starts from its golden's filled data directory, where the image does
// not read POSTGRES_PASSWORD, so only a real server can show which password the
// role ended up with and whether anybody is asked for it.

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	dockerdb "github.com/antifailure/antifailure/engine/internal/db/docker"
	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// theOldFixedPassword is the shared constant every container used before each
// got its own. A branch that still answered to it would be the regression this
// whole change exists to prevent, so it is one of the passwords a branch must
// refuse.
const theOldFixedPassword = "antifailure-local-only"

func TestEachBranchHasItsOwnPasswordAndRefusesEveryOther(t *testing.T) {
	requireImage(t, writerImage)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	e := newExtensionProvider(t, dockerdb.Options{
		Version: 17, PortFrom: 49600, Image: writerImage,
		SeedSQL: `CREATE TABLE ledger (id int primary key); INSERT INTO ledger VALUES (1);`,
	})
	var candidate string
	gv := e.refresh(ctx, provider.GoldenSpec{
		Version: 17, RulesHash: "pw1", Provenance: "password-isolation",
		// What a golden of an older release and a customer's own image can bring:
		// the shared password stored as md5, and a pg_hba.conf that trusts the
		// network and asks for a password on the socket.
		Mask: func(ctx context.Context, conn secrets.Value) error {
			candidate = passwordOf(t, conn.Reveal())
			for _, set := range []string{`password_encryption = 'md5'`, `log_min_duration_statement = 0`} {
				if err := pgcopy.Exec(ctx, conn, `ALTER SYSTEM SET `+set); err != nil {
					return err
				}
			}
			return pgcopy.Exec(ctx, conn, `SET password_encryption = 'md5';
				ALTER ROLE antifailure PASSWORD '`+theOldFixedPassword+`';
				DO $$ BEGIN EXECUTE format('COPY (VALUES (%L), (%L)) TO %L',
					'local all all scram-sha-256', 'host all all all trust',
						current_setting('data_directory') || '/pg_hba.conf'); END $$`)
		},
	})

	// The golden's configuration names no password.
	cli, err := dockerutil.Client()
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	img, err := cli.ImageInspect(ctx, gv.ProviderRef)
	require.NoError(t, err)
	for _, v := range img.Config.Env {
		require.NotContains(t, v, candidate, "the golden carries its candidate's password")
	}

	first := e.branch(ctx, gv.ID, "env_pw_first0001")
	second := e.branch(ctx, gv.ID, "env_pw_second001")

	// THE CONTROL. Each branch is readable through its own connection string,
	// which carries the password its role was actually set to. If this fails,
	// the refusals below prove nothing.
	require.Equal(t, int64(1), scan[int64](t, e.open(ctx, first), `SELECT count(*) FROM ledger`),
		"the first branch could not be read with its own password")
	require.Equal(t, int64(1), scan[int64](t, e.open(ctx, second), `SELECT count(*) FROM ledger`),
		"the second branch could not be read with its own password")

	firstURL := e.connString(ctx, first).Reveal()
	secondURL := e.connString(ctx, second).Reveal()
	firstPassword := passwordOf(t, firstURL)
	secondPassword := passwordOf(t, secondURL)

	// Each is its own, and neither is the old shared constant.
	require.NotEqual(t, firstPassword, secondPassword,
		"two branches of one golden were handed the same password")
	require.NotEqual(t, theOldFixedPassword, firstPassword, "a branch kept the old shared password")
	require.NotEqual(t, theOldFixedPassword, secondPassword, "a branch kept the old shared password")

	// The first branch refuses the second's password, the old shared one, and a
	// made up one. Each is tried at the first branch's own address, so only the
	// password differs: a refusal is about the password and not the host.
	for name, password := range map[string]string{
		"the sibling branch's password": secondPassword,
		"the old shared password":       theOldFixedPassword,
		"a made up password":            "not-the-password",
		"the candidate's password":      candidate,
		"no password":                   "",
	} {
		requireRefused(t, tryConnect(ctx, withPassword(t, firstURL, password)), "the first branch accepted "+name)
	}

	// And the symmetric case, so the proof does not rest on one direction: the
	// second branch refuses the first's password.
	requireRefused(t, tryConnect(ctx, withPassword(t, secondURL, firstPassword)),
		"the second branch accepted the first branch's password")

	// Neither the log nor the insights' statistics hold the password. The whole
	// log, and before the query below, which has the password in its own text.
	log := branchLogTail(ctx, "env_pw_first0001", "all")
	require.Contains(t, log, "database system is ready to accept connections", "the log could not be read")
	require.Contains(t, log, "duration:", "the golden's setting to log every statement did not arrive")
	require.NotContains(t, log, firstPassword)
	conn := e.open(ctx, first)
	_, err = conn.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS pg_stat_statements`)
	require.NoError(t, err)
	require.Zero(t, scan[int64](t, conn, `SELECT count(*) FROM pg_stat_statements WHERE strpos(query, '`+firstPassword+`') > 0`))
	// An extension such as pg_cron connects to its own server over localhost
	// without a password.
	_, err = conn.Exec(ctx, `CREATE EXTENSION dblink`)
	require.NoError(t, err)
	for _, host := range []string{"127.0.0.1", "::1"} {
		require.Equal(t, 1, scan[int](t, conn, `SELECT one FROM dblink(
			'host=`+host+` user=antifailure dbname=antifailure', 'SELECT 1') AS t(one int)`), host)
	}

	// An engine that died before it set the password leaves a branch that
	// answers to another one. The next run finds it and repairs it.
	_, err = conn.Exec(ctx, `ALTER ROLE antifailure PASSWORD 'something else'`)
	require.NoError(t, err)
	require.Error(t, tryConnect(ctx, firstURL))
	again, err := e.p.Branch(ctx, gv.ID, "env_pw_first0001")
	require.NoError(t, err)
	require.Equal(t, first.ProviderRef, again.ProviderRef, "the branch was made anew")
	require.True(t, first.New)
	require.False(t, again.New, "it was only found")
	require.NoError(t, tryConnect(ctx, firstURL))
}

// requireRefused wants the server's own refusal. A connection that failed for
// another reason says nothing about the password.
func requireRefused(t *testing.T, err error, msg string) {
	t.Helper()
	require.Error(t, err, msg)
	require.Regexp(t, `28P01|28000|empty password`, err.Error(), msg)
}

// passwordOf reads the password out of a connection URL.
func passwordOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	password, set := u.User.Password()
	require.True(t, set, "the connection URL carries no password")
	return password
}

// withPassword returns the URL with its password replaced, so a connection can
// be tried at the same host with a different credential.
func withPassword(t *testing.T, raw, password string) string {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	u.User = url.UserPassword(u.User.Username(), password)
	return u.String()
}

// tryConnect opens a connection and reads one value, so a server that lets a
// connection open but would reject a query is still counted as reachable. It
// returns the error rather than asserting, because the caller decides whether a
// success or a failure is what the test wanted.
func tryConnect(ctx context.Context, raw string) error {
	dialCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	conn, err := pgx.Connect(dialCtx, raw)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var one int
	return conn.QueryRow(dialCtx, `SELECT 1`).Scan(&one)
}

// A project's own image can ask for a password on the socket. One that drops the
// arguments decides by itself who may connect, from its first moment on, and is
// refused whatever its rules say.
func TestPasswordInAnImageOfTheProjectsOwn(t *testing.T) {
	requireImage(t, writerImage)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cli, err := dockerutil.Client()
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()

	const dropsArguments = `ENTRYPOINT ["/bin/sh","-c","exec docker-entrypoint.sh postgres"]`
	const trustsAll = `ENV POSTGRES_HOST_AUTH_METHOD=trust`
	const socketAsks = `ENV POSTGRES_INITDB_ARGS=--auth-local=scram-sha-256`
	// The image runs these against a server of its own, before the real one. A
	// password given to that one would count as given too early.
	const setsUpSlowly = "echo 'sleep 30' > /docker-entrypoint-initdb.d/slow.sh"
	for name, tc := range map[string]struct {
		first   string
		changes []string
		refused string
	}{
		"slow":      {first: setsUpSlowly},
		"socket":    {changes: []string{socketAsks}},
		"arguments": {changes: []string{dropsArguments, trustsAll}, refused: "does not pass its arguments on"},
		"both":      {changes: []string{dropsArguments, socketAsks}, refused: "does not pass its arguments on"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newExtensionProvider(t, dockerdb.Options{Version: 17, PortFrom: 49650, Image: writerImage})
			c, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{Config: &container.Config{
				Image: writerImage, Entrypoint: []string{"/bin/sh", "-c", tc.first},
				Labels: dockerutil.Managed("pw-image", "", time.Now()),
			}})
			require.NoError(t, err)
			defer func() { _ = dockerutil.RemoveContainer(context.Background(), cli, c.ID) }()
			_, err = cli.ContainerStart(ctx, c.ID, client.ContainerStartOptions{})
			require.NoError(t, err)
			code, err := dockerutil.AwaitExit(ctx, cli, c.ID)
			require.NoError(t, err)
			require.Zero(t, code)
			ref := "antifailure/test-password:" + name
			changes := append([]string{`ENTRYPOINT ["docker-entrypoint.sh"]`, `CMD ["postgres"]`}, tc.changes...)
			_, err = cli.ContainerCommit(ctx, c.ID, client.ContainerCommitOptions{Reference: ref, Changes: changes})
			require.NoError(t, err)
			defer func() { _, _ = cli.ImageRemove(context.Background(), ref, client.ImageRemoveOptions{}) }()

			began := time.Now()
			err = e.p.CheckImage(ctx, ref)
			if tc.refused == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.refused)
			require.Less(t, time.Since(began), 2*time.Minute, "it waited for the time to run out")
		})
	}
}

// A build that opens the golden's data and brings no shell or no psql is named
// as that. It is not a build that cannot open the data.
func TestPasswordNeedsTheImagesOwnTools(t *testing.T) {
	requireImage(t, writerImage)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	cli, err := dockerutil.Client()
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	writer := newExtensionProvider(t, dockerdb.Options{Version: 17, PortFrom: 49700, Image: writerImage})
	gv := writer.refresh(ctx, provider.GoldenSpec{Version: 17, RulesHash: "pw2", Provenance: "password-tools"})

	// A refused connection leaves a line like this in the log of a healthy
	// server, and it must not be read as a server that refuses the data.
	const refusedSomebody = `ENTRYPOINT ["/bin/sh","-c","echo 'FATAL:  password authentication failed' >&2; exec docker-entrypoint.sh $@","sh"]`
	for name, file := range map[string]string{"sh": "/bin/sh", "ready": "/usr/local/bin/pg_isready", "psql": "/usr/local/bin/psql"} {
		t.Run(name, func(t *testing.T) {
			c, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{Config: &container.Config{
				Image: writerImage, Entrypoint: []string{"/bin/rm", file},
				Labels: dockerutil.Managed("pw-image", "", time.Now()),
			}})
			require.NoError(t, err)
			defer func() { _ = dockerutil.RemoveContainer(context.Background(), cli, c.ID) }()
			_, err = cli.ContainerStart(ctx, c.ID, client.ContainerStartOptions{})
			require.NoError(t, err)
			code, err := dockerutil.AwaitExit(ctx, cli, c.ID)
			require.NoError(t, err)
			require.Zero(t, code, "the file was not removed, so this image is the ordinary one")
			ref := "antifailure/test-password:without-" + name
			entrypoint := refusedSomebody
			if name == "sh" {
				entrypoint = `ENTRYPOINT ["docker-entrypoint.sh"]`
			}
			_, err = cli.ContainerCommit(ctx, c.ID, client.ContainerCommitOptions{
				Reference: ref, Changes: []string{entrypoint, `CMD ["postgres"]`},
			})
			require.NoError(t, err)
			defer func() { _, _ = cli.ImageRemove(context.Background(), ref, client.ImageRemoveOptions{}) }()

			reader := newExtensionProvider(t, dockerdb.Options{
				Version: 17, PortFrom: 49750, Image: writerImage, BranchImage: ref,
			})
			began := time.Now()
			b, err := reader.p.Branch(ctx, gv.ID, "env_pw_tools_"+name)
			defer func() { _ = reader.p.Destroy(context.Background(), b) }()
			require.ErrorContains(t, err, "the image has no /bin/sh, no pg_isready or no psql")
			require.Less(t, time.Since(began), 2*time.Minute, "it waited for the time to run out")
		})
	}
}

// A golden of an older release carries the password that everybody knows. A
// neighbour that keeps trying it while a branch starts needs one connection to
// leave a superuser behind, and that one outlives the change of the password.
func TestPasswordKeepsANeighbourOutWhileABranchStarts(t *testing.T) {
	requireImage(t, writerImage)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	cli, err := dockerutil.Client()
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	e := newExtensionProvider(t, dockerdb.Options{Version: 17, PortFrom: 49800, Image: writerImage})
	gv := e.refresh(ctx, provider.GoldenSpec{
		Version: 17, RulesHash: "pw3", Provenance: "password-neighbour",
		Mask: func(ctx context.Context, conn secrets.Value) error {
			return pgcopy.Exec(ctx, conn, `ALTER ROLE antifailure PASSWORD '`+theOldFixedPassword+`'`)
		},
	})

	run := func(id string, script string) string {
		t.Helper()
		x, err := cli.ExecCreate(ctx, id, client.ExecCreateOptions{
			Cmd: []string{"sh", "-c", script}, AttachStdout: true, AttachStderr: true, TTY: true,
		})
		require.NoError(t, err)
		a, err := cli.ExecAttach(ctx, x.ID, client.ExecAttachOptions{TTY: true})
		require.NoError(t, err)
		defer a.Close()
		out, err := io.ReadAll(a.Reader)
		require.NoError(t, err)
		return strings.TrimSpace(string(out))
	}
	// It has to have stood before the closed door, or it proves nothing. On a
	// busy machine it can come too late, and then another branch is tried.
	stoodThere := false
	for try := 0; try < 6 && !stoodThere; try++ {
		c, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{Config: &container.Config{
			Image: writerImage, Labels: dockerutil.Managed("pw-neighbour", "", time.Now()),
			Env: []string{"PGPASSWORD=" + theOldFixedPassword, "PGCONNECT_TIMEOUT=2"},
			Entrypoint: []string{"sh", "-c", `until [ -s /tmp/ip ]; do :; done
				while :; do psql -qX -h "$(cat /tmp/ip)" -U antifailure -d antifailure \
					-c "CREATE ROLE backdoor SUPERUSER LOGIN PASSWORD 'b'" >> /tmp/said 2>&1 && echo GOT-IN >> /tmp/said; done`},
		}})
		require.NoError(t, err)
		t.Cleanup(func() { _ = dockerutil.RemoveContainer(context.Background(), cli, c.ID) })
		_, err = cli.ContainerStart(ctx, c.ID, client.ContainerStartOptions{})
		require.NoError(t, err)

		env := fmt.Sprintf("env_pw_neighbour%d", try)
		type made struct {
			b   provider.Branch
			err error
		}
		done := make(chan made, 1)
		go func() {
			b, err := e.p.Branch(ctx, gv.ID, env)
			done <- made{b, err}
		}()
		ip := ""
		for ip == "" && len(done) == 0 {
			info, err := cli.ContainerInspect(ctx, "af-db-"+env, client.ContainerInspectOptions{})
			if err != nil || info.Container.NetworkSettings == nil {
				continue
			}
			for _, n := range info.Container.NetworkSettings.Networks {
				if n.IPAddress.IsValid() {
					ip = n.IPAddress.String()
				}
			}
		}
		run(c.ID, "echo "+ip+" > /tmp/ip")
		m := <-done
		t.Cleanup(func() { _ = e.p.Destroy(context.Background(), m.b) })
		require.NoError(t, m.err)
		// Until it has met the open door too, where the old password is refused.
		said := run(c.ID, `for i in $(seq 100); do grep -q "password authentication failed" /tmp/said && break; sleep 0.1; done; cat /tmp/said`)
		require.Contains(t, said, "password authentication failed", "the neighbour never reached the server")
		stoodThere = strings.Contains(said, "no pg_hba.conf entry")
		conn := e.open(ctx, m.b)
		planted := scan[int64](t, conn, `SELECT count(*) FROM pg_roles WHERE rolname = 'backdoor'`)
		require.NoError(t, dockerutil.RemoveContainer(ctx, cli, c.ID))
		require.NotContains(t, said, "GOT-IN", "the neighbour got in with the old password")
		require.Zero(t, planted, "the neighbour left a superuser behind")
	}
	require.True(t, stoodThere, "the neighbour never tried while the door was closed, so this proved nothing")
}
