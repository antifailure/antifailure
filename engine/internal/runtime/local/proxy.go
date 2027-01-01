package local

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/pkg/provider"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/envcert"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/proxyimage"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// ProxyAlias is the hostname the sidecar answers to inside an environment, and
// ProxyPort is where it listens.
//
// Fixed names, because they appear in every service's proxy variables and in
// every decision log line, and a name that changes per environment makes two
// runs impossible to compare.
const (
	ProxyAlias = "af-proxy"
	ProxyPort  = 3128
)

// configPath is where the sidecar's configuration is placed inside it.
const configPath = "/etc/antifailure/proxy.json"

// sidecarConfig mirrors the sidecar's own Config. It is declared here rather
// than imported so that the runtime does not depend on a main package, and it
// is one struct in two places on purpose: the sidecar is compiled from source
// carried in this binary, so a mismatch fails its own test rather than a
// build.
type sidecarConfig struct {
	Egress      schema.Egress     `json:"egress"`
	Subnet      string            `json:"subnet"`
	Internal    []string          `json:"internal"`
	EnvID       string            `json:"env_id"`
	MockPacks   []string          `json:"mock_packs,omitempty"`
	CodeNames   []string          `json:"code_names,omitempty"`
	CodeValues  []string          `json:"code_values,omitempty"`
	Credentials map[string]string `json:"credentials,omitempty"`
	// Emulators mirrors the sidecar's own map of the same name. An emulate
	// rule names an emulator and the sidecar looks the address up here, so a
	// manifest can never name a place to send traffic to: only something a
	// registration already declared and the registry already checked.
	Emulators      map[string]emulatorRoute `json:"emulators,omitempty"`
	Resolver       string                   `json:"resolver,omitempty"`
	CACert         string                   `json:"ca_cert,omitempty"`
	CAKey          string                   `json:"ca_key,omitempty"`
	DatabaseRoutes []provider.DatabaseRoute `json:"database_routes,omitempty"`
	// HostScopes mirrors the sidecar's own field of the same name.
	HostScopes []provider.HostScope `json:"host_scopes,omitempty"`
}

// emulatorRoute mirrors the sidecar's own type of the same name, declared here
// for the same reason sidecarConfig is: the runtime must not import a main
// package, and the sidecar is compiled from source this binary carries, so a
// mismatch fails the sidecar's own test rather than a build.
type emulatorRoute struct {
	Address string `json:"address"`
}

// startProxy builds, places, and starts the egress sidecar.
//
// The sidecar is the only container in the environment on both networks, so it
// is the only thing with a route out. Services are told to use it through the
// standard proxy variables, and what makes that trustworthy is not the
// variables, which any library may ignore, but the network underneath: a
// service that ignores them has nowhere to send the packet. A badly behaved
// SDK fails to connect rather than quietly reaching the internet.
func (r *Runtime) startProxy(
	ctx context.Context,
	spec provider.EnvSpec,
	serviceNames []string,
	ca *envcert.Authority,
	nets networks,
	journal func(string, string) error,
	progress func(string),
) (string, error) {
	if err := r.ensureProxyImage(ctx, progress); err != nil {
		return "", err
	}

	subnet, err := r.networkSubnet(ctx, nets.inner)
	if err != nil {
		return "", err
	}

	envID, modelEnv, egress := spec.EnvID, spec.ModelEnv, spec.Egress
	cfg := proxyConfig(spec, subnet, serviceNames, ca)
	compiled, err := json.Marshal(cfg)
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040, "detail", "compiling the policy: "+err.Error())
	}
	fingerprint := configurationFingerprint(string(compiled), strings.Join(modelEnv, "\x00"))

	name := proxyName(envID)
	if err := journal(kindContainer, name); err != nil {
		return "", err
	}
	if existing, err := r.cli.ContainerInspect(ctx, name, client.ContainerInspectOptions{}); err == nil {
		if err := r.checkExisting(ctx, existing.Container); err != nil {
			return "", err
		}
		if existing.Container.Config == nil || !dockerutil.IsOurs(existing.Container.Config.Labels) || existing.Container.Config.Labels[dockerutil.LabelEnv] != envID {
			return "", aferrors.Coded(aferrors.AFRUN040, "detail", "the existing proxy does not belong to this environment")
		}
		if existing.Container.State != nil && existing.Container.State.Running && r.runsImage(ctx, existing.Container, proxyimage.Tag()) && existing.Container.Config.Labels[configurationLabel] == fingerprint {
			return runningProxyIP(existing.Container.NetworkSettings, nets.inner)
		}
		if rmErr := dockerutil.RemoveContainer(ctx, r.cli, existing.Container.ID); rmErr != nil {
			return "", rmErr
		}
	}

	labels := r.managed(dockerutil.KindSidecar, envID)
	labels[dockerutil.LabelService] = ProxyAlias
	labels[configurationLabel] = fingerprint

	resp, err := r.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:  proxyimage.Tag(),
			Labels: labels,
			Cmd:    []string{"-config", configPath},
			// Passed as an environment variable rather than written into the
			// configuration file, so a model key never lands on disk. Only a
			// rule in synth mode uses it, and an environment with none is
			// given none.
			Env: modelEnv,
		},
		HostConfig: &container.HostConfig{
			RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
		},
		NetworkingConfig: &network.NetworkingConfig{
			// Created on the outer network, because that is the one with a
			// route out. The inner one is attached before it starts.
			EndpointsConfig: map[string]*network.EndpointSettings{nets.edge: {}},
		},
		Name: name,
	})
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040,
			"detail", "creating the egress proxy: "+err.Error())
	}

	if _, err := r.cli.NetworkConnect(ctx, nets.inner, client.NetworkConnectOptions{
		Container:      resp.ID,
		EndpointConfig: &network.EndpointSettings{Aliases: []string{ProxyAlias}},
	}); err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040,
			"detail", "attaching the egress proxy: "+err.Error())
	}
	// Readable only by root, and the sidecar is the one container that runs
	// as root, because this file carries the authority's private key.
	if err := r.copyInto(ctx, resp.ID, configPath, 0o600, compiled); err != nil {
		return "", err
	}

	if _, err := r.cli.ContainerStart(ctx, resp.ID, client.ContainerStartOptions{}); err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040,
			"detail", "starting the egress proxy: "+err.Error())
	}
	if err := r.waitProxyReady(ctx, resp.ID); err != nil {
		return "", err
	}
	selfIP, err := r.startedProxyIP(ctx, resp.ID, nets.inner)
	if err != nil {
		return "", err
	}
	rules := 0
	if egress != nil {
		rules = len(egress.Rules)
	}
	progress(fmt.Sprintf(
		"gateway ready with %d %s, everything else takes the default",
		rules, plural(rules, "rule", "rules")))
	return selfIP, nil
}

