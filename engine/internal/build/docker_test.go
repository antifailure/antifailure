package build

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	dockerclient "github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

func requireBuilder(t *testing.T) *DockerBuilder {
	t.Helper()
	if os.Getenv("AF_SKIP_DOCKER") != "" {
		t.Skip("skipped: AF_SKIP_DOCKER is set")
	}
	b, err := NewDockerBuilder(DockerOptions{Clock: clock.New()})
	if err != nil {
		t.Skipf("skipped: no Docker daemon is reachable: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := b.cli.Ping(ctx, dockerclient.PingOptions{}); err != nil {
		_ = b.Close()
		t.Skipf("skipped: the Docker daemon did not respond: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

// buildAndClean builds a request and removes whatever image it produced,
// including when the assertion under test is what failed.
func buildAndClean(t *testing.T, b *DockerBuilder, req Request) (Result, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	res, err := b.Build(ctx, req)
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_, _ = b.cli.ImageRemove(c, ImageRef(req), dockerclient.ImageRemoveOptions{Force: true, PruneChildren: true})
	})
	return res, err
}

func contextFor(t *testing.T, files map[string]string) *Context {
	t.Helper()
	c, err := NewContext(ContextOptions{Root: tree(t, files), Service: "web"})
	require.NoError(t, err)
	return c
}

func TestDockerBuilder_BuildsFromADockerfileInTheRepository(t *testing.T) {
	b := requireBuilder(t)
	c := contextFor(t, map[string]string{
		"Dockerfile": "FROM alpine:3.20\nCOPY hello.txt /hello.txt\nCMD [\"cat\", \"/hello.txt\"]\n",
		"hello.txt":  "hello from the context\n",
	})

	var progress []string
	res, err := buildAndClean(t, b, Request{
		Service: "web", Context: c, EnvID: "env-build-1",
		Progress: func(l string) { progress = append(progress, l) },
	})
	require.NoError(t, err)
	require.False(t, res.Cached)
	require.NotEmpty(t, progress, "the build reports progress as it goes")
	require.Positive(t, res.Duration)

	insp, err := b.cli.ImageInspect(context.Background(), res.ImageRef)
	require.NoError(t, err)
	require.True(t, dockerutil.IsOurs(insp.Config.Labels),
		"the image carries the managed label, or the leak detector cannot find it")
	require.Equal(t, "env-build-1", insp.Config.Labels[dockerutil.LabelEnv])
}

func TestDockerBuilder_SecondBuildOfTheSameContentIsACacheHit(t *testing.T) {
	b := requireBuilder(t)
	c := contextFor(t, map[string]string{
		"Dockerfile": "FROM alpine:3.20\nRUN echo one > /one\n",
	})
	req := Request{Service: "web", Context: c, EnvID: "env-build-2"}

	first, err := buildAndClean(t, b, req)
	require.NoError(t, err)
	require.False(t, first.Cached)

	second, err := b.Build(context.Background(), req)
	require.NoError(t, err)
	require.True(t, second.Cached, "nothing changed, so nothing is built")
	require.Zero(t, second.Duration)
	require.Equal(t, first.ImageRef, second.ImageRef)
}

func TestDockerBuilder_BuildsAGeneratedDockerfile(t *testing.T) {
	b := requireBuilder(t)
	// The buildpack path: the repository has no Dockerfile, and the generated
	// one is injected into the context rather than written to the user's disk.
	c := contextFor(t, map[string]string{"app.txt": "generated build\n"})

	res, err := buildAndClean(t, b, Request{
		Service: "web", Context: c, EnvID: "env-build-3",
		Dockerfile: "FROM alpine:3.20\nCOPY app.txt /app.txt\nCMD [\"cat\", \"/app.txt\"]\n",
	})
	require.NoError(t, err)
	require.False(t, res.Cached)

	// And the user's repository is untouched.
	_, statErr := os.Stat(c.Root + "/Dockerfile")
	require.Error(t, statErr, "nothing was written into the repository")
}

func TestDockerBuilder_ReportsAFailingBuildWithTheOutputThatExplainsIt(t *testing.T) {
	b := requireBuilder(t)
	c := contextFor(t, map[string]string{
		"Dockerfile": "FROM alpine:3.20\nRUN echo the-reason-it-failed >&2 && exit 3\n",
	})

	res, err := buildAndClean(t, b, Request{Service: "worker", Context: c, EnvID: "env-build-4"})
	require.Error(t, err)

	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Equal(t, aferrors.AFBLD001, coded.Code())
	require.Contains(t, coded.Message(), "worker", "the message names the service that failed")
	require.NotEmpty(t, res.Log, "the output is kept, because it is the only thing that explains the failure")
	require.Contains(t, strings.Join(res.Log, "\n"), "the-reason-it-failed")
}

// A Dockerfile in a subdirectory is conventionally built with that directory
// as its context, which is what 'docker build dashboard' does. When it is
// built from the repository root instead, the daemon reports a path that is
// not in the context, which reads as a broken Dockerfile rather than as one
// line of manifest. The refusal has to name build.context.
//
// This tests the classification rather than a real build, deliberately: it has
// to run on a machine with no Docker daemon, and a check that skips itself
// reads as a pass in the summary.
func TestBuildFailure_NamesTheContextWhenTheDockerfileIsNotAtItsRoot(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		req  Request
		want aferrors.Code
	}{
		{
			name: "a Dockerfile in a subdirectory of its context",
			req:  Request{Service: "dashboard", DockerfilePath: "dashboard/Dockerfile"},
			want: aferrors.AFBLD005,
		},
		{
			name: "a Dockerfile at the root of its context",
			req:  Request{Service: "web", DockerfilePath: "Dockerfile"},
			want: aferrors.AFBLD001,
		},
		{
			name: "a generated Dockerfile, which has no path in the repository",
			req:  Request{Service: "web", Dockerfile: "FROM alpine\n", DockerfilePath: "a/Dockerfile"},
			want: aferrors.AFBLD001,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := buildFailure(errors.New("the daemon said no"), tc.req, "2s")
			var coded *aferrors.Error
			require.True(t, aferrors.As(err, &coded))
			require.Equal(t, tc.want, coded.Code())
			if tc.want == aferrors.AFBLD005 {
				require.Contains(t, coded.NextStep(), "build.context to dashboard",
					"a refusal that does not name the fix is the dead end this exists to close")
			}
		})
	}
}

