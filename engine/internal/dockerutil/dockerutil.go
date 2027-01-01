// Package dockerutil holds what every Docker backed component shares.
//
// There are three of them: the database provider, the build engine, and the
// local runtime. The thing they must agree on is not the API client, which is
// trivial, but the labels. The leak detector finds resources by label rather
// than by name, so a container an older version created under a different
// naming scheme is still found and removed, and a container with no label is
// never touched at all. That second half is what keeps Antifailure from
// deleting somebody's own Postgres because it happened to be called postgres.
//
// If the three components stamped their own labels, the leak detector would
// have to know all three schemes, and the one it did not know about would be
// the one that leaked.
package dockerutil

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// CleanupWait is the maximum time a cleanup after an ordinary failure may
// wait for the Docker daemon to answer.
//
// A cleanup that runs because something else failed (not because the user
// pressed Control C) gets this budget. The daemon is expected to be healthy
// in this case, so ten seconds is ample. If the daemon does not answer, the
// cleanup returns an error and the resource is recorded in the journal so
// that af down removes it.
const CleanupWait = 10 * time.Second

// InterruptWait is the maximum time a cleanup after a context cancellation
// may wait for the Docker daemon to answer.
//
// When the user presses Control C, the context is cancelled. Several cleanup
// paths deliberately detach from that cancellation with context.WithoutCancel
// so that a container created but not started can still be removed. If the
// daemon has died and accepts the connection but never answers, that call
// would block forever. This bound limits the wait to two seconds after an
// interrupt, so the person waiting gets control back promptly. A cleanup that
// is cut short leaves its resource recorded in the journal so that af down
// removes it.
const InterruptWait = 5 * time.Second

// CleanupContext returns a context for a cleanup operation that outlives a
// cancelled parent but is bounded.
//
// It is equivalent to CleanupContextWithin(ctx, CleanupWait). The returned
// context keeps the parent's values (via context.WithoutCancel) and has a
// deadline of CleanupWait from now, or InterruptWait if the parent was
// already cancelled at the moment of the call. The cancel function must be
// called when the cleanup finishes.
func CleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return CleanupContextWithin(ctx, CleanupWait)
}

// CleanupContextWithin returns a context for a cleanup operation with a
// specific limit.
//
// The returned context keeps the parent's values (via context.WithoutCancel)
// and has a deadline of limit from now, except when the parent is already
// cancelled (ctx.Err() != nil), in which case the deadline is min(limit,
// InterruptWait). This bounds the wait after an interrupt while still
// allowing longer waits for ordinary failures. The cancel function must be
// called when the cleanup finishes.
func CleanupContextWithin(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	d := limit
	if ctx.Err() != nil {
		if InterruptWait < d {
			d = InterruptWait
		}
	}
	return context.WithTimeout(context.WithoutCancel(ctx), d)
}

// Alive pings the Docker daemon with its own timeout and returns the ping
// error, or nil when the daemon answered.
//
// This is used to check whether a daemon is reachable without blocking the
// caller indefinitely. The within parameter bounds the ping.
func Alive(ctx context.Context, cli *client.Client, within time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	_, err := cli.Ping(ctx, client.PingOptions{})
	return err
}

