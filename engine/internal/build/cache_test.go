package build

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// envFrom returns a Getenv that reads only the given map, so a test never
// depends on what the machine running it has set.
func envFrom(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestCacheConfigFromEnv_ReadsTheSettingsAndRefusesMistakes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		env     map[string]string
		want    cacheConfig
		errCode aferrors.Code
	}{
		{name: "empty is no cache", env: map[string]string{}, want: cacheConfig{}},
		{
			name: "builder alone selects buildx without a cache",
			env:  map[string]string{envBuildxBuilder: " af-cache "},
			want: cacheConfig{builder: "af-cache"},
		},
		{
			name: "one from entry",
			env: map[string]string{
				envBuildxBuilder:  "af-cache",
				envBuildCacheFrom: "type=local,src=/tmp/c",
			},
			want: cacheConfig{builder: "af-cache", from: []string{"type=local,src=/tmp/c"}},
		},
		{
			name: "two to entries split by a semicolon",
			env: map[string]string{
				envBuildxBuilder: "af-cache",
				envBuildCacheTo:  "type=local,dest=/tmp/new,mode=max; type=registry,ref=ghcr.io/org/cache",
			},
			want: cacheConfig{
				builder: "af-cache",
				to:      []string{"type=local,dest=/tmp/new,mode=max", "type=registry,ref=ghcr.io/org/cache"},
			},
		},
		{
			name:    "an empty entry between semicolons is refused",
			env:     map[string]string{envBuildxBuilder: "af-cache", envBuildCacheFrom: "type=local,src=/a;;type=local,src=/b"},
			errCode: aferrors.AFBLD014,
		},
		{
			name:    "a trailing semicolon is refused",
			env:     map[string]string{envBuildxBuilder: "af-cache", envBuildCacheTo: "type=local,dest=/a;"},
			errCode: aferrors.AFBLD014,
		},
		{
			name:    "a spec without type= is refused",
			env:     map[string]string{envBuildxBuilder: "af-cache", envBuildCacheFrom: "src=/tmp/c"},
			errCode: aferrors.AFBLD014,
		},
		{
			name:    "a type key with no value is refused",
			env:     map[string]string{envBuildxBuilder: "af-cache", envBuildCacheFrom: "type=,src=/tmp/c"},
			errCode: aferrors.AFBLD014,
		},
		{
			name:    "a key that only ends in type is not a type",
			env:     map[string]string{envBuildxBuilder: "af-cache", envBuildCacheFrom: "mytype=local"},
			errCode: aferrors.AFBLD014,
		},
		{
			name:    "a cache with no builder is refused",
			env:     map[string]string{envBuildCacheFrom: "type=local,src=/tmp/c"},
			errCode: aferrors.AFBLD014,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := cacheConfigFromEnv(envFrom(tc.env))
			if tc.errCode != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), string(tc.errCode))
				require.Equal(t, cacheConfig{}, got)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestCacheConfigFromEnv_ErrorsNeverEchoTheSpec(t *testing.T) {
	t.Parallel()
	const secretRef = "ghcr.io/org/cache-with-token-9917"
	_, err := cacheConfigFromEnv(envFrom(map[string]string{
		envBuildxBuilder:  "af-cache",
		envBuildCacheFrom: "type=registry,ref=" + secretRef + ";",
	}))
	require.Error(t, err)
	require.NotContains(t, err.Error(), secretRef)
}

// The argv a build without any cache setting gets today. The golden is written
// out by hand so that a change to the default command shows up as a diff here.
var defaultBuildxArgs = []string{
	"--host", "unix:///var/run/docker.sock", "build",
	"--load", "--progress=plain", "--tag", "img:tag", "--file", "gen.web",
	"--label", "a=b",
	"--build-arg", "FLAVOR=mint",
	"-",
}

func argvFixture() (client.ImageBuildOptions, Request) {
	opts := client.ImageBuildOptions{
		Dockerfile: "gen.web",
		Labels:     map[string]string{"a": "b"},
	}
	req := Request{Args: map[string]string{"FLAVOR": "mint"}}
	return opts, req
}

