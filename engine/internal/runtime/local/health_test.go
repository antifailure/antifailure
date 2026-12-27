package local_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/conformance"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/servicehealth/healthtest"
)

func TestAServiceThatFailsIsToldFromOneThatWasStopped(t *testing.T) {
	r := requireRuntime(t)
	id := envID(t, r, "health")
	saidWhenRed(t, id, "hungry")
	healthtest.Run(t, r, id, conformance.DefaultShellImage, 15*time.Second, false)
}

// saidWhenRed prints what Docker itself said about a service when the test fails.
// Docker sometimes ends a container at its memory limit and never says so, and
// without its own answer that looks the same as an engine that did not listen.
// It decides nothing. Call it after envID, so that it runs before the environment is gone.
func saidWhenRed(t *testing.T, envID, service string) {
	t.Helper()
	cli, err := dockerutil.Client()
	require.NoError(t, err)
	ctx, stop := context.WithCancel(context.Background())
	// Listened to from the start, because the daemon keeps only its last few
	// events and other tests make many.
	stream := cli.Events(ctx, client.EventsListOptions{Filters: dockerutil.EnvFilter(envID)})
	var mu sync.Mutex
	var heard []string
	note := func(line string) {
		mu.Lock()
		defer mu.Unlock()
		heard = append(heard, line)
	}
	go func() {
		for {
			select {
			case m := <-stream.Messages:
				if m.Type == events.ContainerEventType && m.Actor.Attributes[dockerutil.LabelService] == service {
					line := clockTime(time.Unix(0, m.TimeNano)) + " " + string(m.Action)
					if code := m.Actor.Attributes["exitCode"]; code != "" {
						line += " exit code " + code
					}
					note(line)
				}
			case err := <-stream.Err:
				if ctx.Err() == nil {
					note(clockTime(time.Now()) + " the events stopped here: " + fmt.Sprint(err))
				}
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() {
		defer func() { stop(); _ = cli.Close() }()
		if !t.Failed() {
			return
		}
		ask, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		out := []string{"what Docker says about " + service + ", asked at " + clockTime(time.Now())}
		out = append(out, dockerState(ask, cli, envID, service)...)
		mu.Lock()
		out = append(out, "events: "+strings.Join(heard, "; "))
		mu.Unlock()
		t.Log(strings.Join(append(out, dockerBuild(ask, cli)...), "\n"))
	})
}

func clockTime(at time.Time) string { return at.UTC().Format("15:04:05.000000") }

func dockerState(ctx context.Context, cli *client.Client, envID, service string) []string {
	list, err := cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: dockerutil.EnvFilter(envID)})
	if err != nil {
		return []string{"state: not known, " + err.Error()}
	}
	var out []string
	for _, c := range list.Items {
		if c.Labels[dockerutil.LabelService] != service {
			continue
		}
		insp, err := cli.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
		if err != nil || insp.Container.State == nil {
			out = append(out, fmt.Sprintf("state of %s: not known, %v", c.ID[:12], err))
			continue
		}
		s := insp.Container.State
		out = append(out, fmt.Sprintf("state of %s: OOMKilled=%v exit code=%d status=%s started=%s finished=%s",
			c.ID[:12], s.OOMKilled, s.ExitCode, s.Status, s.StartedAt, s.FinishedAt))
	}
	if len(out) == 0 {
		return []string{"state: Docker has no container of it"}
	}
	return out
}

func dockerBuild(ctx context.Context, cli *client.Client) []string {
	var out []string
	if info, err := cli.Info(ctx, client.InfoOptions{}); err != nil {
		out = append(out, "cgroup driver: not known, "+err.Error())
	} else {
		out = append(out, fmt.Sprintf("cgroup driver: %s, cgroup version %s, kernel %s",
			info.Info.CgroupDriver, info.Info.CgroupVersion, info.Info.KernelVersion))
	}
	version, err := cli.ServerVersion(ctx, client.ServerVersionOptions{})
	if err != nil {
		return append(out, "versions: not known, "+err.Error())
	}
	parts := []string{"Docker " + version.Version}
	for _, c := range version.Components {
		parts = append(parts, c.Name+" "+c.Version)
	}
	return append(out, "versions: "+strings.Join(parts, ", "))
}
