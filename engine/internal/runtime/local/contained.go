package local

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/envcert"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A contained check is a repository's own tests, run where nothing of the
// engine can be read. Two kinds of container make it up. The first installs the
// project's packages on a network where the sidecar lets the package registries
// through and nothing else. The others run the tests, on the environment's own
// network, where the copy of the database is and which has no way out. Each
// gets a private copy of the stopped installer's volume. No
// process of an install is left when the tests start, and no container is ever
// on both networks.

// containedUser is who everything in the container runs as. It is the first
// user of most images, node's among them, and it needs no entry in the others.
const containedUser = 1000

// ContainedSpec is what every container of a contained check is given.
type ContainedSpec struct {
	EnvID string
	Image string
	// Root is where the volume is mounted.
	Root string
	// Env is the whole environment, besides what the network needs. Nothing is
	// added to it from the engine's own.
	Env  []string
	Argv []string
	Dir  string
	// Timeout stops the container and everything in it.
	Timeout time.Duration
	Out     io.Writer
}

// packagesEnvID names the network an install runs on. It is an environment of
// its own, so that the ordinary teardown removes all of it.
func packagesEnvID(envID string) string { return envID + "-packages" }

// PrepareContained puts the checkout into a new volume and runs an install
// there. files writes the checkout as a tar archive whose names start under
// Root. The container it returns is stopped and holds the volume.
func (r *Runtime) PrepareContained(
	ctx context.Context, s ContainedSpec, files func(*tar.Writer) error, hosts []string, progress func(string),
) (holder string, oc ExecOutcome, err error) {
	// Asked first, because an install takes a minute and is of no use without an
	// environment to test beside.
	if _, err := r.environmentNetwork(ctx, s.EnvID); err != nil {
		return "", oc, err
	}
	if err := r.ensureImageByRef(ctx, s.Image, "a check", progress); err != nil {
		return "", oc, err
	}
	id := packagesEnvID(s.EnvID)
	keep := func(string, string) error { return nil }
	nets, err := r.ensureNetworks(ctx, id, keep)
	if err != nil {
		return "", oc, err
	}
	egress := &schema.Egress{Default: schema.ModeBlock}
	for _, h := range hosts {
		egress.Rules = append(egress.Rules, schema.EgressRule{Host: h, Mode: schema.ModeAllow})
	}
	proxyIP, err := r.startProxy(ctx, provider.EnvSpec{EnvID: id, Egress: egress}, nil, nil, nets, keep, func(string) {})
	if err != nil {
		return "", oc, err
	}
	proxy := fmt.Sprintf("http://%s:%d", ProxyAlias, ProxyPort)
	s.Env = append(append([]string(nil), s.Env...), "HTTPS_PROXY="+proxy, "https_proxy="+proxy, "HTTP_PROXY="+proxy, "http_proxy="+proxy)

	holder, err = r.createContained(ctx, s, nets.inner, proxyIP)
	if err != nil {
		return "", oc, err
	}
	reader, writer := io.Pipe()
	finished := make(chan error, 1)
	go func() {
		tw := tar.NewWriter(r.redactor.RefuseRegistered(writer))
		werr := files(tw)
		if werr == nil {
			werr = tw.Close()
		}
		_ = writer.CloseWithError(werr)
		finished <- werr
	}()
	_, err = r.cli.CopyToContainer(ctx, holder, client.CopyToContainerOptions{
		DestinationPath: "/", Content: reader, CopyUIDGID: true,
	})
	// Closed before the error is read, so that the writer above always ends.
	_ = reader.Close()
	if writeErr := <-finished; writeErr != nil && (err == nil || !errors.Is(writeErr, io.ErrClosedPipe)) {
		return holder, oc, fmt.Errorf("copying the checkout: %w", writeErr)
	}
	if err != nil {
		return holder, oc, aferrors.Wrap(err, aferrors.AFRUN040, "detail", "copying the checkout into the check's container: "+err.Error())
	}
	oc, err = r.runContained(ctx, holder, s)
	return holder, oc, err
}

// RunContained runs one command on a prepared volume, in a container of its
// own on the environment's network, and removes the container.
func (r *Runtime) RunContained(ctx context.Context, holder string, s ContainedSpec) (ExecOutcome, error) {
	from, err := r.environmentNetwork(ctx, s.EnvID)
	if err != nil {
		return ExecOutcome{}, err
	}
	r.hideDatabasePassword(from.env)
	s.Env = append(append([]string(nil), s.Env...), from.env...)
	id, err := r.createContained(ctx, s, from.network, from.dns)
	if err != nil {
		return ExecOutcome{}, err
	}
	defer r.removeContained(ctx, id)
	// Copy the whole prepared tree, including tool caches and dependencies.
	// No process in the test can write to the source of a later copy.
	archive, err := r.cli.CopyFromContainer(ctx, holder, client.CopyFromContainerOptions{SourcePath: s.Root})
	if err != nil {
		return ExecOutcome{}, fmt.Errorf("reading the prepared checkout: %w", err)
	}
	_, err = r.cli.CopyToContainer(ctx, id, client.CopyToContainerOptions{
		DestinationPath: "/", Content: archive.Content, CopyUIDGID: true,
	})
	_ = archive.Content.Close()
	if err != nil {
		return ExecOutcome{}, fmt.Errorf("copying the prepared checkout: %w", err)
	}
	for path, body := range from.certificates {
		if err := r.copyInto(ctx, id, path, 0o644, body); err != nil {
			return ExecOutcome{}, err
		}
	}
	return r.runContained(ctx, id, s)
}