func coded(t *testing.T, err error) *aferrors.Error {
	t.Helper()
	var e *aferrors.Error
	require.True(t, aferrors.As(err, &e))
	return e
}

type refusedRoundTripper struct{}

func (refusedRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, refusedConnectionError()
}

func refusedConnectionError() net.Error {
	return &net.OpError{
		Op: "dial", Net: "tcp", Err: errors.New("connection refused"),
	}
}

func dockerConnectionFailure(t *testing.T) error {
	t.Helper()
	cli, err := dockerclient.New(
		dockerclient.WithHost("http://docker.invalid"),
		dockerclient.WithHTTPClient(&http.Client{Transport: refusedRoundTripper{}}),
		dockerclient.WithAPIVersion("1.48"),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })

	_, err = cli.Ping(context.Background(), dockerclient.PingOptions{})
	require.True(t, dockerclient.IsErrConnectionFailed(err),
		"the fixture must exercise Docker's typed connection failure")
	return err
}

func TestStartFailure_ClassifiesEveryImmediateDockerFailure(t *testing.T) {
	t.Parallel()
	b := &DockerBuilder{redactor: redact.New()}
	connectionFailure := dockerConnectionFailure(t)
	cases := []struct {
		name      string
		err       error
		wantCode  aferrors.Code
		retryable bool
		is        error
	}{
		{
			name:     "invalid argument",
			err:      cerrdefs.ErrInvalidArgument.WithMessage("the request is invalid"),
			wantCode: aferrors.AFBLD006,
		},
		{
			name:     "not found",
			err:      cerrdefs.ErrNotFound.WithMessage("the endpoint was not found"),
			wantCode: aferrors.AFBLD006,
		},
		{
			name:     "unauthorized",
			err:      cerrdefs.ErrUnauthenticated.WithMessage("the endpoint refused the credential"),
			wantCode: aferrors.AFBLD006,
		},
		{
			name:     "permission denied",
			err:      cerrdefs.ErrPermissionDenied.WithMessage("the endpoint refused this operation"),
			wantCode: aferrors.AFBLD006,
		},
		{
			name:     "not implemented",
			err:      cerrdefs.ErrNotImplemented.WithMessage("the endpoint does not implement builds"),
			wantCode: aferrors.AFBLD006,
		},
		{
			name:     "observed missing Dockerfile response",
			err:      errors.New("Error response from daemon: Cannot locate specified Dockerfile: Dockerfile"),
			wantCode: aferrors.AFBLD006,
		},
		{
			name:      "cancelled",
			err:       context.Canceled,
			wantCode:  aferrors.AFBLD007,
			retryable: true,
			is:        context.Canceled,
		},
		{
			name:      "deadline exceeded",
			err:       context.DeadlineExceeded,
			wantCode:  aferrors.AFBLD007,
			retryable: true,
			is:        context.DeadlineExceeded,
		},
		{
			name:      "connection failed",
			err:       connectionFailure,
			wantCode:  aferrors.AFBLD007,
			retryable: true,
		},
		{
			name:      "unavailable",
			err:       cerrdefs.ErrUnavailable.WithMessage("the endpoint is unavailable"),
			wantCode:  aferrors.AFBLD007,
			retryable: true,
		},
		{
			name:      "resource exhausted",
			err:       cerrdefs.ErrResourceExhausted.WithMessage("the builder is at capacity"),
			wantCode:  aferrors.AFBLD007,
			retryable: true,
		},
		{
			name:      "internal",
			err:       cerrdefs.ErrInternal.WithMessage("the endpoint failed internally"),
			wantCode:  aferrors.AFBLD007,
			retryable: true,
		},
		{
			name:      "unknown",
			err:       cerrdefs.ErrUnknown.WithMessage("the endpoint returned an unknown response"),
			wantCode:  aferrors.AFBLD007,
			retryable: true,
		},
		{
			name:      "conflict",
			err:       cerrdefs.ErrConflict.WithMessage("the builder is changing state"),
			wantCode:  aferrors.AFBLD007,
			retryable: true,
		},
		{
			name:      "unclassified",
			err:       errors.New("the response stream did not open"),
			wantCode:  aferrors.AFBLD007,
			retryable: true,
		},
		{
			name: "permanent classification wins",
			err: errors.Join(
				cerrdefs.ErrInvalidArgument.WithMessage("the request is invalid"),
				context.Canceled,
			),
			wantCode: aferrors.AFBLD006,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := b.startFailure(tc.err, Request{Service: "api"})
			e := coded(t, got)
			require.Equal(t, tc.wantCode, e.Code())
			require.Equal(t, tc.retryable, e.Retryable())
			require.Contains(t, e.NextStep(), "no build log exists")
			require.NotContains(t, strings.ToLower(e.NextStep()), "read the build log")
			if tc.is != nil {
				require.ErrorIs(t, got, tc.is,
					"sanitizing the cause must preserve cancellation identity")
			}
		})
	}
}

