package fault_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/fault"
)

// pinnedNetemImage is the helper image as the production code names it. The
// test repeats the literal rather than reading the unexported constant, so a
// change to the image is a change a test has to be made to accept.
const pinnedNetemImage = "nicolaka/netshoot:v0.13@sha256:a20c2531bf35436ed3766cd6cfe89d352b050ccc4d7005ce6400adf97503da1b"

const netemEnv = "env-netem"

// netemDaemon is a Docker daemon with one target container the environment
// owns and a simulated kernel for its network namespace.
//
// It does not run the shell scripts the helpers are given. It recognises which
// script it was handed, by the commands in it, and answers the way tc would:
// a replace sets the queue, a show prints it, a delete removes it. The flags
// make it misbehave in exactly the ways the injector has to refuse, so every
// refusal below is driven by a daemon that produced it, not by a test that
// described it.
type netemDaemon struct {
	fault.Docker

	targetLabels map[string]string
	running      bool

	// ifaces is the namespace's interfaces, loopback included.
	ifaces []string
	// netem is the delay tc holds on the non-loopback interfaces, in the words
	// tc prints, or empty for none.
	netem string

	// ignoresJitter is a replace that keeps the delay and drops the jitter it
	// was asked for, which is a fault that landed with half its shape.
	ignoresJitter bool

	// applyRefused is a kernel without sch_netem: replace is refused.
	applyRefused bool
	// applyIgnored is a replace that exits zero and applies nothing.
	applyIgnored bool
	// showWrong is a listing that reports a different delay from the one held.
	showWrong bool

	imagePresent bool
	pullErr      error
	pullSays     string

	creates  []client.ContainerCreateOptions
	starts   int
	removes  int
	pulls    int
	inspects int
	helpers  map[string]*netemHelper
}

type netemHelper struct {
	script  string
	exit    int
	output  string
	removed bool
}

func newNetemDaemon() *netemDaemon {
	return &netemDaemon{
		targetLabels: map[string]string{
			dockerutil.LabelManaged: dockerutil.ManagedValue,
			dockerutil.LabelEnv:     netemEnv,
			dockerutil.LabelKind:    "branch",
		},
		running:      true,
		ifaces:       []string{"lo", "eth0"},
		imagePresent: true,
		helpers:      map[string]*netemHelper{},
	}
}

func (d *netemDaemon) ContainerInspect(_ context.Context, id string, _ client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	d.inspects++
	if id != "tgt" {
		return client.ContainerInspectResult{}, fmt.Errorf("%w: no container %s", cerrdefs.ErrNotFound, id)
	}
	status := "exited"
	if d.running {
		status = "running"
	}
	return client.ContainerInspectResult{Container: container.InspectResponse{
		ID:     "tgt",
		Name:   "/af-db-tgt",
		Config: &container.Config{Labels: d.targetLabels},
		State:  &container.State{Running: d.running, Status: container.ContainerState(status)},
	}}, nil
}

func (d *netemDaemon) ContainerCreate(_ context.Context, opts client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	d.creates = append(d.creates, opts)
	id := fmt.Sprintf("helper-%d", len(d.creates))
	h := &netemHelper{}
	if opts.Config != nil && len(opts.Config.Cmd) == 3 {
		h.script = opts.Config.Cmd[2]
	}
	d.helpers[id] = h
	return client.ContainerCreateResult{ID: id}, nil
}

func (d *netemDaemon) ContainerStart(_ context.Context, id string, _ client.ContainerStartOptions) (client.ContainerStartResult, error) {
	h, ok := d.helpers[id]
	if !ok {
		return client.ContainerStartResult{}, fmt.Errorf("%w: %s is not a helper", cerrdefs.ErrNotFound, id)
	}
	d.starts++
	d.run(h)
	return client.ContainerStartResult{}, nil
}