// Labels stamped on everything Antifailure creates.
const (
	// LabelManaged is present on every resource and on nothing else. Its
	// value is the schema version of the label set, so a future change can be
	// recognised rather than guessed at.
	LabelManaged = "dev.antifailure.managed"
	// LabelKind says what the resource is: golden, branch, service, sidecar,
	// network, or volume.
	LabelKind = "dev.antifailure.kind"
	// LabelEnv is the environment id the resource belongs to. Teardown of one
	// environment must never touch another's.
	LabelEnv = "dev.antifailure.env"
	// LabelGolden is the golden version a branch came from.
	LabelGolden = "dev.antifailure.golden"
	// LabelRules is the masking rules digest a golden was produced under, and
	// LabelAttestation is the signed statement that it verified.
	//
	// On the image, because the image is the only thing that survives. A
	// golden's metadata used to live in the struct a refresh returned and
	// nowhere else: `ListGoldens` rebuilt every version from its tag, so the
	// rules digest came back empty and the attestation came back missing. Two
	// separate checks read those fields, and both were silently inert.
	LabelRules       = "dev.antifailure.rules"
	LabelAttestation = "dev.antifailure.attestation"
	// LabelProvenance is which project a golden was made for, and out of what.
	//
	// Separate from LabelRules because the two answer different questions and
	// the daemon is shared. The rules digest says how a golden was masked; two
	// unrelated projects with no masking.yaml were masked identically and
	// share it, which is how `af up` in one project branched another project's
	// production data. This says whose it is.
	LabelProvenance = "dev.antifailure.provenance"
	// LabelPreload is the libraries a golden's Postgres was started with,
	// beyond the statistics module every container here preloads, comma
	// separated in the order they were given.
	//
	// On the image for the same reason LabelRules is, and it is load bearing
	// rather than descriptive. A library like timescaledb or citus is loaded
	// at server start, not created in a database, and a server that carries
	// the extension's catalog entries and not its library refuses to start:
	// "the extension must be loaded via shared_preload_libraries". A branch is
	// a container started from the golden image by whatever manifest is in the
	// tree at the time, so a manifest that has since stopped asking for the
	// library would start a branch that cannot come up at all, from a golden
	// that was perfectly good. Reading it back off the image is what makes the
	// branch carry what the golden was built with.
	LabelPreload = "dev.antifailure.preload"
	// LabelService is the manifest service name a container runs.
	LabelService = "dev.antifailure.service"
	// LabelHostPort survives a stop, when Docker no longer lists the binding.
	LabelHostPort = "dev.antifailure.host-port"
	// LabelServiceKind is web, worker, or cron.
	//
	// Recorded rather than inferred. Status used to decide a service was web
	// because a published port had been found for it, which meant a worker
	// came back with no kind at all and a web service came back with no kind
	// until its forwarder existed. af up reads the kind back to choose the
	// service whose URL it prints, so the inference was one race away from an
	// environment that is running and reports no address.
	LabelServiceKind = "dev.antifailure.service-kind"
	// LabelBranchImage is the database build a caller asked this branch's
	// server to come out of, and the empty string for the golden's own.
	//
	// Recorded so that finding an existing branch can ask whether it is the
	// branch that was asked for, which is not the same question as whether one
	// exists. A comparison that varies the database build keeps the
	// environment identifier deliberately, so without this label a branch
	// already running on one build is adopted for a run that asked for
	// another: the rebase never happens, and the report names a build that
	// nothing measured. An absent label reads as the empty string, which is
	// what every branch created before this existed actually ran, so nothing
	// already up is disturbed by the comparison being added.
	LabelBranchImage = "dev.antifailure.branch-image"
	// LabelCreated is RFC 3339, used to age out orphans whose creating
	// process died before it could clean up.
	LabelCreated = "dev.antifailure.created"
	// LabelExpires is when the environment's lifetime ends, in Unix seconds.
	//
	// Unix seconds and not RFC 3339, unlike LabelCreated, because a Kubernetes
	// label value may not contain a colon and every RFC 3339 timestamp does.
	// The reaper reads this label on both runtimes, so the encoding has to be
	// one that both accept, and a decimal integer is the only timestamp format
	// that is.
	//
	// Absent means no stated lifetime, which the reaper treats as "leave it
	// alone" rather than "expired". A resource created by an older release
	// carries no expiry, and destroying those on sight would make an upgrade
	// delete everything a machine was holding.
	LabelExpires = "dev.antifailure.expires"

	// LabelProject is the project scope a candidate was started for: the
	// ProjectScope of the manifest root. A sweep removes only candidates
	// carrying its own project, so one project's refresh never removes another
	// project's candidate that is still being built.
	LabelProject = "dev.antifailure.project"
	// LabelOwnerHost is the host name of the process that started a candidate.
	// Liveness is judged on this host only; a candidate from another host is
	// treated as alive.
	LabelOwnerHost = "dev.antifailure.owner-host"
	// LabelOwnerPID is the process id of the process that started a candidate.
	// Together with LabelOwnerHost it says whether the refresh that made the
	// candidate is still running.
	LabelOwnerPID = "dev.antifailure.owner-pid"
)

