package fault_test

import (
	"context"
	"io"
	"net"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/fault"
)

// Two checks on one machine. The first has stopped its database to see what the
// app does, and the second starts one of its own on the same port. It used to get
// the port, and the first database could not start again.
func TestAStoppedDatabaseKeepsItsPort_LiveDocker(t *testing.T) {
	cli := requireDocker(t)
	ensureImage(t, cli, sleeperImage)
	envID := envName("holdL")
	ports, port := dockerutil.NewPortAllocator(0, cli.ContainerList), 0
	inside := network.MustParsePort("5432/tcp")
	create := func(env string) string {
		labels := ours(env, dockerutil.KindBranch, "")
		host := &container.HostConfig{
			RestartPolicy: container.RestartPolicy{Name: "no"},
			PortBindings:  dockerutil.LoopbackBinding(labels, inside, port),
		}
		c, err := cli.ContainerCreate(t.Context(), client.ContainerCreateOptions{
			Config: &container.Config{Image: sleeperImage, Cmd: []string{"/bin/sh", "-c", "trap 'exit 0' TERM; sleep 600 & wait"}, Labels: labels,
				ExposedPorts: network.PortSet{inside: struct{}{}}},
			HostConfig: host,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = dockerutil.RemoveContainer(context.Background(), cli, c.ID) })
		return c.ID
	}
	start := func(id string) error {
		_, err := cli.ContainerStart(t.Context(), id, client.ContainerStartOptions{})
		return err
	}

	var first string
	var err error
	// Another test on this machine can win the race for the port.
	for range 10 {
		port, err = ports.Free(t.Context())
		require.NoError(t, err)
		first = create(envID)
		if err = start(first); !dockerutil.IsPortTaken(err) {
			break
		}
		require.NoError(t, dockerutil.RemoveContainer(t.Context(), cli, first))
	}
	require.NoError(t, err)
	// Like every client of a database that is stopped: its connection is closed by
	// the other side, and the kernel remembers it.
	c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
	require.NoError(t, err)
	require.NoError(t, c.SetReadDeadline(time.Now().Add(10*time.Second)))
	_, err = c.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
	require.NoError(t, c.Close())
	inj, err := fault.New(cli, envID)
	require.NoError(t, err)
	in, err := inj.Inject(t.Context(), fault.Fault{
		Name: "stop-the-database", Kind: fault.KindContainerStop, Target: fault.Target{Role: fault.RoleDatabase},
	})
	require.NoError(t, err)

	second := create(envName("holdM"))
	err = start(second)
	require.True(t, dockerutil.IsPortTaken(err), "the second one is refused and takes another port: %v", err)

	before := time.Now()
	require.NoError(t, in.Undo(t.Context()))
	require.Less(t, time.Since(before), 10*time.Second)
	state, err := cli.ContainerInspect(t.Context(), first, client.ContainerInspectOptions{})
	require.NoError(t, err)
	require.True(t, state.Container.State.Running)
	require.Equal(t, []network.PortBinding{{HostIP: netip.MustParseAddr("127.0.0.1"), HostPort: strconv.Itoa(port)}},
		state.Container.NetworkSettings.Ports[inside], "at the address its clients know")
}
