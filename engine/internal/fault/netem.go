package fault

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// netemHelperImage is the image the network_delay helper runs.
//
// Why a third party image, and why it is pinned by digest. The egress sidecar
// is built FROM scratch so that it has no shell and no tools at all, and that
// is the property its whole design protects: adding iproute2 to it would give
// up the no-shell guarantee for the one control that decides what the
// environment may reach. A bespoke helper image would have to be built on every
// machine that runs a rehearsal, which is a build step nobody reviews. So the
// helper is a published image that already carries tc, pinned to the digest of
// its multi architecture index, so that the bytes it runs cannot change under
// the tag. The Docker daemon on the host pulls it, not the environment, so the
// environment's default deny egress policy does not apply to the pull. It needs
// registry access once per machine, or the image pre-pulled with the command the
// refusal prints.
const netemHelperImage = "nicolaka/netshoot:v0.13@sha256:a20c2531bf35436ed3766cd6cfe89d352b050ccc4d7005ce6400adf97503da1b"

const (
	// minNetworkDelay and maxNetworkDelay bound a network_delay. A delay under a
	// millisecond is below what netem's clock resolves, and one over thirty
	// seconds is a rehearsal of a dead network, which network_partition already
	// is, more honestly.
	minNetworkDelay = time.Millisecond
	maxNetworkDelay = 30 * time.Second

	// netemHelperTimeout bounds one helper run from create to remove. The work
	// is a few tc calls; a run that takes this long has hung, and a hung helper
	// holds the target's namespace for the whole of it.
	netemHelperTimeout = 2 * time.Minute

	// netemTolerance is how far a delay tc reports may sit from the one asked
	// for. tc stores netem times in microseconds and prints them rounded, so an
	// exact comparison would fail on a correct queue.
	netemTolerance = time.Millisecond
)

// readBackNetemScript lists every non-loopback interface of the namespace the
// helper shares with the target, and the queue tc reports on it. It is the
// only evidence the delay landed that this package accepts: the apply run's
// exit code says tc did not refuse, and this says what the kernel now holds.
const readBackNetemScript = `for d in $(ls /sys/class/net); do [ "$d" = lo ] && continue; echo "IFACE $d"; tc qdisc show dev "$d" || exit 1; done`

// clearNetemScript deletes the root queue on every non-loopback interface that
// has a netem queue, and leaves every other queue alone, then runs the read
// back. Deleting only what is netem is what makes it safe to run when nothing
// was applied, which is the second undo, and when something else put a queue on
// the interface, which is not this package's to remove.
const clearNetemScript = `for d in $(ls /sys/class/net); do [ "$d" = lo ] && continue; case "$(tc qdisc show dev "$d")" in *netem*) tc qdisc del dev "$d" root || exit 1 ;; esac; done; ` + readBackNetemScript

// applyNetemScript sets a netem root queue on every non-loopback interface. The
// two numbers are formatted from integers this package validated, and no text a
// caller supplied ever reaches the shell.
func applyNetemScript(delayMs, jitterMs int64) string {
	return fmt.Sprintf(`for d in $(ls /sys/class/net); do [ "$d" = lo ] && continue; tc qdisc replace dev "$d" root netem delay %dms %dms || exit 1; done`,
		delayMs, jitterMs)
}

// netemLink is one interface of the target's namespace and the netem queue tc
// reported on it, or an empty Qdisc when it reported none.
type netemLink struct {
	Name  string
	Qdisc string
}