// ManagedValue is what LabelManaged is stamped with.
//
// Nothing reads it. Ownership is decided by the label being present, not by
// its value, so that a future release which stamps something else here still
// finds and cleans up what this one created. A leak detector that matched on
// the value would go blind the day the value changed, which is the one day it
// most needs to work.
const ManagedValue = "true"

// Kinds of resource, as they appear in LabelKind.
const (
	KindGolden    = "golden"
	KindCandidate = "candidate"
	KindBranch    = "branch"
	KindService   = "service"
	KindSidecar   = "sidecar"
	KindEmulator  = "emulator"
	KindNetwork   = "network"
	KindVolume    = "volume"
	// KindStorage is the container that holds the branch's data directory
	// mounted and does nothing else. It runs no server and answers no request,
	// and the database's data directory stops existing the moment it stops, so
	// it is a safety control in the same sense the sidecar is.
	KindStorage = "storage"
	// KindNetem is the short-lived helper a network_delay fault runs inside
	// the target's network namespace to set and read back a traffic shaping
	// queue. It is labelled like everything else this engine creates, so the
	// environment's own teardown finds it if a run dies between its create and
	// its remove, and it is never a target: a fault resolves targets by the
	// database and service kinds only.
	KindNetem = "netem"
)

// Managed returns the label set every resource carries.
func Managed(kind, envID string, now time.Time) map[string]string {
	l := map[string]string{
		LabelManaged: ManagedValue,
		LabelKind:    kind,
		LabelCreated: now.UTC().Format(time.RFC3339),
	}
	if envID != "" {
		l[LabelEnv] = envID
	}
	return l
}

// ManagedUntil returns the label set for a resource with a stated lifetime.
//
// One function rather than a caller that adds the label itself, because the
// reaper's whole predicate is this label: a create site that stamps the rest
// of the set and forgets this one produces a resource nothing will ever
// collect, and that is the leak the reaper exists to close.
//
// A zero expiry returns the ordinary set. That is the honest answer for a
// resource belonging to the machine rather than to an environment, such as
// the sidecar image, which no environment's lifetime governs.
func ManagedUntil(kind, envID string, now, expires time.Time) map[string]string {
	l := Managed(kind, envID, now)
	if !expires.IsZero() {
		l[LabelExpires] = strconv.FormatInt(expires.UTC().Unix(), 10)
	}
	return l
}

// IsOurs reports whether a label set belongs to Antifailure.
//
// Every destructive operation goes through this. A resource that does not
// carry the managed label is somebody else's, and the only correct thing to do
// with it is nothing.
func IsOurs(labels map[string]string) bool {
	return labels[LabelManaged] != ""
}

// Filter builds a label filter for a listing call.
func Filter(pairs ...string) client.Filters {
	// Presence, not equality. Docker treats a bare key as an existence test,
	// which is what makes this find a resource an older release labelled
	// differently.
	f := make(client.Filters).Add("label", LabelManaged)
	for i := 0; i+1 < len(pairs); i += 2 {
		f.Add("label", pairs[i]+"="+pairs[i+1])
	}
	return f
}

// EnvFilter matches everything belonging to one environment.
func EnvFilter(envID string) client.Filters { return Filter(LabelEnv, envID) }

// Client opens a connection to the daemon.
//
// The error is coded rather than wrapped raw, because "cannot connect to the
// Docker daemon" with no next step is the single most common first failure a
// new user hits, and the next step depends on which endpoint was tried.
func Client() (*client.Client, error) {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", Host())
	}
	return cli, nil
}

// Host is the daemon endpoint in use, for error messages.
func Host() string {
	if h := os.Getenv("DOCKER_HOST"); h != "" {
		return h
	}
	return "unix:///var/run/docker.sock"
}

