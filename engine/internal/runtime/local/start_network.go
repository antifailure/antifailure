package local

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/moby/moby/client"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Save the peer while the container is running. A stopped container
// can already have lost its address by the time we read its log.
type startupPeer struct {
	id, ip  string
	started time.Time
}

func (r *Runtime) startupInfo(ctx context.Context, id, network string) (startupPeer, int64, int64) {
	peer := startupPeer{id: id}
	insp, err := r.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return peer, 0, 0
	}
	peer.ip, _ = runningProxyIP(insp.Container.NetworkSettings, network)
	if state := insp.Container.State; state != nil {
		peer.started, _ = time.Parse(time.RFC3339Nano, state.StartedAt)
	}
	if cfg := insp.Container.HostConfig; cfg != nil {
		cpu, mem := hostConfigResources(cfg.Resources)
		return peer, cpu, mem
	}
	return peer, 0, 0
}

var downloadTool = regexp.MustCompile(`(?i)\b(?:apt-get|apk|curl|wget|pip3?|npm)\b`)
var downloadFailure = regexp.MustCompile(`(?i)failed to fetch|unable to fetch|could not resolve|failed to download|403 forbidden|403.*forbidden|proxy error|proxyerror|connection (?:refused|failed)|tunnel failed|curl: \(\d+\)|wget:|E403|ERR_PNPM_FETCH|unable to select packages`)
var safeGatewayHost = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,252}$`)

func (r *Runtime) explainStop(ctx context.Context, envID string, s provider.ServiceSpec, peer startupPeer, log string, err error) error {
	err = startupDiagnostic(err, log)
	var failure *aferrors.Error
	if !aferrors.As(err, &failure) || failure.Code() != aferrors.AFRUN005 || peer.ip == "" || peer.started.IsZero() {
		return err
	}
	code := failure.Fields["code"]
	command := s.Command + " " + strings.Join(s.Args, " ")
	if code == "0" || code == "127" || !startupDownload(command, log, code) {
		return err
	}
	finished, parseErr := time.Parse(time.RFC3339Nano, failure.Fields["finished"])
	if parseErr != nil || finished.Before(peer.started) {
		return err
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	decisions, readErr := r.OwnDecisions(probe, envID, 500)
	if readErr != nil {
		return err
	}
	if host := refusedDownload(peer, finished, decisions); host != "" {
		failure.Fields["blocked_host"] = r.redactor.String(host)
		failure.Entry.Message = "Service {service} stopped with exit code {code}. The gateway refused access to {blocked_host} during startup."
		failure.Entry.NextStep = downloadRemedy
	}
	return err
}

const downloadRemedy = "Use an image that already contains the program, or add an egress rule for that host in antifailure.yaml."

func startupDownload(command, log, code string) bool {
	if !downloadTool.MatchString(command+"\n"+log) && !strings.Contains(log, "Failed to fetch") {
		return false
	}
	return downloadFailure.MatchString(log) || code == "100" && strings.Contains(command, "apt-get") || code == "22" && strings.Contains(command, "curl")
}

func refusedDownload(peer startupPeer, finished time.Time, decisions []Decision) string {
	for _, d := range decisions {
		if d.Peer == peer.ip && !d.At.Before(peer.started) && !d.At.After(finished) && !d.Browser && d.Mode == "block" && !d.Allowed && d.Status == 403 && safeGatewayHost.MatchString(d.Host) {
			return d.Host
		}
	}
	return ""
}
