package dockerutil_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// puller is a daemon that gives one answer after another, and its last for ever.
type puller struct {
	answers []answer
	at      []time.Time
	open    int
}

type answer struct {
	body string
	cut  bool
	err  error
}

func (p *puller) ImagePull(context.Context, string, client.ImagePullOptions) (client.ImagePullResponse, error) {
	a := p.answers[min(len(p.at), len(p.answers)-1)]
	p.at = append(p.at, time.Now())
	if a.err != nil {
		return nil, a.err
	}
	p.open++
	var r io.Reader = strings.NewReader(a.body)
	if a.cut {
		r = io.MultiReader(r, brokenReader{})
	}
	return &pullStream{Reader: r, p: p}, nil
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

type pullStream struct {
	client.ImagePullResponse
	io.Reader
	p *puller
}

func (s *pullStream) Read(b []byte) (int, error) { return s.Reader.Read(b) }
func (s *pullStream) Close() error               { s.p.open--; return nil }

const (
	pulling = `{"status":"Pulling from acme/db","id":"17"}` + "\n"
	done    = pulling + `{"status":"Download complete","id":"a"}` + "\n" + `{"status":"Download complete","id":"b"}` + "\n"
)

func failed(why string) answer {
	return answer{body: pulling + `{"errorDetail":{"message":` + quoted(why) + `},"error":` + quoted(why) + `}` + "\n"}
}

func quoted(s string) string { return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"` }

func TestPullImage_SaysWhyAndTriesAgainOnlyWhatCanPass(t *testing.T) {
	const ref = "acme/timeout:17"
	for name, c := range map[string]struct {
		answers []answer
		pulls   int
		says    string // empty for a pull that succeeds
	}{
		"a pull that works":     {[]answer{{body: done}}, 1, ""},
		"timeout, then success": {[]answer{failed(`Get "https://r.test/v2/": net/http: TLS handshake timeout`), {body: done}}, 2, ""},
		"reset, then success":   {[]answer{failed("read tcp 10.0.0.1:1->10.0.0.2:443: connection reset by peer"), {body: done}}, 2, ""},
		"cut off, then success": {[]answer{{body: pulling, cut: true}, {body: done}}, 2, ""},
		"half a message":        {[]answer{{body: pulling + `{"status":"Down`}}, 3, "reading the pull's progress: unexpected EOF (tried 3 times)"},
		"the daemon is away":    {[]answer{{err: cerrdefs.ErrUnavailable.WithMessage("starting")}, {body: done}}, 2, ""},
		"no answer in time":     {[]answer{{err: errors.New("Get https://r.test/v2/: i/o timeout")}, {body: done}}, 2, ""},
		"a server error": {[]answer{failed("received unexpected HTTP status: 503 Service Unavailable")}, 3,
			"received unexpected HTTP status: 503 Service Unavailable (tried 3 times)"},
		"the registry closes": {[]answer{failed(`Get "https://r.test/v2/": EOF`)}, 3, `Get "https://r.test/v2/": EOF (tried 3 times)`},
		"no such tag": {[]answer{failed("manifest for " + ref + " not found: manifest unknown")}, 1,
			"manifest for " + ref + " not found: manifest unknown"},
		"denied": {[]answer{failed("pull access denied for acme/x, repository does not exist")}, 1,
			"pull access denied for acme/x, repository does not exist"},
		"the limit": {[]answer{failed("toomanyrequests: You have reached your pull rate limit")}, 1,
			"toomanyrequests: You have reached your pull rate limit"},
		"an answer beside a timeout": {[]answer{failed("denied: the token timed out")}, 1, "denied: the token timed out"},
		"an image called timeout":    {[]answer{failed("no space left on device, writing " + ref)}, 1, "no space left on device, writing " + ref},
		"a repository called timeout": {[]answer{failed("https://r.test/v2/acme/timeout/: disk is full")}, 1,
			"https://r.test/v2/acme/timeout/: disk is full"},
		"only the older field": {[]answer{{body: `{"error":"disk is full"}`}}, 1, "disk is full"},
		"only the newer field": {[]answer{{body: `{"errorDetail":{"message":"disk is full"}}`}}, 1, "disk is full"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &puller{answers: c.answers}
				err := dockerutil.PullImage(t.Context(), p, ref, nil)
				if c.says == "" {
					require.NoError(t, err)
				} else {
					require.EqualError(t, err, c.says)
				}
				require.Len(t, p.at, c.pulls)
				require.Zero(t, p.open, "a stream was left open")
				for i, wait := range []time.Duration{time.Second, 2 * time.Second}[:c.pulls-1] {
					require.Equal(t, wait, p.at[i+1].Sub(p.at[i]))
				}
			})
		})
	}
}