// networkDelay adds latency to every packet the target sends.
//
// The order is the claim. The helper applies the queue, a second helper reads
// it back, and only a read back that shows the requested delay on every
// non-loopback interface counts as injected. Any step that fails, including the
// read back disagreeing with what was asked for, runs the undo before it returns,
// so a refused fault leaves the namespace as it found it and no Injection is
// returned for it to be undone by someone else.
//
// What the delay does, stated once here and in the docs: it is applied to the
// target's egress, so it delays the packets the target sends. For a database
// that is its answers. A client that waits on a reply sees the whole delay, and
// the database's own view of what it received is unchanged.
func (i *Injector) networkDelay(ctx context.Context, c Container, f Fault) (string, func(context.Context) error, error) {
	if !i.running(ctx, c.ID) {
		return "", nil, codedExec(f, c, "the container is not running, so it has no network namespace to delay")
	}
	if err := i.ensureNetemImage(ctx, f, c); err != nil {
		return "", nil, err
	}
	undo := func(ctx context.Context) error { return i.clearNetem(ctx, c) }

	// refuse clears whatever the apply may have left behind, then returns the
	// coded refusal. Clearing first is the whole point: the refusal says the
	// fault did not land, and that has to be true of the namespace too.
	refuse := func(why string) (string, func(context.Context) error, error) {
		if err := undo(context.WithoutCancel(ctx)); err != nil {
			why += "; and the attempt to clear it failed as well: " + err.Error()
		}
		return "", nil, codedExec(f, c, "the delay could NOT be applied, so nothing was delayed and the fault did not land: "+why+
			". A kernel without the sch_netem module refuses this with an error like the ones above, which is a refusal and not a pass; "+
			"some Docker Desktop virtual machines can be built without it")
	}

	applied, err := i.netemHelper(ctx, c, applyNetemScript(f.Delay.Milliseconds(), f.Jitter.Milliseconds()))
	if err != nil {
		return refuse("the helper could not run: " + err.Error())
	}
	if applied.ExitCode != 0 {
		return refuse(fmt.Sprintf("tc exited %d: %s", applied.ExitCode, strings.TrimSpace(applied.Output)))
	}

	readBack, err := i.netemHelper(ctx, c, readBackNetemScript)
	if err != nil {
		return refuse("the read back could not run: " + err.Error())
	}
	if readBack.ExitCode != 0 {
		return refuse(fmt.Sprintf("the read back exited %d: %s", readBack.ExitCode, strings.TrimSpace(readBack.Output)))
	}
	links, err := verifyNetemApplied(readBack.Output, f.Delay, f.Jitter)
	if err != nil {
		return refuse(err.Error())
	}

	shown := make([]string, 0, len(links))
	names := make([]string, 0, len(links))
	for _, l := range links {
		names = append(names, l.Name)
		shown = append(shown, l.Name+": "+l.Qdisc)
	}
	evidence := fmt.Sprintf("added %s of delay with %s of jitter to every packet %s sends on %s, through a helper that joined its network namespace with NET_ADMIN; read back by a second helper: %s",
		f.Delay, f.Jitter, name(c), strings.Join(names, ", "), strings.Join(shown, "; "))
	return evidence, undo, nil
}

// clearNetem removes the delay and reads back that none is left.
//
// A container that is not running has no network namespace to hold a queue.
// Its queue went with its namespace, so there is nothing to remove and nothing
// that can be left behind, and an undo that tried to reach it would turn a
// target that died during the hold into a second failure. That is the rule
// every undo in this package follows.
//
// Idempotent: the second call finds no netem queue, deletes nothing, and reads
// back that none is there.
func (i *Injector) clearNetem(ctx context.Context, c Container) error {
	if !i.running(ctx, c.ID) {
		return nil
	}
	res, err := i.netemHelper(ctx, c, clearNetemScript)
	if err != nil {
		return fmt.Errorf("fault: removing the network delay from %s: %w", name(c), err)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("fault: removing the network delay from %s: tc exited %d: %s",
			name(c), res.ExitCode, strings.TrimSpace(res.Output))
	}
	if err := verifyNetemGone(res.Output); err != nil {
		return fmt.Errorf("fault: the network delay on %s was not confirmed gone after its undo: %w", name(c), err)
	}
	return nil
}