// ProjectScope returns the scope a project's resources are labelled with.
//
// The scope is derived from the absolute, cleaned path of the project root with
// symlinks resolved, so two checkouts of one repository get two scopes and the
// same checkout always gets the same one. The first sixteen hex digits of its
// SHA-256 keep the label short and free of characters a label value may not
// contain. An empty root returns the empty string, which means unscoped.
func ProjectScope(root string) string {
	if root == "" {
		return ""
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	abs = filepath.Clean(abs)
	// Resolve symlinks so that a symlink to a directory has the same scope
	// as the directory itself.
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	sum := sha256.Sum256([]byte(abs))
	return hex.EncodeToString(sum[:])[:16]
}

// Discard drains and closes a stream.
//
// Docker's attach and pull endpoints require the body to be read to completion
// before the operation is considered finished. Closing without reading leaves
// the daemon holding the operation open, which shows up much later as a
// mysterious hang in an unrelated call.
func Discard(r io.ReadCloser) {
	if r == nil {
		return
	}
	_, _ = io.Copy(io.Discard, r)
	_ = r.Close()
}

// AwaitExit blocks until a container exits and returns its exit code.
//
// It exists so that no caller has to know the sharp edge in ContainerWait, and
// so that none of them can abandon a wait.
//
// ContainerWait hands back two channels and a goroutine that sends exactly one
// value on one of them. The result channel is UNBUFFERED, and the goroutine
// closes the response body in a defer that runs only after that send. A caller
// that also selects on ctx.Done() can therefore walk away at the moment the
// result is being handed over -- select picks at random between two ready
// cases -- and park the goroutine on the send for good. The body is never
// closed, so the connection never goes back into the transport's idle pool,
// and Client.Close cannot reclaim it, because CloseIdleConnections only
// touches connections that are idle. readLoop and writeLoop then outlive the
// process, which is what a leak detector reports, in a stack with no frame
// from this repository.
//
// Both call sites in this repository were written that way. The fix is not to
// drain the abandoned channels afterwards but to never abandon them: the wait
// request is made with this same context, so cancelling it fails the request
// the goroutine is reading, and the goroutine reports that on the error
// channel. Receiving from both channels and nothing else therefore returns
// promptly when the deadline passes AND leaves nothing parked, which is why
// there is no ctx.Done() case here and must not be one.
func AwaitExit(ctx context.Context, cli *client.Client, id string) (int64, error) {
	wait := cli.ContainerWait(ctx, id, client.ContainerWaitOptions{
		Condition: container.WaitConditionNotRunning,
	})
	select {
	case err := <-wait.Error:
		return 0, err
	case status := <-wait.Result:
		return status.StatusCode, nil
	}
}

// LoopbackBinding records the same port that Docker will bind. Only this
// machine should be able to reach a copy of production data.
func LoopbackBinding(labels map[string]string, port network.Port, hostPort int) network.PortMap {
	labels[LabelHostPort] = strconv.Itoa(hostPort)
	return network.PortMap{port: []network.PortBinding{{
		HostIP: netip.MustParseAddr("127.0.0.1"), HostPort: labels[LabelHostPort],
	}}}
}

type listContainers func(context.Context, client.ContainerListOptions) (client.ContainerListResult, error)

// PortAllocator remembers this process's choices until Docker can bind them.
// Another process can still win the race, so callers retry a lost bind.
type PortAllocator struct {
	mu    sync.Mutex
	from  int
	taken map[int]bool
	list  listContainers
}

// DefaultPortFrom is where allocation starts when nothing moves it.
//
// It is below the ephemeral range on macOS and Windows, which both hand out
// 49152 upwards, so an allocation there cannot collide with an outbound
// connection somebody else made. It is INSIDE Linux's, which is 32768 to 60999
// by default and has no gap above it wide enough to sit in, so on Linux, which
// is what CI runs, a collision with an outbound connection is possible and the
// retry below is what covers it. Moving the default under 32768 would put it
// among the ports real services listen on, which trades a rare retry for a
// regular one.
const DefaultPortFrom = 43000

// PortRangeStartVar names the environment variable that moves the range.
//
// A machine is what runs out of ports, not a repository, so this is a variable
// rather than a manifest field: two people sharing one checkout need different
// ranges, and a CI runner hosting four environments at once needs a different
// range from either of them. A manifest field would commit every user of the
// repository to one answer and would be wrong for all but one of them.
const PortRangeStartVar = "AF_PORT_RANGE_START"

// PortRangeFrom is where allocation starts, honouring PortRangeStartVar.
//
// A nil getenv reads the process environment. An unset variable is the default
// and is not an error; a variable set to something that cannot be a port is,
// because silently ignoring it would leave a user who set it staring at the
// range they were trying to move away from.
func PortRangeFrom(getenv func(string) string) (int, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	raw := strings.TrimSpace(getenv(PortRangeStartVar))
	if raw == "" {
		return DefaultPortFrom, nil
	}
	n, err := strconv.Atoi(raw)
	// The ceiling leaves room for the whole span the allocator searches plus
	// the offset the local runtime adds, so a value that parses cannot hand
	// out a number that is not a port.
	if err != nil || n < 1024 || n > maxPort-6000 {
		return 0, aferrors.Coded(aferrors.AFRUN046, "value", raw,
			"limit", fmt.Sprintf("1024 and %d", maxPort-6000))
	}
	return n, nil
}

// PortRetries bounds how many times a lost race is retried.
//
// Three, because each attempt takes a different port and the chance of losing
// three races in a row is negligible unless something is wrong in a way more
// attempts would not fix.
const PortRetries = 3

// IsPortTaken reports whether the daemon refused because the host port was
// already bound.
//
// Matched on the message because the daemon does not give this a distinct
// error type. The match is deliberately narrow: a broader one would swallow a
// real networking failure and retry it three times before reporting it. The
// daemon says one thing when another container holds the port and another when
// a process on the host does, and both are the same situation.
func IsPortTaken(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "port is already allocated") ||
		strings.Contains(msg, "address already in use")
}

