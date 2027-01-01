package build

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// buildxWaits is how long Docker may take to say that it has Buildx, for each time it is
// asked. Without Buildx the build falls back to a builder that does not know newer
// Dockerfile commands, so a busy machine must not be taken for one that has no Buildx.
var buildxWaits = []time.Duration{10 * time.Second, time.Minute}

var (
	errNoBuildx     = errors.New("no Docker Buildx is installed that reaches the same Docker")
	errBuildxSilent = errors.New("no answer from Docker in time about Buildx")
)

// buildxAvailable returns the docker program whose Buildx can do the build. It asks again,
// with more time, when there was no answer. An answer is final.
func (b *DockerBuilder) buildxAvailable(ctx context.Context) (string, error) {
	path, err := exec.LookPath("docker")
	if err != nil {
		return "", errNoBuildx
	}
	waits := b.buildxWaits
	if waits == nil {
		waits = buildxWaits
	}
	for _, wait := range waits {
		probe, cancel := context.WithTimeout(ctx, wait)
		there := b.hasBuildx(probe, path)
		silent := probe.Err() != nil
		cancel()
		switch {
		case there:
			return path, nil
		case ctx.Err() != nil:
			return "", ctx.Err()
		case !silent:
			return "", errNoBuildx
		}
	}
	return "", errBuildxSilent
}

// hasBuildx asks only after the daemon refused a sessionless BuildKit
// call. Before handing the CLI a source archive, prove that its explicit host
// reaches the same daemon the engine will run images on. The CLI's selected
// context and Buildx builder are not evidence of that: either may be remote.
func (b *DockerBuilder) hasBuildx(ctx context.Context, path string) bool {
	cmd := exec.CommandContext(ctx, path, "buildx", "version")
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	cmd.Env = dockerBuildEnv()
	// WaitDelay bounds how long cmd.Wait waits for the copying goroutines
	// after the process exits. A grandchild of the CLI (a credential helper,
	// a buildx child) can hold the pipes open for ever, so without this an
	// interrupt would wait until the grandchild exits.
	cmd.WaitDelay = 2 * time.Second
	if cmd.Run() != nil {
		return false
	}
	info, err := b.cli.Info(ctx, client.InfoOptions{})
	if err != nil || info.Info.ID == "" {
		return false
	}
	cmd = exec.CommandContext(ctx, path, "--host", b.cli.DaemonHost(), "info", "--format", "{{.ID}}")
	cmd.Env = dockerBuildEnv()
	// WaitDelay bounds how long cmd.Wait waits for the copying goroutines
	// after the process exits. A grandchild of the CLI can hold the pipes
	// open for ever, so without this an interrupt would wait until the
	// grandchild exits.
	cmd.WaitDelay = 2 * time.Second
	cliID, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(cliID)) == info.Info.ID
}

// An explicit --host chooses the engine's endpoint; stripping context and
// builder selectors prevents a user's unrelated remote builder from receiving
// the build context. `docker build` (unlike `docker buildx build`) uses that
// daemon's bundled default builder when no builder override is supplied.
//
// Buildx asks git about the folder its context names, unless it is told not to
// with both of the last two. The context is a stream here, named "-", so the
// folder would be one of that name in the project, and git would take it for a
// repository if a clone made it look like one.
func dockerBuildEnv() []string {
	blocked := map[string]bool{
		"DOCKER_HOST": true, "DOCKER_CONTEXT": true,
		"DOCKER_DEFAULT_PLATFORM": true, "BUILDX_BUILDER": true,
		"BUILDKIT_HOST": true, "BUILDX_GIT_INFO": true, "BUILDX_GIT_LABELS": true,
	}
	var out []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !blocked[strings.ToUpper(key)] {
			out = append(out, entry)
		}
	}
	return append(out, "BUILDX_GIT_INFO=false", "BUILDX_GIT_LABELS=false")
}

// attemptBuildx sends the exact context tar and managed labels used by the
// daemon API. --load is essential: a successful build left only in a Buildx
// cache is not an image the environment can start or teardown can find.
//
// A cache is an optimisation, so a build that failed only because the cache
// could not be read or written is run once more without it. A Dockerfile
// failure is returned as it is and never repeated.
func (b *DockerBuilder) attemptBuildx(
	ctx context.Context, dockerPath string, req Request, opts client.ImageBuildOptions,
	extra map[string]string, ref string,
) (log []string, buildErr error, err error) {
	log, buildErr, err = b.runBuildx(ctx, dockerPath, req, opts, extra, ref, b.cache)
	if ctx.Err() != nil || !usesCache(b.cache) || (err == nil && buildErr == nil) || !cacheFailure(log) {
		return log, buildErr, err
	}
	if req.Progress != nil {
		req.notice(cacheNotUsedNotice)
	}
	// The builder is kept: only the cache is dropped, so the retry still runs
	// on the builder the operator chose.
	return b.runBuildx(ctx, dockerPath, req, opts, extra, ref, cacheConfig{builder: b.cache.builder})
}

