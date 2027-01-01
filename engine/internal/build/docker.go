package build

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	dockerbuild "github.com/moby/moby/api/types/build"
	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// generatedDockerfile is where a buildpack's Dockerfile is placed inside the
// context.
//
// Under a dot directory so it cannot collide with anything in the repository,
// and named per service so two services building from one context do not
// overwrite each other's.
const generatedDockerfile = ".antifailure/Dockerfile"

// ImageRepo is where built service images live. One repository with the tag
// carrying the service and the content digest means docker images already
// lists them readably, and docker image rm already knows how to remove one.
const ImageRepo = "antifailure/service"

// Request is one service's build.
type Request struct {
	// Service is the manifest service name.
	Service string
	// Context is the files the build sees.
	Context *Context
	// Dockerfile is generated content to inject. Empty means the build uses a
	// file already in the context.
	Dockerfile string
	// DockerfilePath is the path within the context to build from, used when
	// Dockerfile is empty.
	DockerfilePath string
	// Target is the stage to stop at, for a multi stage Dockerfile.
	Target string
	// Args are build arguments.
	//
	// They are not secrets and are not treated as such: a build argument ends
	// up in the image history, where anyone who can pull the image can read
	// it. A build that needs a credential gets it through a mount, not here.
	Args map[string]string
	// EnvID labels the image, so teardown and the leak detector can find it.
	EnvID string
	// Progress receives build output a line at a time, already redacted.
	Progress func(line string)
	// Notice receives what the builder decided, such as a fall back to another
	// builder. It is separate from Progress because the terminal hides build
	// output unless verbose was asked for, and a fall back that only verbose
	// shows is a silent one. Nil sends it to Progress.
	Notice func(line string)
}

// notice says what the builder decided to whoever is listening.
func (r Request) notice(line string) {
	switch {
	case r.Notice != nil:
		r.Notice(line)
	case r.Progress != nil:
		r.Progress(line)
	}
}

// Result is what a build produced.
type Result struct {
	// Service is the manifest service name.
	Service string
	// ImageRef is the tag the image can be run by.
	ImageRef string
	// Cached is true when the image already existed and nothing was built.
	Cached bool
	// Duration is how long it took, zero when cached.
	Duration time.Duration
	// Log is the build output, redacted, kept for the failure report.
	Log []string
}

// Builder builds service images.
//
// It is an interface so that the plan can be exercised without a daemon, and
// so that a future remote builder is a package rather than a fork.
type Builder interface {
	Build(ctx context.Context, req Request) (Result, error)
	Close() error
}

// DockerBuilder builds with the local Docker daemon.
type DockerBuilder struct {
	cli      *client.Client
	clock    clock.Clock
	redactor *redact.Redactor
	// noCache forces a rebuild even when the tag exists, for af up --rebuild.
	noCache bool
	// buildKit is whether the daemon was asked for the modern builder.
	buildKit bool
	// whyOldBuilder is why it was not.
	whyOldBuilder string
	// cache is the Buildx cache and builder from the environment. The zero
	// value leaves every build as it was before caches existed.
	cache cacheConfig
	// buildxWaits replaces the package's buildxWaits in a test.
	buildxWaits []time.Duration
}

// DockerOptions configure the builder.
type DockerOptions struct {
	Clock    clock.Clock
	Redactor *redact.Redactor
	NoCache  bool
	// Getenv reads the process environment, for DOCKER_BUILDKIT. Nil uses the
	// real one.
	Getenv func(string) string
}

// NewDockerBuilder returns a builder talking to the local daemon.
func NewDockerBuilder(opts DockerOptions) (*DockerBuilder, error) {
	cli, err := dockerutil.Client()
	if err != nil {
		return nil, err
	}
	if opts.Clock == nil {
		opts.Clock = clock.New()
	}
	if opts.Redactor == nil {
		opts.Redactor = redact.New()
	}
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
	}
	cache, err := cacheConfigFromEnv(opts.Getenv)
	if err != nil {
		_ = cli.Close()
		return nil, err
	}
	b := &DockerBuilder{cli: cli, clock: opts.Clock, redactor: opts.Redactor, noCache: opts.NoCache, cache: cache}
	// buildKitPingWaits limits how long an interrupt during construction waits
	// for the daemon to answer.
	b.whyOldBuilder = whyOldBuilder(context.Background(), cli, opts.Getenv)
	b.buildKit = b.whyOldBuilder == ""
	return b, nil
}

