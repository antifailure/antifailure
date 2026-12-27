package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// failsafe bounds every wait in these tests. It only ever fires when something
// is broken, so a passing run never depends on how long a wait takes.
const failsafe = 10 * time.Second

// progressLog collects the progress lines an orchestrator prints, under a lock
// because the concurrent builds print from several goroutines.
type progressLog struct {
	mu    sync.Mutex
	lines []string
}

func (p *progressLog) add(line string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lines = append(p.lines, line)
}

func (p *progressLog) snapshot() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.lines...)
}

// parallelManifest is a manifest of worker services, each with its own
// directory holding a Dockerfile, so every one of them takes the real build
// path up to the builder.
func parallelManifest(names ...string) string {
	var b strings.Builder
	b.WriteString("version: 1\nname: parallel\nservices:\n")
	for _, name := range names {
		fmt.Fprintf(&b, "  - name: %s\n    kind: worker\n    command: node %s.js\n    path: %s\n", name, name, name)
	}
	return b.String()
}

// parallelOrchestrator builds an orchestrator over a manifest whose services
// are each in a directory of their own, with fake as the builder. The progress
// lines it prints are returned alongside it.
func parallelOrchestrator(
	t *testing.T, manifestYAML string, parallel int, verbose bool,
	fake func(context.Context, build.Request) (build.Result, error),
) (*Orchestrator, *progressLog) {
	t.Helper()
	dir := t.TempDir()
	m := manifestYAML
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(m), 0o644))
	// Every service directory the manifest names gets a Dockerfile, so the
	// build can find one without a buildpack guess.
	for _, line := range strings.Split(m, "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "path: "); ok {
			require.NoError(t, os.MkdirAll(filepath.Join(dir, name), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, name, "Dockerfile"), []byte("FROM scratch\n"), 0o644))
		}
	}
	loaded, err := manifest.Load(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)

	log := &progressLog{}
	o, err := New(Options{
		Root: dir, Manifest: loaded, Branch: "feature/parallel",
		Clock: clock.New(), Redactor: redact.New(),
		Progress: log.add, Verbose: verbose,
	})
	require.NoError(t, err)
	o.buildWith = fake
	o.buildParallel = parallel
	return o, log
}

type buildsOut struct {
	specs         []provider.ServiceSpec
	built, cached int
	err           error
}

// buildsAsync runs buildServices in its own goroutine and returns the channel
// its result arrives on, so a test can gate the builds and still time out.
func buildsAsync(ctx context.Context, o *Orchestrator, provided []string) <-chan buildsOut {
	done := make(chan buildsOut, 1)
	go func() {
		specs, built, cached, err := o.buildServices(ctx, &session{}, provided, nil)
		done <- buildsOut{specs: specs, built: built, cached: cached, err: err}
	}()
	return done
}

func waitBuilds(t *testing.T, done <-chan buildsOut) buildsOut {
	t.Helper()
	select {
	case out := <-done:
		return out
	case <-time.After(failsafe):
		t.Fatal("buildServices did not return")
		return buildsOut{}
	}
}

func specNames(specs []provider.ServiceSpec) []string {
	names := make([]string, 0, len(specs))
	for _, s := range specs {
		names = append(names, s.Name)
	}
	return names
}

// a. The builds finish in the reverse of manifest order. The specs, and the
// counts, still come out in manifest order.
func TestBuildParallel_ResultsFollowManifestNotCompletion(t *testing.T) {
	t.Parallel()
	gates := map[string]chan struct{}{
		"alpha": make(chan struct{}), "beta": make(chan struct{}), "gamma": make(chan struct{}),
	}
	finished := make(chan string, 3)
	o, _ := parallelOrchestrator(t, parallelManifest("alpha", "beta", "gamma"), 0, false,
		func(_ context.Context, req build.Request) (build.Result, error) {
			<-gates[req.Service]
			finished <- req.Service
			res := build.Result{Service: req.Service, ImageRef: "img/" + req.Service}
			// beta is an image that was already built, so it counts as cached.
			res.Cached = req.Service == "beta"
			return res, nil
		})
	done := buildsAsync(context.Background(), o, nil)

	var completion []string
	for _, name := range []string{"gamma", "beta", "alpha"} {
		gates[name] <- struct{}{}
		completion = append(completion, <-finished)
	}
	require.Equal(t, []string{"gamma", "beta", "alpha"}, completion, "the builds did not finish in reverse")

	out := waitBuilds(t, done)
	require.NoError(t, out.err)
	require.Equal(t, []string{"alpha", "beta", "gamma"}, specNames(out.specs))
	require.Equal(t, "img/alpha", out.specs[0].Image)
	require.Equal(t, "img/gamma", out.specs[2].Image)
	require.Equal(t, 2, out.built)
	require.Equal(t, 1, out.cached)
}