// ContainerStarter is what starting a container again needs of Docker.
type ContainerStarter interface {
	ContainerInspect(context.Context, string, client.ContainerInspectOptions) (client.ContainerInspectResult, error)
	ContainerStart(context.Context, string, client.ContainerStartOptions) (client.ContainerStartResult, error)
	NetworkConnect(context.Context, string, client.NetworkConnectOptions) (client.NetworkConnectResult, error)
}

// Networks are the ones a container was on before a start of it failed.
type Networks map[string]*network.EndpointSettings

// StartAgain gives a passing connection time to close. Clients already
// know this container's address, so we cannot pick another port.
//
// Docker 29.0 to 29.9 takes a container off its network when a start fails on a taken
// port. Every later start then succeeds, and the container has no port for the rest of
// its life (https://github.com/moby/moby/issues/51758). So it is put back each time.
//
// had starts out empty. A caller that tries again after a failure passes the same one, so
// that what this try could not put back is put back by the next. A container that was
// taken off a network on purpose before the first try stays off it.
func StartAgain(ctx context.Context, cli ContainerStarter, id string, had Networks) error {
	c, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	maps.Copy(had, networksOf(c.Container))
	return startAgain(ctx, cli, id, had)
}

// StartShared is StartAgain for a server that many runs share and that nothing takes off
// its network on purpose. One that is on none was left so by an earlier failed start, and
// is put back too, also while it runs. Nothing in it is lost.
func StartShared(ctx context.Context, cli ContainerStarter, c container.InspectResponse) error {
	had := networksOf(c)
	if LostItsNetwork(c) {
		// The network it was made for. Not NetworkName, which on Windows answers for a
		// Windows Docker.
		name := string(c.HostConfig.NetworkMode)
		if name == network.NetworkDefault {
			name = network.NetworkBridge
		}
		had = Networks{name: nil}
		// Before the start: a stopped container needs no port to join.
		if err := BackOnNetworks(ctx, cli, c.ID, had); err != nil && !IsPortTaken(err) {
			return err
		}
	}
	return startAgain(ctx, cli, c.ID, had)
}