// buildKitPingWaits bounds the question asked at construction, for each time it
// is asked. A daemon on a busy machine can need longer than the first one, and
// it still has the modern builder.
var buildKitPingWaits = []time.Duration{2 * time.Second, 10 * time.Second}

// whyOldBuilder decides which builder to ask the daemon for. It returns why that
// has to be the old one, or nothing when it is the modern one.
//
// Asked once, at construction, rather than per build, because the answer is a
// property of the daemon and a build should not pay for a round trip to learn
// something it already knew.
//
// DOCKER_BUILDKIT=0 is honoured because it is the escape hatch every Docker
// user already knows, and because a new builder needs one. Anything else,
// including the variable being unset, means "whatever the daemon says it has",
// which is what the docker CLI does.
func whyOldBuilder(ctx context.Context, cli *client.Client, getenv func(string) string) string {
	if v := getenv("DOCKER_BUILDKIT"); v == "0" || strings.EqualFold(v, "false") {
		return "DOCKER_BUILDKIT turns BuildKit off"
	}
	var ping client.PingResult
	var err error
	for _, wait := range buildKitPingWaits {
		asked, cancel := context.WithTimeout(ctx, wait)
		ping, err = cli.Ping(asked, client.PingOptions{})
		silent := asked.Err() != nil
		cancel()
		if err == nil || !silent || ctx.Err() != nil {
			break
		}
	}
	if err != nil {
		// The legacy builder is the safe answer when the daemon will not say.
		// It is slower and it is present on every daemon that has ever
		// existed, and a build that runs slowly is better than one that does
		// not run.
		return "Docker did not say whether it has BuildKit"
	}
	if ping.BuilderVersion != dockerbuild.BuilderBuildKit {
		return "Docker does not offer BuildKit"
	}
	return ""
}

// OldBuilderNotice says that builds use the old builder, and why. It is empty when
// they use BuildKit. The lifecycle prints it, because a silent fall back to the slow
// builder is a regression nobody would notice.
func (b *DockerBuilder) OldBuilderNotice() string {
	if b.whyOldBuilder == "" {
		return ""
	}
	return "this build uses Docker's old builder and will be slow, because " + b.whyOldBuilder
}

// Close releases the daemon connection.
func (b *DockerBuilder) Close() error { return b.cli.Close() }

// ImageRef returns the tag a request will produce.
//
// It is derived from everything that can change the image: the context digest,
// the Dockerfile, the target stage, and the build arguments. Two requests that
// agree on all of those produce the same image, so the second one is a lookup
// rather than a build. Leaving any of them out would mean serving a stale
// image after a change nobody could see.
func ImageRef(req Request) string {
	h := sha256.New()
	write := func(parts ...string) {
		for _, p := range parts {
			_, _ = io.WriteString(h, p)
			_, _ = h.Write([]byte{0})
		}
	}
	write("v1", req.Context.Digest, req.Dockerfile, req.DockerfilePath, req.Target)
	for _, k := range sortedKeys(req.Args) {
		write(k, req.Args[k])
	}
	return fmt.Sprintf("%s:%s-%s", ImageRepo, sanitizeTag(req.Service), hex.EncodeToString(h.Sum(nil))[:16])
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// sanitizeTag keeps a service name to what a Docker tag allows.
func sanitizeTag(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '.', r == '_':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + 32)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-._")
	if out == "" {
		return "service"
	}
	if len(out) > 100 {
		out = out[:100]
	}
	return out
}

