package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Every container has a password of its own. Its port is published on loopback
// only, but other containers on its Docker network reach it all the same, and
// for them this password is the lock.
const passwordVariable = "POSTGRES_PASSWORD="

func newContainerPassword() (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("db.docker: make a password for the container: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// passwordFromContainer reads the password a container was created with. A
// later process has no other place to learn it from, and whoever can inspect a
// container can already run commands in it.
func passwordFromContainer(cfg *container.Config) (string, bool) {
	if cfg == nil {
		return "", false
	}
	for _, e := range cfg.Env {
		if v, ok := strings.CutPrefix(e, passwordVariable); ok && v != "" {
			return v, true
		}
	}
	return "", false
}

// errOwnPassword is a server that runs and could not be given its password, or
// that did not prove that it asks for it. It is not about the data directory.
var errOwnPassword = errors.New("db.docker: the database could not be given a password of its own")

// errNotUpYet is a server that does not take connections yet.
var errNotUpYet = errors.New("the server does not accept connections yet")

// readyThenPSQL runs psql on its input over the local socket, and only against
// the real server. While the image fills an empty data directory it runs a
// temporary one that answers on the socket alone and is stopped again, so a
// server that does not listen on TCP is not the one to talk to.
const readyThenPSQL = `pg_isready -q -h 127.0.0.1 -U antifailure -d antifailure || { [ $? = 127 ] && exit 127; exit 75; }
exec psql -X -w -q -v ON_ERROR_STOP=1 -U antifailure -d antifailure -f -`

// hbaFile decides who may connect, in place of the one in the data directory.
// That one comes from the golden or from the project's own image, so it can
// trust everybody, or ask for a password on the socket that nobody here knows.
const (
	hbaFile    = "/antifailure-pg_hba.conf"
	hbaSetting = "hba_file=" + hbaFile
)

// hbaClosed is what a server starts with: nobody comes in from the network. A
// golden's role still has the password the golden was made with, which for an
// older golden is one that everybody knows, and one connection with it is
// enough to leave a superuser behind that outlives the change of the password.
//
// The rules are the stock image's. An extension such as pg_cron connects to its
// own server over localhost and has no password. Loopback leads in only from
// inside the container, where the socket is open anyway.
//
// So nothing that passes connections on, such as a relay in front of the
// database, may ever share this container's network namespace: whatever came
// through it would arrive from 127.0.0.1 and be let in without the password.
// The network helper of the fault package joins it for a moment, and only runs tc.
const hbaClosed = `local all all trust
host all all 127.0.0.1/32 trust
host all all ::1/128 trust
local replication all trust
host replication all 127.0.0.1/32 trust
host replication all ::1/128 trust
`

// hbaOpen lets the network in with the password, and comes after ownPassword
// has given the role its own.
const hbaOpen = hbaClosed + `host all all all scram-sha-256
host replication all all scram-sha-256
`

// writeHBA puts hbaFile into a container. A running server reads it when it is
// told to.
func (p *Provider) writeHBA(ctx context.Context, id, rules string) error {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	err := tw.WriteHeader(&tar.Header{
		Name: strings.TrimPrefix(hbaFile, "/"), Mode: 0o644, Size: int64(len(rules)),
		ModTime: p.clock.Now().UTC(), Typeflag: tar.TypeReg,
	})
	if err == nil {
		_, err = io.WriteString(tw, rules)
	}
	if err == nil {
		err = tw.Close()
	}
	if err == nil {
		_, err = p.cli.CopyToContainer(ctx, id, client.CopyToContainerOptions{DestinationPath: "/", Content: &buf})
	}
	if err != nil {
		return fmt.Errorf("db.docker: write %s into the container: %w", hbaFile, err)
	}
	return nil
}

// scramVerifier is what Postgres stores for a password. The server gets this in
// place of the password, so that no setting of the golden's can bring the
// password into the log or the statistics. It opens nothing by itself.
func scramVerifier(password string) (string, error) {
	const iterations = 4096
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("db.docker: make a salt: %w", err)
	}
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		return "", fmt.Errorf("db.docker: derive the verifier: %w", err)
	}
	mac := func(message string) []byte {
		h := hmac.New(sha256.New, salted)
		h.Write([]byte(message))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(mac("Client Key"))
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iterations, b64(salt), b64(stored[:]), b64(mac("Server Key"))), nil
}

