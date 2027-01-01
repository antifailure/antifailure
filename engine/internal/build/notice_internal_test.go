package build

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

// A notice sent to Progress is hidden unless verbose was asked for.
func TestNotice_IsNotSentWithTheBuildOutput(t *testing.T) {
	t.Parallel()
	var progress, notice []string
	req := Request{Progress: func(l string) { progress = append(progress, l) }}
	req.notice("a")
	require.Equal(t, []string{"a"}, progress)
	req.Notice = func(l string) { notice = append(notice, l) }
	req.notice("b")
	require.Equal(t, []string{"a"}, progress)
	require.Equal(t, []string{"b"}, notice)
	Request{}.notice("nobody listens")
}

func TestPlatformArgs_AreSetForTheOldBuilder(t *testing.T) {
	t.Parallel()
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Version":"29.1.3","ApiVersion":"1.44","Os":"linux","Arch":"arm64"}`))
	}))
	defer daemon.Close()
	cli, err := client.New(client.WithHost(daemon.URL), client.WithAPIVersion("1.44"))
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	b := &DockerBuilder{cli: cli}

	mine := "amd64"
	got := b.platformArgs(t.Context(), map[string]*string{"TARGETARCH": &mine, "EMPTY": nil})
	require.Equal(t, "amd64", *got["TARGETARCH"], "a value the project set wins")
	require.Equal(t, "arm64", *got["BUILDARCH"])
	require.Equal(t, "linux", *got["TARGETOS"])
	require.Equal(t, "linux/arm64", *got["TARGETPLATFORM"])
	require.Contains(t, got, "EMPTY")

	daemon.Close()
	require.Len(t, b.platformArgs(t.Context(), map[string]*string{"TARGETARCH": &mine}), 1)
}