func TestStartFailure_RedactsEveryExposedCopyOfTheCause(t *testing.T) {
	t.Parallel()
	const secret = "opaque-lilac-cabinet-94173"
	r := redact.New()
	require.True(t, r.Register(secret))
	b := &DockerBuilder{redactor: r}

	cases := []struct {
		name string
		err  error
		code aferrors.Code
	}{
		{
			name: "permanent refusal",
			err: cerrdefs.ErrInvalidArgument.WithMessage(
				"the invalid request carried " + secret,
			),
			code: aferrors.AFBLD006,
		},
		{
			name: "temporary interruption",
			err:  errors.New("the connection ended around " + secret),
			code: aferrors.AFBLD007,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := b.startFailure(tc.err, Request{Service: "api"})
			e := coded(t, got)
			require.Equal(t, tc.code, e.Code())

			cause := aferrors.Unwrap(e)
			require.NotNil(t, cause)
			surfaces := map[string]string{
				"normal message":            e.Message(),
				"full error and event text": e.Error(),
				"verbose and JSON cause":    cause.Error(),
			}
			for name, rendered := range surfaces {
				t.Run(name, func(t *testing.T) {
					require.NotContains(t, rendered, secret, "%s exposed the original", name)
				})
			}

			t.Run("cause cannot be unwrapped", func(t *testing.T) {
				_, unwraps := cause.(interface{ Unwrap() error })
				require.False(t, unwraps,
					"the sanitized cause must not expose the original through Unwrap")
			})
		})
	}
}