// ownRulesNotUsed is what the script says of a server that runs with another
// pg_hba.conf than hbaFile.
const ownRulesNotUsed = "af-own-rules-not-used"

// ownPasswordSQL gives the role its password, because a filled data directory
// keeps the golden's. Mark both commands inside the statement so the
// statistics readers can leave them out before taking the busiest queries.
const ownPasswordSQL = `DO /* af_own_password */ $$ BEGIN
  IF current_setting('hba_file') <> '` + hbaFile + `' THEN
    RAISE EXCEPTION '` + ownRulesNotUsed + `';
  END IF;
END $$;
ALTER ROLE antifailure /* af_own_password */ PASSWORD '%s';
`

// letNetworkIn makes the server read hbaOpen, and succeeds once it refuses a
// connection over the container's own network address without a password. Docker
// writes the container's name and address into /etc/hosts, and a name that led
// to loopback is not an answer.
const letNetworkIn = `psql -X -w -q -U antifailure -d antifailure -Atc 'SELECT pg_reload_conf()' || exit 1
host=$(cat /etc/hostname)
[ -n "$host" ] || { echo "the container's own name could not be read from /etc/hostname"; exit 1; }
for i in $(seq 50); do
  out=$(env -u PGPASSWORD PGPASSFILE=/dev/null PGCONNECT_TIMEOUT=2 psql -X -w -h "$host" -U antifailure -d antifailure -Atc 'SELECT 1' 2>&1)
  case "$out" in *"(127."*|*"(::1)"*) ;; *"no password supplied"*) exit 0;; esac
  sleep 0.2
done
echo "a connection to '$host' without a password was not refused: $out"
exit 1`

// openWithOwnPassword waits for the server, gives it the container's password
// and waits until that opens it. A container for which this fails is not to be
// used, because it may still answer to its golden's password.
func (p *Provider) openWithOwnPassword(ctx context.Context, conn secrets.Value, id, password string) error {
	if err := p.ownPassword(ctx, id, password); err != nil {
		return err
	}
	return p.waitReady(ctx, conn)
}

func (p *Provider) ownPassword(ctx context.Context, id, password string) error {
	verifier, err := scramVerifier(password)
	if err != nil {
		return err
	}
	deadline := p.clock.Now().Add(readyTimeout)
	// Most servers answer within the first tenths of a second, so the first waits are
	// short. One fixed wait made a server that was a moment late cost all of it.
	for wait := 20 * time.Millisecond; ; wait = min(2*wait, 250*time.Millisecond) {
		// On the input, never in an argument: arguments stand in the process
		// list and in the daemon's record of the exec.
		res, err := p.execInput(ctx, id, readyThenPSQL, fmt.Sprintf(ownPasswordSQL, verifier))
		if err == nil && res.ExitCode == 0 {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && (strings.Contains(res.Output, ownRulesNotUsed) ||
			res.ExitCode == 2 && strings.Contains(res.Output, "no password supplied")) {
			return fmt.Errorf("%w: the image does not pass its arguments on to postgres, so its own "+
				"pg_hba.conf decides who may connect. Let its entrypoint pass them on, as the one of the "+
				"official postgres image does", errOwnPassword)
		}
		// psql's own answers to a statement that failed.
		if err == nil && (res.ExitCode == 1 || res.ExitCode == 3) {
			return fmt.Errorf("%w: %s", errOwnPassword, strings.TrimSpace(res.Output))
		}
		if stopped := p.stopped(ctx, id); stopped != nil {
			return aferrors.Wrap(stopped, aferrors.AFDB002, "host", "127.0.0.1")
		}
		// After the look at the container, because one that stops in the middle
		// gives all kinds of codes.
		if err == nil && res.ExitCode == 127 {
			return fmt.Errorf("%w: the image has no /bin/sh, no pg_isready or no psql, and all three are needed: %s",
				errOwnPassword, strings.TrimSpace(res.Output))
		}
		if !p.clock.Now().Before(deadline) {
			if err == nil {
				err = errNotUpYet
				if said := strings.TrimSpace(res.Output); said != "" {
					err = errors.New(said)
				}
			}
			return aferrors.Wrap(err, aferrors.AFDB002, "host", "127.0.0.1")
		}
		if err := p.clock.Sleep(ctx, wait); err != nil {
			return err
		}
	}
	if err := p.writeHBA(ctx, id, hbaOpen); err != nil {
		return err
	}
	res, err := p.execInput(ctx, id, letNetworkIn, "")
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("%w: no proof that it refuses a connection without one: %s",
			errOwnPassword, strings.TrimSpace(res.Output))
	}
	return nil
}

