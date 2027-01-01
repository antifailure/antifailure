package fault

import (
	"context"
	"errors"
	"maps"
	"testing"
	"testing/synctest"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

// outage is Docker 29.0 to 29.9 with one container: a start that fails on a taken port
// also takes the container off its network.
type outage struct {
	Docker
	running  bool
	refusals int
	connect  error // What a connect answers.
	gone     error // What a look answers, once it is removed.
	nets     map[string]*network.EndpointSettings
}

func (d *outage) ContainerInspect(context.Context, string, client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	if d.gone != nil {
		return client.ContainerInspectResult{}, d.gone
	}
	return client.ContainerInspectResult{Container: container.InspectResponse{
		State:           &container.State{Running: d.running},
		NetworkSettings: &container.NetworkSettings{Networks: maps.Clone(d.nets)},
	}}, nil
}

func (d *outage) ContainerStop(context.Context, string, client.ContainerStopOptions) (client.ContainerStopResult, error) {
	d.running = false
	return client.ContainerStopResult{}, nil
}

func (d *outage) ContainerStart(context.Context, string, client.ContainerStartOptions) (client.ContainerStartResult, error) {
	if d.refusals > 0 {
		d.refusals--
		clear(d.nets)
		return client.ContainerStartResult{}, errors.New("bind: address already in use")
	}
	d.running = true
	return client.ContainerStartResult{}, nil
}

func (d *outage) NetworkDisconnect(_ context.Context, id string, _ client.NetworkDisconnectOptions) (client.NetworkDisconnectResult, error) {
	delete(d.nets, id)
	return client.NetworkDisconnectResult{}, nil
}

func (d *outage) NetworkConnect(_ context.Context, id string, how client.NetworkConnectOptions) (client.NetworkConnectResult, error) {
	if d.connect != nil {
		return client.NetworkConnectResult{}, d.connect
	}
	if _, on := d.nets[id]; on {
		return client.NetworkConnectResult{}, errors.New("endpoint with name db already exists in network " + id)
	}
	d.nets[id] = how.EndpointConfig
	return client.NetworkConnectResult{}, nil
}

// A database that is stopped and cut off at once stays cut off until the cut itself is
// undone, in whichever order the two are undone, and is on its network at the end.
func TestStoppedAndCutOffAtOnce(t *testing.T) {
	const net = "af-net"
	for name, tc := range map[string]struct{ cutFirst, undoCutFirst, startFailsOnce bool }{
		"stopped, cut, started, joined":              {},
		"stopped, cut, joined, started":              {undoCutFirst: true},
		"cut, stopped, started, joined":              {cutFirst: true},
		"cut, stopped, joined, started":              {cutFirst: true, undoCutFirst: true},
		"the start fails, then joined, then started": {startFailsOnce: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := &outage{running: true, nets: map[string]*network.EndpointSettings{
					net: {NetworkID: net, Aliases: []string{"db"}}}}
				i, c := &Injector{cli: d}, Container{ID: "db"}
				inject := func(how func(context.Context, Container, Fault) (string, func(context.Context) error, error)) func(context.Context) error {
					_, undo, err := how(t.Context(), c, Fault{})
					require.NoError(t, err)
					return undo
				}
				var start, join func(context.Context) error
				if tc.cutFirst {
					join = inject(i.networkPartition)
					start = inject(i.containerStop)
				} else {
					start = inject(i.containerStop)
					join = inject(i.networkPartition)
				}
				require.Empty(t, d.nets)
				d.refusals = 1 // The port is taken for a moment when it starts.
				if tc.startFailsOnce {
					d.refusals = 1000
					require.ErrorContains(t, start(t.Context()), "address already in use")
					d.refusals = 1
				}
				if tc.undoCutFirst || tc.startFailsOnce {
					require.NoError(t, join(t.Context()))
					require.NoError(t, start(t.Context()))
				} else {
					require.NoError(t, start(t.Context()))
					require.Empty(t, d.nets, "starting it must not undo the cut")
					require.NoError(t, join(t.Context()))
				}
				require.True(t, d.running)
				require.NotNil(t, d.nets[net])
				require.Equal(t, []string{"db"}, d.nets[net].Aliases)
			})
		})
	}
}

// The start worked and joining the network again did not. The container runs then, and
// the second undo must not take that for the whole of it.
func TestASecondUndoPutsARunningContainerBackOnItsNetwork(t *testing.T) {
	d := &outage{running: true, nets: map[string]*network.EndpointSettings{"af-net": {Aliases: []string{"db"}}}}
	i := &Injector{cli: d}
	_, undo, err := i.containerStop(t.Context(), Container{ID: "db"}, Fault{})
	require.NoError(t, err)
	synctest.Test(t, func(t *testing.T) {
		d.refusals, d.connect = 1, errors.New("the daemon did not answer")
		require.ErrorContains(t, undo(t.Context()), "back on the network af-net")
		require.True(t, d.running)
		require.Empty(t, d.nets, "the control: it runs and is off its network")
		d.connect = nil
		require.NoError(t, undo(t.Context()))
		require.Contains(t, d.nets, "af-net")
		_, kept := i.networks.Load("db")
		require.False(t, kept, "nothing is remembered once it worked")
	})
}

// A database that somebody removes during the outage is not back, and every undo says so.
func TestARemovedContainerStaysAnError(t *testing.T) {
	const removing = "Container db is marked for removal and cannot be connected or disconnected to the network"
	synctest.Test(t, func(t *testing.T) {
		d := &outage{running: true, nets: map[string]*network.EndpointSettings{"af-net": {}}}
		_, undo, err := (&Injector{cli: d}).containerStop(t.Context(), Container{ID: "db"}, Fault{})
		require.NoError(t, err)
		d.refusals, d.connect = 1, errors.New(removing)
		require.ErrorContains(t, undo(t.Context()), removing)
		d.running, d.gone = false, cerrdefs.ErrNotFound.WithMessage("No such container: db")
		for range 2 {
			require.ErrorIs(t, undo(t.Context()), d.gone)
		}
	})
}