// b. A fails while B is running. B is stopped by the cancelled context, and
// buildServices does not return until B's goroutine has ended.
func TestBuildParallel_FirstRealErrorCancelsSiblingsAndWaits(t *testing.T) {
	t.Parallel()
	errAlpha := errors.New("alpha build broke")
	var live atomic.Int32
	var betaSawCancel atomic.Bool
	betaStarted := make(chan struct{})
	o, _ := parallelOrchestrator(t, parallelManifest("alpha", "beta"), 0, false,
		func(ctx context.Context, req build.Request) (build.Result, error) {
			if req.Service == "alpha" {
				<-betaStarted
				return build.Result{}, errAlpha
			}
			live.Add(1)
			defer live.Add(-1)
			close(betaStarted)
			<-ctx.Done()
			betaSawCancel.Store(true)
			return build.Result{}, ctx.Err()
		})
	out := waitBuilds(t, buildsAsync(context.Background(), o, nil))

	require.ErrorIs(t, out.err, errAlpha)
	require.False(t, errors.Is(out.err, context.Canceled), "the sibling's cancellation was returned instead of the failure")
	require.True(t, betaSawCancel.Load(), "beta was not cancelled when alpha failed")
	require.Equal(t, int32(0), live.Load(), "beta was still running when buildServices returned")
	require.Nil(t, out.specs)
}

// c. Two services fail, and the one that fails first in time is the later one
// in the manifest. The error is the earlier one's.
func TestBuildParallel_ReturnsTheEarliestManifestFailure(t *testing.T) {
	t.Parallel()
	errAlpha := errors.New("alpha build broke")
	errBeta := errors.New("beta build broke")
	betaFailed := make(chan struct{})
	alphaStarted := make(chan struct{})
	o, _ := parallelOrchestrator(t, parallelManifest("alpha", "beta"), 0, false,
		func(_ context.Context, req build.Request) (build.Result, error) {
			if req.Service == "beta" {
				// Beta fails only once alpha is inside its build. Without this
				// a slow goroutine start lets beta's failure cancel alpha
				// before it ever runs, and then alpha has no error to return.
				<-alphaStarted
				defer close(betaFailed)
				return build.Result{}, errBeta
			}
			close(alphaStarted)
			// alpha fails only after beta has, so the chronological first
			// failure is beta's and the manifest's first is alpha's.
			<-betaFailed
			return build.Result{}, errAlpha
		})
	out := waitBuilds(t, buildsAsync(context.Background(), o, nil))

	require.ErrorIs(t, out.err, errAlpha)
	require.False(t, errors.Is(out.err, errBeta), "the chronologically first failure was returned")
}

// d. The concurrency bound. The first builds block on a gate, so every build
// that is allowed to run is running at the same time before the gate opens.
func TestBuildParallel_BoundsConcurrentBuilds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		parallel int
		want     int
	}{
		{"explicit bound of two", 2, 2},
		{"zero means the default of four", 0, 4},
	}
	names := []string{"s1", "s2", "s3", "s4", "s5"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			running, maxRunning := 0, 0
			started := make(chan string, len(names))
			gate := make(chan struct{})
			o, _ := parallelOrchestrator(t, parallelManifest(names...), tc.parallel, false,
				func(_ context.Context, req build.Request) (build.Result, error) {
					mu.Lock()
					running++
					if running > maxRunning {
						maxRunning = running
					}
					mu.Unlock()
					started <- req.Service
					<-gate
					mu.Lock()
					running--
					mu.Unlock()
					return build.Result{ImageRef: "img/" + req.Service}, nil
				})
			done := buildsAsync(context.Background(), o, nil)

			for i := 0; i < tc.want; i++ {
				select {
				case <-started:
				case <-time.After(failsafe):
					t.Fatalf("only %d of the %d allowed builds started", i, tc.want)
				}
			}
			// Passing code never sends a build past the bound, so this window can
			// only ever catch a broken bound. A builder that ran over the bound
			// would have started one more by now.
			select {
			case extra := <-started:
				t.Fatalf("build %s started beyond the bound of %d", extra, tc.want)
			case <-time.After(200 * time.Millisecond):
			}
			close(gate)

			out := waitBuilds(t, done)
			require.NoError(t, out.err)
			require.Len(t, out.specs, len(names))
			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, tc.want, maxRunning)
		})
	}
}