// Build produces an image for one service.
func (b *DockerBuilder) Build(ctx context.Context, req Request) (Result, error) {
	if req.Context == nil {
		return Result{}, aferrors.Coded(aferrors.AFBLD010, "service", req.Service, "path", "its folder")
	}
	ref := ImageRef(req)
	res := Result{Service: req.Service, ImageRef: ref}

	if !b.noCache {
		if _, err := b.cli.ImageInspect(ctx, ref); err == nil {
			res.Cached = true
			return res, nil
		}
	}

	dockerfilePath := req.DockerfilePath
	var extra map[string]string
	if req.Dockerfile != "" {
		dockerfilePath = generatedDockerfile + "." + sanitizeTag(req.Service)
		extra = map[string]string{dockerfilePath: req.Dockerfile}
	}
	if dockerfilePath == "" {
		dockerfilePath = "Dockerfile"
	}

	args := make(map[string]*string, len(req.Args))
	for k, v := range req.Args {
		args[k] = &v
	}

	started := b.clock.Now()
	opts := client.ImageBuildOptions{
		Tags:        []string{ref},
		Dockerfile:  dockerfilePath,
		Target:      req.Target,
		BuildArgs:   args,
		Remove:      true,
		ForceRemove: true,
		NoCache:     b.noCache,
		PullParent:  false,
		Labels:      dockerutil.Managed(dockerutil.KindService, req.EnvID, started),
	}

	// Only the Buildx CLI can read or write a cache, so a build that names one
	// goes there before the daemon API. If Buildx cannot be used the build
	// still runs on the daemon, without the cache, and the operator is told.
	directTried := false
	var dockerPath string
	var missing error
	if usesBuildxDirectly(b.cache) {
		directTried = true
		dockerPath, missing = b.buildxAvailable(ctx)
		if missing == nil {
			if done, buildxErr := b.buildWithBuildx(ctx, req, opts, extra, ref, &res, started, dockerPath); done {
				return res, buildxErr
			}
		}
		if ctx.Err() != nil {
			return res, b.startFailure(ctx.Err(), req)
		}
		if errors.Is(missing, errBuildxSilent) {
			req.notice(cacheNotUsedNotice + ", because Docker did not answer in time when asked for Buildx")
		} else {
			req.notice(cacheNotUsedNotice)
		}
	}

	log, buildErr, err := b.attempt(ctx, req, opts, extra, b.buildKit)
	if err == nil && b.buildKit && needsSession(buildErr) {
		// A plain Linux daemon requires a BuildKit session. The Docker CLI
		// knows how to open one, and can read the same bounded tar context this
		// builder already sent. If Buildx is unavailable or its setup fails,
		// the slower legacy builder remains the safety net. A build that already
		// tried Buildx above is not sent to it again.
		if !directTried {
			dockerPath, missing = b.buildxAvailable(ctx)
		}
		if !directTried && missing == nil {
			if req.Progress != nil {
				req.Progress("BuildKit needs a session; building with Docker Buildx")
			}
			if done, buildxErr := b.buildWithBuildx(ctx, req, opts, extra, ref, &res, started, dockerPath); done {
				return res, buildxErr
			}
		}
		if ctx.Err() != nil {
			return res, b.startFailure(ctx.Err(), req)
		}
		if errors.Is(missing, errBuildxSilent) {
			req.notice(buildxSilentNotice)
		} else {
			req.notice(sessionFallbackNotice)
		}
		log, buildErr, err = b.attempt(ctx, req, opts, extra, false)
	}
	if err != nil {
		return res, b.startFailure(err, req)
	}

	res.Log = log
	res.Duration = b.clock.Since(started)
	if buildErr != nil && ctx.Err() != nil {
		return res, stopped(ctx.Err(), req, res.Duration, log)
	}
	if buildErr != nil {
		return res, buildFailure(buildErr, req, res.Duration.Round(time.Second).String(), log...)
	}
	return res, nil
}