// runBuildx runs one Buildx build with the given cache settings.
func (b *DockerBuilder) runBuildx(
	ctx context.Context, dockerPath string, req Request, opts client.ImageBuildOptions,
	extra map[string]string, ref string, cache cacheConfig,
) (log []string, buildErr error, err error) {
	args := buildxArgs(b.cli.DaemonHost(), req, opts, ref, cache)
	cmd := exec.CommandContext(ctx, dockerPath, args...)
	cmd.Env = dockerBuildEnv()
	cmd.Stdin = req.Context.tarWith(extra)
	output := &buildxOutput{redactor: b.redactor, progress: req.Progress}
	cmd.Stdout, cmd.Stderr = output, output
	// WaitDelay bounds how long cmd.Wait waits for the copying goroutines
	// after the process exits. A grandchild of the CLI (a credential helper,
	// a buildx child) can hold the pipes open for ever, so without this an
	// interrupt would wait until the grandchild exits.
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	output.flush()
	if ctx.Err() != nil {
		return output.lines, nil, ctx.Err()
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			if buildxSetupFailure(output.lines) {
				return output.lines, nil, err
			}
			return output.lines, err, nil
		}
		return output.lines, nil, err
	}
	return output.lines, nil, nil
}

// buildxArgs is the argv for one Buildx build. Without a builder or a cache it
// is the argv the CLI has always been given, byte for byte. A named builder
// selects `buildx build --builder`, and each cache spec becomes its own flag.
// The cache flags sit before the trailing "-", which tells the CLI to read the
// context from stdin, because a flag after it would be read as a path.
func buildxArgs(host string, req Request, opts client.ImageBuildOptions, ref string, cache cacheConfig) []string {
	args := []string{"--host", host}
	if cache.builder != "" {
		args = append(args, "buildx", "build", "--builder", cache.builder)
	} else {
		args = append(args, "build")
	}
	args = append(args, "--load", "--progress=plain", "--tag", ref, "--file", opts.Dockerfile)
	if opts.Target != "" {
		args = append(args, "--target", opts.Target)
	}
	if opts.NoCache {
		args = append(args, "--no-cache")
	}
	for _, key := range sortedKeys(opts.Labels) {
		args = append(args, "--label", key+"="+opts.Labels[key])
	}
	for _, key := range sortedKeys(req.Args) {
		args = append(args, "--build-arg", key+"="+req.Args[key])
	}
	for _, spec := range cache.from {
		args = append(args, "--cache-from", spec)
	}
	for _, spec := range cache.to {
		args = append(args, "--cache-to", spec)
	}
	return append(args, "-")
}

// CLI/builder setup failures and exits before any build step get a second try
// with the legacy daemon builder. A Dockerfile error is returned with its
// Buildx output instead of spending minutes rebuilding the same service.
func buildxSetupFailure(lines []string) bool {
	output := strings.ToLower(strings.Join(lines, "\n"))
	for _, message := range []string{
		"cannot connect to the docker daemon",
		"failed to initialize builder",
		"failed to bootstrap builder",
		"failed to find driver",
		"no builder instance found",
	} {
		if strings.Contains(output, message) {
			return true
		}
	}
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			return false
		}
	}
	// A CLI that exits before starting a build has not disproven the image;
	// the legacy daemon path is still able to try it.
	return true
}

const maxBuildxLineBytes = 1 << 20

// exec may copy stdout and stderr concurrently. Hold one line at a time, then
// redact before it reaches progress or the bounded failure-log tail. A line
// beyond 1 MiB is discarded whole, not printed in unredacted fragments.
type buildxOutput struct {
	mu       sync.Mutex
	partial  []byte
	dropping bool
	lines    []string
	redactor *redact.Redactor
	progress func(string)
}

func (w *buildxOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, value := range p {
		if value == '\n' {
			w.emit()
			continue
		}
		if w.dropping {
			continue
		}
		if len(w.partial) >= maxBuildxLineBytes {
			w.partial = nil
			w.dropping = true
			continue
		}
		w.partial = append(w.partial, value)
	}
	return len(p), nil
}

func (w *buildxOutput) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.partial) > 0 || w.dropping {
		w.emit()
	}
}

func (w *buildxOutput) emit() {
	line := "[build output line exceeded 1 MiB]"
	if !w.dropping {
		line = w.redactor.String(strings.TrimRight(string(w.partial), "\r"))
	}
	w.partial = nil
	w.dropping = false
	if line == "" {
		return
	}
	if len(w.lines) < maxLoggedLines {
		w.lines = append(w.lines, line)
	} else {
		copy(w.lines, w.lines[1:])
		w.lines[len(w.lines)-1] = line
	}
	if w.progress != nil {
		w.progress(line)
	}
}

var _ io.Writer = (*buildxOutput)(nil)
