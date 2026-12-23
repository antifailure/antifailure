package env

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func ask(t *testing.T, gate *outageDoc, token, path string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, gate.URL+path, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = res.Body.Close()
	return res.StatusCode
}

// Every order in which a runner can ask, stop asking, or disappear has to end
// with the database running.
func TestAnOutageIsAlwaysEnded(t *testing.T) {
	for name, asks := range map[string][]string{
		"asked for and ended":        {"/break", "/mend"},
		"asked for and never ended":  {"/break"},
		"ended without being asked":  {"/mend"},
		"asked for twice":            {"/break", "/break"},
		"ended twice":                {"/break", "/mend", "/mend"},
		"asked for again afterwards": {"/break", "/mend", "/break"},
		"never asked for":            {},
	} {
		t.Run(name, func(t *testing.T) {
			var broken atomic.Int32
			gate, stop, err := serveOutage(func(context.Context) (func(context.Context) error, error) {
				broken.Add(1)
				return func(context.Context) error { broken.Add(-1); return nil }, nil
			})
			require.NoError(t, err)
			for _, a := range asks {
				require.Equal(t, http.StatusOK, ask(t, gate, gate.Token, a))
				require.LessOrEqual(t, broken.Load(), int32(1), "one outage at a time")
			}
			require.NoError(t, stop())
			require.Zero(t, broken.Load())
		})
	}
}

func TestARunnerThatDiesMidRequestStillGetsTheDatabaseBack(t *testing.T) {
	var broken atomic.Int32
	started := make(chan struct{})
	gate, stop, err := serveOutage(func(context.Context) (func(context.Context) error, error) {
		close(started)
		time.Sleep(200 * time.Millisecond)
		broken.Add(1)
		return func(context.Context) error { broken.Add(-1); return nil }, nil
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, gate.URL+"/break", nil)
		req.Header.Set("Authorization", "Bearer "+gate.Token)
		if res, err := http.DefaultClient.Do(req); err == nil {
			_ = res.Body.Close()
		}
	}()
	<-started
	cancel()
	require.NoError(t, stop())
	require.Zero(t, broken.Load())
}

func TestNobodyElseCanStopTheDatabase(t *testing.T) {
	gate, stop, err := serveOutage(func(context.Context) (func(context.Context) error, error) {
		t.Error("a request without the token reached the database")
		return func(context.Context) error { return nil }, nil
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, ask(t, gate, "", "/break"))
	require.Equal(t, http.StatusUnauthorized, ask(t, gate, gate.Token+"x", "/break"))
	require.NoError(t, stop())
}

func TestADatabaseThatWillNotStartIsReported(t *testing.T) {
	gate, stop, err := serveOutage(func(context.Context) (func(context.Context) error, error) {
		return func(context.Context) error { return errors.New("no") }, nil
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, ask(t, gate, gate.Token, "/break"))
	require.Equal(t, http.StatusInternalServerError, ask(t, gate, gate.Token, "/mend"))
	require.Error(t, stop())
}

func TestAChangeCutShortCannotSayWhatItReaches(t *testing.T) {
	some := []change.File{{Path: "README.md"}}
	for name, tc := range map[string]struct {
		files     []change.File
		truncated bool
		err       error
		read      bool
	}{
		"whole": {some, false, nil, true}, "cut short": {some, true, nil, false},
		"empty": {nil, false, nil, false}, "unreadable": {some, false, errors.New("no base"), false},
	} {
		_, read := changedPaths(tc.files, tc.truncated, tc.err)
		require.Equal(t, tc.read, read, name)
	}
}

// The manifest is all it is given, so a refused host cannot get in. One that is
// only covered by a pattern is a name the application made, and is not written.
func TestOnlyHostsTheManifestNamesMayBeRepeated(t *testing.T) {
	rules := func(hosts ...string) *schema.Manifest {
		e := &schema.Egress{}
		for _, h := range hosts {
			e.Rules = append(e.Rules, schema.EgressRule{Host: h, Mode: schema.ModeBlock})
		}
		return &schema.Manifest{Egress: e}
	}
	require.Equal(t, []string{"api.github.com", "api.stripe.com"}, namedHosts(rules("api.stripe.com", "*.example.com", "api.github.com", "api.stripe.com")))
	require.Empty(t, namedHosts(&schema.Manifest{}))
}