// buildWithBuildx runs the build through the Buildx CLI. It reports done when
// the build has a final answer for the caller: a built image, or a Dockerfile
// error. A CLI or load problem reports not done, so the daemon may still try.
func (b *DockerBuilder) buildWithBuildx(
	ctx context.Context, req Request, opts client.ImageBuildOptions,
	extra map[string]string, ref string, res *Result, started time.Time, dockerPath string,
) (bool, error) {
	log, buildErr, err := b.attemptBuildx(ctx, dockerPath, req, opts, extra, ref)
	if ctx.Err() != nil && lastStep(log) != "" {
		res.Log = log
		res.Duration = b.clock.Since(started)
		return true, stopped(ctx.Err(), req, res.Duration, log)
	}
	if err != nil {
		// A CLI infrastructure failure must not break a build the daemon's
		// legacy builder could still complete.
		return false, nil
	}
	res.Log = log
	res.Duration = b.clock.Since(started)
	if buildErr != nil {
		return true, buildFailure(buildErr, req, res.Duration.Round(time.Second).String(), log...)
	}
	if _, inspectErr := b.cli.ImageInspect(ctx, ref); inspectErr == nil {
		return true, nil
	}
	// A successful exit with no loaded image is not a result either.
	return false, nil
}

// startFailure reports an error returned before Docker opened the response
// stream. Result has no log on this path, so AF-BLD-001 cannot tell the reader
// to inspect one. A permanent endpoint refusal and a request that was
// cancelled or interrupted need different retry guidance.
//
// The endpoint's text can contain a credential. Redact it once here, before it
// reaches the normal message, the wrapped error, JSON output, or an event.
func (b *DockerBuilder) startFailure(err error, req Request) error {
	raw := err.Error()
	code := aferrors.AFBLD007
	if cerrdefs.IsInvalidArgument(err) ||
		cerrdefs.IsNotFound(err) ||
		cerrdefs.IsUnauthorized(err) ||
		cerrdefs.IsPermissionDenied(err) ||
		cerrdefs.IsNotImplemented(err) ||
		strings.Contains(raw, "Cannot locate specified Dockerfile") {
		code = aferrors.AFBLD006
	}

	detail := b.redactor.String(raw)
	cause := sanitizedBuildCause{message: detail, original: err}
	return aferrors.Wrap(cause, code, "service", req.Service, "detail", detail)
}

// stopped reports a build that was cancelled, or ran out of time, after it had begun. A
// build that is slow says nothing wrong in its log, so the step it was in is the answer to
// what took so long.
func stopped(err error, req Request, after time.Duration, log []string) error {
	step := lastStep(log)
	if step == "" {
		step = "before its first step"
	} else {
		step = "in this step: " + step
	}
	e := aferrors.Wrap(err, aferrors.AFBLD007, "service", req.Service,
		"duration", after.Round(time.Second).String(), "detail", step)
	e.Entry.Message = "The build for {service} was stopped after {duration}, {detail}"
	e.Entry.NextStep = "Run 'af up' again if you stopped it. If it ran out of time, look at what that step downloads or builds."
	return e
}

// buildStep is the first line of a step: "#5 [build 1/5] FROM golang:1.23" from BuildKit,
// or "Step 1/5 : FROM golang:1.23" from Docker's old builder.
var buildStep = regexp.MustCompile(`^(?:(#\d+) \[|Step \d+/\d+ : )`)

// lastStep is the step a build was in when its log ended, and how far that step had come
// if it said so. Steps run beside each other, so the last line can belong to an earlier one.
func lastStep(log []string) string {
	last := ""
	for i := len(log) - 1; i >= 0; i-- {
		line := strings.TrimSpace(log[i])
		m := buildStep.FindStringSubmatch(line)
		if number, _, _ := strings.Cut(line, " "); last == "" && strings.HasPrefix(number, "#") {
			last = line
		}
		if m == nil {
			continue
		}
		number, said, _ := strings.Cut(last, " ")
		switch {
		case m[1] == "" || last == line:
			return line
		case number == m[1]:
			return line + " (" + said + ")"
		}
	}
	return last
}

