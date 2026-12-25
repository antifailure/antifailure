package local

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/runtime/logline"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

var _ provider.ServiceWatcher = (*Runtime)(nil)

// ServiceInstances lists every container that runs a service, and how it ended
// if it did.
func (r *Runtime) ServiceInstances(ctx context.Context, envID string) ([]provider.ServiceInstance, error) {
	containers, err := r.cli.ContainerList(ctx, client.ContainerListOptions{
		All: true, Filters: dockerutil.EnvFilter(envID),
	})
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	var out []provider.ServiceInstance
	for _, c := range containers.Items {
		service, name := c.Labels[dockerutil.LabelService], dockerutil.FirstName(c.Names)
		if c.Labels[dockerutil.LabelKind] != dockerutil.KindService || !runsService(name, envID, service) {
			continue
		}
		insp, err := r.cli.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
		if err != nil {
			return nil, aferrors.Wrap(err, aferrors.AFRUN040,
				"detail", fmt.Sprintf("inspecting %s: %v", service, err))
		}
		state := insp.Container.State
		if state == nil {
			continue
		}
		started, _ := time.Parse(time.RFC3339Nano, state.StartedAt)
		if started.Year() <= 1 {
			// Created and never started, so there is no run to speak of.
			continue
		}
		in := provider.ServiceInstance{
			Service: service, Kind: c.Labels[dockerutil.LabelServiceKind], ID: c.ID, Name: name,
			Running: state.Running, StartedAt: started, Restarts: insp.Container.RestartCount,
		}
		if !state.Running {
			at, _ := time.Parse(time.RFC3339Nano, state.FinishedAt)
			in.Ended = &provider.ServiceEnd{
				ExitCode: state.ExitCode, OutOfMemory: state.OOMKilled, StartedAt: started, At: at,
			}
		}
		out = append(out, in)
	}
	return out, nil
}

// runsService tells a service's own containers from the one that ran its
// migration, which carries the same labels.
func runsService(name, envID, service string) bool {
	rest, ok := strings.CutPrefix(name, containerName(envID, service, 1))
	if !ok || rest == "" {
		return ok
	}
	n, err := strconv.Atoi(strings.TrimPrefix(rest, "-"))
	return err == nil && n > 1
}

// ServiceLog streams one container's log. A container here is never started
// again, so it has one run and one log.
func (r *Runtime) ServiceLog(
	ctx context.Context, _ string, in provider.ServiceInstance, _ bool,
	from provider.LogPosition, line func(at time.Time, text string) error,
) (provider.LogPosition, error) {
	opts := client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Timestamps: true}
	since := from.Out
	if from.Err.Before(since) {
		since = from.Err
	}
	if !since.IsZero() {
		opts.Since = since.UTC().Format(time.RFC3339Nano)
	}
	rc, err := r.cli.ContainerLogs(ctx, in.ID, opts)
	if err != nil {
		return from, err
	}
	defer func() { _ = rc.Close() }()
	return logline.ReadDocker(rc, from, !in.Running, line)
}