// run plays the helper's script against the simulated namespace.
func (d *netemDaemon) run(h *netemHelper) {
	switch {
	case strings.Contains(h.script, "qdisc replace"):
		if d.applyRefused {
			h.exit, h.output = 2, "Error: Specified qdisc kind is unknown.\n"
			return
		}
		if !d.applyIgnored {
			m := regexp.MustCompile(`delay (\d+)ms (\d+)ms`).FindStringSubmatch(h.script)
			if m == nil {
				h.exit, h.output = 2, "the apply carried no delay\n"
				return
			}
			if d.ignoresJitter {
				d.netem = fmt.Sprintf("delay %s seed 1", ms(m[1]))
			} else {
				d.netem = fmt.Sprintf("delay %s  %s seed 1", ms(m[1]), ms(m[2]))
			}
		}
	case strings.Contains(h.script, "qdisc del"):
		// The clear run deletes what is netem and then reads back, which is
		// what the script says it does.
		if strings.Contains(d.netem, "delay") {
			d.netem = ""
		}
	}
	h.output = d.listing()
}

// ms renders a number of milliseconds the way tc prints a time.
func ms(n string) string {
	v, err := strconv.Atoi(n)
	if err != nil {
		panic(err)
	}
	return (time.Duration(v) * time.Millisecond).String()
}

// listing is what the read back's tc qdisc show prints for each interface.
func (d *netemDaemon) listing() string {
	var b strings.Builder
	for _, iface := range d.ifaces {
		if iface == "lo" {
			continue
		}
		fmt.Fprintf(&b, "IFACE %s\n", iface)
		if d.netem == "" {
			b.WriteString("qdisc noqueue 0: root refcnt 2\n")
			continue
		}
		held := d.netem
		if d.showWrong {
			held = "delay 100ms"
		}
		fmt.Fprintf(&b, "qdisc netem 8001: root refcnt 2 limit 1000 %s\n", held)
	}
	return b.String()
}

func (d *netemDaemon) ContainerWait(_ context.Context, id string, _ client.ContainerWaitOptions) client.ContainerWaitResult {
	h := d.helpers[id]
	result := make(chan container.WaitResponse, 1)
	code := int64(0)
	if h != nil {
		code = int64(h.exit)
	}
	result <- container.WaitResponse{StatusCode: code}
	return client.ContainerWaitResult{Result: result, Error: make(chan error)}
}

func (d *netemDaemon) ContainerLogs(_ context.Context, id string, _ client.ContainerLogsOptions) (client.ContainerLogsResult, error) {
	h, ok := d.helpers[id]
	if !ok {
		return nil, fmt.Errorf("%w: no logs for %s", cerrdefs.ErrNotFound, id)
	}
	return io.NopCloser(bytes.NewReader(framed(h.output))), nil
}

// framed wraps text in one stdout frame: an eight byte header, the stream
// type first and the length big endian in the last four, then the bytes. It
// is what the daemon sends for a container with no TTY, and stdcopy reads it
// back.
func framed(s string) []byte {
	header := make([]byte, 8)
	header[0] = 1
	binary.BigEndian.PutUint32(header[4:], uint32(len(s)))
	return append(header, s...)
}

func (d *netemDaemon) ContainerRemove(_ context.Context, id string, _ client.ContainerRemoveOptions) (client.ContainerRemoveResult, error) {
	d.removes++
	if h, ok := d.helpers[id]; ok {
		h.removed = true
	}
	return client.ContainerRemoveResult{}, nil
}

func (d *netemDaemon) ImageInspect(context.Context, string, ...client.ImageInspectOption) (client.ImageInspectResult, error) {
	if !d.imagePresent {
		return client.ImageInspectResult{}, fmt.Errorf("%w: no such image", cerrdefs.ErrNotFound)
	}
	return client.ImageInspectResult{}, nil
}

func (d *netemDaemon) ImagePull(_ context.Context, _ string, _ client.ImagePullOptions) (client.ImagePullResponse, error) {
	d.pulls++
	if d.pullErr != nil {
		return nil, d.pullErr
	}
	d.imagePresent = d.pullSays == ""
	return pulledImage{body: strings.NewReader(d.pullSays)}, nil
}

// pulledImage is the stream a pull returns. Only Read and Close are reached,
// because the injector reads the stream to its end and closes it.
type pulledImage struct {
	client.ImagePullResponse
	body io.Reader
}

func (p pulledImage) Read(b []byte) (int, error) { return p.body.Read(b) }
func (pulledImage) Close() error                 { return nil }

func netemInjector(t *testing.T, d *netemDaemon) *fault.Injector {
	t.Helper()
	inj, err := fault.New(d, netemEnv)
	require.NoError(t, err)
	return inj
}