// e. The caller's context is cancelled in the middle of the builds. The error
// is the context's, and nothing is still running when the call returns.
func TestBuildParallel_ParentCancelledMidBuild(t *testing.T) {
	t.Parallel()
	var live atomic.Int32
	started := make(chan struct{}, 2)
	o, _ := parallelOrchestrator(t, parallelManifest("alpha", "beta"), 0, false,
		func(ctx context.Context, _ build.Request) (build.Result, error) {
			live.Add(1)
			defer live.Add(-1)
			started <- struct{}{}
			<-ctx.Done()
			return build.Result{}, ctx.Err()
		})
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := buildsAsync(parent, o, nil)

	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(failsafe):
			t.Fatal("the builds did not start")
		}
	}
	cancel()
	out := waitBuilds(t, done)

	require.ErrorIs(t, out.err, context.Canceled)
	require.Equal(t, int32(0), live.Load(), "a build was still running when buildServices returned")
	require.Equal(t, 0, out.built+out.cached, "a cancelled build was counted as completed")
	require.Nil(t, out.specs)
}

// f. A failed build's log comes out as one block. Another build prints lines
// while the failed one is dumping its log, and none of them land inside it.
func TestBuildParallel_FailureLogStaysContiguous(t *testing.T) {
	t.Parallel()
	errX := errors.New("xray build broke")
	yankeeStarted := make(chan struct{})
	var o *Orchestrator
	log := &progressLog{}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"),
		[]byte(parallelManifest("xray", "yankee")), 0o644))
	for _, name := range []string{"xray", "yankee"} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, name), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name, "Dockerfile"), []byte("FROM scratch\n"), 0o644))
	}
	loaded, err := manifest.Load(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)
	o, err = New(Options{
		Root: dir, Manifest: loaded, Branch: "feature/parallel",
		Clock: clock.New(), Redactor: redact.New(), Progress: log.add,
	})
	require.NoError(t, err)
	o.buildWith = func(_ context.Context, req build.Request) (build.Result, error) {
		if req.Service == "xray" {
			<-yankeeStarted
			return build.Result{Log: []string{"xray log 1", "xray log 2", "xray log 3", "xray log 4"}}, errX
		}
		close(yankeeStarted)
		// Yankee keeps printing while xray's failure is reported.
		for i := 0; i < 200; i++ {
			o.say(fmt.Sprintf("yankee line %d", i))
		}
		return build.Result{ImageRef: "img/yankee"}, nil
	}
	out := waitBuilds(t, buildsAsync(context.Background(), o, nil))
	require.ErrorIs(t, out.err, errX)

	lines := log.snapshot()
	at := -1
	for i, line := range lines {
		if line == "xray log 1" {
			at = i
			break
		}
	}
	require.GreaterOrEqual(t, at, 0, "xray's log was not printed")
	require.Less(t, at+3, len(lines))
	require.Equal(t, []string{"xray log 1", "xray log 2", "xray log 3", "xray log 4"}, lines[at:at+4],
		"the failed build's log was split by another build's output")
}