// Authority reads back the certificate authority a running environment was given, and
// nil when it has none. The sidecar's own file is the one place that holds the key.
func (r *Runtime) Authority(ctx context.Context, envID string) (*envcert.Authority, error) {
	found, err := r.cli.ContainerInspect(ctx, proxyName(envID), client.ContainerInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c := found.Container
	if c.Config == nil || !dockerutil.IsOurs(c.Config.Labels) || c.Config.Labels[dockerutil.LabelEnv] != envID {
		return nil, nil
	}
	file, err := r.cli.CopyFromContainer(ctx, c.ID, client.CopyFromContainerOptions{SourcePath: configPath})
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Content.Close() }()
	files := tar.NewReader(file.Content)
	if _, err := files.Next(); err != nil {
		return nil, err
	}
	var cfg sidecarConfig
	if err := json.NewDecoder(files).Decode(&cfg); err != nil {
		return nil, err
	}
	if cfg.CACert == "" {
		return nil, nil
	}
	return &envcert.Authority{CertPEM: cfg.CACert, KeyPEM: secrets.New(cfg.CAKey)}, nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// networkSubnet reads a network's address range.
func (r *Runtime) networkSubnet(ctx context.Context, networkID string) (string, error) {
	insp, err := r.cli.NetworkInspect(ctx, networkID, client.NetworkInspectOptions{})
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	for _, cfg := range insp.Network.IPAM.Config {
		if cfg.Subnet.IsValid() {
			return cfg.Subnet.String(), nil
		}
	}
	return "", aferrors.Coded(aferrors.AFRUN040,
		"detail", "the environment network has no address range")
}

// startedProxyIP reads the sidecar's address once it is running.
func (r *Runtime) startedProxyIP(ctx context.Context, id, networkID string) (string, error) {
	insp, err := r.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	return runningProxyIP(insp.Container.NetworkSettings, networkID)
}

// runningProxyIP reads the sidecar's address on the environment's inner
// network.
//
// It is what every service is pointed at for DNS, so a sidecar without one
// means an environment where nothing is intercepted, which would look
// contained and would not be.
func runningProxyIP(settings *container.NetworkSettings, networkID string) (string, error) {
	if settings != nil {
		for _, ep := range settings.Networks {
			if ep != nil && ep.NetworkID == networkID && ep.IPAddress.IsValid() {
				return ep.IPAddress.String(), nil
			}
		}
	}
	return "", aferrors.Coded(aferrors.AFRUN040,
		"detail", "the egress proxy has no address on the environment network")
}

func proxyName(envID string) string { return "af-proxy-" + envID }

// emulatorAliases appends each emulator's alias to the internal name list.
func emulatorAliases(names []string, emulators []provider.EmulatorSpec) []string {
	for _, e := range emulators {
		// An in-sidecar emulator has no container and so no name on the
		// environment's network. Listing it would make the sidecar's resolver
		// promise a host that nothing answers at.
		if e.InSidecar {
			continue
		}
		names = append(names, EmulatorAlias(e.Name))
	}
	return names
}

func orEmptyEgress(e *schema.Egress) schema.Egress {
	if e == nil {
		// No egress section means block everything, which is what an empty
		// policy with no default compiles to. Sending null would make the
		// sidecar fail to parse and the environment fail to start, for a
		// manifest that is perfectly valid.
		return schema.Egress{Default: schema.ModeBlock}
	}
	return *e
}

// waitProxyReady blocks until the sidecar says it is listening.
//
// It announces itself on stdout before it binds, so this waits for a line
// rather than for a timeout. A service started before the proxy is listening
// gets a connection refused on its first outbound call, which looks exactly
// like a blocked host and is not one.
func (r *Runtime) waitProxyReady(ctx context.Context, id string) error {
	deadline := r.clock.Now().Add(90 * time.Second)
	for {
		out := r.lastLogLines(ctx, id)
		if strings.Contains(out, `"event":"ready"`) {
			return nil
		}
		if err := r.proxyStillRunning(ctx, id, out); err != nil {
			return err
		}
		if !r.clock.Now().Before(deadline) {
			return aferrors.Coded(aferrors.AFRUN004,
				"service", "the egress proxy", "timeout", "90s", "health", "startup")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.clock.After(200 * time.Millisecond):
		}
	}
}

func (r *Runtime) proxyStillRunning(ctx context.Context, id, out string) error {
	insp, err := r.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	if insp.Container.State == nil || insp.Container.State.Running {
		return nil
	}
	return aferrors.Coded(aferrors.AFRUN005,
		"service", "the egress proxy",
		"code", strconv.Itoa(insp.Container.State.ExitCode)+"\n"+out)
}

// ensureProxyImage puts the sidecar image on this daemon: present, then
// fetched, then compiled.
//
// The work is in proxyobtain.go, which states the failure it was written for
// and holds the ordering table. This is the call site.
func (r *Runtime) ensureProxyImage(ctx context.Context, progress func(string)) error {
	job := &proxyImageJob{
		daemon:   r.cli,
		clock:    r.clock,
		redactor: r.redactor,
		labels:   r.managed(dockerutil.KindSidecar, ""),
		getenv:   r.getenv,
		progress: progress,
	}
	return job.obtain(ctx)
}

// copyInto writes a file into a sidecar.
//
// The proxy gets its policy before it starts. The forwarder can get a
// new port while it runs.
func (r *Runtime) copyInto(ctx context.Context, id, path string, mode int64, body []byte) error {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{
		Name: strings.TrimPrefix(path, "/"), Mode: mode, Size: int64(len(body)),
		ModTime: r.clock.Now().UTC(), Format: tar.FormatPAX, Typeflag: tar.TypeReg,
	}); err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	if _, err := tw.Write(body); err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	if err := tw.Close(); err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	// Copied to the root, with the path carried in the header, because the
	// runtime image is scratch and has no directories to copy into.
	_, err := r.cli.CopyToContainer(ctx, id, client.CopyToContainerOptions{
		DestinationPath: "/",
		Content:         bytes.NewReader(buf.Bytes()),
	})
	if err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN040,
			"detail", "writing "+path+" into the proxy: "+err.Error())
	}
	return nil
}

