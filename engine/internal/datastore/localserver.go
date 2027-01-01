package datastore

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	dockerclient "github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// ServerSpec describes the container a datastore runs on this machine.
type ServerSpec struct {
	Engine, Image    string
	Port             int
	PasswordVariable string
	Env, Cmd         []string
	Missing          error
	CreateMessage    string
}

// LocalServerOptions configure a managed database container.
type LocalServerOptions struct {
	// Name is the container. The provider supplies its default name.
	Name string
	// PortFrom is the first host port tried. Zero reads AF_PORT_RANGE_START.
	PortFrom int
	// Getenv reads the environment, and may be nil.
	Getenv func(string) string
	// Ready bounds the wait for the server to answer.
	Ready time.Duration
	// Progress receives a line per step, and may be nil.
	Progress func(string)
	// OnlyIfPresent refuses to create a server, which is what a teardown
	// wants: there is nothing to drop on a server that does not exist.
	OnlyIfPresent bool
}

// RunningServer describes the container and its current host port.
type RunningServer struct {
	ID       string
	Port     int
	Started  bool
	Password secrets.Value
	Public   bool
	Cmd      []string
}

// Ensure reuses a managed container or starts one, then reads its published port.
func (s ServerSpec) Ensure(ctx context.Context, opts LocalServerOptions) (RunningServer, error) {
	if opts.Progress == nil {
		opts.Progress = func(string) {}
	}
	cli, err := dockerutil.Client()
	if err != nil {
		return RunningServer{}, err
	}
	defer func() { _ = cli.Close() }()

	started, err := s.findOrCreate(ctx, cli, opts)
	// Another af makes it at the same moment. Until Docker has copied the image
	// for it, which takes long on a busy disk, the name is taken and nothing has
	// it. Or that af took it away again, to try another port.
	for end := time.Now().Add(opts.Ready); errors.Is(err, errOther) && time.Now().Before(end); {
		select {
		case <-ctx.Done():
			return RunningServer{}, ctx.Err()
		case <-time.After(time.Second):
		}
		started, err = s.findOrCreate(ctx, cli, opts)
	}
	if err != nil {
		return RunningServer{}, err
	}

	fresh, port, err := PublishedPort(ctx, cli, opts.Name, opts.Progress)
	if err != nil {
		return RunningServer{}, fmt.Errorf("datastore.%s: %w", s.Engine, err)
	}

	var settings []string
	server := RunningServer{ID: fresh.ID, Port: port, Started: started}
	if fresh.Config != nil {
		server.Cmd = fresh.Config.Cmd
		settings = fresh.Config.Env
	}
	password, public, err := Password(settings, s.PasswordVariable)
	if err != nil {
		return RunningServer{}, err
	}
	server.Password, server.Public = secrets.New(password), public
	return server, nil
}

// errOther says that another af is making the container, or took it away. An image
// that cannot be found is not that, and waiting would not bring it.
var errOther = errors.New("another af has it")

// findOrCreate makes sure that the container runs, and reports whether it had to
// be started.
func (s ServerSpec) findOrCreate(
	ctx context.Context, cli *dockerclient.Client, opts LocalServerOptions,
) (started bool, err error) {
	insp, err := cli.ContainerInspect(ctx, opts.Name, dockerclient.ContainerInspectOptions{})
	switch {
	case err == nil:
		// A container of that name that this did not make is somebody's own
		// server. Never use it for managed databases.
		if insp.Container.Config == nil || !dockerutil.IsOurs(insp.Container.Config.Labels) {
			return false, fmt.Errorf(
				"datastore.%s: a container called %s exists and Antifailure did not create "+
					"it, so this will not use it; rename it or remove it", s.Engine, opts.Name)
		}
		if insp.Container.State == nil || !insp.Container.State.Running ||
			dockerutil.LostItsNetwork(insp.Container) {
			if err := dockerutil.StartShared(ctx, cli, insp.Container); err != nil {
				if cerrdefs.IsNotFound(err) || cerrdefs.IsConflict(err) {
					err = errors.Join(errOther, err)
				}
				return false, fmt.Errorf(
					"datastore.%s: starting the existing %s container: %w", s.Engine, opts.Name, err)
			}
			return true, nil
		}
	case cerrdefs.IsNotFound(err):
		if opts.OnlyIfPresent {
			return false, s.Missing
		}
		if s.CreateMessage != "" {
			opts.Progress(s.CreateMessage)
		}
		if err := s.createLocalServer(ctx, cli, opts); err != nil {
			if cerrdefs.IsConflict(err) {
				err = errors.Join(errOther, err)
			}
			return false, err
		}
		return true, nil
	default:
		return false, fmt.Errorf(
			"datastore.%s: inspecting the %s container: %w", s.Engine, opts.Name, err)
	}
	return false, nil
}