func delayFault(delay, jitter time.Duration) fault.Fault {
	return fault.Fault{
		Name:   "slow-the-database",
		Kind:   fault.KindNetworkDelay,
		Target: fault.Target{Role: fault.RoleDatabase},
		Delay:  delay,
		Jitter: jitter,
	}
}

func TestNetworkDelay_HelperJoinsTheTargetsNamespaceWithNetAdminAndNothingElse(t *testing.T) {
	d := newNetemDaemon()
	in, err := netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(300*time.Millisecond, 50*time.Millisecond))
	require.NoError(t, err)
	require.Contains(t, in.Evidence, "added 300ms of delay with 50ms of jitter")

	// Two helpers for the apply: the replace, then the read back.
	require.Len(t, d.creates, 2, "the apply and its read back are two helper runs")
	for i, opts := range d.creates {
		require.Equal(t, pinnedNetemImage, opts.Config.Image, "helper %d runs the pinned image", i)
		hc := opts.HostConfig
		require.Equal(t, container.NetworkMode("container:tgt"), hc.NetworkMode,
			"helper %d must join the target's network namespace and nothing else", i)
		require.Equal(t, []string{"NET_ADMIN"}, hc.CapAdd, "helper %d holds exactly NET_ADMIN", i)
		require.False(t, hc.Privileged, "helper %d is privileged", i)
		require.True(t, hc.ReadonlyRootfs, "helper %d has a writable root filesystem", i)
		require.Equal(t, dockerutil.KindNetem, opts.Config.Labels[dockerutil.LabelKind])
		require.Equal(t, netemEnv, opts.Config.Labels[dockerutil.LabelEnv],
			"helper %d carries no environment label, so the teardown would not find it", i)
		require.Equal(t, dockerutil.ManagedValue, opts.Config.Labels[dockerutil.LabelManaged])
	}
	require.Contains(t, d.creates[0].Config.Cmd[2], "netem delay 300ms 50ms",
		"the apply command must carry the delay and jitter in milliseconds, formatted from integers")
	require.Equal(t, 2, d.removes, "each helper is removed once it has been read")
	for id, h := range d.helpers {
		require.True(t, h.removed, "helper %s was left behind", id)
	}
}

func TestNetworkDelay_AppliesThenReadsBackThenClearsOnUndo(t *testing.T) {
	d := newNetemDaemon()
	in, err := netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(300*time.Millisecond, 0))
	require.NoError(t, err)
	require.Contains(t, d.netem, "delay 300ms",
		"the simulated kernel must hold the delay after the apply")

	require.NoError(t, in.Undo(t.Context()))
	require.Empty(t, d.netem, "the undo left a netem queue in the target's namespace")
	require.Len(t, d.creates, 3, "the undo is one more helper run")
	require.Contains(t, d.creates[2].Config.Cmd[2], "qdisc del",
		"the undo must delete the queue it removed")
}

func TestNetworkDelay_RefusesAContainerOfAnotherEnvironmentBeforeAnyHelper(t *testing.T) {
	d := newNetemDaemon()
	d.targetLabels = map[string]string{
		dockerutil.LabelManaged: dockerutil.ManagedValue,
		dockerutil.LabelEnv:     "env-someone-else",
		dockerutil.LabelKind:    "branch",
	}
	_, err := netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(300*time.Millisecond, 0))
	require.ErrorIs(t, err, fault.ErrOtherEnvironment)
	require.Empty(t, d.creates, "a helper was created for a container this environment does not own")
}

func TestNetworkDelay_RefusesAnUnlabelledContainerBeforeAnyHelper(t *testing.T) {
	d := newNetemDaemon()
	d.targetLabels = map[string]string{dockerutil.LabelEnv: netemEnv}
	_, err := netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(300*time.Millisecond, 0))
	require.ErrorIs(t, err, fault.ErrNotOurs)
	require.Empty(t, d.creates, "a helper was created for a container nobody labelled as ours")
}

func TestNetworkDelay_RefusesATargetThatIsNotRunningBeforeAnyHelper(t *testing.T) {
	d := newNetemDaemon()
	d.running = false
	_, err := netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(300*time.Millisecond, 0))
	require.Error(t, err)
	require.Contains(t, err.Error(), "AF-CHS-003")
	require.Contains(t, err.Error(), "not running")
	require.Empty(t, d.creates, "a helper was created for a stopped container, which has no namespace to delay")
}