// Decision is one line of the sidecar's decision log.
//
// It mirrors the record the sidecar writes. Every request produces one,
// allowed or not: a log that only records refusals answers "why was this
// blocked" and not "did anything reach Stripe", and the second question is the
// one somebody asks after an incident.
type Decision struct {
	Peer     string    `json:"peer,omitempty"`
	Event    string    `json:"event"`
	At       time.Time `json:"-"`
	AtRaw    string    `json:"at"`
	Method   string    `json:"method"`
	Host     string    `json:"host"`
	Port     int       `json:"port"`
	Path     string    `json:"path"`
	TLS      bool      `json:"tls"`
	Mode     string    `json:"mode"`
	Rule     string    `json:"rule"`
	Reason   string    `json:"reason"`
	Allowed  bool      `json:"allowed"`
	Status   int       `json:"status"`
	Bytes    int64     `json:"bytes"`
	Duration string    `json:"duration"`
	Error    string    `json:"error"`
	Seq      uint64    `json:"seq"`
	Via      string    `json:"via"`
	HostOnly bool      `json:"host_only"`
	// Stream marks a connection that was not HTTP, decided on the server name
	// in its TLS handshake and forwarded without anything inside it being
	// read. Present here because the sidecar writes it and because the two
	// fields below are a standing record of what happens when it does not:
	// waited_ms and synthesized were both written for months into a struct
	// with no field for them and silently dropped.
	Stream bool `json:"stream"`
	// Substituted marks a request whose credential the sidecar replaced on
	// the way out, so a reader can tell a sandbox call from a live one.
	Substituted bool `json:"substituted"`
	// WaitedMs and Limit are how long a rate limit held this request and what
	// that limit is in words.
	//
	// The sidecar has always written both halves of this and nothing read
	// them: waited_ms was absent from this struct, so it was decoded into
	// nothing, and the limit was never written at all because describeRate
	// had no caller outside its own test. A request shaped for half a second
	// looked in af net log exactly like a slow application.
	WaitedMs int64  `json:"waited_ms"`
	Limit    string `json:"limit"`
	// Synthesized marks a response a model invented rather than a server
	// returning it, so a workflow that touched one reports unverified rather
	// than passed.
	//
	// The sidecar has written this since synth existed and nothing on this
	// side of the boundary had a field for it, so `json.Unmarshal` dropped it
	// silently and every consumer downstream, `af net log` and the report and
	// the runner's verdict, saw a synthesized call as an ordinary allowed one.
	// The promise that a synthesized response comes back unverified was made
	// in five places and could not be kept by any of them, because the fact
	// never left the proxy.
	Synthesized bool `json:"synthesized"`
	// Pack and Fixture name what answered a mocked request. Dropped the same
	// way and for the same reason, against a comment in the sidecar saying "a
	// mock that cannot say which fixture produced a response is a mock nobody
	// can debug".
	Pack    string `json:"pack"`
	Fixture string `json:"fixture"`
	// RequestBytes and RequestType describe an upload a mock route discarded.
	// Dropped by the decoder until this field existed, the same as Pack and
	// Fixture were, so an upload's size was written to the log and read by
	// nothing.
	RequestBytes int64  `json:"request_bytes"`
	RequestType  string `json:"request_type"`
	// Emulator names which emulator answered, for a rule in emulate mode. An
	// environment running LocalStack beside Azurite has two of them, and a
	// decision that cannot say which one answered is a decision nobody can
	// act on.
	Emulator string `json:"emulator"`
	// KeyID is the access key identifier the request was signed with, and
	// never the secret. An emulator verifies no signature, so the only thing
	// between a misconfigured application and a real cloud account is the
	// live credential tripwire, and a refusal is auditable only if the
	// requests that were ACCEPTED say which key they carried.
	KeyID string `json:"key_id"`
	// Browser marks a request of the test browser's rather than a service's. A
	// check that judges the application by what it asked for has to leave these out.
	Browser bool `json:"browser"`
	// Credential is set for the browser under a sandbox rule: yes when the page
	// carried a credential of its own, no, or unknown when the sidecar could not see.
	Credential string `json:"credential"`
}