// LostItsNetwork reports a container that is on no network and was made to be on one.
func LostItsNetwork(c container.InspectResponse) bool {
	if c.HostConfig == nil || c.NetworkSettings == nil || len(c.NetworkSettings.Networks) > 0 {
		return false
	}
	mode := c.HostConfig.NetworkMode
	return mode != "" && mode.IsPrivate() && !mode.IsNone()
}

func networksOf(c container.InspectResponse) Networks {
	if c.NetworkSettings == nil {
		return nil
	}
	return c.NetworkSettings.Networks
}

func startAgain(ctx context.Context, cli ContainerStarter, id string, had Networks) error {
	until := time.Now().Add(10 * time.Second)
	for {
		_, err := cli.ContainerStart(ctx, id, client.ContainerStartOptions{})
		// After a start that worked as well: the one that failed can be another run's.
		if err == nil || IsPortTaken(err) {
			err = errors.Join(err, BackOnNetworks(ctx, cli, id, had))
		}
		if !IsPortTaken(err) || !time.Now().Before(until) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(min(500*time.Millisecond, time.Until(until))):
		}
	}
}

// BackOnNetworks connects the container to each network of had that it is not on. For one
// that somebody is removing the error is a conflict, and for one that is gone not found.
func BackOnNetworks(ctx context.Context, cli ContainerStarter, id string, had Networks) error {
	if len(had) == 0 {
		return nil
	}
	now, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	var failed error
	for name, was := range had {
		if _, on := networksOf(now.Container)[name]; on {
			continue
		}
		var how *network.EndpointSettings
		if was != nil {
			// What was asked for, without the addresses the last start got.
			how = &network.EndpointSettings{
				IPAMConfig: was.IPAMConfig, Links: was.Links, Aliases: was.Aliases,
				DriverOpts: was.DriverOpts, GwPriority: was.GwPriority,
			}
		}
		_, err := cli.NetworkConnect(ctx, name, client.NetworkConnectOptions{Container: id, EndpointConfig: how})
		if err != nil && strings.Contains(err.Error(), "is marked for removal") {
			// A start answers this with a conflict, and a connect with no kind of error.
			err = cerrdefs.ErrConflict.WithMessage(err.Error())
		}
		// Another run can have been first.
		if err != nil && !strings.Contains(err.Error(), "already exists in network") {
			failed = errors.Join(failed, fmt.Errorf("putting the container back on the network %s: %w", name, err))
		}
	}
	return failed
}

// maxPort is the last number that can be a TCP port.
const maxPort = 65535

// NewPortAllocator returns an allocator starting at from, or at the default.
func NewPortAllocator(from int, list listContainers) *PortAllocator {
	if from <= 0 {
		from = DefaultPortFrom
	}
	return &PortAllocator{from: from, taken: map[int]bool{}, list: list}
}

// A container needs its port before its first start, while it runs and during an
// outage. The ports of running ones are in here because one can stop between this
// list and the listen probe. The value says that the container does not run.
// A failed list leaves the usual listen probe and bind retries in place.
func (a *PortAllocator) ourPorts(ctx context.Context) map[int]bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	list, err := a.list(ctx, client.ContainerListOptions{All: true, Filters: Filter()})
	if err != nil {
		return nil
	}
	held := make(map[int]bool)
	for _, c := range list.Items {
		if !IsOurs(c.Labels) {
			continue
		}
		if p, err := strconv.Atoi(c.Labels[LabelHostPort]); err == nil && p > 0 && p <= maxPort {
			held[p] = held[p] || c.State != "running"
		}
	}
	return held
}

// Free returns a free loopback port or an error naming the range it searched.
func (a *PortAllocator) Free(ctx context.Context) (int, error) {
	return a.Prefer(ctx, 0)
}