func TestPullImage_StopsWhenTheCallerDoes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &puller{answers: []answer{failed("i/o timeout")}}
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		start := time.Now()
		err := dockerutil.PullImage(ctx, p, "acme/db:17", nil)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.EqualError(t, err, "i/o timeout (context deadline exceeded)")
		require.Equal(t, 300*time.Millisecond, time.Since(start), "the wait outlived the caller")
		require.Len(t, p.at, 1)
	})
	synctest.Test(t, func(t *testing.T) {
		p := &puller{answers: []answer{{err: context.DeadlineExceeded}}}
		ctx, cancel := context.WithTimeout(t.Context(), 0)
		defer cancel()
		err := dockerutil.PullImage(ctx, p, "acme/db:17", nil)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.EqualError(t, err, "context deadline exceeded", "said twice")
		require.Len(t, p.at, 1)
	})
}

func TestPullImage_ShowsNoCredentials(t *testing.T) {
	for says, want := range map[string]string{
		`Get "https://bob:hunter2@r.test/v2/": disk is full`:              `Get "https://***@r.test/v2/": disk is full`,
		`Get "https://cdn.test/blob?sig=abc%2Bdef&se=2026": disk is full`: `Get "https://cdn.test/blob?***": disk is full`,
		`header Authorization: Bearer abcdefghijklmnop0123456789 refused`: "",
	} {
		err := dockerutil.PullImage(t.Context(), &puller{answers: []answer{failed(says)}}, "acme/db:17", nil)
		require.Error(t, err)
		if want != "" {
			require.EqualError(t, err, want)
		}
		require.NotContains(t, err.Error(), "abcdefghijklmnop0123456789")
	}
}

func TestPullImage_KeepsTheKindOfError(t *testing.T) {
	p := &puller{answers: []answer{{err: cerrdefs.ErrNotFound.WithMessage("no such repository")}}}
	require.True(t, cerrdefs.IsNotFound(dockerutil.PullImage(t.Context(), p, "acme/db:17", nil)))
}

func TestPullImage_TellsEachStatusOnce(t *testing.T) {
	var heard []string
	p := &puller{answers: []answer{{body: done}}}
	require.NoError(t, dockerutil.PullImage(t.Context(), p, "acme/db:17", func(s string) { heard = append(heard, s) }))
	require.Equal(t, []string{"Pulling from acme/db", "Download complete"}, heard)
}

// The same through the real client, because what a cut connection looks like is
// up to it and not to a stand-in.
func TestPullImage_ThroughTheClient(t *testing.T) {
	pulls := 0
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		pulls++
		if pulls == 1 {
			_, _ = io.WriteString(w, pulling)
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		_, _ = io.WriteString(w, failed("toomanyrequests: slow down").body)
	}))
	defer daemon.Close()
	cli, err := client.New(client.WithHost(daemon.URL), client.WithAPIVersion("1.44"))
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	require.EqualError(t, dockerutil.PullImage(t.Context(), cli, "acme/db:17", nil), "toomanyrequests: slow down")
	require.Equal(t, 2, pulls)
}

// A sealed installation asks the daemon for nothing, also when the caller did
// not look, and the answer is not tried again.
func TestASealedInstallationPullsNothing(t *testing.T) {
	airgap.Reset()
	t.Cleanup(airgap.Reset)
	airgap.Seal("the image pull test")
	p := &puller{answers: []answer{{body: `{"status":"done"}`}}}
	start := time.Now()
	require.ErrorIs(t, dockerutil.PullImage(context.Background(), p, "example/image:latest", nil), airgap.ErrSealed)
	require.Empty(t, p.at)
	require.Less(t, time.Since(start), time.Second, "it was tried again")
}