// sanitizedBuildCause keeps cancellation identity without making the
// original text reachable through the error chain. It deliberately does not
// implement Unwrap. Verbose and JSON output both render Error, which returns
// only the redacted message.
type sanitizedBuildCause struct {
	message  string
	original error
}

func (e sanitizedBuildCause) Error() string { return e.message }

func (e sanitizedBuildCause) Is(target error) bool {
	return errors.Is(e.original, target)
}

// buildFailure names build.context when the build ran from the repository root
// over a Dockerfile that lives somewhere else.
//
// A Dockerfile at dashboard/Dockerfile is conventionally built with dashboard
// as its context, which is what 'docker build dashboard' does. af init reads
// the COPY lines and sets build.context when they settle it, but they do not
// always settle it, and a hand written manifest never had the benefit. When
// the guess is wrong the daemon reports a path that does not exist in the
// context, which reads as a broken Dockerfile rather than as one line of
// manifest. DockerfilePath is relative to the context, so a separator in it is
// exactly the condition: the Dockerfile is not at the root of what it is
// being built from.
func buildFailure(err error, req Request, duration string, log ...string) error {
	failure := classifyBuildFailure(err, req, duration)
	reason := strings.TrimSpace(err.Error())
	for _, line := range log {
		if diagnostic.MatchString(line) && !dockerInstruction.MatchString(line) && !strings.Contains(strings.ToLower(line), "warning:") {
			reason = strings.TrimSpace(line)
			break
		}
	}
	if exit127.MatchString(err.Error()) || exit127.MatchString(reason) {
		if program := dockerutil.MissingProgram(strings.Join(log, "\n")); program != "" {
			reason = "The shell could not find " + program + ". It exited with code 127."
		}
	}
	if reason != "" {
		failure.Entry.Message = "The build for {service} failed after {duration}. {reason}"
		failure.Fields["reason"] = reason
		switch {
		case strings.Contains(reason, "VCS status") || strings.Contains(reason, "not a git repository"):
			failure.Entry.NextStep = "Check that the build context contains the Git metadata the build reads."
		case strings.Contains(reason, "exec format error"):
			failure.Entry.NextStep = "Choose a base image built for the Docker host's CPU architecture."
		case strings.Contains(reason, "EBADENGINE"):
			failure.Entry.NextStep = "Use a Node version supported by the package named in this error."
		case strings.Contains(reason, "ERR_PNPM_TARBALL_HTTP_STATUS"):
			failure.Entry.NextStep = "Check that the package registry serves the version pinned in the lockfile."
		case failure.Code() == aferrors.AFBLD001:
			failure.Entry.NextStep = "Fix the failing build step shown above and run af up again."
		}
	}
	if req.Context != nil {
		detail := strings.Join(log, "\n") + "\n" + err.Error() + "\n" + reason
		if hint := missingInput(req.Context, detail); hint != "" {
			failure.Entry.NextStep = hint
		} else if name := absentCopySource(req, detail); name != "" {
			failure.Fields["reason"] = fmt.Sprintf("The Dockerfile copies `%s`, which is not in the repository. Something else has to build it first.", name)
			failure.Entry.NextStep = "Run the project's build step before af up, or choose a Dockerfile that builds from source."
		}
	}
	return failure
}

var exit127 = regexp.MustCompile(`(?i)\b(?:exit(?: code| status)?|code):? 127\b`)
var missingCopy = regexp.MustCompile(`can't copy ['"]([\w.-]+)['"]: doesn't exist`)
var missingOutput = regexp.MustCompile(`["']/(build|dist)/?["']: not found`)
var missingEmbed = regexp.MustCompile(`([\w.-]+)/[\w.-]+\.go:\d+:\d+: pattern (build|dist)/\*: no matching files found`)
var beforeDocker = regexp.MustCompile(`^((?:npm|pnpm|yarn|bun) run (build[\w:-]*)) && docker (?:buildx )?build `)