// Prefer tries a caller's reservation first unless a stopped container needs it. A
// running one may be the caller's own, which it is about to replace.
func (a *PortAllocator) Prefer(ctx context.Context, preferred int) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	held := a.ourPorts(ctx)
	if preferred > 0 && preferred <= maxPort && !held[preferred] && !a.taken[preferred] {
		a.taken[preferred] = true
		return preferred, nil
	}
	const span = 2000
	// Clamped to the port space. Without this, an allocator started near the
	// top spends its whole search on numbers that cannot be a port, and
	// reports exhaustion of a range that was never searchable.
	end := a.from + span
	if end > maxPort+1 {
		end = maxPort + 1
	}
	if a.from > maxPort {
		return 0, aferrors.Coded(aferrors.AFRUN009,
			"range", fmt.Sprintf("%d-%d", a.from, a.from+span))
	}
	for p := a.from; p < end; p++ {
		if _, ours := held[p]; ours || a.taken[p] {
			continue
		}
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err != nil {
			continue
		}
		_ = ln.Close()
		a.taken[p] = true
		return p, nil
	}
	return 0, aferrors.Coded(aferrors.AFRUN009,
		"range", fmt.Sprintf("%d-%d", a.from, end-1))
}

// Release returns a port to the pool, for a container that failed to start.
func (a *PortAllocator) Release(p int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.taken, p)
}

// ErrNotOurs is returned when a caller names a resource Antifailure did not
// create. It is a distinct error because the right response is to refuse
// loudly rather than to fall back to doing nothing.
var ErrNotOurs = errors.New("dockerutil: the resource is not managed by Antifailure")

// RemoveContainer removes a container if it is ours, and reports nothing to do
// if it is already gone.
//
// Teardown runs after crashes, so "already gone" is the normal case, not an
// exceptional one. Treating it as an error would make a clean teardown look
// like a failure every second time.
func RemoveContainer(ctx context.Context, cli *client.Client, id string) error {
	insp, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			return nil
		}
		return err
	}
	if insp.Container.Config == nil || !IsOurs(insp.Container.Config.Labels) {
		return fmt.Errorf("%w: container %s", ErrNotOurs, ShortID(id))
	}
	_, err = cli.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	if err != nil && cerrdefs.IsNotFound(err) {
		return nil
	}
	return err
}

// RemoveNetwork removes a network Antifailure created, and refuses one it did
// not.
//
// It exists because RemoveContainer had no counterpart and callers therefore
// reached for cli.NetworkRemove directly, which removes whatever the name
// resolves to. The engine's journal replay was one of those callers: it
// addresses a resource by the name recorded before creation, which is the right
// handle for compensating a crash and is not, on its own, evidence of
// ownership. A name is a request; a label is a fact.
//
// A network that is not there is not an error. That is the ordinary state a
// compensating delete finds, and the caller's intent is satisfied.
func RemoveNetwork(ctx context.Context, cli *client.Client, id string) error {
	insp, err := cli.NetworkInspect(ctx, id, client.NetworkInspectOptions{})
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			return nil
		}
		return err
	}
	if !IsOurs(insp.Network.Labels) {
		return fmt.Errorf("%w: network %s", ErrNotOurs, id)
	}
	if _, err := cli.NetworkRemove(ctx, id, client.NetworkRemoveOptions{}); err != nil && !cerrdefs.IsNotFound(err) {
		return err
	}
	return nil
}

// RemoveVolume removes a volume Antifailure created, and refuses one it did not.
//
// The same reasoning as RemoveNetwork, and it matters more here: a container can
// be recreated and a network can be recreated, and the data in somebody else's
// volume cannot.
//
// force, because a volume whose container is already gone is exactly the state a
// compensating delete finds. It forces past the container check, never past the
// ownership one.
func RemoveVolume(ctx context.Context, cli *client.Client, id string) error {
	insp, err := cli.VolumeInspect(ctx, id, client.VolumeInspectOptions{})
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			return nil
		}
		return err
	}
	if !IsOurs(insp.Volume.Labels) {
		return fmt.Errorf("%w: volume %s", ErrNotOurs, id)
	}
	if _, err := cli.VolumeRemove(ctx, id, client.VolumeRemoveOptions{Force: true}); err != nil && !cerrdefs.IsNotFound(err) {
		return err
	}
	return nil
}