// ensureNetemImage makes sure the helper image is on this machine.
//
// Inspected first and pulled only when the daemon says it is absent. The inspect
// is the cheap path and the one every run takes after the first, and a pull on
// every run would be a registry round trip inside a fault's window.
func (i *Injector) ensureNetemImage(ctx context.Context, f Fault, c Container) error {
	present, err := dockerutil.ImagePresent(ctx, i.cli, netemHelperImage)
	if err != nil {
		return codedExec(f, c, err.Error())
	}
	if present {
		return nil
	}
	// An air gapped installation refuses the pull before it is made, the way
	// every other image pull in the engine does, and the refusal reads as the
	// fault not being applied, never as a pass.
	if err := airgap.CheckImage(airgap.SiteImagePull, netemHelperImage); err != nil {
		return codedExec(f, c, pullRefusal(err.Error()))
	}
	rc, err := i.cli.ImagePull(ctx, netemHelperImage, client.ImagePullOptions{})
	if err != nil {
		return codedExec(f, c, pullRefusal(err.Error()))
	}
	// Drained before the pull counts as finished, for the reason every other
	// pull in this repository drains it.
	dockerutil.Discard(rc)
	present, err = dockerutil.ImagePresent(ctx, i.cli, netemHelperImage)
	if err != nil {
		return codedExec(f, c, err.Error())
	}
	if !present {
		return codedExec(f, c, pullRefusal("the pull finished and the image is still absent"))
	}
	return nil
}

// pullRefusal is what a machine without the helper image is told.
//
// It names the command rather than only the failure, because the failure is
// almost always a machine with no route to the registry, and the fix is a
// one time pull from a machine that has one.
func pullRefusal(reason string) string {
	return fmt.Sprintf("the helper image %s is not on this machine and could not be pulled (%s). "+
		"Pull it once from a machine with registry access, with: docker pull %s",
		netemHelperImage, reason, netemHelperImage)
}

// netemHelper runs one script in a short lived container that shares the
// target's network namespace, and returns what it printed and how it exited.
//
// Its capabilities are exactly NET_ADMIN, which is what tc needs and nothing
// else is granted; it is never privileged; its root filesystem is read only; and
// its restart policy is off. It is labelled as this environment's, so the
// environment's own teardown finds it if a run dies between its create and its
// remove. It is removed before this returns, and a failure to remove it is
// reported rather than swallowed, because a helper left holding a namespace is a
// thing somebody has to be able to see.
func (i *Injector) netemHelper(ctx context.Context, c Container, script string) (res execResult, err error) {
	ctx, cancel := context.WithTimeout(ctx, netemHelperTimeout)
	defer cancel()

	created, err := i.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: fmt.Sprintf("af-netem-%s-%d", dockerutil.ShortID(c.ID), time.Now().UnixNano()),
		Config: &container.Config{
			Image:  netemHelperImage,
			Cmd:    []string{"/bin/sh", "-c", script},
			Labels: dockerutil.Managed(dockerutil.KindNetem, i.envID, time.Now()),
		},
		HostConfig: &container.HostConfig{
			NetworkMode:    container.NetworkMode("container:" + c.ID),
			CapAdd:         []string{"NET_ADMIN"},
			Privileged:     false,
			ReadonlyRootfs: true,
			RestartPolicy:  container.RestartPolicy{Name: "no"},
		},
	})
	if err != nil {
		return execResult{}, fmt.Errorf("fault: creating the network helper for %s: %w", name(c), err)
	}
	defer func() {
		if _, rmErr := i.cli.ContainerRemove(context.WithoutCancel(ctx), created.ID,
			client.ContainerRemoveOptions{Force: true}); rmErr != nil && err == nil {
			err = fmt.Errorf("fault: removing the network helper %s from %s: %w",
				dockerutil.ShortID(created.ID), name(c), rmErr)
		}
	}()

	if _, err := i.cli.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		return execResult{}, fmt.Errorf("fault: starting the network helper for %s: %w", name(c), err)
	}
	// The wait is made with this same context, so cancelling it fails the
	// request the wait is reading and the goroutine behind it reports that on
	// the error channel. Receiving from both channels and nothing else is what
	// leaves nothing parked (see dockerutil.AwaitExit).
	wait := i.cli.ContainerWait(ctx, created.ID, client.ContainerWaitOptions{
		Condition: container.WaitConditionNotRunning,
	})
	var code int
	select {
	case werr := <-wait.Error:
		return execResult{}, fmt.Errorf("fault: waiting for the network helper for %s: %w", name(c), werr)
	case status := <-wait.Result:
		code = int(status.StatusCode)
	}

	body, err := i.cli.ContainerLogs(ctx, created.ID, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return execResult{ExitCode: code}, fmt.Errorf("fault: reading the network helper's output for %s: %w", name(c), err)
	}
	defer func() { _ = body.Close() }()
	var out strings.Builder
	// The container has no TTY, so the daemon frames stdout and stderr into one
	// stream, and tc's error text is on stderr. Read the frames, or the error
	// that explains a refusal arrives with eight bytes of header in front of
	// every line of it.
	if _, err := stdcopy.StdCopy(&out, &out, io.LimitReader(body, execOutputLimit)); err != nil {
		return execResult{Output: out.String(), ExitCode: code},
			fmt.Errorf("fault: reading the network helper's output for %s: %w", name(c), err)
	}
	return execResult{Output: out.String(), ExitCode: code}, nil
}