// Decisions reads the sidecar's decision log for an environment. A negative
// limit requests the complete log and fails if it exceeds the inspection cap.
//
// Read from the container's output rather than a mounted file, because a file
// needs a volume, a volume needs cleaning up, and a volume is one more thing
// that can outlive the environment.
func (r *Runtime) Decisions(ctx context.Context, envID string, limit int) ([]Decision, error) {
	return r.decisions(ctx, envID, limit, nil)
}

// OwnDecisions is Decisions for a reader that sends them somewhere. It refuses
// the log of another checkout's sidecar, which has the same name as this one's
// when the two checkouts share a project and a branch.
func (r *Runtime) OwnDecisions(ctx context.Context, envID string, limit int) ([]Decision, error) {
	return r.decisions(ctx, envID, limit, r.owner)
}

func (r *Runtime) decisions(ctx context.Context, envID string, limit int, owner *dockerutil.Owner) ([]Decision, error) {
	if limit == 0 {
		limit = 200
	}
	id := proxyName(envID)
	insp, err := r.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			if limit < 0 {
				return nil, fmt.Errorf("egress sidecar is absent, so its decisions cannot be verified")
			}
			// Nothing running is not an error. Somebody asking what the
			// environment reached before bringing it up should be told that,
			// not handed a Docker error.
			return nil, nil
		}
		return nil, aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	if owner != nil {
		var labels map[string]string
		if insp.Container.Config != nil {
			labels = insp.Container.Config.Labels
		}
		if err := owner.Check(ctx, labels, "container "+id); err != nil {
			return nil, err
		}
		// By its id from here on, so that it is the container that was checked.
		id = insp.Container.ID
	}

	tail := "all"
	if limit > 0 {
		tail = strconv.Itoa(limit + 50)
	}
	const tooLong = "egress decision log exceeds the 64 MiB inspection limit"
	read := r.sidecarLog
	if limit < 0 {
		read = r.wholeSidecarLog
	}
	body, err := read(ctx, id, tail, 64<<20, tooLong)
	if err != nil {
		return nil, err
	}
	return parseDecisions([]byte(body), limit)
}

// wholeSidecarLog is sidecarLog for a reader that judges by the whole log. It waits for
// what the sidecar has written and Docker has not stored yet.
func (r *Runtime) wholeSidecarLog(ctx context.Context, id, tail string, maxLog int64, tooLong string) (string, error) {
	insp, err := r.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	read := func() (string, error) { return r.sidecarLog(ctx, id, tail, maxLog, tooLong) }
	// A sidecar that has ended has nothing more on its way.
	if state := insp.Container.State; state == nil || !state.Running {
		return read()
	}
	status, _, err := r.sidecarStatus(ctx, id)
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	if status.Failed {
		return "", fmt.Errorf("the network proxy could not write down everything this app copy tried to reach")
	}
	return writtenLog(ctx, r.clock, status.Sequence, read)
}

func (r *Runtime) sidecarLog(ctx context.Context, id, tail string, maxLog int64, tooLong string) (string, error) {
	rc, err := r.cli.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Tail: tail,
	})
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	defer func() { _ = rc.Close() }()
	body, err := io.ReadAll(io.LimitReader(rc, maxLog+1))
	if err != nil && !errors.Is(err, io.EOF) {
		return "", aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	if int64(len(body)) > maxLog {
		return "", errors.New(tooLong)
	}
	return stripDockerLogFraming(string(body)), nil
}