func TestNetworkDelay_AKernelWithoutNetemRefusesCodedAndLeavesNothingApplied(t *testing.T) {
	d := newNetemDaemon()
	d.applyRefused = true
	in, err := netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(300*time.Millisecond, 0))
	require.Nil(t, in, "a refused fault returned an injection to undo")
	require.Error(t, err)
	require.Contains(t, err.Error(), "AF-CHS-003")
	require.Contains(t, err.Error(), "the delay could NOT be applied")
	require.Contains(t, err.Error(), "Specified qdisc kind is unknown", "the daemon's own words must reach the refusal")
	require.Contains(t, err.Error(), "sch_netem")
	require.Empty(t, d.netem, "a refused apply left a queue behind")

	// The apply, then the clear that the refusal runs before it returns.
	require.Len(t, d.creates, 2)
	require.Contains(t, d.creates[1].Config.Cmd[2], "qdisc del")
}

func TestNetworkDelay_AReadBackThatShowsNoQueueRefusesAndClears(t *testing.T) {
	d := newNetemDaemon()
	d.applyIgnored = true
	in, err := netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(300*time.Millisecond, 0))
	require.Nil(t, in)
	require.Error(t, err)
	require.Contains(t, err.Error(), "AF-CHS-003")
	require.Contains(t, err.Error(), "shows no netem queue after the apply",
		"a fault whose delay never landed was reported as injected")
	require.Len(t, d.creates, 3, "apply, read back, then the clear the refusal runs")
	require.Contains(t, d.creates[2].Config.Cmd[2], "qdisc del")
}

func TestNetworkDelay_AReadBackOfTheWrongDelayRefuses(t *testing.T) {
	// The falsification arm for the read back: a queue that is there and is
	// the wrong queue must be refused by its delay, not accepted by its
	// presence.
	d := newNetemDaemon()
	d.showWrong = true
	in, err := netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(300*time.Millisecond, 0))
	require.Nil(t, in)
	require.Error(t, err)
	require.Contains(t, err.Error(), "shows a delay of 100ms and not the 300ms asked for")
}

func TestNetworkDelay_AReadBackMissingTheRequestedJitterRefuses(t *testing.T) {
	// A kernel that keeps the delay and drops the jitter: the fault would land
	// with half its shape, and the read back must say so rather than pass on
	// the delay alone.
	d := newNetemDaemon()
	d.ignoresJitter = true
	in, err := netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(300*time.Millisecond, 50*time.Millisecond))
	require.Nil(t, in)
	require.Error(t, err)
	require.Contains(t, err.Error(), "shows no jitter of 50ms")
}

func TestNetworkDelay_UndoIsIdempotentAndReadsBackThatNothingIsLeft(t *testing.T) {
	d := newNetemDaemon()
	in, err := netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(200*time.Millisecond, 0))
	require.NoError(t, err)
	require.NoError(t, in.Undo(t.Context()))
	creates := len(d.creates)
	require.Empty(t, d.netem)

	require.NoError(t, in.Undo(t.Context()), "a second undo reported a problem it created")
	require.Len(t, d.creates, creates, "a second undo ran the clear again")
}

func TestNetworkDelay_AClearOnANamespaceWithNothingToRemoveSucceeds(t *testing.T) {
	// The clear is also what a refused apply runs, and a refusal can happen
	// on a namespace where the replace never changed anything. So the clear
	// must read back success when there is no queue to delete. The applyIgnored
	// refusal is that case: the replace exits zero and holds nothing, and the
	// clear that follows must not report a failure of its own.
	d := newNetemDaemon()
	d.applyIgnored = true
	_, err := netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(300*time.Millisecond, 0))
	require.Error(t, err)
	require.Contains(t, err.Error(), "shows no netem queue after the apply",
		"the refusal must be the read back's, not a failure of the clear that ran after it")
	require.NotContains(t, err.Error(), "removing the network delay",
		"the clear on an empty namespace reported a failure")
}

