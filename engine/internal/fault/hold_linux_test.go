package fault

import (
	"context"
	"net"
	"net/netip"
	"syscall"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

// portDocker is a daemon with one container that has its port while it runs and
// needs it to start.
type portDocker struct {
	Docker
	t      *testing.T
	host   *container.HostConfig
	at     string
	ln     net.Listener
	starts int
	// late is how long after its answer the daemon lets go of the port.
	late time.Duration
}

func (d *portDocker) ContainerInspect(context.Context, string, client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	return client.ContainerInspectResult{Container: container.InspectResponse{
		State: &container.State{Running: d.ln != nil}, HostConfig: d.host}}, nil
}

func (d *portDocker) down() {
	ln := d.ln
	d.ln = nil
	if d.late > 0 {
		time.AfterFunc(d.late, func() { _ = ln.Close() })
		return
	}
	require.NoError(d.t, ln.Close())
}

func (d *portDocker) ContainerStop(context.Context, string, client.ContainerStopOptions) (client.ContainerStopResult, error) {
	d.down()
	return client.ContainerStopResult{}, nil
}

func (d *portDocker) ContainerKill(_ context.Context, _ string, o client.ContainerKillOptions) (client.ContainerKillResult, error) {
	if o.Signal == "KILL" {
		d.down()
	}
	return client.ContainerKillResult{}, nil
}

func (d *portDocker) ContainerStart(context.Context, string, client.ContainerStartOptions) (client.ContainerStartResult, error) {
	d.starts++
	var err error
	d.ln, err = net.Listen("tcp", d.at)
	return client.ContainerStartResult{}, err
}

func running(t *testing.T, policy container.RestartPolicyMode, bind string) *portDocker {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	at := ln.Addr().String()
	_, port, err := net.SplitHostPort(at)
	require.NoError(t, err)
	d := &portDocker{t: t, ln: ln, at: at, host: &container.HostConfig{
		RestartPolicy: container.RestartPolicy{Name: policy},
		PortBindings: network.PortMap{network.MustParsePort("5432/tcp"): []network.PortBinding{
			{HostIP: netip.MustParseAddr(bind), HostPort: port}}},
	}}
	t.Cleanup(func() {
		if d.ln != nil {
			_ = d.ln.Close()
		}
	})
	return d
}

func isFree(at string) bool {
	ln, err := net.Listen("tcp", at)
	return err == nil && ln.Close() == nil
}

func TestAStoppedContainersPortIsHeldUntilItStarts(t *testing.T) {
	stop, kill := (*Injector).containerStop, (*Injector).containerKill
	for _, tc := range []struct {
		name   string
		inject func(*Injector, context.Context, Container, Fault) (string, func(context.Context) error, error)
		policy container.RestartPolicyMode
		bind   string
		held   bool
	}{
		{"stopped", stop, "no", "127.0.0.1", true},
		{"stopped, no policy written", stop, "", "127.0.0.1", true},
		{"killed", kill, "no", "127.0.0.1", true},
		{"Docker starts it again by itself", kill, "unless-stopped", "127.0.0.1", false},
		{"open to other machines", stop, "no", "0.0.0.0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := running(t, tc.policy, tc.bind)
			_, undo, err := tc.inject(&Injector{cli: d}, t.Context(), Container{ID: "db"}, Fault{Signal: "KILL"})
			require.NoError(t, err)
			require.Equal(t, !tc.held, isFree(d.at))
			require.NoError(t, undo(t.Context()))
			require.Equal(t, 1, d.starts, "the port was free at the first try")
		})
	}
}

// A signal need not end a container, and somebody else can have started it. The
// undo has nothing to do then, and lets go all the same.
func TestTheHoldEndsWhenTheContainerAlreadyRuns(t *testing.T) {
	d := running(t, "no", "127.0.0.1")
	_, undo, err := (&Injector{cli: d}).containerKill(t.Context(), Container{ID: "db"}, Fault{Signal: "HUP"})
	require.NoError(t, err)
	require.NoError(t, undo(t.Context()))
	require.Zero(t, d.starts)
	d.down()
	time.Sleep(50 * time.Millisecond)
	require.True(t, isFree(d.at), "nothing is waiting for the port any more")
}

func TestThePortIsHeldWhenDockerAnswersBeforeItIsFree(t *testing.T) {
	for name, inject := range map[string]func(*Injector, context.Context, Container, Fault) (string, func(context.Context) error, error){
		"stop": (*Injector).containerStop, "kill": (*Injector).containerKill,
	} {
		t.Run(name, func(t *testing.T) {
			d := running(t, "no", "127.0.0.1")
			d.late = 200 * time.Millisecond
			_, undo, err := inject(&Injector{cli: d}, t.Context(), Container{ID: "db"}, Fault{Signal: "KILL"})
			require.NoError(t, err)
			c, err := net.Dial("tcp", d.at)
			if err == nil {
				_ = c.Close()
			}
			require.ErrorIs(t, err, syscall.ECONNREFUSED, "Docker has let go")
			require.False(t, isFree(d.at))
			require.NoError(t, undo(t.Context()))
			require.Equal(t, 1, d.starts)
		})
	}
}
