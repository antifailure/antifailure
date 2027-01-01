package datastore

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	dockerclient "github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

// says answers one inspection after the other, and the last one again and again.
type says struct {
	answers []*container.NetworkSettings
	state   container.State
	err     error
	asked   int
}

func (s *says) ContainerInspect(context.Context, string, dockerclient.ContainerInspectOptions) (dockerclient.ContainerInspectResult, error) {
	s.asked++
	now := s.answers[min(s.asked, len(s.answers))-1]
	return dockerclient.ContainerInspectResult{Container: container.InspectResponse{ID: strconv.Itoa(s.asked), NetworkSettings: now, State: &s.state}}, s.err
}

func quiet(string) {}

func published(port string) *container.NetworkSettings {
	return &container.NetworkSettings{Ports: network.PortMap{
		network.MustParsePort("8123/tcp"): []network.PortBinding{{HostPort: port}},
	}}
}

// A server that died and is started again counts as running, and has no port meanwhile.
func TestPublishedPort_WaitsForAServerThatIsStartedAgain(t *testing.T) {
	docker := &says{answers: []*container.NetworkSettings{nil, {}, published(""), published("18123")}}
	docker.state = container.State{Running: true, Restarting: true, ExitCode: 137, OOMKilled: true}
	var said []string
	seen, port, err := PublishedPort(t.Context(), docker, "af-clickhouse", func(line string) { said = append(said, line) })
	require.NoError(t, err)
	require.Equal(t, []string{"waiting for the af-clickhouse container: it ran out of memory and Docker is starting it again"}, said)
	require.Equal(t, 18123, port)
	require.Equal(t, 4, docker.asked)
	require.Equal(t, "4", seen.ID, "the container is the one that has this port")
}

func TestPublishedPort_EndsAndSaysWhy(t *testing.T) {
	// The clock in here jumps ahead, so the whole wait takes no time.
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		_, _, err := PublishedPort(t.Context(), &says{answers: []*container.NetworkSettings{{}}}, "af-mysql", quiet)
		require.EqualError(t, err, "the af-mysql container publishes no port")
		require.Equal(t, portWait, time.Since(start))

		dying := &says{answers: []*container.NetworkSettings{{}}, state: container.State{Restarting: true, ExitCode: 70}}
		_, _, err = PublishedPort(t.Context(), dying, "af-mysql", quiet)
		require.EqualError(t, err, "the af-mysql container publishes no port: it ended with exit code 70 and "+
			"Docker is starting it again. See 'docker logs af-mysql'")
	})

	gone := &says{answers: []*container.NetworkSettings{nil}, err: errors.New("no such container")}
	_, _, err := PublishedPort(t.Context(), gone, "af-mysql", quiet)
	require.ErrorContains(t, err, "no such container")
	require.Equal(t, 1, gone.asked)

	stopped, stop := context.WithCancel(t.Context())
	stop()
	_, _, err = PublishedPort(stopped, &says{answers: []*container.NetworkSettings{{}}}, "af-mysql", quiet)
	require.ErrorIs(t, err, context.Canceled)
}

type removes struct {
	err, lookErr error
	startedAt    string
	asked        []dockerclient.ContainerRemoveOptions
}

func (r *removes) ContainerInspect(context.Context, string, dockerclient.ContainerInspectOptions) (dockerclient.ContainerInspectResult, error) {
	return dockerclient.ContainerInspectResult{Container: container.InspectResponse{
		State: &container.State{StartedAt: r.startedAt}}}, r.lookErr
}

func (r *removes) ContainerRemove(_ context.Context, _ string, how dockerclient.ContainerRemoveOptions) (dockerclient.ContainerRemoveResult, error) {
	r.asked = append(r.asked, how)
	return dockerclient.ContainerRemoveResult{}, r.err
}

func TestRemoveUnstarted(t *testing.T) {
	const never = "0001-01-01T00:00:00Z" // What Docker says for one that never ran.
	broken := errors.New("the daemon is gone")
	for name, c := range map[string]struct {
		docker removes
		err    error
		other  bool
		asks   int
	}{
		"removed":              {docker: removes{startedAt: never}, asks: 1},
		"gone at the look":     {docker: removes{lookErr: cerrdefs.ErrNotFound}},
		"gone at the removal":  {docker: removes{startedAt: never, err: cerrdefs.ErrNotFound}, asks: 1},
		"another run uses it":  {docker: removes{startedAt: never, err: cerrdefs.ErrConflict}, other: true, asks: 1},
		"it ran and stopped":   {docker: removes{startedAt: "2026-12-30T07:44:06.42Z"}, other: true},
		"it cannot be seen":    {docker: removes{lookErr: broken}, err: broken},
		"it cannot be removed": {docker: removes{startedAt: never, err: broken}, err: broken, asks: 1},
	} {
		other, err := RemoveUnstarted(t.Context(), &c.docker, "c1")
		require.ErrorIs(t, err, c.err, name)
		require.Equal(t, c.other, other, name)
		require.Len(t, c.docker.asked, c.asks, name)
		for _, how := range c.docker.asked {
			require.Equal(t, dockerclient.ContainerRemoveOptions{RemoveVolumes: true}, how, name)
		}
	}
}
