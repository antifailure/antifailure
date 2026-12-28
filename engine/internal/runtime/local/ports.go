package local

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/proxyimage"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// The app may have no shell. Run our own binary in its network, with
// neither the app's files nor its environment.
func (r *Runtime) watchPorts(ctx context.Context, envID, id string, left time.Duration) string {
	ctx, cancel := context.WithTimeout(ctx, min(left, 30*time.Second))
	defer cancel()
	c, err := r.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config:     &container.Config{Image: proxyimage.Tag(), Cmd: []string{"-listeners"}, Labels: r.managed(dockerutil.KindSidecar, envID)},
		HostConfig: &container.HostConfig{NetworkMode: container.NetworkMode("container:" + id), ReadonlyRootfs: true},
	})
	if err != nil {
		return ""
	}
	if _, err = r.cli.ContainerStart(ctx, c.ID, client.ContainerStartOptions{}); err != nil {
		r.removeContained(ctx, c.ID)
		return ""
	}
	return c.ID
}

// Only the last sample matters. Reading it from one helper avoids a new
// container for each poll on a busy daemon.
func (r *Runtime) listeners(ctx context.Context, id string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	logs, err := r.cli.ContainerLogs(ctx, id, client.ContainerLogsOptions{ShowStdout: true, Tail: "1"})
	if err != nil {
		return ""
	}
	defer func() { _ = logs.Close() }()
	data, err := io.ReadAll(io.LimitReader(logs, 1<<20))
	if err != nil || len(data) == 1<<20 {
		return ""
	}
	return stripDockerLogFraming(string(data))
}

// Linux prints each address as native 32 bit words, then a hex port.
// Docker's own resolver on 127.0.0.11 is not part of the app.
func otherPort(s provider.ServiceSpec, raw string) (int, string) {
	var all, public []int
	local := true
	for _, field := range strings.Fields(raw) {
		addr, num, _ := strings.Cut(field, ":")
		n, err := strconv.ParseUint(num, 16, 16)
		if err != nil || n == 0 || addr == "0B00007F" {
			continue
		}
		port := int(n)
		if !slices.Contains(all, port) {
			all = append(all, port)
		}
		switch addr {
		case "00000000", "00000000000000000000000000000000":
			local = false
			if port != s.Port && !slices.Contains(public, port) {
				public = append(public, port)
			}
		case "00000000000000000000000001000000":
		default:
			if len(addr) != 8 || !strings.HasSuffix(addr, "7F") {
				local = false
			}
		}
	}
	if len(all) == 0 {
		return 0, ""
	}
	slices.Sort(all)
	ports := make([]string, len(all))
	for i, p := range all {
		ports[i] = strconv.Itoa(p)
	}
	list := strings.Join(ports, ", ")
	hint := fmt.Sprintf("%s listens on %s.", s.Name, list)
	if local {
		return 0, fmt.Sprintf("%s listens only on localhost (%s). It has to listen on 0.0.0.0.", s.Name, list)
	}
	// Somebody wrote this port down. A change that moves the app away from it
	// breaks the app for its users too.
	if !s.PortGuessed {
		return 0, hint
	}
	if len(public) != 1 || helperPort(public[0]) && len(all) != 1 {
		return 0, hint
	}
	return public[0], hint
}

func helperPort(port int) bool {
	switch port {
	case 2345, 5005, 6060, 9000, 9090, 9100, 9229, 9230, 9404:
		return true
	}
	return false
}

func (r *Runtime) forwardPort(ctx context.Context, id string, port int) error {
	return r.copyInto(ctx, id, "/af-forward-port", 0600, []byte(strconv.Itoa(port)))
}

// Keep the host port and the app's PORT. Only the forwarder's destination
// changes. Put it back if this was a helper or the app is still starting.
func (r *Runtime) tryPort(ctx context.Context, envID string, s provider.ServiceSpec, port, hostPort int, hc, page *http.Client) (bool, error) {
	ingress, err := r.cli.ContainerInspect(ctx, ingressName(envID, s.Name), client.ContainerInspectOptions{})
	if err != nil {
		return false, err
	}
	cfg := ingress.Container.Config
	if cfg == nil || cfg.Image != proxyimage.Tag() || !dockerutil.IsOurs(cfg.Labels) || cfg.Labels[dockerutil.LabelEnv] != envID || cfg.Labels[dockerutil.LabelService] != s.Name {
		return false, nil
	}
	id := ingress.Container.ID
	if err := r.forwardPort(ctx, id, port); err != nil {
		return false, err
	}
	if helperPort(port) && s.HealthPath == "" {
		s.HealthPath = "/"
	}
	if ask(ctx, hc, page, s.HealthPath, hostPort) == nil {
		return true, nil
	}
	return false, r.forwardPort(ctx, id, s.Port)
}
