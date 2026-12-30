package dockerutil

import (
	"context"
	"errors"
	"maps"
	"net/netip"
	"testing"
	"testing/synctest"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

// forgets is Docker 29.0 to 29.9: a start that fails on a taken port also takes the
// container off the network the port is on.
type forgets struct {
	mode     container.NetworkMode
	nets     map[string]*network.EndpointSettings
	refusals int    // Starts that fail.
	other    bool   // Another run's start fails just before one of ours works.
	connect  error  // What a connect answers.
	gone     string // A network that is not there any more.
	starts   int
	asked    []client.NetworkConnectOptions
}

var errTaken = errors.New("failed to bind host port 127.0.0.1:43002/tcp: address already in use")

func (d *forgets) look() container.InspectResponse {
	return container.InspectResponse{
		ID: "c1", HostConfig: &container.HostConfig{NetworkMode: d.mode},
		NetworkSettings: &container.NetworkSettings{Networks: maps.Clone(d.nets)},
	}
}

func (d *forgets) ContainerInspect(context.Context, string, client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	return client.ContainerInspectResult{Container: d.look()}, nil
}

func (d *forgets) ContainerStart(context.Context, string, client.ContainerStartOptions) (client.ContainerStartResult, error) {
	d.starts++
	if d.starts <= d.refusals || d.other {
		delete(d.nets, string(d.mode))
	}
	if d.starts <= d.refusals {
		return client.ContainerStartResult{}, errTaken
	}
	return client.ContainerStartResult{}, nil
}

func (d *forgets) NetworkConnect(_ context.Context, name string, how client.NetworkConnectOptions) (client.NetworkConnectResult, error) {
	d.asked = append(d.asked, how)
	if name == d.gone {
		return client.NetworkConnectResult{}, errors.New("network " + name + " not found")
	}
	if err := d.connect; err != nil {
		if IsPortTaken(err) {
			d.connect = nil // It is free the next time.
		}
		return client.NetworkConnectResult{}, err
	}
	if d.nets == nil {
		d.nets = map[string]*network.EndpointSettings{}
	}
	d.nets[name] = &network.EndpointSettings{}
	return client.NetworkConnectResult{}, nil
}

func TestStartAgainKeepsTheNetworks(t *testing.T) {
	fixed := &network.EndpointIPAMConfig{IPv4Address: netip.MustParseAddr("172.18.0.9")}
	two := func() map[string]*network.EndpointSettings {
		return map[string]*network.EndpointSettings{
			"af-net": {Aliases: []string{"db"}, GwPriority: 3, IPAMConfig: fixed, NetworkID: "n1", IPAddress: netip.MustParseAddr("172.18.0.2")},
			"other":  {Aliases: []string{"two"}},
		}
	}
	asked := client.NetworkConnectOptions{
		Container: "c1", EndpointConfig: &network.EndpointSettings{
			Aliases: []string{"db"}, GwPriority: 3, IPAMConfig: fixed}}
	synctest.Test(t, func(t *testing.T) {
		for name, d := range map[string]*forgets{
			"its own start failed":    {refusals: 1},
			"another run's start did": {other: true},
			"the port is taken again": {refusals: 1, connect: errTaken},
			"another run was first":   {},
			"nothing failed":          {},
			"it cannot be put back":   {refusals: 1, connect: errors.New("no such network")},
			"the port stays taken":    {refusals: 1000},
			"it was on none to begin": {refusals: 1},
		} {
			d.mode, d.nets = "af-net", two()
			switch name {
			case "it was on none to begin":
				d.nets = nil
			case "another run was first":
				d.other, d.connect = true, errors.New("endpoint with name db already exists in network af-net")
			}
			err := StartAgain(t.Context(), d, "c1", Networks{})
			switch name {
			case "it cannot be put back":
				require.ErrorContains(t, err, "back on the network af-net: no such network", name)
				continue
			case "it was on none to begin":
				// A check can take it off on purpose, and puts it back itself.
				require.NoError(t, err, name)
				require.Empty(t, d.asked, name)
				continue
			case "the port stays taken":
				require.ErrorIs(t, err, errTaken, name)
			default:
				require.NoError(t, err, name)
			}
			if name == "nothing failed" {
				require.Empty(t, d.asked, name)
				continue
			}
			require.NotEmpty(t, d.asked, name)
			require.Equal(t, asked, d.asked[0], name)
			if name != "another run was first" {
				require.Contains(t, d.nets, "af-net", name)
			}
			require.Contains(t, d.nets, "other", name)
		}
	})
}

// What one try could not put back, the next one does, also when the container runs by then.
func TestATryThatFailedIsMadeGoodByTheNext(t *testing.T) {
	again := func(t *testing.T, try func(context.Context, ContainerStarter, string, Networks) error) *forgets {
		d := &forgets{mode: "af-net", refusals: 1, connect: errors.New("the daemon did not answer"),
			nets: Networks{"af-net": {Aliases: []string{"db"}}}}
		had := Networks{}
		require.ErrorContains(t, StartAgain(t.Context(), d, "c1", had), "did not answer")
		require.NotContains(t, d.nets, "af-net", "the control: it is off its network")
		d.connect = nil
		require.NoError(t, try(t.Context(), d, "c1", had))
		return d
	}
	synctest.Test(t, func(t *testing.T) {
		require.Contains(t, again(t, StartAgain).nets, "af-net")
		require.Contains(t, again(t, BackOnNetworks).nets, "af-net")
	})
}

// A network that is gone does not keep the container off the others.
func TestEveryNetworkIsTried(t *testing.T) {
	had := Networks{"one": nil, "two": nil, "three": nil, "gone": nil}
	// The order is another one each time, and the one that is gone must not be the last.
	for range 200 {
		d := &forgets{gone: "gone"}
		require.ErrorContains(t, BackOnNetworks(t.Context(), d, "c1", had), "back on the network gone: network gone not found")
		require.Len(t, d.nets, 3)
	}
}

// Docker gives this answer no kind. Whoever shares the container has to know it from an
// error that waiting does not cure, and for an outage check it stays an error.
func TestAConnectToAContainerThatIsBeingRemovedIsAConflict(t *testing.T) {
	const said = "Container c1 is marked for removal and cannot be connected or disconnected to the network"
	d := &forgets{connect: errors.New(said)}
	err := BackOnNetworks(t.Context(), d, "c1", Networks{"bridge": nil})
	require.EqualError(t, err, "putting the container back on the network bridge: "+said)
	require.True(t, cerrdefs.IsConflict(err))

	d.connect = errors.New("no more addresses")
	err = BackOnNetworks(t.Context(), d, "c1", Networks{"bridge": nil})
	require.ErrorContains(t, err, "no more addresses")
	require.False(t, cerrdefs.IsConflict(err))
}

func TestStartSharedPutsAServerBackOnItsNetwork(t *testing.T) {
	for mode, want := range map[container.NetworkMode]string{
		"bridge": "bridge", "default": "bridge", "af-net": "af-net",
		"none": "", "container:other": "", "": "",
	} {
		d := &forgets{mode: mode}
		require.Equal(t, want != "", LostItsNetwork(d.look()), mode)
		require.NoError(t, StartShared(t.Context(), d, d.look()), mode)
		require.Equal(t, 1, d.starts, mode)
		if want == "" {
			require.Empty(t, d.asked, mode)
			continue
		}
		require.Contains(t, d.nets, want, mode)
		require.False(t, LostItsNetwork(d.look()), mode)
	}
	require.False(t, LostItsNetwork(container.InspectResponse{}), "an answer without the settings says nothing")
}