func (s ServerSpec) createLocalServer(ctx context.Context, cli *dockerclient.Client, opts LocalServerOptions) error {
	if err := s.ensureImage(ctx, cli); err != nil {
		return err
	}
	from := opts.PortFrom
	if from == 0 {
		resolved, err := dockerutil.PortRangeFrom(opts.Getenv)
		if err != nil {
			return err
		}
		from = resolved
	}
	// Keep one allocator so a retry skips the port that lost the race.
	ports := dockerutil.NewPortAllocator(from, cli.ContainerList)
	for attempt := 0; ; attempt++ {
		port, err := ports.Free(ctx)
		if err != nil {
			return err
		}
		err = s.startLocalServerOn(ctx, cli, opts.Name, port)
		if err == nil {
			return nil
		}
		if errors.Is(err, errOther) || !dockerutil.IsPortTaken(err) || attempt >= dockerutil.PortRetries {
			return err
		}
	}
}

func (s ServerSpec) startLocalServerOn(ctx context.Context, cli *dockerclient.Client, name string, port int) error {
	password, err := NewPassword()
	if err != nil {
		return err
	}
	serverPort := network.MustParsePort(strconv.Itoa(s.Port) + "/tcp")
	labels := dockerutil.Managed(s.Engine+"-server", "", time.Now())
	resp, err := cli.ContainerCreate(ctx, dockerclient.ContainerCreateOptions{
		Config: &container.Config{
			Image:        s.Image,
			Labels:       labels,
			Env:          append([]string{s.PasswordVariable + "=" + password}, s.Env...),
			Cmd:          s.Cmd,
			ExposedPorts: network.PortSet{serverPort: struct{}{}},
		},
		HostConfig: &container.HostConfig{
			// Loopback only, which keeps other machines out. It does not keep
			// other containers out: the password does.
			PortBindings:  dockerutil.LoopbackBinding(labels, serverPort, port),
			RestartPolicy: container.RestartPolicy{Name: "unless-stopped"},
		},
		Name: name,
	})
	if err != nil {
		return fmt.Errorf("datastore.%s: creating the %s container: %w", s.Engine, name, err)
	}
	if _, err := cli.ContainerStart(ctx, resp.ID, dockerclient.ContainerStartOptions{}); err != nil {
		startErr := fmt.Errorf("datastore.%s: starting the %s container: %w", s.Engine, name, err)
		// Without cancellation so that a container created but not started is
		// removed even when the context was cancelled. The wait is bounded so
		// that a dead daemon does not make an interrupt wait forever.
		cleanupCtx, cancel := dockerutil.CleanupContext(ctx)
		defer cancel()
		other, rmErr := RemoveUnstarted(cleanupCtx, cli, resp.ID)
		if rmErr != nil {
			return errors.Join(startErr, fmt.Errorf(
				"datastore.%s: removing the %s container that did not start, "+
					"so its name is still taken: %w", s.Engine, name, rmErr))
		}
		if other {
			return errors.Join(errOther, startErr)
		}
		return startErr
	}
	return nil
}

func (s ServerSpec) ensureImage(ctx context.Context, cli *dockerclient.Client) error {
	ref := s.Image
	if _, err := cli.ImageInspect(ctx, ref); err == nil {
		return nil
	}
	if err := airgap.CheckImage(airgap.SiteImagePull, ref); err != nil {
		return fmt.Errorf("datastore.%s: %s is not present locally and cannot be pulled: %w", s.Engine, ref, err)
	}
	if err := dockerutil.PullImage(ctx, cli, ref, nil); err != nil {
		return fmt.Errorf("datastore.%s: pull %s: %w", s.Engine, ref, err)
	}
	if _, err := cli.ImageInspect(ctx, ref); err != nil {
		return fmt.Errorf("datastore.%s: %s is not present after pulling it: %w", s.Engine, ref, err)
	}
	return nil
}

// AttachToNetwork gives the server its datastore alias on the environment network.
func (s ServerSpec) AttachToNetwork(ctx context.Context, ref, networkID, alias string) (int, error) {
	cli, err := dockerutil.Client()
	if err != nil {
		return 0, err
	}
	defer func() { _ = cli.Close() }()

	insp, err := cli.ContainerInspect(ctx, ref, dockerclient.ContainerInspectOptions{})
	if err != nil {
		return 0, fmt.Errorf("datastore.%s: inspecting %s: %w", s.Engine, ref, err)
	}
	if insp.Container.Config == nil || !dockerutil.IsOurs(insp.Container.Config.Labels) {
		return 0, fmt.Errorf("%w: container %s", dockerutil.ErrNotOurs, dockerutil.ShortID(ref))
	}
	if insp.Container.NetworkSettings != nil {
		for id, ep := range insp.Container.NetworkSettings.Networks {
			if id == networkID || (ep != nil && ep.NetworkID == networkID) {
				return s.Port, nil
			}
		}
	}
	_, err = cli.NetworkConnect(ctx, networkID, dockerclient.NetworkConnectOptions{
		Container:      ref,
		EndpointConfig: &network.EndpointSettings{Aliases: []string{alias}},
	})
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return 0, fmt.Errorf("datastore.%s: attaching %s to the environment network: %w", s.Engine,
			dockerutil.ShortID(ref), err)
	}
	return s.Port, nil
}