// writtenLogPatience is how long writtenLog waits for a line that was written.
const writtenLogPatience = 10 * time.Second

// writtenLog reads a sidecar's log until it holds the line with the number written, the
// last one the sidecar had printed when it was asked. Docker stores a line a moment after
// it was printed, so the last thing an app tried could be missing without a word.
func writtenLog(ctx context.Context, clk clock.Clock, written uint64, read func() (string, error)) (string, error) {
	deadline := clk.Now().Add(writtenLogPatience)
	for {
		body, err := read()
		if err != nil {
			return "", err
		}
		last := lastWritten(body)
		if last >= written {
			return body, nil
		}
		if !clk.Now().Before(deadline) {
			return "", fmt.Errorf("the network proxy of this app copy wrote %d lines and its log ends at line %d, so what the app tried to reach is not complete", written, last)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-clk.After(20 * time.Millisecond):
		}
	}
}

// lastWritten is the number of the last whole line the sidecar numbered.
func lastWritten(body string) uint64 {
	for body != "" {
		start := strings.LastIndexByte(strings.TrimRight(body, "\r\n"), '\n') + 1
		var line struct {
			Seq uint64 `json:"seq"`
		}
		if json.Unmarshal([]byte(body[start:]), &line) == nil && line.Seq > 0 {
			return line.Seq
		}
		body = body[:start]
	}
	return 0
}

// parseDecisions reads a decision log the sidecar was found and read for. Its
// answer is never nil: a log that was read and holds no decision is an empty,
// non-nil list, because every reader of it treats nil as a log that could not be
// read at all. The ssrf and side_effect families refuse to reach a verdict on
// nil, and MCP reports it as unavailable, so an application that made no
// outbound call was reported as one nobody could observe.
func parseDecisions(body []byte, limit int) ([]Decision, error) {
	out := []Decision{}
	for _, line := range strings.Split(stripDockerLogFraming(string(body)), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var d Decision
		if err := json.Unmarshal([]byte(line), &d); err != nil {
			// A malformed or truncated decision is missing evidence. The caller
			// must not report a clean egress check from a partial stream.
			return nil, fmt.Errorf("egress decision log contains incomplete JSON: %w", err)
		}
		if d.Event != "decision" {
			continue
		}
		if t, parseErr := time.Parse(time.RFC3339Nano, d.AtRaw); parseErr == nil {
			d.At = t
		}
		out = append(out, d)
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

// Message is one message the sidecar captured instead of sending.
type Message struct {
	Event    string   `json:"event"`
	AtRaw    string   `json:"at"`
	Seq      uint64   `json:"seq"`
	Provider string   `json:"provider"`
	Kind     string   `json:"kind"`
	From     string   `json:"from"`
	To       []string `json:"to"`
	Subject  string   `json:"subject"`
	Text     string   `json:"text"`
	HTML     string   `json:"html"`
	Links    []string `json:"links"`
	Code     string   `json:"code"`
	Host     string   `json:"host"`
	Path     string   `json:"path"`
}

// At returns the time the message was captured.
func (m Message) At() time.Time {
	t, _ := time.Parse(time.RFC3339Nano, m.AtRaw)
	return t
}

// Recipient returns the first recipient, which is what a workflow waits on.
func (m Message) Recipient() string {
	if len(m.To) == 0 {
		return ""
	}
	return m.To[0]
}

// Link returns the most likely link in the message, which is what an agent
// following a magic link needs.
func (m Message) Link() string {
	if len(m.Links) == 0 {
		return ""
	}
	return m.Links[0]
}

// Messages reads what the sidecar captured for an environment. As in Decisions, a
// negative limit asks for every message, and one that cannot be read is an error.
func (r *Runtime) Messages(ctx context.Context, envID string, limit int) ([]Message, error) {
	if limit < 0 {
		return r.allMessages(ctx, envID)
	}
	if limit == 0 {
		limit = 100
	}
	lines, _, err := r.sidecarLines(ctx, envID, strconv.Itoa(limit*4), messageLogLimit)
	if err != nil {
		return nil, err
	}
	return parseMessages(lines, limit), nil
}

func (r *Runtime) allMessages(ctx context.Context, envID string) ([]Message, error) {
	id := proxyName(envID)
	if _, err := r.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{}); cerrdefs.IsNotFound(err) {
		return nil, nil
	}
	body, err := r.wholeSidecarLog(ctx, id, "all", 64<<20, "the log of captured messages exceeds the 64 MiB inspection limit")
	if err != nil {
		return nil, err
	}
	out := []Message{}
	for _, line := range sidecarLinesFrom([]byte(body)) {
		var kind struct {
			Event string `json:"event"`
		}
		if err := json.Unmarshal([]byte(line), &kind); err != nil {
			return nil, fmt.Errorf("the log of captured messages contains incomplete JSON: %w", err)
		}
		if kind.Event != "message" {
			continue
		}
		var m Message
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			return nil, fmt.Errorf("a captured message cannot be read: %w", err)
		}
		out = append(out, m)
	}
	return out, nil
}

