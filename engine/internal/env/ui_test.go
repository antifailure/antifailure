package env

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	reportpkg "github.com/antifailure/antifailure/engine/internal/report"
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

// Docker calls a container running before the database in it answers, and a page
// is timed from the moment the outage is said to be over.
func TestAnOutageIsOverWhenTheDatabaseAnswers(t *testing.T) {
	var steps []string
	step := func(name string, fails error) func(context.Context) error {
		return func(context.Context) error { steps = append(steps, name); return fails }
	}
	taken, silent := errors.New("the port is taken"), errors.New("no answer in a minute")

	require.NoError(t, startedAgain(step("start", nil), step("ask", nil))(t.Context()))
	require.Equal(t, []string{"start", "ask"}, steps)

	steps = nil
	require.ErrorIs(t, startedAgain(step("start", taken), step("ask", nil))(t.Context()), taken)
	require.Equal(t, []string{"start"}, steps, "one that is not running is not waited for")

	// Said to the runner, and tried again when the inspection ends.
	steps = nil
	gate, stop, err := serveOutage(func(context.Context) (func(context.Context) error, error) {
		return startedAgain(step("start", nil), step("ask", silent)), nil
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, ask(t, gate, gate.Token, "/break"))
	require.Equal(t, http.StatusInternalServerError, ask(t, gate, gate.Token, "/mend"))
	require.ErrorIs(t, stop(), silent)
	require.Equal(t, []string{"start", "ask", "start", "ask"}, steps)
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

// A problem that nobody compared must not hide one that the change is known to have.
func TestTheProblemThatFailsTheRunIsAKnownOneIfThereIsOne(t *testing.T) {
	open := reportpkg.Finding{Rule: "ui.dead_control", Level: reportpkg.LevelFail, NotChecked: true, Title: "open"}
	known := reportpkg.Finding{Rule: "ui.blank_page", Level: reportpkg.LevelFail, Title: "known"}
	warning := reportpkg.Finding{Rule: "ui.low_contrast", Level: reportpkg.LevelWarn, Title: "warning"}
	for want, found := range map[string][]reportpkg.Finding{
		"known": {warning, open, known}, "open": {warning, open, open}, "": {warning},
	} {
		rep := TestReport{UIFindings: found}
		require.Equal(t, want != "", rep.AnyFailed(), want)
		if f := rep.UIFailed(); want != "" {
			require.Equal(t, want, f.Title)
		} else {
			require.Nil(t, f)
		}
	}
}