func TestBuildxArgs_WithoutAnyCacheSettingIsTheSameArgvAsBefore(t *testing.T) {
	t.Parallel()
	opts, req := argvFixture()
	got := buildxArgs("unix:///var/run/docker.sock", req, opts, "img:tag", cacheConfig{})
	require.Equal(t, defaultBuildxArgs, got)
}

func TestBuildxArgs_WithACacheUsesTheNamedBuilderAndPutsFlagsBeforeTheContext(t *testing.T) {
	t.Parallel()
	opts, req := argvFixture()
	cache := cacheConfig{
		builder: "af-cache",
		from:    []string{"type=local,src=/tmp/c", "type=registry,ref=ghcr.io/org/cache"},
		to:      []string{"type=local,dest=/tmp/new,mode=max"},
	}
	got := buildxArgs("unix:///var/run/docker.sock", req, opts, "img:tag", cache)
	want := []string{
		"--host", "unix:///var/run/docker.sock", "buildx", "build", "--builder", "af-cache",
		"--load", "--progress=plain", "--tag", "img:tag", "--file", "gen.web",
		"--label", "a=b",
		"--build-arg", "FLAVOR=mint",
		"--cache-from", "type=local,src=/tmp/c",
		"--cache-from", "type=registry,ref=ghcr.io/org/cache",
		"--cache-to", "type=local,dest=/tmp/new,mode=max",
		"-",
	}
	require.Equal(t, want, got)
	require.Contains(t, strings.Join(got, " "), "buildx build --builder af-cache --load")
	// The context is read from stdin only when "-" is last, so nothing may
	// follow it.
	require.Equal(t, "-", got[len(got)-1])
}

func TestUsesBuildxDirectly_ANamedBuilderSkipsTheDaemonAPIFirst(t *testing.T) {
	t.Parallel()
	require.False(t, usesBuildxDirectly(cacheConfig{}))
	require.True(t, usesBuildxDirectly(cacheConfig{builder: "af-cache"}))
	require.True(t, usesBuildxDirectly(cacheConfig{builder: "af-cache", to: []string{"type=local,dest=/x"}}))
}

func TestCacheFailure_MatchesCacheProblemsNotDockerfileErrors(t *testing.T) {
	t.Parallel()
	require.True(t, cacheFailure([]string{"ERROR: failed to configure registry cache importer: unauthorized"}))
	require.True(t, cacheFailure([]string{"ERROR: error writing cache: no space left"}))
	require.True(t, cacheFailure([]string{"ERROR: cache export unable to push"}))
	require.False(t, cacheFailure([]string{"#5 ERROR: process \"/bin/sh -c false\" did not complete successfully: exit code: 1"}))
	require.False(t, cacheFailure([]string{"#5 0.2 npm cache clean failed to run", "#5 ERROR: exit code: 1"}))
	require.False(t, cacheFailure([]string{"#4 [2/3] RUN make", "ERROR: failed to solve: boom"}))
	require.False(t, cacheFailure(nil))
}

// fakeDocker writes a script that records every invocation's argv, one
// argument per line, then runs the behaviour given for the invocation number.
func fakeDocker(t *testing.T, behaviour string) (dockerPath, record string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in docker is a shell script")
	}
	dir := t.TempDir()
	dockerPath = filepath.Join(dir, "docker")
	record = filepath.Join(dir, "argv.log")
	script := "#!/bin/sh\n" +
		"record='" + record + "'\n" +
		"n=$(cat \"$record.count\" 2>/dev/null || echo 0)\n" +
		"n=$((n+1))\n" +
		"echo $n > \"$record.count\"\n" +
		"for a in \"$@\"; do printf '%s\\n' \"$a\" >> \"$record\"; done\n" +
		"echo '---' >> \"$record\"\n" +
		behaviour + "\n"
	require.NoError(t, os.WriteFile(dockerPath, []byte(script), 0o755))
	return dockerPath, record
}

