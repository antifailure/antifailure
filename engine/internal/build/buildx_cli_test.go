package build

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

func TestBuildxOutput_RedactsBeforeProgressAndKeepsABoundedTail(t *testing.T) {
	t.Parallel()
	r := redact.New()
	const secret = "correct-horse-battery-staple-9917"
	require.True(t, r.Register(secret))
	var progress []string
	w := &buildxOutput{redactor: r, progress: func(line string) { progress = append(progress, line) }}
	_, err := w.Write([]byte("step 1 " + secret[:15]))
	require.NoError(t, err)
	_, err = w.Write([]byte(secret[15:] + "\n"))
	require.NoError(t, err)
	for i := 0; i < maxLoggedLines+1; i++ {
		_, err = w.Write([]byte("safe line\n"))
		require.NoError(t, err)
	}
	w.flush()
	require.Len(t, progress, maxLoggedLines+2)
	require.NotContains(t, progress[0], secret)
	require.Contains(t, progress[0], redact.Marker)
	require.Len(t, w.lines, maxLoggedLines)
	require.NotContains(t, strings.Join(w.lines, "\n"), secret)
}

func TestBuildxOutput_DropsOversizedLinesWithoutLeakingFragments(t *testing.T) {
	t.Parallel()
	var progress []string
	w := &buildxOutput{redactor: redact.New(), progress: func(line string) { progress = append(progress, line) }}
	_, err := w.Write([]byte(strings.Repeat("x", maxBuildxLineBytes+1) + "\nnext\n"))
	require.NoError(t, err)
	require.Equal(t, []string{"[build output line exceeded 1 MiB]", "next"}, progress)
}

func TestBuildxAvailable_AbsentDockerKeepsTheLegacyPath(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	path, err := (&DockerBuilder{}).buildxAvailable(t.Context())
	require.ErrorIs(t, err, errNoBuildx)
	require.Empty(t, path)
}

// requireBuildx is where the Docker with Buildx is. go test prints ok for a package whose
// test skipped, so where Docker is promised a missing Buildx is a failure.
func requireBuildx(t *testing.T, b *DockerBuilder) string {
	t.Helper()
	path, err := b.buildxAvailable(t.Context())
	if err != nil && os.Getenv("AF_REQUIRE_DOCKER") != "" {
		t.Fatalf("AF_REQUIRE_DOCKER is set, so this cannot be skipped: %v", err)
	}
	if err != nil {
		t.Skipf("skipped: %v", err)
	}
	return path
}