// ShortID trims a Docker id to the twelve characters the CLI shows, which is
// what somebody comparing our output to docker ps will be looking at.
func ShortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// FirstName returns the readable name from Docker's slash prefixed list.
func FirstName(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return strings.TrimPrefix(names[0], "/")
}

// ImageInspector is the one method ImagePresent needs.
//
// An interface rather than *client.Client so the two error paths can be tested
// without a daemon. The whole point of the helper is which ERROR it received,
// and a real daemon cannot be asked to produce a chosen error on demand.
type ImageInspector interface {
	ImageInspect(ctx context.Context, ref string, opts ...client.ImageInspectOption) (client.ImageInspectResult, error)
}

// ImagePresent reports whether the daemon holds an image, and REFUSES TO GUESS
// when it cannot tell.
//
// The two valued read this replaces is the reason it exists. Written inline,
// the check is `if _, err := cli.ImageInspect(ctx, ref); err == nil`, and every
// error takes the same branch as a genuine absence. Not found and "the daemon
// was too busy to answer" become the same answer, and the caller that was
// asking "is this image here" is told no by a daemon that never looked.
//
// That is not a theoretical shape. A test in engine/internal/runtime/local
// asserts that a sidecar image is ABSENT before proving the air gap refuses to
// build it. Its precondition inspected the tag, read a non-not-found error as
// absence, and continued; the image was present, so the code under test took
// its own early return and the assertion failed nine lines later saying an
// error was expected. The precondition existed precisely to stop the test
// running in that state and it waved it through, because it could not tell the
// two errors apart. A check that cannot say "I could not look" reports the
// reassuring answer instead.
//
// So absence is only ever a not found. Anything else is returned, and the
// caller decides.
func ImagePresent(ctx context.Context, cli ImageInspector, ref string) (bool, error) {
	if _, err := cli.ImageInspect(ctx, ref); err != nil {
		if cerrdefs.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("asking the daemon whether %s is present: %w", ref, err)
	}
	return true, nil
}

// ownedBy refuses a resource that does not belong to one environment. Every
// environment on a machine carries the managed label, so that label alone does
// not say whose a resource is.
func ownedBy(labels map[string]string, envID, what string) error {
	if envID == "" || !IsOurs(labels) || labels[LabelEnv] != envID {
		return fmt.Errorf("%w: %s does not belong to %s", ErrNotOurs, what, envID)
	}
	return nil
}

// RemoveContainerOf is RemoveContainer for one environment's own container.
func RemoveContainerOf(ctx context.Context, cli *client.Client, id, envID string, owner *Owner) error {
	insp, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var labels map[string]string
	if insp.Container.Config != nil {
		labels = insp.Container.Config.Labels
	}
	if err := ownedBy(labels, envID, "container "+ShortID(id)); err != nil {
		return err
	}
	if err := owner.Check(ctx, labels, "container "+ShortID(id)); err != nil {
		return err
	}
	return RemoveContainer(ctx, cli, insp.Container.ID)
}

// RemoveNetworkOf is RemoveNetwork for one environment's own network.
func RemoveNetworkOf(ctx context.Context, cli *client.Client, id, envID string, owner *Owner) error {
	insp, err := cli.NetworkInspect(ctx, id, client.NetworkInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := ownedBy(insp.Network.Labels, envID, "network "+id); err != nil {
		return err
	}
	if err := owner.Check(ctx, insp.Network.Labels, "network "+id); err != nil {
		return err
	}
	return RemoveNetwork(ctx, cli, insp.Network.ID)
}

// RemoveVolumeOf is RemoveVolume for one environment's own volume.
func RemoveVolumeOf(ctx context.Context, cli *client.Client, id, envID string, owner *Owner) error {
	insp, err := cli.VolumeInspect(ctx, id, client.VolumeInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := ownedBy(insp.Volume.Labels, envID, "volume "+id); err != nil {
		return err
	}
	if err := owner.Check(ctx, insp.Volume.Labels, "volume "+id); err != nil {
		return err
	}
	return RemoveVolume(ctx, cli, id)
}
