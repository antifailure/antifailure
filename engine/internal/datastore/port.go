package datastore

import (
	"context"
	"fmt"
	"strconv"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	dockerclient "github.com/moby/moby/client"
)

// portWait is how long a server gets to come back after it died.
const portWait = 30 * time.Second

type inspector interface {
	ContainerInspect(context.Context, string, dockerclient.ContainerInspectOptions) (dockerclient.ContainerInspectResult, error)
}

// PublishedPort is the container called name and its host port. Docker also calls a
// container running that has just died and is being started again, and such a one has no
// port until it is back. So this asks again, and tells progress that and how it died.
// The container and the port are of one look, so its password belongs to that port.
func PublishedPort(
	run context.Context, cli inspector, name string, progress func(string),
) (container.InspectResponse, int, error) {
	var none container.InspectResponse
	ctx, cancel := context.WithTimeout(run, portWait)
	defer cancel()
	died := ""
	for {
		insp, err := cli.ContainerInspect(ctx, name, dockerclient.ContainerInspectOptions{})
		if err != nil && ctx.Err() == nil {
			return none, 0, fmt.Errorf("asking for the port of the %s container: %w", name, err)
		}
		if insp.Container.NetworkSettings != nil {
			for _, bindings := range insp.Container.NetworkSettings.Ports {
				for _, b := range bindings {
					if n, err := strconv.Atoi(b.HostPort); err == nil && n > 0 {
						return insp.Container, n, nil
					}
				}
			}
		}
		if st := insp.Container.State; st != nil && st.Restarting && died == "" {
			died = fmt.Sprintf("it ended with exit code %d and Docker is starting it again", st.ExitCode)
			if st.OOMKilled {
				died = "it ran out of memory and Docker is starting it again"
			}
			progress("waiting for the " + name + " container: " + died)
		}
		select {
		case <-ctx.Done():
			if run.Err() != nil {
				return none, 0, run.Err()
			}
			if died != "" {
				return none, 0, fmt.Errorf("the %s container publishes no port: %s. See 'docker logs %s'", name, died, name)
			}
			return none, 0, fmt.Errorf("the %s container publishes no port", name)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

type remover interface {
	inspector
	ContainerRemove(context.Context, string, dockerclient.ContainerRemoveOptions) (dockerclient.ContainerRemoveResult, error)
}

// RemoveUnstarted removes a container that this run made and could not start. Another
// af finds it by its name meanwhile, and starts it when its port is free again. Then it
// is a server in use, and other says so. That is why the removal is not forced: Docker
// refuses to remove a container that runs, and no start comes between its look and its
// removal. One that ran and has stopped again would be removed, with the copies in it,
// so this looks first whether it ever ran.
func RemoveUnstarted(ctx context.Context, cli remover, id string) (other bool, err error) {
	insp, err := cli.ContainerInspect(ctx, id, dockerclient.ContainerInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if st := insp.Container.State; st != nil {
		if at, err := time.Parse(time.RFC3339Nano, st.StartedAt); err == nil && !at.IsZero() {
			return true, nil
		}
	}
	_, err = cli.ContainerRemove(ctx, id, dockerclient.ContainerRemoveOptions{RemoveVolumes: true})
	switch {
	case err == nil, cerrdefs.IsNotFound(err):
		return false, nil
	case cerrdefs.IsConflict(err):
		return true, nil
	}
	return false, err
}