func missingInput(c *Context, log string) string {
	if match := missingCopy.FindStringSubmatch(log); match != nil && !c.Has(match[1]) && c.Has(".dockerignore") {
		if info, err := os.Stat(filepath.Join(c.Root, match[1])); err == nil && info.Mode().IsRegular() {
			return match[1] + " is on disk but was left out of the build. Check .dockerignore."
		}
	}
	var dir, output string
	if match := missingEmbed.FindStringSubmatch(log); match != nil {
		dir, output = match[1], match[2]
	} else if match := missingOutput.FindStringSubmatch(log); match != nil {
		output = match[1]
	} else if strings.Contains(log, "tar: dist: Cannot stat: No such file or directory") {
		output = "dist"
	} else {
		return ""
	}
	file := at(dir, "package.json")
	raw, _ := c.Read(file)
	var pkg struct{ Scripts map[string]string }
	if json.Unmarshal(raw, &pkg) != nil {
		return ""
	}
	var step string
	for _, script := range pkg.Scripts {
		if match := beforeDocker.FindStringSubmatch(script); match != nil && pkg.Scripts[match[2]] != "" {
			if step != "" && step != match[1] {
				return ""
			}
			step = match[1]
		}
	}
	if step != "" {
		return fmt.Sprintf("Docker needs %s. %s runs '%s' before Docker. Run that step first.", at(dir, output), file, step)
	}
	if pkg.Scripts["build"] != "" {
		for _, mgr := range nodeManagers {
			if c.Has(at(dir, mgr.lockfile)) {
				return fmt.Sprintf("The build needs %s. %s lists '%s run build'. Check that it makes this folder before you run af up.",
					at(dir, output), file, mgr.name)
			}
		}
	}
	return ""
}

var diagnostic = regexp.MustCompile(`(?i)(?:^|\s)(?:error:|error obtaining VCS status|fatal:|E: |npm (?:err!|error)|ERR_PNPM_|failed to |cannot find|unable to locate|exec format error)|: (?:not found|no such file|permission denied|exec format error)`)
var dockerInstruction = regexp.MustCompile(`(?i)(?:^|\] )(?:RUN|COPY|ADD|ENV|ARG)\s`)

func classifyBuildFailure(err error, req Request, duration string) *aferrors.Error {
	dir := path.Dir(req.DockerfilePath)
	if req.Dockerfile != "" || dir == "." || dir == "/" || dir == "" {
		return aferrors.Wrap(err, aferrors.AFBLD001,
			"service", req.Service, "duration", duration)
	}
	return aferrors.Wrap(err, aferrors.AFBLD005,
		"service", req.Service, "duration", duration,
		"dockerfile", req.DockerfilePath, "dir", dir)
}

// attempt runs one build and reads its stream.
//
// Two errors come back and they are different things. The first means Docker
// did not open a response stream, so there is no build log. It may be a
// permanent refusal or a temporary interruption. The second arrives inside
// the stream after the build ran, so the log is the evidence to read.
func (b *DockerBuilder) attempt(
	ctx context.Context,
	req Request,
	opts client.ImageBuildOptions,
	extra map[string]string,
	buildKit bool,
) (log []string, buildErr error, err error) {
	opts.Version = dockerbuild.BuilderV1
	if buildKit {
		opts.Version = dockerbuild.BuilderBuildKit
	} else {
		opts.BuildArgs = b.platformArgs(ctx, opts.BuildArgs)
	}

	resp, err := b.cli.ImageBuild(ctx, req.Context.tarWith(extra), opts)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	// Two languages, one endpoint. Which one the daemon answers in is decided
	// by the version asked for above, so the reader is chosen by the same
	// flag rather than by sniffing the first document.
	read := b.stream
	if buildKit {
		read = b.streamBuildKit
	}
	log, buildErr = read(resp.Body, req.Progress)
	return log, buildErr, nil
}

const buildxSilentNotice = "Docker did not answer in time when asked for Buildx, so this build uses " +
	"Docker's old builder. It is slower and cannot run some Dockerfiles. The machine may be too busy: run it again when it has less to do"