// invocations splits the recorded argv into one slice per run.
func invocations(t *testing.T, record string) [][]string {
	t.Helper()
	raw, err := os.ReadFile(record)
	require.NoError(t, err)
	var runs [][]string
	var current []string
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if line == "---" {
			runs = append(runs, current)
			current = nil
			continue
		}
		current = append(current, line)
	}
	return runs
}

// cacheBuilder is a builder whose CLI is the fake docker. Its daemon host is
// a value that is never dialled, because the fake CLI ignores it.
func cacheBuilder(t *testing.T, cache cacheConfig) *DockerBuilder {
	t.Helper()
	cli, err := client.New(client.WithHost("tcp://127.0.0.1:2375"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	return &DockerBuilder{cli: cli, redactor: redact.New(), cache: cache}
}

func cacheRequest(t *testing.T, progress *[]string) Request {
	t.Helper()
	req := Request{
		Service:    "web",
		Context:    contextFor(t, map[string]string{"app.txt": "x\n"}),
		Dockerfile: "FROM alpine:3.20\n",
		EnvID:      "env-cache-test",
	}
	req.Progress = func(line string) { *progress = append(*progress, line) }
	return req
}

func TestAttemptBuildx_RetriesOnceWithoutTheCacheWhenOnlyTheCacheFailed(t *testing.T) {
	t.Parallel()
	dockerPath, record := fakeDocker(t,
		`if [ "$n" -eq 1 ]; then echo "ERROR: failed to configure registry cache importer: unauthorized" >&2; exit 1; fi; exit 0`)
	cache := cacheConfig{builder: "af-cache", from: []string{"type=local,src=/tmp/c"}, to: []string{"type=local,dest=/tmp/new"}}
	b := cacheBuilder(t, cache)
	var progress []string
	req := cacheRequest(t, &progress)
	opts, _ := argvFixture()

	log, buildErr, err := b.attemptBuildx(t.Context(), dockerPath, req, opts, nil, "img:tag")
	require.NoError(t, err)
	require.NoError(t, buildErr, strings.Join(log, "\n"))

	runs := invocations(t, record)
	require.Len(t, runs, 2)
	require.Contains(t, runs[0], "--cache-from")
	require.Contains(t, runs[0], "--cache-to")
	require.NotContains(t, runs[1], "--cache-from")
	require.NotContains(t, runs[1], "--cache-to")
	// The retry keeps the builder the operator chose. Dropping it would mean
	// building on the default driver, which is a different change.
	require.Contains(t, runs[1], "--builder")
	require.Contains(t, progress, cacheNotUsedNotice)
}

func TestAttemptBuildx_NeverRetriesADockerfileError(t *testing.T) {
	t.Parallel()
	dockerPath, record := fakeDocker(t,
		`echo '#5 ERROR: process "/bin/sh -c false" did not complete successfully: exit code: 1' >&2; exit 1`)
	cache := cacheConfig{builder: "af-cache", to: []string{"type=local,dest=/tmp/new"}}
	b := cacheBuilder(t, cache)
	var progress []string
	req := cacheRequest(t, &progress)
	opts, _ := argvFixture()

	log, buildErr, err := b.attemptBuildx(t.Context(), dockerPath, req, opts, nil, "img:tag")
	require.NoError(t, err)
	require.Error(t, buildErr)
	require.Contains(t, strings.Join(log, "\n"), "did not complete successfully")
	require.Len(t, invocations(t, record), 1)
	require.NotContains(t, progress, cacheNotUsedNotice)
}

func TestAttemptBuildx_WithoutACacheAFailureIsReturnedWithoutARetry(t *testing.T) {
	t.Parallel()
	dockerPath, record := fakeDocker(t,
		`echo "ERROR: failed to configure registry cache importer: unauthorized" >&2; exit 1`)
	b := cacheBuilder(t, cacheConfig{builder: "af-cache"})
	var progress []string
	req := cacheRequest(t, &progress)
	opts, _ := argvFixture()

	_, _, err := b.attemptBuildx(t.Context(), dockerPath, req, opts, nil, "img:tag")
	require.Error(t, err)
	require.Len(t, invocations(t, record), 1)
}
