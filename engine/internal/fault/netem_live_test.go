package fault_test

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/fault"
)

// TestNetworkDelay_LiveDockerDelaysTheTargetsAnswersAndUndoRestoresThem is the
// one proof that the network_delay mechanism works on a real daemon, and not
// only against a simulated kernel.
//
// Two containers this environment owns share a throwaway network. The probe
// pings the target by its alias, which is a round trip, and the target's
// reply is what is delayed: netem shapes what a container SENDS, so the time a
// ping takes is the target's egress delay plus a few hundred microseconds of
// the network itself. Three samples are taken before the fault, three while
// the fault is held, and three after the undo.
//
// The falsification is inside the test. Before the fault the round trip must be
// under 50 ms, so a network that is already slow cannot pass the "during"
// check. During the fault it must be at least 250 ms, the delay less 50 ms of
// slack, so a fault that never landed cannot pass it either. The qdisc is read
// back from a separate helper while the fault is held, and it must name the
// delay, because the round trip alone could be a slow machine.
//
// What it cannot show is the local runtime's mechanism for a daemon whose
// kernel has no sch_netem. That is a refusal the fault package makes on the
// apply run, and the unit tests drive it. This test needs the kernel to have
// the module, and it fails if it does not: a daemon that cannot apply the
// delay is a failure of this proof, not a skip.
func TestNetworkDelay_LiveDockerDelaysTheTargetsAnswersAndUndoRestoresThem(t *testing.T) {
	cli := requireDocker(t)
	envID := envName("netemL")

	netName := fmt.Sprintf("af-netem-net-%d", time.Now().UnixNano())
	created, err := cli.NetworkCreate(t.Context(), netName, client.NetworkCreateOptions{
		Labels: dockerutil.Managed("network", envID, time.Now()),
	})
	require.NoError(t, err, "creating the throwaway network")
	t.Cleanup(func() { _ = dockerutil.RemoveNetwork(context.Background(), cli, created.ID) })

	target := sleeper(t, cli, ours(envID, dockerutil.KindBranch, ""))
	probe := sleeper(t, cli, ours(envID, dockerutil.KindService, "probe"))
	for _, c := range []struct{ id, alias string }{{target, "netem-target"}, {probe, "netem-probe"}} {
		_, err := cli.NetworkConnect(t.Context(), created.ID, client.NetworkConnectOptions{
			Container: c.id, EndpointConfig: &network.EndpointSettings{Aliases: []string{c.alias}},
		})
		require.NoError(t, err, "connecting %s to the throwaway network", c.alias)
	}

	inj, err := fault.New(cli, envID)
	require.NoError(t, err)
	probeShell, err := inj.Shell(t.Context(), fault.Target{Role: fault.RoleService, Service: "probe"})
	require.NoError(t, err)

	before := pingSamples(t, probeShell, 3)
	for i, rtt := range before {
		require.Lessf(t, rtt, 50*time.Millisecond,
			"sample %d before the fault took %s; the network is too slow for the 'during' check to mean anything", i, rtt)
	}

	const delay = 300 * time.Millisecond
	in, err := inj.Inject(t.Context(), fault.Fault{
		Name: "slow-the-database", Kind: fault.KindNetworkDelay,
		Target: fault.Target{Role: fault.RoleDatabase}, Delay: delay,
	})
	require.NoError(t, err, "the delay was refused on a daemon that should be able to apply it")
	require.Contains(t, in.Evidence, "300ms of delay")

	// The read back is a helper of its own, separate from the one that applied
	// the queue, so what it reports is what the kernel holds now.
	out, code := tcInNamespace(t, cli, envID, target, "for d in $(ls /sys/class/net); do [ \"$d\" = lo ] && continue; echo \"IFACE $d\"; tc qdisc show dev \"$d\" || exit 1; done")
	require.Zero(t, code, "the read back exited %d: %s", code, out)
	require.Contains(t, out, "netem", "no netem queue is in the target's namespace while the fault is held")
	require.Contains(t, out, "delay 300ms", "the queue in the namespace does not carry the 300ms delay: %s", out)

	during := pingSamples(t, probeShell, 3)
	for i, rtt := range during {
		require.GreaterOrEqualf(t, rtt, 250*time.Millisecond,
			"sample %d while the fault was held took %s; the delay did not reach the target's replies", i, rtt)
	}

	require.NoError(t, in.Undo(t.Context()), "the undo failed")

	out, code = tcInNamespace(t, cli, envID, target, "for d in $(ls /sys/class/net); do [ \"$d\" = lo ] && continue; echo \"IFACE $d\"; tc qdisc show dev \"$d\" || exit 1; done")
	require.Zero(t, code, "the read back after the undo exited %d: %s", code, out)
	require.NotContains(t, out, "netem", "a netem queue survived the undo: %s", out)

	after := pingSamples(t, probeShell, 3)
	for i, rtt := range after {
		require.Lessf(t, rtt, 50*time.Millisecond,
			"sample %d after the undo took %s; the delay outlived the fault", i, rtt)
	}

	t.Logf("round trip ms before=%v during=%v after=%v", millis(before), millis(during), millis(after))

	// Nothing the test or the fault created is left: no helper, labelled as this
	// environment's, is on the daemon.
	listing, err := cli.ContainerList(t.Context(), client.ContainerListOptions{
		All: true, Filters: dockerutil.EnvFilter(envID),
	})
	require.NoError(t, err)
	var helpers []string
	for _, c := range listing.Items {
		if c.Labels[dockerutil.LabelKind] == dockerutil.KindNetem {
			helpers = append(helpers, c.ID)
		}
	}
	require.Empty(t, helpers, "network helper containers were left behind: %v", helpers)
}