// hideDatabasePassword keeps the address of the copy out of reports. A branch
// that a cloud provider made can have the password of the database it came from,
// and a test that fails to connect prints it.
func (r *Runtime) hideDatabasePassword(env []string) {
	for _, kv := range env {
		value, ok := strings.CutPrefix(kv, "DATABASE_URL=")
		if !ok || r.redactor == nil {
			continue
		}
		r.redactor.Register(value)
		if u, err := url.Parse(value); err == nil {
			if password, ok := u.User.Password(); ok {
				r.redactor.Register(password)
			}
		}
	}
}

// CloseContained removes a prepared volume and the network it was made on.
func (r *Runtime) CloseContained(ctx context.Context, envID string, holders []string) {
	for _, h := range holders {
		r.removeContained(ctx, h)
	}
	cctx, cancel := dockerutil.CleanupContextWithin(ctx, time.Minute)
	defer cancel()
	_, _ = r.Down(cctx, packagesEnvID(envID))
}

func (r *Runtime) removeContained(ctx context.Context, id string) {
	cctx, cancel := dockerutil.CleanupContextWithin(ctx, time.Minute)
	defer cancel()
	_ = dockerutil.RemoveContainer(cctx, r.cli, id)
}

// createContained creates one container. Every container owns its volume.
func (r *Runtime) createContained(ctx context.Context, s ContainedSpec, networkID, dns string) (string, error) {
	// A network from an earlier run can predate bridge isolation. Check
	// both networks before placing any project code on them.
	net, err := r.cli.NetworkInspect(ctx, networkID, client.NetworkInspectOptions{})
	if err != nil || !net.Network.Internal || net.Network.Options[bridgeMode] != "isolated" ||
		(net.Network.EnableIPv6 && net.Network.Options["com.docker.network.bridge.gateway_mode_ipv6"] != "isolated") {
		return "", fmt.Errorf("the check needs an isolated Docker bridge. Run af down and af up to recreate the network")
	}
	addr, err := netip.ParseAddr(dns)
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040, "detail", "the sidecar address is not a valid IP: "+dns)
	}
	// The kind teardown removes and status does not list as a service.
	labels := r.managed(dockerutil.KindSidecar, s.EnvID)
	labels[dockerutil.LabelService] = "check"
	cfg := &container.Config{
		Image: s.Image, Labels: labels, Env: s.Env, Cmd: s.Argv,
		// An image's entrypoint is for its own program and not for a check's.
		Entrypoint: []string{},
		WorkingDir: s.Dir,
		User:       fmt.Sprintf("%d:%d", containedUser, containedUser),
	}
	host := &container.HostConfig{
		DNS:         []netip.Addr{addr},
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		// Something has to collect the processes a test leaves behind.
		Init: new(bool),
	}
	*host.Init = true
	cfg.Volumes = map[string]struct{}{s.Root: {}}
	resp, err := r.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: cfg, HostConfig: host,
		NetworkingConfig: &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{networkID: {}}},
	})
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040, "detail", "creating the check's container: "+err.Error())
	}
	return resp.ID, nil
}

// runContained starts a container, waits for it and copies its output. A
// container that runs past the timeout is killed with everything in it.
func (r *Runtime) runContained(ctx context.Context, id string, s ContainedSpec) (ExecOutcome, error) {
	insp, err := r.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return ExecOutcome{}, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	oc := ExecOutcome{ImageID: insp.Container.Image}
	if _, err := r.cli.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return oc, aferrors.Wrap(err, aferrors.AFRUN040, "detail", "starting the check's container: "+err.Error())
	}
	wctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	code, err := dockerutil.AwaitExit(wctx, r.cli, id)
	switch {
	case ctx.Err() != nil:
		return oc, ctx.Err()
	case wctx.Err() != nil:
		oc.TimedOut = true
		if _, err := r.cli.ContainerKill(ctx, id, client.ContainerKillOptions{Signal: "SIGKILL"}); err != nil && !cerrdefs.IsConflict(err) {
			// A conflict is a container that ended by itself in the same moment.
			return oc, aferrors.Wrap(err, aferrors.AFRUN040, "detail", "stopping a check that ran past its timeout: "+err.Error())
		}
	case err != nil:
		return oc, aferrors.Wrap(err, aferrors.AFRUN040, "detail", "waiting for the check: "+err.Error())
	}
	oc.ExitCode = int(code)
	logs, err := r.cli.ContainerLogs(ctx, id, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return oc, aferrors.Wrap(err, aferrors.AFRUN040, "detail", "reading the check's output: "+err.Error())
	}
	defer func() { _ = logs.Close() }()
	if _, err := stdcopy.StdCopy(s.Out, s.Out, logs); err != nil {
		return oc, aferrors.Wrap(err, aferrors.AFRUN040, "detail", "reading the check's output: "+err.Error())
	}
	return oc, nil
}