// slowDocker is a daemon that wants a session for BuildKit and a docker program that
// starts with the given script. The program then answers as one with Buildx does.
func slowDocker(t *testing.T, script string) *DockerBuilder {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in docker is a shell script")
	}
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			_, _ = w.Write([]byte(`{"ID":"this-daemon"}`))
		case strings.HasSuffix(r.URL.Path, "/version"):
			_, _ = w.Write([]byte(`{"Os":"linux","Arch":"amd64"}`))
		case r.URL.Query().Get("version") == "2":
			_, _ = w.Write([]byte(`{"errorDetail":{"message":"no active sessions"},"error":"no active sessions"}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"the old builder was asked"}`))
		}
	}))
	t.Cleanup(daemon.Close)
	cli, err := client.New(client.WithHost(daemon.URL), client.WithAPIVersion("1.44"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"),
		[]byte("#!/bin/sh\nasked='"+filepath.Join(dir, "asked")+"'\necho x >> \"$asked\"\n"+script+"\necho this-daemon\n"), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return &DockerBuilder{cli: cli, clock: clock.New(), redactor: redact.New(), noCache: true, buildKit: true}
}

func TestBuildxAvailable_SilenceIsNotANo(t *testing.T) {
	const once = `if [ "$(wc -l < "$asked")" -eq 1 ]; then exec sleep 20; fi`
	for name, tc := range map[string]struct {
		script string
		waits  []time.Duration
		want   error
	}{
		"four seconds are fine":        {"sleep 2", nil, nil},
		"the second question is heard": {once, []time.Duration{time.Second, 10 * time.Second}, nil},
		"never an answer":              {"exec sleep 20", []time.Duration{300 * time.Millisecond, 600 * time.Millisecond}, errBuildxSilent},
		"a no is final":                {"exit 1", nil, errNoBuildx},
	} {
		t.Run(name, func(t *testing.T) {
			b := slowDocker(t, tc.script)
			b.buildxWaits = tc.waits
			path, err := b.buildxAvailable(t.Context())
			require.ErrorIs(t, err, tc.want)
			require.Equal(t, tc.want == nil, path != "")
		})
	}
	t.Run("the build was stopped", func(t *testing.T) {
		b := slowDocker(t, "exec sleep 20")
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		_, err := b.buildxAvailable(ctx)
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

// A busy daemon that needs longer than the first two seconds has the modern builder too.
// One that refuses is not asked again. Each reason for the old builder is the true one.
func TestOldBuilderNotice_SaysWhatDockerSaid(t *testing.T) {
	const old = "this build uses Docker's old builder and will be slow, because "
	offers := func(builder string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Builder-Version", builder) }
	}
	silent := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	refuses := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
	waits := buildKitPingWaits
	t.Cleanup(func() { buildKitPingWaits = waits })
	for name, tc := range map[string]struct {
		first, later http.HandlerFunc
		variable     string
		asked        int32 // The client asks with HEAD, and with GET when that is refused.
		want         string
	}{
		"it has BuildKit":     {offers("2"), offers("2"), "", 1, ""},
		"no answer at first":  {silent, offers("2"), "", 2, ""},
		"no answer at all":    {silent, silent, "", 2, old + "Docker did not say whether it has BuildKit"},
		"a refusal":           {refuses, refuses, "", 2, old + "Docker did not say whether it has BuildKit"},
		"it has none":         {offers("1"), offers("1"), "", 1, old + "Docker does not offer BuildKit"},
		"it was switched off": {offers("2"), offers("2"), "0", 0, old + "DOCKER_BUILDKIT turns BuildKit off"},
	} {
		t.Run(name, func(t *testing.T) {
			buildKitPingWaits = waits
			if name == "no answer at all" {
				buildKitPingWaits = []time.Duration{200 * time.Millisecond, 400 * time.Millisecond}
			}
			var asked atomic.Int32
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if asked.Add(1) == 1 {
					tc.first(w, r)
				} else {
					tc.later(w, r)
				}
			}))
			t.Cleanup(daemon.Close)
			t.Setenv("DOCKER_HOST", strings.Replace(daemon.URL, "http://", "tcp://", 1))
			t.Setenv("DOCKER_API_VERSION", "1.44")
			t.Setenv("DOCKER_TLS_VERIFY", "")
			b, err := NewDockerBuilder(DockerOptions{Getenv: func(name string) string {
				if name == "DOCKER_BUILDKIT" {
					return tc.variable
				}
				return ""
			}})
			require.NoError(t, err)
			t.Cleanup(func() { _ = b.Close() })
			require.Equal(t, tc.want == "", b.buildKit)
			require.Equal(t, tc.want, b.OldBuilderNotice())
			require.Equal(t, tc.asked, asked.Load())
		})
	}
}

// The person who waits for the build reads why it uses the old builder.
func TestBuild_SaysWhyItUsesTheOldBuilder(t *testing.T) {
	short := []time.Duration{200 * time.Millisecond, 400 * time.Millisecond}
	for name, tc := range map[string]struct {
		script string
		cache  cacheConfig
		want   []string
	}{
		"no Buildx":               {"exit 1", cacheConfig{}, []string{sessionFallbackNotice}},
		"no answer":               {"exec sleep 20", cacheConfig{}, []string{buildxSilentNotice}},
		"no answer, with a cache": {"exec sleep 20", cacheConfig{builder: "af-cache"}, []string{cacheNotUsedNotice + ", because Docker did not answer in time when asked for Buildx", buildxSilentNotice}},
	} {
		t.Run(name, func(t *testing.T) {
			b := slowDocker(t, tc.script)
			b.buildxWaits, b.cache = short, tc.cache
			var said []string
			_, err := b.Build(t.Context(), Request{
				Service: "web", EnvID: "env-slow-docker",
				Context: contextFor(t, map[string]string{"Dockerfile": "FROM scratch\n"}),
				Notice:  func(line string) { said = append(said, line) },
			})
			require.ErrorContains(t, err, "the old builder was asked")
			require.Equal(t, tc.want, said)
		})
	}
}

func TestBuildxAvailable_RejectsADifferentDaemonBeforeSendingSource(t *testing.T) {
	b := requireBuilder(t)
	dir := t.TempDir()
	docker := filepath.Join(dir, "docker")
	contents := "#!/bin/sh\nif [ \"$1\" = buildx ]; then echo buildx; else echo another-daemon; fi\n"
	require.NoError(t, os.WriteFile(docker, []byte(contents), 0o755))
	t.Setenv("PATH", dir)
	path, err := b.buildxAvailable(t.Context())
	require.ErrorIs(t, err, errNoBuildx)
	require.Empty(t, path)
}

func TestBuildxSetupFailure_DistinguishesTheBuilderFromTheDockerfile(t *testing.T) {
	t.Parallel()
	require.True(t, buildxSetupFailure([]string{"ERROR: failed to initialize builder: connection refused"}))
	require.True(t, buildxSetupFailure([]string{"ERROR: builder could not start"}))
	require.False(t, buildxSetupFailure([]string{"#4 ERROR: process /bin/sh exited with code 7"}))
	require.False(t, buildxSetupFailure([]string{"#4 RUN curl https://service.test", "#4 ERROR: connection refused"}))
}

func TestAttemptBuildx_BuildsTheManagedImageVisibleToTheDaemon(t *testing.T) {
	b := requireBuilder(t)
	// A user's selected context and builder may be remote. The archive must go
	// to the daemon the SDK selected before these CLI settings are consulted.
	t.Setenv("DOCKER_CONTEXT", "somewhere-that-does-not-exist")
	t.Setenv("BUILDX_BUILDER", "somewhere-that-does-not-exist")
	dockerPath := requireBuildx(t, b)
	c := contextFor(t, map[string]string{"app.txt": "from buildx\n"})
	req := Request{
		Service: "web", Context: c, EnvID: "env-buildx-test",
		Dockerfile: "FROM alpine:3.20\nARG FLAVOR\nCOPY app.txt /app.txt\nRUN printf '%s' \"$FLAVOR\" > /flavor\n",
		Args:       map[string]string{"FLAVOR": "mint"},
	}
	ref := ImageRef(req)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, _ = b.cli.ImageRemove(ctx, ref, client.ImageRemoveOptions{Force: true, PruneChildren: true})
	})
	var progress []string
	req.Progress = func(line string) { progress = append(progress, line) }
	opts := client.ImageBuildOptions{
		Dockerfile: generatedDockerfile + ".web",
		Labels:     dockerutil.Managed(dockerutil.KindService, req.EnvID, time.Now()),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	log, buildErr, err := b.attemptBuildx(ctx, dockerPath, req, opts,
		map[string]string{opts.Dockerfile: req.Dockerfile}, ref)
	require.NoError(t, err)
	require.NoError(t, buildErr, strings.Join(log, "\n"))
	require.NotEmpty(t, progress)
	image, err := b.cli.ImageInspect(ctx, ref)
	require.NoError(t, err, "--load must put the image in the daemon the engine uses")
	require.True(t, dockerutil.IsOurs(image.Config.Labels))
	require.Equal(t, req.EnvID, image.Config.Labels[dockerutil.LabelEnv])
	// The generated Dockerfile consumed the context and the build arg. An
	// image inspect alone would miss a success that built the wrong thing.
	run := exec.CommandContext(ctx, dockerPath, "--host", b.cli.DaemonHost(), "run", "--rm", ref,
		"sh", "-c", "cat /app.txt /flavor")
	run.Env = dockerBuildEnv()
	output, err := run.CombinedOutput()
	require.NoError(t, err, string(output))
	require.Equal(t, "from buildx\nmint", string(output))
}