// pingSamples runs one ICMP echo from the probe per sample and returns each
// round trip. The probe and the target share a network, and the target is
// reached by its alias, so the name is resolved by the daemon and not assumed.
func pingSamples(t *testing.T, probe *fault.Shell, n int) []time.Duration {
	t.Helper()
	pattern := regexp.MustCompile(`time=([0-9.]+) ms`)
	out := make([]time.Duration, 0, n)
	for i := 0; i < n; i++ {
		res, err := probe.Run(t.Context(), []string{"/bin/sh", "-c", "ping -c 1 -W 3 netem-target"})
		require.NoError(t, err, "the probe could not run ping")
		require.Zero(t, res.ExitCode, "ping from the probe failed: %s", res.Stdout)
		m := pattern.FindStringSubmatch(res.Stdout)
		require.NotNilf(t, m, "ping printed no round trip time: %s", res.Stdout)
		ms, err := strconv.ParseFloat(m[1], 64)
		require.NoError(t, err)
		out = append(out, time.Duration(ms*float64(time.Millisecond)))
	}
	return out
}

// tcInNamespace runs a script in a helper that shares the target's network
// namespace, the way the fault does, and returns what it printed and how it
// exited. It is a separate implementation on purpose: the proof must not read
// the namespace through the code it is proving.
func tcInNamespace(t *testing.T, cli *client.Client, envID, targetID, script string) (string, int) {
	t.Helper()
	ctx := t.Context()
	helper, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: fmt.Sprintf("af-netem-read-%d", time.Now().UnixNano()),
		Config: &container.Config{
			Image:  pinnedNetemImage,
			Cmd:    []string{"/bin/sh", "-c", script},
			Labels: dockerutil.Managed(dockerutil.KindNetem, envID, time.Now()),
		},
		HostConfig: &container.HostConfig{
			NetworkMode:    container.NetworkMode("container:" + targetID),
			CapAdd:         []string{"NET_ADMIN"},
			ReadonlyRootfs: true,
		},
	})
	require.NoError(t, err, "creating the read back helper")
	// Removed as soon as its output is read, not at the end of the test: the
	// leftover check below runs before the end of the test, and a helper kept
	// until then would be reported as one this proof left behind.
	defer func() { _ = dockerutil.RemoveContainer(context.Background(), cli, helper.ID) }()

	_, err = cli.ContainerStart(ctx, helper.ID, client.ContainerStartOptions{})
	require.NoError(t, err, "starting the read back helper")
	code, err := dockerutil.AwaitExit(ctx, cli, helper.ID)
	require.NoError(t, err, "waiting for the read back helper")

	body, err := cli.ContainerLogs(ctx, helper.ID, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
	require.NoError(t, err, "reading the read back helper's output")
	defer func() { _ = body.Close() }()
	var out bytes.Buffer
	_, err = stdcopy.StdCopy(&out, &out, body)
	require.NoError(t, err)
	return strings.TrimSpace(out.String()), int(code)
}

// millis renders round trips for the log line a reader of the test sees.
func millis(ds []time.Duration) []float64 {
	out := make([]float64, 0, len(ds))
	for _, d := range ds {
		out = append(out, float64(d.Microseconds())/1000)
	}
	return out
}