// messageLogLimit bounds how much sidecar log one message read takes.
const messageLogLimit = 32 << 20

// recordingLogLimit bounds how much sidecar log a recording read takes. It is
// larger than a message read because a recording is a whole response, up to
// 256 KiB of it after escaping, and 200 of them per host can fill the message
// limit before the list is complete.
const recordingLogLimit = 256 << 20

// Recording is one response the sidecar kept for af net record. Its body is
// already sanitized in the sidecar, before the line was written, so a reader of
// this value never sees a credential the sidecar removed.
type Recording struct {
	Event       string `json:"event"`
	AtRaw       string `json:"at"`
	Host        string `json:"host"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	Status      int    `json:"status"`
	ContentType string `json:"content_type"`
	Body        string `json:"body"`
	Truncated   bool   `json:"truncated"`
	BodyOmitted bool   `json:"body_omitted"`
}

// recordingPatience is how long Recordings waits for the next recording that has
// started. The sidecar cleans one at a time and gives each ten seconds.
const recordingPatience = 30 * time.Second

// Recordings reads the responses the sidecar kept for an environment, one per
// host, method, path and status. It answers an empty, non-nil list when the
// sidecar ran and kept none, and nil when there was no sidecar to read.
//
// An answer reaches the application before its copy is cleaned, so a recording
// can still be on its way when the log is read. This waits for it.
func (r *Runtime) Recordings(ctx context.Context, envID string) ([]Recording, error) {
	return allRecordings(ctx, r.clock, func() ([]string, error) {
		lines, overflow, err := r.sidecarLines(ctx, envID, "all", recordingLogLimit)
		if err == nil && overflow {
			// A cut log ends in a half line, which would read as corruption, so the
			// reason is said here rather than left to the parser.
			err = fmt.Errorf("egress recording log exceeds the %d MiB inspection limit", recordingLogLimit>>20)
		}
		return lines, err
	})
}

// allRecordings reads the log until every recording that started is in it. The
// patience starts again with each one that arrives.
func allRecordings(ctx context.Context, clk clock.Clock, read func() ([]string, error)) ([]Recording, error) {
	last, deadline := -1, time.Time{}
	for {
		lines, err := read()
		if err != nil {
			return nil, err
		}
		recs, missing, err := parseRecordings(lines)
		if err != nil || missing == 0 {
			return recs, err
		}
		if now := clk.Now(); len(recs) != last {
			last, deadline = len(recs), now.Add(recordingPatience)
		} else if !now.Before(deadline) {
			return nil, unfinishedRecordings(missing)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-clk.After(100 * time.Millisecond):
		}
	}
}

// unfinishedRecordings is the refusal to hand over a list that lacks something.
func unfinishedRecordings(missing int) error {
	what := "1 recorded response was"
	if missing != 1 {
		what = fmt.Sprintf("%d recorded responses were", missing)
	}
	return fmt.Errorf("%s never finished in the network proxy of this app copy, so the list is not complete; "+
		"send the request again after af down and af up", what)
}

// ParseRecordings reads recording lines from a sidecar log, the same way
// Recordings does, for a caller that already holds the log.
func ParseRecordings(body []byte) ([]Recording, error) {
	recs, missing, err := parseRecordings(sidecarLinesFrom(body))
	if err == nil && missing > 0 {
		return nil, unfinishedRecordings(missing)
	}
	return recs, err
}

// parseRecordings keeps the recording events and ignores every other kind of
// line. A malformed line is an error rather than a skipped one, for the reason
// parseDecisions gives: a recording that was silently lost is a fixture that
// quietly answers less than the service did. missing counts the recordings that
// were announced and are not there; an older sidecar announces none.
func parseRecordings(lines []string) (recs []Recording, missing int, err error) {
	if lines == nil {
		return nil, 0, nil
	}
	out := []Recording{}
	// Counted per number, because a sidecar that was restarted begins again at one
	// in the same log.
	pending := map[uint64]int{}
	for _, line := range lines {
		// The event is read first, so that a decision or a message that shares
		// a field name with a recording with another type is never decoded as
		// one.
		var kind struct {
			Event  string `json:"event"`
			Number uint64 `json:"number"`
		}
		if err := json.Unmarshal([]byte(line), &kind); err != nil {
			return nil, 0, fmt.Errorf("sidecar recording log contains incomplete JSON: %w", err)
		}
		if kind.Event == "recording_started" {
			pending[kind.Number]++
			missing++
			continue
		}
		if kind.Event != "recording" {
			continue
		}
		var rec Recording
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return nil, 0, fmt.Errorf("sidecar recording log contains incomplete JSON: %w", err)
		}
		if pending[kind.Number] > 0 {
			pending[kind.Number]--
			missing--
		}
		out = append(out, rec)
	}
	return out, missing, nil
}

// parseMessages keeps the two answers apart that its readers depend on: nil
// lines, meaning no sidecar was there to read, stay nil, and lines that were
// read but carry no message become an empty, non-nil list.
func parseMessages(lines []string, limit int) []Message {
	if lines == nil {
		return nil
	}
	out := []Message{}
	for _, line := range lines {
		var m Message
		if err := json.Unmarshal([]byte(line), &m); err != nil || m.Event != "message" {
			continue
		}
		out = append(out, m)
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// sidecarLines reads the tail of the sidecar's output. It reports overflow when
// the log was longer than maxBytes, so a caller that cannot use a cut log can
// say so instead of reading the cut as corruption.
func (r *Runtime) sidecarLines(ctx context.Context, envID, tail string, maxBytes int64) ([]string, bool, error) {
	id := proxyName(envID)
	if _, err := r.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{}); err != nil {
		if cerrdefs.IsNotFound(err) {
			// Nothing running is not an error. Somebody asking what arrived
			// before bringing the environment up should be told that, not
			// handed a Docker error.
			return nil, false, nil
		}
		return nil, false, aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	rc, err := r.cli.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Tail: tail,
	})
	if err != nil {
		return nil, false, aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	defer func() { _ = rc.Close() }()

	// One byte past the limit is read so that a log which is exactly at the
	// limit is told apart from one that was longer.
	body, err := io.ReadAll(io.LimitReader(rc, maxBytes+1))
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	if int64(len(body)) > maxBytes {
		return sidecarLinesFrom(body[:maxBytes]), true, nil
	}
	return sidecarLinesFrom(body), false, nil
}

// sidecarLinesFrom picks the JSON lines out of a sidecar log that was read. It
// answers an empty, non-nil list for a log with none, so a sidecar that was
// there and said nothing is never mistaken for one that was not there.
func sidecarLinesFrom(body []byte) []string {
	out := []string{}
	for _, line := range strings.Split(stripDockerLogFraming(string(body)), "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "{") {
			out = append(out, line)
		}
	}
	return out
}

// WaitForMessage blocks until a message arrives that matches, or the deadline
// passes.
//
// The polling interval is short because a workflow is blocked on this: an
// agent that signed up is standing still until the welcome email arrives, and
// every second of interval is a second added to every test that waits.
func (r *Runtime) WaitForMessage(
	ctx context.Context, envID string, match func(Message) bool, timeout time.Duration,
) (Message, error) {
	deadline := r.clock.Now().Add(timeout)
	seen := uint64(0)
	if existing, err := r.Messages(ctx, envID, 200); err == nil {
		for _, m := range existing {
			if m.Seq > seen {
				seen = m.Seq
			}
			// Checked before waiting, because the message often arrived
			// before anybody started waiting for it. A wait that only ever
			// looks forward is how a test flakes on a fast machine.
			if match(m) {
				return m, nil
			}
		}
	}
	for {
		select {
		case <-ctx.Done():
			return Message{}, ctx.Err()
		case <-r.clock.After(250 * time.Millisecond):
		}
		msgs, err := r.Messages(ctx, envID, 200)
		if err != nil {
			return Message{}, err
		}
		for _, m := range msgs {
			if m.Seq > seen && match(m) {
				return m, nil
			}
		}
		if !r.clock.Now().Before(deadline) {
			return Message{}, aferrors.Coded(aferrors.AFNET011,
				"match", "the filter", "timeout", timeout.Round(time.Second).String())
		}
	}
}

// Delivery is the result of sending a webhook into the environment.
type Delivery struct {
	// Service is the service that received it.
	Service string
	// URL is where it was delivered.
	URL string
	// Status is what the application answered.
	Status int
	// Body is the start of the response, which is where an application puts
	// the reason it rejected an event.
	Body string
	// RedirectsTo is where a 3xx leads: a path of the application's own without
	// its parameters, or words for an address that is not shown. Empty for any
	// other answer.
	RedirectsTo string
	// Duration is how long the application took.
	Duration time.Duration
}

// Deliver posts a signed event to a service inside the environment.
//
// It goes through the service's published address rather than into the
// network, because that is the same path the provider's own callback would
// take and it exercises whatever sits in front of the handler.
func (r *Runtime) Deliver(
	ctx context.Context, envID, service, path string, body []byte, headers map[string]string,
) (Delivery, error) {
	return r.Request(ctx, envID, service, http.MethodPost, path, body, headers, 0)
}

// Request sends one HTTP request to a service inside the environment, by the
// same published address a provider's callback takes.
//
// Deliver is the POST of it. A platform cron is a GET with a bearer header, and
// a route that answers 405 to a POST it was never meant to get said nothing
// about whether the schedule works.
func (r *Runtime) Request(
	ctx context.Context, envID, service, method, path string, body []byte, headers map[string]string,
	timeout time.Duration,
) (Delivery, error) {
	env, err := r.Status(ctx, envID)
	if err != nil {
		return Delivery{}, err
	}
	var target provider.RunningService
	for _, s := range env.Services {
		if s.URL == "" {
			continue
		}
		if service == "" || s.Name == service {
			target = s
			break
		}
	}
	if target.URL == "" {
		return Delivery{}, aferrors.Coded(aferrors.AFNET012,
			"service", orAny(service), "detail", "no service in this environment is reachable")
	}
	return r.requestTo(ctx, target, method, path, body, headers, timeout)
}

// requestTo sends the request, and a redirect is its answer, because the body and
// the headers are signed for this address and the application would choose who
// else gets them. Senders differ in production: Stripe counts a redirect as a
// failed delivery, Vercel does not follow one from a cron, and Slack follows a
// 301 or a 302.
func (r *Runtime) requestTo(
	ctx context.Context, target provider.RunningService, method, path string, body []byte,
	headers map[string]string, timeout time.Duration,
) (Delivery, error) {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	started := r.clock.Now()
	req, err := http.NewRequestWithContext(ctx, method, target.URL+path, bytes.NewReader(body))
	if err != nil {
		err = airgap.NoAnswer(err)
		return Delivery{}, aferrors.Wrap(err, aferrors.AFNET012,
			"service", target.Name, "detail", err.Error())
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	resp, err := airgap.SameOriginClient(airgap.SiteWebhookDelivery, timeout, 0).Do(req)
	if err != nil {
		err = airgap.NoAnswer(err)
		return Delivery{}, aferrors.Wrap(err, aferrors.AFNET012,
			"service", target.Name, "detail", err.Error())
	}
	defer func() { _ = resp.Body.Close() }()

	if to := redirectsTo(resp); to != "" {
		// Without the body: a framework writes the whole address into it.
		return Delivery{
			Service: target.Name, URL: target.URL + path, Status: resp.StatusCode,
			RedirectsTo: to, Duration: r.clock.Since(started),
		}, nil
	}

	// Bounded, because the interesting part of a rejection is the first line
	// and an application that answers with a whole HTML page should not fill
	// somebody's terminal with it.
	preview, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return Delivery{
		Service: target.Name, URL: target.URL + path, Status: resp.StatusCode,
		Body:     strings.TrimSpace(r.redactor.String(string(preview))),
		Duration: r.clock.Since(started),
	}, nil
}

func orAny(s string) string {
	if s == "" {
		return "any"
	}
	return s
}

// EnsureProxyImage builds the egress sidecar's image on the local Docker
// daemon if it is not already there, and returns its reference.
//
// Exported because the Kubernetes runtime needs the same image and cannot
// build it: it talks to an API server, not to a daemon, and the sidecar is
// compiled from source carried in this binary. So the engine builds it here,
// on the machine that ran af, and hands the reference to whichever runtime is
// going to place it. A cluster that has no access to this machine's daemon
// gets the reference from configuration instead, which is the same path an air
// gapped install uses.
func (r *Runtime) EnsureProxyImage(ctx context.Context, progress func(string)) (string, error) {
	if progress == nil {
		progress = func(string) {}
	}
	if err := r.ensureProxyImage(ctx, progress); err != nil {
		return "", err
	}
	return proxyimage.Tag(), nil
}

// proxyConfig is the sidecar's whole configuration for one environment.
//
// A function of its arguments with no daemon in it, so that a test can read
// what the sidecar will be told without starting one. Everything the sidecar
// enforces arrives through this value, which makes a field left out of it a
// control that silently does not exist. It takes the specification whole for
// that reason: handed the fields one at a time, as it used to be, a caller can
// drop one and nothing notices.
func proxyConfig(
	spec provider.EnvSpec,
	subnet string,
	serviceNames []string,
	ca *envcert.Authority,
) sidecarConfig {
	// Written in rather than baked into the image, so that editing a rule
	// rebuilds nothing and one image serves every environment on the machine.
	//
	// The subnet is passed rather than the address, because Docker does not
	// assign an address until the container starts, which is after this file
	// has to exist. The sidecar finds its own inside it.
	cfg := sidecarConfig{
		Egress: orEmptyEgress(spec.Egress),
		Subnet: subnet,
		// The emulator aliases are internal names, exactly as the datastore
		// names are and for exactly the same reason: the sidecar answers DNS
		// for the environment, and a name it answered for itself is a name it
		// could never forward to. Leaving them out would make the sidecar
		// resolve af-emu-localstack to its own address and forward the
		// request to itself, forever.
		Internal: emulatorAliases(append(
			append([]string{DatabaseAlias, ProxyAlias}, serviceNames...), spec.Datastores...), spec.Emulators),
		EnvID:          spec.EnvID,
		Emulators:      emulatorRoutes(spec.Emulators),
		DatabaseRoutes: spec.DatabaseRoutes,
		// The confinement to the environment's own tenant, beside the rules
		// and never inside them. Dropping this line leaves a sidecar that
		// enforces the manifest and lets a wildcard for the platform reach
		// production's project.
		HostScopes: spec.HostScopes,
	}
	if ca != nil {
		cfg.CACert, cfg.CAKey = ca.CertPEM, ca.KeyPEM.Reveal()
	}
	cfg.MockPacks = spec.MockPacks
	cfg.CodeNames, cfg.CodeValues = spec.CodeNames, spec.CodeValues
	if len(spec.SandboxCredentials) > 0 {
		cfg.Credentials = make(map[string]string, len(spec.SandboxCredentials))
		for name, value := range spec.SandboxCredentials {
			cfg.Credentials[name] = value.Reveal()
		}
	}
	return cfg
}