const sessionFallbackNotice = "Docker Buildx is not installed or did not work, so this build uses " +
	"Docker's old builder. It is slower and cannot run some Dockerfiles. Install the Docker Buildx plugin to fix it"

// platformArgs adds the platform arguments that BuildKit sets by itself and the
// old builder leaves empty.
//
// A Dockerfile that downloads supercronic-linux-$TARGETARCH asked for
// supercronic-linux- on a machine with no Buildx, and failed on an address with
// a missing part. An argument the project set wins. A daemon that will not say
// what it runs on leaves the arguments as they were.
func (b *DockerBuilder) platformArgs(ctx context.Context, set map[string]*string) map[string]*string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	v, err := b.cli.ServerVersion(ctx, client.ServerVersionOptions{})
	if err != nil || v.Os == "" || v.Arch == "" {
		return set
	}
	out := map[string]*string{}
	for _, side := range []string{"TARGET", "BUILD"} {
		for name, value := range map[string]string{
			"OS": v.Os, "ARCH": v.Arch, "PLATFORM": v.Os + "/" + v.Arch,
		} {
			out[side+name] = &value
		}
	}
	for name, value := range set {
		out[name] = value
	}
	return out
}

// needsSession reports whether a build failed because BuildKit wanted a
// session that this client never opened.
//
// The daemon's /build endpoint runs BuildKit against a session, and the
// session is a separate gRPC stream the client is expected to open first: it
// is how registry credentials, secrets and SSH sockets reach the builder.
// Opening one means the buildkit session packages, which pull a dependency
// graph an order of magnitude larger than everything this binary uses to talk
// to Docker, including a Kubernetes client that would then have to be kept in
// step with the one the cluster runtime already pins.
//
// This is why the negotiation in whyOldBuilder is not enough on its own. The
// daemon's ping advertises BuildKit as the default builder, which is true and
// is what the CLI uses, and the CLI opens a session. So the ping is an honest
// answer to a question this client is asking slightly wrong, and there is no
// field on it that says "and you will need a session". It works on Docker
// Desktop and fails on a plain Linux dockerd, which is the worst possible
// split: every developer machine is fine and every CI runner is not.
//
// So the answer is to notice and build anyway. A first attempt costs the time
// to resolve one FROM line, which is the zero seconds this failed in on the
// runner, and what the user gets is a slower build rather than no build. The
// alternative is refusing to build on the one machine that matters most.
//
// Matched on the daemon's text because that is all there is: the message
// arrives as a plain string over HTTP with no code beside it.
func needsSession(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no active sessions")
}

// buildMessage is the daemon's streaming output.
type buildMessage struct {
	Stream string `json:"stream"`
	Status string `json:"status"`
	Error  string `json:"error"`
	Detail *struct {
		Message string `json:"message"`
	} `json:"errorDetail"`
}

// maxLoggedLines bounds what is kept from a build.
//
// A failing build can produce tens of thousands of lines, and the useful ones
// are at the end. Keeping everything would put a webpack log into a support
// bundle; keeping the tail keeps the error and the steps that led to it.
const maxLoggedLines = 400

// stream reads the daemon's output, redacting as it goes.
//
// Redaction happens here rather than at the call sites because a build log is
// the single most likely place for a secret to appear: an npm token in a
// registry URL, a connection string echoed by a migration, a key printed by a
// misconfigured script. Redacting at the writer means a missed call site
// cannot leak.
func (b *DockerBuilder) stream(r io.Reader, progress func(string)) ([]string, error) {
	dec := json.NewDecoder(r)
	var lines []string
	var buildErr error
	for {
		var msg buildMessage
		if err := dec.Decode(&msg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			// A truncated stream means the daemon went away mid build. The
			// lines gathered so far are still the best evidence available.
			return lines, err
		}
		text := msg.Stream
		if text == "" {
			text = msg.Status
		}
		for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			clean := b.redactor.String(line)
			if progress != nil {
				progress(clean)
			}
			lines = append(lines, clean)
			if len(lines) > maxLoggedLines {
				lines = lines[len(lines)-maxLoggedLines:]
			}
		}
		if msg.Error != "" || (msg.Detail != nil && msg.Detail.Message != "") {
			detail := msg.Error
			if msg.Detail != nil && msg.Detail.Message != "" {
				detail = msg.Detail.Message
			}
			// Appended to the log as well as recorded. The daemon sends the
			// failure in its own message with no stream text, so a log built
			// only from stream text ends at the last successful step and
			// omits the one line that says what went wrong.
			clean := b.redactor.String(detail)
			lines = append(lines, clean)
			if progress != nil {
				progress(clean)
			}
			// Recorded rather than returned immediately, so the rest of the
			// stream is drained. Closing early leaves the daemon holding the
			// build open.
			buildErr = errors.New(clean)
		}
	}
	return lines, buildErr
}