func TestNetworkDelay_ImageIsPulledOnlyWhenTheDaemonSaysItIsAbsent(t *testing.T) {
	d := newNetemDaemon()
	_, err := netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(300*time.Millisecond, 0))
	require.NoError(t, err)
	require.Zero(t, d.pulls, "an image that is present was pulled again")

	d = newNetemDaemon()
	d.imagePresent = false
	_, err = netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(300*time.Millisecond, 0))
	require.NoError(t, err)
	require.Equal(t, 1, d.pulls, "an absent image was not pulled exactly once")
}

func TestNetworkDelay_APullThatFailsNamesTheCommandThatFixesIt(t *testing.T) {
	d := newNetemDaemon()
	d.imagePresent = false
	d.pullErr = errors.New("dial tcp: lookup registry-1.docker.io: no such host")
	in, err := netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(300*time.Millisecond, 0))
	require.Nil(t, in)
	require.Error(t, err)
	require.Contains(t, err.Error(), "AF-CHS-003")
	require.Contains(t, err.Error(), "docker pull "+pinnedNetemImage,
		"the refusal must say the one command that makes the fault possible on this machine")
	require.Empty(t, d.creates, "a helper was created from an image that could not be pulled")
}

func TestNetworkDelay_APullThatFailsOnTheWaySaysWhatTheRegistrySaid(t *testing.T) {
	d := newNetemDaemon()
	d.imagePresent = false
	d.pullSays = `{"errorDetail":{"message":"toomanyrequests: slow down"},"error":"toomanyrequests: slow down"}`
	_, err := netemInjector(t, d).InjectInto(t.Context(), "tgt", delayFault(300*time.Millisecond, 0))
	require.ErrorContains(t, err, "could not be pulled (toomanyrequests: slow down)")
	require.Equal(t, 1, d.pulls)
}

func TestNetworkDelay_ValidateRefusesEveryMisstatedDelay(t *testing.T) {
	db := fault.Target{Role: fault.RoleDatabase}
	cases := map[string]struct {
		in   fault.Fault
		want string
	}{
		"no delay": {
			in:   fault.Fault{Name: "x", Kind: fault.KindNetworkDelay, Target: db},
			want: "AF-CHS-002",
		},
		"a delay under a millisecond": {
			in:   fault.Fault{Name: "x", Kind: fault.KindNetworkDelay, Target: db, Delay: time.Microsecond * 500},
			want: "between 1ms and 30s",
		},
		"a delay of 31 seconds": {
			in:   fault.Fault{Name: "x", Kind: fault.KindNetworkDelay, Target: db, Delay: 31 * time.Second},
			want: "between 1ms and 30s",
		},
		"a negative jitter": {
			in:   fault.Fault{Name: "x", Kind: fault.KindNetworkDelay, Target: db, Delay: time.Second, Jitter: -time.Millisecond},
			want: "may be zero or more",
		},
		"a jitter greater than the delay": {
			in:   fault.Fault{Name: "x", Kind: fault.KindNetworkDelay, Target: db, Delay: 100 * time.Millisecond, Jitter: 101 * time.Millisecond},
			want: "no greater than the delay",
		},
		"a delay on a network partition": {
			in:   fault.Fault{Name: "x", Kind: fault.KindNetworkPartition, Target: db, Delay: time.Second},
			want: "kind that delays nothing",
		},
		"a jitter on a pause": {
			in:   fault.Fault{Name: "x", Kind: fault.KindContainerPause, Target: db, Jitter: time.Second},
			want: "kind that delays nothing",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := fault.Validate(tc.in)
			require.Error(t, err, "the fault was accepted")
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestNetworkDelay_ValidateAcceptsTheEdgesOfItsRange(t *testing.T) {
	db := fault.Target{Role: fault.RoleDatabase}
	for name, f := range map[string]fault.Fault{
		"the minimum delay with no jitter": {Name: "a", Kind: fault.KindNetworkDelay, Target: db, Delay: time.Millisecond},
		"the maximum delay":                {Name: "b", Kind: fault.KindNetworkDelay, Target: db, Delay: 30 * time.Second},
		"a jitter equal to the delay":      {Name: "c", Kind: fault.KindNetworkDelay, Target: db, Delay: time.Second, Jitter: time.Second},
	} {
		require.NoErrorf(t, fault.Validate(f), "%s was refused", name)
	}
}
