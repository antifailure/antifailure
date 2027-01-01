package dockerutil_test

import (
	"context"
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
)

// An app's database that was stopped for a check, and whose port is taken for a moment
// when it starts again, has its port, both its networks, its names and its fixed address
// afterwards.
func TestStartAgain_KeepsThePortTheNamesAndTheAddress(t *testing.T) {
	cli := requireDaemon(t)
	ctx := t.Context()
	labels := map[string]string{dockerutil.LabelManaged: "true"}
	// A fixed address needs a network with a subnet that was chosen. This range is kept
	// for tests by RFC 2544.
	subnet := netip.AddrFrom4([4]byte{198, 18, byte(time.Now().UnixNano() / 1000), 0})
	fixed := subnet.As4()
	fixed[3] = 9
	app, err := cli.NetworkCreate(ctx, "af-startagain-"+strconv.FormatInt(time.Now().UnixNano(), 36), client.NetworkCreateOptions{
		Labels: labels, IPAM: &network.IPAM{Config: []network.IPAMConfig{{Subnet: netip.PrefixFrom(subnet, 24)}}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, dockerutil.RemoveNetwork(context.Background(), cli, app.ID)) })
	first := networkName(t, cli, app.ID)
	second := networkName(t, cli, createNetwork(t, cli, labels))

	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = taken.Close() }()
	port, made := sleeperOn(t, cli, first, taken.Addr().String(), &network.EndpointSettings{
		Aliases: []string{"db"}, IPAMConfig: &network.EndpointIPAMConfig{IPv4Address: netip.AddrFrom4(fixed)}})
	_, err = cli.NetworkConnect(ctx, second, client.NetworkConnectOptions{
		Container: made, EndpointConfig: &network.EndpointSettings{Aliases: []string{"two"}}})
	require.NoError(t, err)

	time.AfterFunc(time.Second, func() { _ = taken.Close() })
	require.NoError(t, dockerutil.StartAgain(ctx, cli, made, dockerutil.Networks{}))

	got, err := cli.ContainerInspect(ctx, made, client.ContainerInspectOptions{})
	require.NoError(t, err)
	require.True(t, got.Container.State.Running)
	require.NotEmpty(t, got.Container.NetworkSettings.Ports[port], "it publishes no port")
	nets := got.Container.NetworkSettings.Networks
	require.Len(t, nets, 2)
	require.Contains(t, nets, first)
	require.Contains(t, nets, second)
	require.Equal(t, []string{"db"}, nets[first].Aliases)
	require.Equal(t, netip.AddrFrom4(fixed), nets[first].IPAddress)
	require.Equal(t, []string{"two"}, nets[second].Aliases)
}

// Two runs find the same shared server running and on no network. Both can use it.
func TestStartShared_TwoRunsRepairTheSameServer(t *testing.T) {
	cli := requireDaemon(t)
	ctx := t.Context()
	labels := map[string]string{dockerutil.LabelManaged: "true"}
	on := networkName(t, cli, createNetwork(t, cli, labels))
	port, made := sleeperOn(t, cli, on, "127.0.0.1:0", &network.EndpointSettings{})
	_, err := cli.ContainerStart(ctx, made, client.ContainerStartOptions{})
	require.NoError(t, err)
	_, err = cli.NetworkDisconnect(ctx, on, client.NetworkDisconnectOptions{Container: made})
	require.NoError(t, err)
	lost, err := cli.ContainerInspect(ctx, made, client.ContainerInspectOptions{})
	require.NoError(t, err)
	require.True(t, dockerutil.LostItsNetwork(lost.Container))
	require.Empty(t, lost.Container.NetworkSettings.Ports[port])

	errs := make(chan error, 2)
	for range 2 {
		go func() { errs <- dockerutil.StartShared(ctx, cli, lost.Container) }()
	}
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	got, err := cli.ContainerInspect(ctx, made, client.ContainerInspectOptions{})
	require.NoError(t, err)
	require.NotEmpty(t, got.Container.NetworkSettings.Ports[port])
}

func networkName(t *testing.T, cli *client.Client, id string) string {
	t.Helper()
	n, err := cli.NetworkInspect(t.Context(), id, client.NetworkInspectOptions{})
	require.NoError(t, err)
	return n.Network.Name
}

// sleeperOn makes a container on the network that publishes one port at host.
func sleeperOn(t *testing.T, cli *client.Client, on, host string, how *network.EndpointSettings) (network.Port, string) {
	t.Helper()
	port := network.MustParsePort("80/tcp")
	made, err := cli.ContainerCreate(t.Context(), client.ContainerCreateOptions{
		Config: &container.Config{Image: testImage, Cmd: []string{"sleep", "60"},
			Labels:       map[string]string{dockerutil.LabelManaged: "true"},
			ExposedPorts: network.PortSet{port: struct{}{}}},
		HostConfig: &container.HostConfig{
			NetworkMode:  container.NetworkMode(on),
			PortBindings: dockerutil.LoopbackBinding(map[string]string{}, port, int(netip.MustParseAddrPort(host).Port())),
		},
		NetworkingConfig: &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{on: how}},
	})
	require.NoError(t, err)
	// The network can go only after the container, which this one removes first.
	t.Cleanup(func() { require.NoError(t, dockerutil.RemoveContainer(context.Background(), cli, made.ID)) })
	return port, made.ID
}