// parseNetemListing reads the output of readBackNetemScript: one IFACE line per
// interface, then the lines tc printed for it.
func parseNetemListing(output string) []netemLink {
	var links []netemLink
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if n, ok := strings.CutPrefix(line, "IFACE "); ok {
			links = append(links, netemLink{Name: strings.TrimSpace(n)})
			continue
		}
		if len(links) > 0 && strings.Contains(line, "netem") {
			links[len(links)-1].Qdisc = line
		}
	}
	return links
}

// netemTimes reads the delay and the jitter out of a line tc printed for a
// netem queue, such as "qdisc netem 8001: root refcnt 2 limit 1000 delay 10ms
// 2ms seed 1804808805202109234". tc separates the two times with a varying
// amount of space and prints them in whichever unit fits, so they are found by
// their place after the word delay and parsed as durations, not matched as text.
func netemTimes(line string) (delay, jitter time.Duration, hasJitter, ok bool) {
	fields := strings.Fields(line)
	at := -1
	for idx, f := range fields {
		if f == "delay" {
			at = idx
			break
		}
	}
	if at < 0 || at+1 >= len(fields) {
		return 0, 0, false, false
	}
	d, err := time.ParseDuration(fields[at+1])
	if err != nil {
		return 0, 0, false, false
	}
	if at+2 < len(fields) {
		if j, err := time.ParseDuration(fields[at+2]); err == nil {
			return d, j, true, true
		}
	}
	return d, 0, false, true
}

// sameDuration reports whether two netem times are the same to within what tc
// can print.
func sameDuration(a, b time.Duration) bool {
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff <= netemTolerance
}

// verifyNetemApplied refuses unless the read back shows the requested delay,
// and the requested jitter when there is one, on every non-loopback interface.
//
// Every interface, not any: a namespace with two interfaces where one of them
// kept its old delay is a fault that landed on half the traffic, and reporting
// that as injected is the defect this check exists to refuse. And an empty
// listing is a refusal too, because a read back that names no interface has
// read nothing, and "nothing to delay" is not the same claim as "delayed".
func verifyNetemApplied(output string, delay, jitter time.Duration) ([]netemLink, error) {
	links := parseNetemListing(output)
	if len(links) == 0 {
		return nil, fmt.Errorf("the read back named no interface other than loopback in the target's namespace, so there was nothing to delay")
	}
	for _, l := range links {
		if l.Qdisc == "" {
			return nil, fmt.Errorf("%s shows no netem queue after the apply", l.Name)
		}
		got, gotJitter, hasJitter, ok := netemTimes(l.Qdisc)
		if !ok {
			return nil, fmt.Errorf("%s shows a netem queue with no delay in it: %q", l.Name, l.Qdisc)
		}
		if !sameDuration(got, delay) {
			return nil, fmt.Errorf("%s shows a delay of %s and not the %s asked for: %q", l.Name, got, delay, l.Qdisc)
		}
		if jitter > 0 && (!hasJitter || !sameDuration(gotJitter, jitter)) {
			return nil, fmt.Errorf("%s shows no jitter of %s after its delay: %q", l.Name, jitter, l.Qdisc)
		}
	}
	return links, nil
}

// verifyNetemGone refuses unless the read back after the undo shows no netem
// queue on any non-loopback interface, and names at least one interface to
// have looked at.
func verifyNetemGone(output string) error {
	links := parseNetemListing(output)
	if len(links) == 0 {
		return fmt.Errorf("the read back named no interface other than loopback, so nothing was looked at")
	}
	for _, l := range links {
		if l.Qdisc != "" {
			return fmt.Errorf("netem is still on %s: %q", l.Name, l.Qdisc)
		}
	}
	return nil
}