func TestAttemptBuildx_ReportsDockerfileFailureWithItsOutput(t *testing.T) {
	b := requireBuilder(t)
	dockerPath := requireBuildx(t, b)
	c := contextFor(t, map[string]string{
		"Dockerfile": "FROM alpine:3.20\nRUN echo buildx-reason >&2 && exit 7\n",
	})
	req := Request{Service: "web", Context: c, EnvID: "env-buildx-failure"}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	log, buildErr, err := b.attemptBuildx(ctx, dockerPath, req,
		client.ImageBuildOptions{Dockerfile: "Dockerfile"}, nil, ImageRef(req))
	require.NoError(t, err)
	require.Error(t, buildErr)
	require.Contains(t, strings.Join(log, "\n"), "buildx-reason")
}

func TestDockerBuildEnv_BuildxAsksGitNothing(t *testing.T) {
	t.Setenv("BUILDX_GIT_INFO", "true")
	t.Setenv("BUILDX_GIT_LABELS", "full")
	var said []string
	for _, entry := range dockerBuildEnv() {
		if strings.HasPrefix(strings.ToUpper(entry), "BUILDX_GIT_") {
			said = append(said, entry)
		}
	}
	require.Equal(t, []string{"BUILDX_GIT_INFO=false", "BUILDX_GIT_LABELS=false"}, said)
}