func TestDockerBuilder_AnImmediateHTTPRefusalHasNoBuildLog(t *testing.T) {
	t.Parallel()
	const detail = "the requested target stage does not exist"
	requests := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/version") {
			// The old builder is told what the daemon runs on first.
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Os":"linux","Arch":"amd64"}`))
			return
		}
		requests <- r.Method + " " + r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"` + detail + `"}`))
	}))
	t.Cleanup(srv.Close)

	cli, err := dockerclient.New(
		dockerclient.WithHost(srv.URL),
		dockerclient.WithHTTPClient(srv.Client()),
		dockerclient.WithAPIVersion("1.48"),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })

	b := &DockerBuilder{
		cli: cli, clock: clock.New(), redactor: redact.New(), noCache: true,
	}
	res, err := b.Build(context.Background(), Request{
		Service: "api",
		Context: contextFor(t, map[string]string{
			"Dockerfile": "FROM scratch\n",
		}),
		EnvID: "env-build-refused",
	})
	require.Error(t, err)
	select {
	case request := <-requests:
		require.Equal(t, "POST /v1.48/build", request,
			"Build must reach Docker's build endpoint for this to cover the live call site")
	default:
		t.Fatal("Build did not reach Docker's build endpoint")
	}

	e := coded(t, err)
	t.Run("uses the immediate refusal code", func(t *testing.T) {
		require.Equal(t, aferrors.AFBLD006, e.Code(),
			"an error before the stream opens must not use AF-BLD-001")
	})
	t.Run("keeps useful endpoint detail", func(t *testing.T) {
		require.Contains(t, e.Message(), detail,
			"the endpoint's useful detail must print without verbose output")
	})
	t.Run("has no build log", func(t *testing.T) {
		require.Empty(t, res.Log,
			"Docker refused the request before opening the stream that carries a log")
	})
}

func TestDockerBuilder_ReportsAnUnusableDockerfile(t *testing.T) {
	b := requireBuilder(t)
	c := contextFor(t, map[string]string{"Dockerfile": "THIS IS NOT A DOCKERFILE\n"})

	_, err := buildAndClean(t, b, Request{Service: "web", Context: c, EnvID: "env-build-5"})
	require.Error(t, err)
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
}

func TestDockerBuilder_BuildArgsChangeTheImage(t *testing.T) {
	b := requireBuilder(t)
	c := contextFor(t, map[string]string{
		"Dockerfile": "FROM alpine:3.20\nARG FLAVOUR=none\nRUN echo $FLAVOUR > /flavour\n",
	})
	one := Request{Service: "web", Context: c, EnvID: "e", Args: map[string]string{"FLAVOUR": "one"}}
	two := Request{Service: "web", Context: c, EnvID: "e", Args: map[string]string{"FLAVOUR": "two"}}
	require.NotEqual(t, ImageRef(one), ImageRef(two),
		"a build argument that changes the image must change what the cache keys on")

	resOne, err := buildAndClean(t, b, one)
	require.NoError(t, err)
	resTwo, err := buildAndClean(t, b, two)
	require.NoError(t, err)
	require.NotEqual(t, resOne.ImageRef, resTwo.ImageRef)
}

func TestDockerBuilder_TargetSelectsAStage(t *testing.T) {
	b := requireBuilder(t)
	c := contextFor(t, map[string]string{
		"Dockerfile": "FROM alpine:3.20 AS early\nRUN echo early > /stage\n" +
			"FROM early AS late\nRUN echo late > /stage\n",
	})
	res, err := buildAndClean(t, b, Request{
		Service: "web", Context: c, EnvID: "env-build-6", Target: "early",
	})
	require.NoError(t, err)
	require.NotEmpty(t, res.ImageRef)
}

// The proof that matters for the buildpacks: a generated Dockerfile has to
// build a real application, not merely look plausible.
func TestBuildpacks_GenerateSomethingThatActuallyBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("skipped in short mode: these pull real language base images")
	}
	b := requireBuilder(t)

	cases := []struct {
		name    string
		files   map[string]string
		command string
		port    int
	}{
		{
			name: "go",
			files: map[string]string{
				"go.mod":  "module example.com/svc\n\ngo 1.23\n",
				"main.go": "package main\n\nfunc main() { println(\"ok\") }\n",
			},
			port: 8080,
		},
		{
			name: "node",
			files: map[string]string{
				"package.json":      `{"name":"svc","version":"1.0.0","scripts":{"start":"node server.js"}}`,
				"package-lock.json": `{"name":"svc","version":"1.0.0","lockfileVersion":3,"requires":true,"packages":{"":{"name":"svc","version":"1.0.0"}}}`,
				"server.js":         "console.log('ok')\n",
			},
			port: 3000,
		},
		{
			name: "python",
			files: map[string]string{
				"requirements.txt": "",
				"main.py":          "print('ok')\n",
			},
			command: "python main.py",
			port:    8000,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := contextFor(t, tc.files)
			bp, ok := DetectBuildpack(c, "", tc.command, tc.port)
			require.True(t, ok, "no buildpack matched")
			require.Equal(t, tc.name, bp.Name)

			res, err := buildAndClean(t, b, Request{
				Service: tc.name, Context: c, EnvID: "env-buildpack", Dockerfile: bp.Dockerfile,
			})
			if err != nil {
				t.Fatalf("the generated Dockerfile does not build: %v\n%s\n\n%s",
					err, bp.Dockerfile, strings.Join(res.Log, "\n"))
			}
			require.NotEmpty(t, res.ImageRef)
		})
	}
}

func TestImageRef_IsStableAndDistinguishes(t *testing.T) {
	t.Parallel()
	c := contextFor(t, map[string]string{"a.txt": "a"})
	base := Request{Service: "web", Context: c}

	require.Equal(t, ImageRef(base), ImageRef(base), "the same request names the same image")
	require.True(t, strings.HasPrefix(ImageRef(base), ImageRepo+":web-"))

	changed := []Request{
		{Service: "worker", Context: c},
		{Service: "web", Context: c, Dockerfile: "FROM alpine\n"},
		{Service: "web", Context: c, DockerfilePath: "docker/Dockerfile"},
		{Service: "web", Context: c, Target: "runtime"},
		{Service: "web", Context: c, Args: map[string]string{"A": "1"}},
	}
	for _, r := range changed {
		require.NotEqual(t, ImageRef(base), ImageRef(r),
			"anything that changes the image must change what it is called")
	}

	other := contextFor(t, map[string]string{"a.txt": "b"})
	require.NotEqual(t, ImageRef(base), ImageRef(Request{Service: "web", Context: other}))
}

func TestImageRef_ArgumentOrderDoesNotMatter(t *testing.T) {
	t.Parallel()
	c := contextFor(t, map[string]string{"a.txt": "a"})
	// Go map iteration is randomised, so an unsorted hash would produce a
	// different tag on some runs and the cache would miss for no reason
	// anybody could reproduce.
	first := ImageRef(Request{Service: "web", Context: c,
		Args: map[string]string{"A": "1", "B": "2", "C": "3"}})
	for i := 0; i < 20; i++ {
		require.Equal(t, first, ImageRef(Request{Service: "web", Context: c,
			Args: map[string]string{"C": "3", "B": "2", "A": "1"}}))
	}
}

func TestSanitizeTag_ProducesSomethingDockerAccepts(t *testing.T) {
	t.Parallel()
	require.Equal(t, "web", sanitizeTag("web"))
	require.Equal(t, "my-service", sanitizeTag("My Service"))
	require.Equal(t, "a-b", sanitizeTag("a/b"))
	require.Equal(t, "service", sanitizeTag(""), "a tag cannot be empty")
	require.Equal(t, "service", sanitizeTag("---"))
	require.Len(t, sanitizeTag(strings.Repeat("a", 200)), 100, "a tag is bounded")
}

func TestBuild_RefusesARequestWithNoContext(t *testing.T) {
	t.Parallel()
	b := &DockerBuilder{clock: clock.NewFake(time.Now())}
	_, err := b.Build(context.Background(), Request{Service: "web"})
	require.Error(t, err)
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Equal(t, aferrors.AFBLD010, coded.Code())
}

func TestReaderBuild(t *testing.T) {
	err := buildFailure(errors.New("exit code 255"), Request{Service: "web"}, "1s", "Installing libgpg-error (1.47)", "#4 exec /bin/sh: exec format error", "#4 ERROR: exit code 255")
	require.Contains(t, coded(t, err).NextStep(), "CPU architecture")
	require.Contains(t, coded(t, err).Message(), "exec format error")
}

func TestIgnoredBuildInput(t *testing.T) {
	files := map[string]string{"AUTHORS": "A", ".dockerignore": "*\n!pyproject.toml", "pyproject.toml": ""}
	req := Request{Context: build(t, tree(t, files), files[".dockerignore"])}
	failure := func() string {
		err := buildFailure(errors.New("exit 1"), req, "1s", "error: can't copy 'AUTHORS': doesn't exist or not a regular file")
		return coded(t, err).NextStep()
	}
	require.Contains(t, failure(), "AUTHORS is on disk but was left out of the build. Check .dockerignore.")
	delete(files, "AUTHORS")
	req.Context = build(t, tree(t, files), files[".dockerignore"])
	require.NotContains(t, failure(), ".dockerignore")
}

func TestMissingBuildStep(t *testing.T) {
	files := map[string]string{
		"package.json":      `{"scripts":{"build":"vite build"}}`,
		"package-lock.json": "{}",
		"ui/package.json":   `{"scripts":{"build":"react-scripts build"}}`,
		"ui/yarn.lock":      "",
	}
	hint := func(line string) string {
		req := Request{Context: build(t, tree(t, files), "")}
		err := buildFailure(errors.New("exit 1"), req, "1s", "#5 ERROR: failed to build", line)
		return coded(t, err).NextStep()
	}
	dist := `failed to calculate checksum: "/dist": not found`
	require.Contains(t, hint(dist), "npm run build")
	require.Contains(t, hint("ui/serve.go:15:12: pattern build/*: no matching files found"), "ui/package.json lists 'yarn run build'")
	require.NotContains(t, hint(`"/other": not found`), "run build")
	files["package.json"] = `{"scripts":{"build":"vite build","image":"npm run build && docker build ."}}`
	require.Contains(t, hint("tar: dist: Cannot stat: No such file or directory"), "runs 'npm run build' before Docker")
	files["package.json"] = `{"scripts":{"build-all":"go build","image":"npm run build-all && docker buildx build ."}}`
	require.Contains(t, hint(`"/build": not found`), "npm run build-all")
	delete(files, "package.json")
	require.NotContains(t, hint(dist), "run build")
}