// inEnvironment is what a container needs to stand where a service stands.
type inEnvironment struct {
	network, dns string
	env          []string
	certificates map[string][]byte
}

// Record provenance when the service is created. The next invocation can
// read a different manifest. Neither its declarations nor an image's defaults
// prove that a value was supplied by the runtime.
const checkEnvLabel = "dev.antifailure.check-env"

func checkEnvNames(spec provider.EnvSpec, service provider.ServiceSpec) string {
	names := []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"}
	if spec.CACertPEM != "" {
		for name := range envcert.TrustEnv() {
			names = append(names, name)
		}
	}
	// A remote branch can retain the source password. Only a database
	// attached to the private network supplies credentials to a test.
	if !spec.DatabaseURL.IsZero() && len(spec.DatabaseRoutes) == 0 {
		names = append(names, "DATABASE_URL")
	}
	var safe []string
	for _, name := range names {
		if _, overridden := service.Env[name]; !overridden {
			safe = append(safe, name)
		}
	}
	sort.Strings(safe)
	return strings.Join(safe, ",")
}

// environmentNetwork reads how a running service stands on the environment's
// network. Only a service with a trusted address can supply the copy.
func (r *Runtime) environmentNetwork(ctx context.Context, envID string) (inEnvironment, error) {
	var in inEnvironment
	nets, err := r.cli.NetworkInspect(ctx, innerNetworkName(envID), client.NetworkInspectOptions{})
	if err != nil {
		return in, fmt.Errorf("a check with an image runs beside the environment, and it is not up")
	}
	list, err := r.cli.ContainerList(ctx, client.ContainerListOptions{Filters: dockerutil.EnvFilter(envID)})
	if err != nil {
		return in, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	sort.Slice(list.Items, func(i, j int) bool {
		return dockerutil.FirstName(list.Items[i].Names) < dockerutil.FirstName(list.Items[j].Names)
	})
	if !nets.Network.Internal || !dockerutil.IsOurs(nets.Network.Labels) || nets.Network.Labels[dockerutil.LabelEnv] != envID {
		return in, fmt.Errorf("the check needs the environment's private network")
	}
	from := ""
	for _, c := range list.Items {
		if c.Labels[dockerutil.LabelKind] != dockerutil.KindService {
			continue
		}
		insp, err := r.cli.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
		if err != nil || insp.Container.Config == nil || insp.Container.HostConfig == nil || len(insp.Container.HostConfig.DNS) == 0 {
			continue
		}
		allowed := strings.Split(c.Labels[checkEnvLabel], ",")
		var env []string
		hasDatabase := false
		for _, kv := range insp.Container.Config.Env {
			name, _, _ := strings.Cut(kv, "=")
			if slices.Contains(allowed, name) {
				env = append(env, kv)
				hasDatabase = hasDatabase || name == "DATABASE_URL"
			}
		}
		if hasDatabase {
			from = c.ID
			in.network, in.dns, in.env = nets.Network.ID, insp.Container.HostConfig.DNS[0].String(), env
			break
		}
	}
	if from == "" {
		return in, fmt.Errorf("no running service has a local database address supplied by the environment")
	}
	in.certificates = map[string][]byte{}
	for _, path := range []string{envcert.BundlePath, provider.DatabaseTrustBundlePath} {
		if body, ok := r.readFrom(ctx, from, path); ok {
			in.certificates[path] = body
		}
	}
	return in, nil
}

// readFrom reads one small file out of a container.
func (r *Runtime) readFrom(ctx context.Context, id, path string) ([]byte, bool) {
	res, err := r.cli.CopyFromContainer(ctx, id, client.CopyFromContainerOptions{SourcePath: path})
	if err != nil {
		return nil, false
	}
	defer func() { _ = res.Content.Close() }()
	tr := tar.NewReader(res.Content)
	if _, err := tr.Next(); err != nil {
		return nil, false
	}
	var b bytes.Buffer
	if _, err := io.Copy(&b, io.LimitReader(tr, 1<<20)); err != nil {
		return nil, false
	}
	return b.Bytes(), true
}