// A clone can hold a folder with the name that a context from a stream has, and
// that folder can look like a repository to git.
func TestAttemptBuildx_AFolderNamedLikeTheStreamRunsNothing(t *testing.T) {
	b := requireBuilder(t)
	dockerPath := requireBuildx(t, b)
	project := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")
	planted := filepath.Join(project, "-")
	for name, body := range map[string]string{
		"HEAD": "ref: refs/heads/main\n", "refs/heads/main": strings.Repeat("1", 40) + "\n", "objects/info/x": "",
		"config": "[core]\n\trepositoryformatversion = 1\n\tbare = false\n\tworktree = .\n" +
			"[extensions]\n\tpartialClone = origin\n[remote \"origin\"]\n\turl = .\n\tpromisor = true\n" +
			"\tuploadpack = \"echo x >> '" + marker + "'; false\"\n",
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(planted, name)), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(planted, name), []byte(body), 0o600))
	}
	t.Chdir(project)
	req := Request{Service: "web", EnvID: "env-buildx-stream",
		Context: contextFor(t, map[string]string{"Dockerfile": "FROM scratch\nCOPY Dockerfile /\n"})}
	opts := client.ImageBuildOptions{Dockerfile: "Dockerfile"}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	t.Cleanup(func() {
		_, _ = b.cli.ImageRemove(context.Background(), ImageRef(req), client.ImageRemoveOptions{Force: true, PruneChildren: true})
	})

	asked := exec.CommandContext(ctx, dockerPath, buildxArgs(b.cli.DaemonHost(), req, opts, ImageRef(req), cacheConfig{})...)
	asked.Env = append(dockerBuildEnv(), "BUILDX_GIT_INFO=true")
	asked.Stdin = req.Context.tarWith(nil)
	said, _ := asked.CombinedOutput()
	if _, err := os.Stat(marker); err != nil {
		t.Skipf("this Buildx does not ask git, so nothing is shown here: %s", said)
	}
	require.NoError(t, os.Remove(marker))

	log, buildErr, err := b.attemptBuildx(ctx, dockerPath, req, opts, nil, ImageRef(req))
	require.NoError(t, err)
	require.NoError(t, buildErr, strings.Join(log, "\n"))
	require.NoFileExists(t, marker, "what the folder names was run")
}