// tarWith returns the context archive with extra files appended.
//
// The archive is stored complete, so appending means dropping the two zero
// blocks that terminate it and writing the new entries in their place. Copying
// every entry through a fresh writer would be correct and would also copy a
// gigabyte of context to add four hundred bytes.
//
// So only the new entries are built, and the stored archive is read where it
// lies, followed by them. It used to be written into a new buffer first, which
// was the copy this is here to avoid, and the buffer then grew to take the
// entries: a 32 MiB context allocated 100 MiB to gain one Dockerfile, on every
// attempt the builder made.
func (c *Context) tarWith(extra map[string]string) io.Reader {
	if len(extra) == 0 {
		return c.Tar()
	}
	body := c.tarball
	const terminator = 2 * 512
	if len(body) >= terminator {
		body = body[:len(body)-terminator]
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, name := range sortedKeys(extra) {
		content := extra[name]
		// Errors here cannot happen for an in memory writer with a valid
		// header, and a partial archive would fail in the daemon with a
		// message about an unexpected EOF, so they are checked rather than
		// ignored.
		if err := tw.WriteHeader(&tar.Header{
			Name: name, Mode: 0o644, Size: int64(len(content)),
			ModTime: epoch, Format: tar.FormatPAX, Typeflag: tar.TypeReg,
		}); err != nil {
			return failingReader{err}
		}
		if _, err := io.WriteString(tw, content); err != nil {
			return failingReader{err}
		}
	}
	if err := tw.Close(); err != nil {
		return failingReader{err}
	}
	return io.MultiReader(bytes.NewReader(body), &buf)
}

type failingReader struct{ err error }

func (f failingReader) Read([]byte) (int, error) { return 0, f.err }

var missingLocalPath = regexp.MustCompile(`["']/([\w.-]+(?:/[\w.-]+)*)["']: not found`)
var copyInstruction = regexp.MustCompile(`(?im)^\s*COPY[ \t]+([^\r\n]+)`)

// A missing file inside a previous stage or a RUN is not a missing
// checkout artifact. Require the reported path in a local COPY as well.
func absentCopySource(req Request, log string) string {
	match := missingLocalPath.FindStringSubmatch(log)
	if match == nil {
		match = missingCopy.FindStringSubmatch(log)
	}
	if match == nil || path.Clean(match[1]) != match[1] || strings.HasPrefix(match[1], ".") || req.Context.Has(match[1]) {
		return ""
	}
	name := match[1]
	root, err := os.OpenRoot(req.Context.Root)
	if err != nil {
		return ""
	}
	defer func() { _ = root.Close() }()
	if _, err := root.Lstat(name); !os.IsNotExist(err) {
		return ""
	}
	body := req.Dockerfile
	if body == "" {
		raw, _ := req.Context.Read(orDefault(req.DockerfilePath, "Dockerfile"))
		body = string(raw)
	}
	for _, m := range copyInstruction.FindAllStringSubmatch(body, -1) {
		args := strings.Fields(m[1])
		if strings.Contains(strings.ToLower(m[1]), "--from=") || len(args) < 2 {
			continue
		}
		for _, src := range args[:len(args)-1] {
			if strings.TrimPrefix(src, "./") == name {
				return name
			}
		}
	}
	return ""
}