// g. A cron and a datastore provided service print their lines in manifest
// order before any build starts, and are not among the specs.
func TestBuildServices_SkippedServicesSayTheirLinesFirst(t *testing.T) {
	t.Parallel()
	const manifestYAML = `
version: 1
name: skips
services:
  - name: web
    kind: worker
    command: node web.js
    path: web
  - name: tick
    kind: cron
    schedule: "* * * * *"
    health_path: /tick
  - name: store
    kind: worker
    command: node store.js
    path: store
`
	o, log := parallelOrchestrator(t, manifestYAML, 0, false, nil)
	// A build records its start in the same log, so the order of the skip
	// lines against the builds can be read off one sequence.
	o.buildWith = func(_ context.Context, req build.Request) (build.Result, error) {
		o.say("BUILD " + req.Service)
		return build.Result{ImageRef: "img/" + req.Service}, nil
	}
	out := waitBuilds(t, buildsAsync(context.Background(), o, []string{"store"}))
	require.NoError(t, out.err)
	require.Equal(t, []string{"web"}, specNames(out.specs))

	lines := log.snapshot()
	require.GreaterOrEqual(t, len(lines), 3)
	require.Contains(t, lines[0], "af cron run tick", "the cron line is not first")
	require.Contains(t, lines[1], "the environment provides store as a datastore", "the datastore line is not second")
	// buildOneFrom announces a build before the builder runs, so the line it
	// prints first is not the builder's own. What matters is that every build
	// line comes after both skip lines.
	build := -1
	for i, line := range lines {
		if line == "BUILD web" {
			build = i
		}
	}
	require.Greater(t, build, 1, "a build started before the skip lines were printed")
}

// h. With verbose on, a line from the build reaches the terminal with the
// service's name in front of it.
func TestBuildParallel_VerboseLinesAreNamed(t *testing.T) {
	t.Parallel()
	o, log := parallelOrchestrator(t, parallelManifest("web"), 0, true,
		func(_ context.Context, req build.Request) (build.Result, error) {
			req.Progress("step one")
			return build.Result{ImageRef: "img/web"}, nil
		})
	out := waitBuilds(t, buildsAsync(context.Background(), o, nil))
	require.NoError(t, out.err)

	lines := log.snapshot()
	require.Contains(t, lines, "web: step one")
	require.NotContains(t, lines, "step one", "the verbose line reached the terminal without its service")
}

func TestOptionalBuild(t *testing.T) {
	for _, which := range []string{"side", "main", "both"} {
		t.Run(which, func(t *testing.T) {
			body := strings.Replace(parallelManifest("side", "main"), "path: side", "path: side\n    optional: true", 1)
			body = strings.Replace(body, "kind: worker\n    command: node main.js", "kind: web\n    port: 8080", 1)
			started, sideDone := make(chan struct{}), make(chan struct{})
			o, _ := parallelOrchestrator(t, body, 2, false, func(ctx context.Context, req build.Request) (build.Result, error) {
				if req.Service == "side" {
					<-started
					defer close(sideDone)
					if which != "main" {
						return build.Result{}, errors.New("missing sample")
					}
					return build.Result{ImageRef: "extra"}, nil
				}
				close(started)
				<-sideDone
				if which != "side" {
					return build.Result{}, errors.New("main broke")
				}
				return build.Result{ImageRef: "app"}, ctx.Err()
			})
			got := waitBuilds(t, buildsAsync(t.Context(), o, nil))
			if which != "side" {
				require.ErrorContains(t, got.err, "main broke")
				return
			}
			require.NoError(t, got.err)
			require.Len(t, got.specs, 2)
			require.True(t, got.specs[0].Optional)
			require.Equal(t, "missing sample", got.specs[0].SkipReason)
			require.Equal(t, "app", got.specs[1].Image)
			require.Equal(t, 1, got.built)
		})
	}
}

func TestOptionalPreviousBuild(t *testing.T) {
	body := strings.Replace(parallelManifest("side", "main"), "path: side", "path: side\n    optional: true", 1)
	o, _ := parallelOrchestrator(t, body, 2, false, func(_ context.Context, req build.Request) (build.Result, error) {
		if req.Service == "side" {
			return build.Result{}, errors.New("bad image")
		}
		return build.Result{ImageRef: "app"}, nil
	})
	specs, err := o.buildPreviousRelease(t.Context(), &session{}, o.opts.Root, o.opts.Manifest, nil)
	require.NoError(t, err)
	require.Len(t, specs, 2)
	require.True(t, specs[0].Optional)
	require.Equal(t, "bad image", specs[0].SkipReason)
	require.Equal(t, "app", specs[1].Image)
}
