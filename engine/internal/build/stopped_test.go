package build

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// A build that ran out of time used to say that nothing was built and that there was no
// log. What it had printed was thrown away, and with it the step that took so long.
func TestAStoppedBuildNamesItsStepAndKeepsItsLog(t *testing.T) {
	const download = "#5 [build 1/5] FROM golang:1.23 (sha256:ab 12MB / 74MB 200s)"
	for name, tc := range map[string]struct {
		builder func(t *testing.T) *DockerBuilder
		detail  string
		log     string
	}{
		"Buildx, in a download": {func(t *testing.T) *DockerBuilder {
			return slowDocker(t, `case " $* " in *" --load "*) printf '#1 [internal] load build definition\n#5 [build 1/5] FROM golang:1.23\n#5 sha256:ab 12MB / 74MB 200s\n'; exec sleep 20 ;; esac`)
		}, "in this step: " + download, "#5 sha256:ab 12MB / 74MB 200s"},
		"the old builder": {func(t *testing.T) *DockerBuilder {
			return hangingDaemon(t, `{"stream":"Step 1/2 : FROM alpine:3.20\n"}{"stream":"Step 2/2 : RUN sleep 60\n"}{"stream":" ---> Running in ab12\n"}`)
		}, "in this step: Step 2/2 : RUN sleep 60", " ---> Running in ab12"},
		"nothing was said yet": {func(t *testing.T) *DockerBuilder { return hangingDaemon(t, "") }, "before its first step", ""},
	} {
		t.Run(name, func(t *testing.T) {
			b := tc.builder(t)
			c, err := NewContext(ContextOptions{Root: t.TempDir(), Service: "web"})
			require.NoError(t, err)
			// Stopped when its last line is here, so that a slow machine changes nothing.
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.log == "" {
				time.AfterFunc(time.Second, cancel)
			}
			res, err := b.Build(ctx, Request{
				Service: "web", Context: c, EnvID: "env-stopped", Dockerfile: "FROM alpine:3.20\n",
				Progress: func(line string) {
					if line == tc.log {
						cancel()
					}
				},
			})
			require.ErrorIs(t, err, context.Canceled)
			e := coded(t, err)
			require.Equal(t, aferrors.AFBLD007, e.Code())
			require.Regexp(t, `^The build for web was stopped after \d+s, `, e.Message())
			require.True(t, strings.HasSuffix(e.Message(), ", "+tc.detail), e.Message())
			require.NotContains(t, e.NextStep(), "no build log")
			if tc.log != "" {
				require.Contains(t, res.Log, tc.log)
			}
		})
	}
}

// hangingDaemon is a Docker with the old builder that says something and then no more.
func hangingDaemon(t *testing.T, says string) *DockerBuilder {
	t.Helper()
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/build") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(says))
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(daemon.Close)
	cli, err := client.New(client.WithHost(daemon.URL), client.WithAPIVersion("1.44"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	return &DockerBuilder{cli: cli, clock: clock.New(), redactor: redact.New(), noCache: true}
}

func TestLastStep(t *testing.T) {
	for want, log := range map[string][]string{
		"":                                      nil,
		"#4 [2/3] RUN make":                     {"#4 [2/3] RUN make"},
		"#4 [2/3] RUN make (0.3 cc a.c)":        {"#4 [2/3] RUN make", "#5 [other 1/1] FROM b", "#4 0.3 cc a.c", "", "  "},
		"#7 0.1 its start was cut from the log": {"#5 [1/3] FROM a", "#7 0.1 its start was cut from the log"},
		"Step 2/9 : RUN a":                      {"Step 1/9 : FROM a", "Step 2/9 : RUN a", "#include <stdio.h>"},
	} {
		require.Equal(t, want, lastStep(log), "%q", log)
	}
}