// adoptPassword gives a branch that is already up the password it was created
// with. The branch stays when that fails, because it may hold somebody's work.
//
// A branch that an older release started keeps its own rules and the password
// every such branch has. Somebody may already have left a role of their own in
// it, so a new password would not make it safe. BranchWarning says so.
func (p *Provider) adoptPassword(ctx context.Context, id string) error {
	info, err := p.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return fmt.Errorf("db.docker: inspect the branch container: %w", err)
	}
	if startedByAnOlderRelease(info.Container.Config) {
		return nil
	}
	password, ok := passwordFromContainer(info.Container.Config)
	if !ok {
		return fmt.Errorf("db.docker: the branch container %s names no password", dockerutil.ShortID(id))
	}
	return p.ownPassword(ctx, id, password)
}

func startedByAnOlderRelease(cfg *container.Config) bool {
	return cfg != nil && !slices.Contains(cfg.Cmd, hbaSetting)
}

// BranchWarning is what is wrong with a branch that works, or empty, and whether
// that is a database open to other containers.
func (p *Provider) BranchWarning(ctx context.Context, b provider.Branch) (said string, open bool) {
	info, err := p.cli.ContainerInspect(ctx, b.ProviderRef, client.ContainerInspectOptions{})
	if err != nil {
		return "it could not be checked who can open the database: " + err.Error(), false
	}
	if !startedByAnOlderRelease(info.Container.Config) {
		return "", false
	}
	return "the database " + strings.TrimPrefix(info.Container.Name, "/") + " was started by an older af, " +
		"with a password that is public. Other containers on its Docker networks can open it and change it. " +
		"To make it new, run 'af down' and then 'af up'. What was written to it since is lost.", true
}

// execInput runs a script inside a container with something on its input.
func (p *Provider) execInput(ctx context.Context, id, script, input string) (execResult, error) {
	created, err := p.cli.ExecCreate(ctx, id, client.ExecCreateOptions{
		Cmd:         []string{"/bin/sh", "-c", script},
		AttachStdin: true, AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return execResult{}, fmt.Errorf("creating an exec in %s: %w", id, err)
	}
	attached, err := p.cli.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return execResult{}, fmt.Errorf("attaching to an exec in %s: %w", id, err)
	}
	defer attached.Close()
	stop := context.AfterFunc(ctx, attached.Close)
	defer stop()
	// A script that ended before it read everything closes the pipe. Its exit
	// code says why, so that is not reported here.
	_, _ = io.WriteString(attached.Conn, input)
	_ = attached.CloseWrite()
	var out bytes.Buffer
	if _, err := stdcopy.StdCopy(&out, &out, io.LimitReader(attached.Reader, execOutputLimit)); err != nil {
		return execResult{Output: out.String()}, fmt.Errorf("reading an exec in %s: %w", id, err)
	}
	return p.awaitExec(ctx, id, created.ID, out.String())
}
