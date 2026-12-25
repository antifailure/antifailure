package cli

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// fakeChecks stands in for the orchestrator. The host checks wait for release or
// for the run to be cancelled, so a test decides what ends first.
type fakeChecks struct {
	mu      sync.Mutex
	asked   [][]string
	started chan struct{}
	release chan struct{}
	ended   chan struct{}
	hostErr error
	panics  bool
}

func newFakeChecks() *fakeChecks {
	return &fakeChecks{started: make(chan struct{}), release: make(chan struct{}), ended: make(chan struct{})}
}

func (f *fakeChecks) RunChecks(ctx context.Context, only []string) ([]check.Result, error) {
	f.mu.Lock()
	f.asked = append(f.asked, only)
	f.mu.Unlock()
	if slices.Contains(only, "unit") {
		defer close(f.ended)
		close(f.started)
		select {
		case <-f.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if f.panics {
			panic("boom")
		}
		if f.hostErr != nil {
			return nil, f.hostErr
		}
	}
	var out []check.Result
	for _, n := range only {
		out = append(out, check.Result{Name: n, Verdict: check.VerdictPass})
	}
	return out, nil
}

// mixedChecks lists a check of the machine, one of a service, and one of the
// machine again, so an order that is not the manifest's shows.
func mixedChecks() *schema.Manifest {
	return &schema.Manifest{Checks: []schema.Check{
		{Name: "unit", Command: "npm", Beside: true}, {Name: "probe", Command: "node", Service: "api"}, {Name: "types", Command: "tsc", Beside: true},
	}}
}

func beginChecks(f *fakeChecks, m *schema.Manifest) *earlyChecks {
	return startHostChecks(context.Background(), f, m, func(fn func() error) error { return fn() })
}

func rowNames(results []check.Result) (names []string) {
	for _, r := range results {
		names = append(names, r.Name+" "+r.Verdict)
	}
	return names
}

// The host checks are at work before anything asks for them, the service check
// is only made when it is asked for, and the rows come in the manifest's order.
func TestEarlyChecks_HostChecksRunBesideAndServiceChecksAfter(t *testing.T) {
	f := newFakeChecks()
	early := beginChecks(f, mixedChecks())
	select {
	case <-f.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the host checks did not start until something asked for them")
	}
	f.mu.Lock()
	require.Equal(t, [][]string{{"unit", "types"}}, f.asked, "a service check was made before the workflows were done")
	f.mu.Unlock()
	close(f.release)
	results, err := early.collect(context.Background(), f, mixedChecks())
	require.NoError(t, err)
	require.Equal(t, []string{"unit pass", "probe pass", "types pass"}, rowNames(results))
	require.Equal(t, [][]string{{"unit", "types"}, {"probe"}}, f.asked, "each check is made once")
}

// Collecting before the suite has ended waits for it. Load is measured next.
func TestEarlyChecks_CollectWaitsForThem(t *testing.T) {
	f := newFakeChecks()
	early := beginChecks(f, mixedChecks())
	got := make(chan []check.Result, 1)
	go func() {
		r, _ := early.collect(context.Background(), f, mixedChecks())
		got <- r
	}()
	select {
	case <-got:
		t.Fatal("the run went on while the suite was still using the machine")
	case <-time.After(50 * time.Millisecond):
	}
	close(f.release)
	require.Len(t, <-got, 3)
}

// Checks that could not run are blocked rows. As a note they would pass.
func TestEarlyChecks_ChecksThatDidNotRunAreBlocked(t *testing.T) {
	for name, set := range map[string]func(*fakeChecks){
		"error": func(f *fakeChecks) { f.hostErr = errors.New("no repository") },
		"panic": func(f *fakeChecks) { f.panics = true },
	} {
		f := newFakeChecks()
		set(f)
		early := beginChecks(f, mixedChecks())
		close(f.release)
		results, err := early.collect(context.Background(), f, mixedChecks())
		require.NoError(t, err, name)
		require.Equal(t, []string{"unit blocked", "probe pass", "types blocked"}, rowNames(results), name)
		require.Contains(t, results[0].Detail, "was not run: ", name)
	}
}

// A run that ends early ends the suite too, and does not return before it has.
func TestEarlyChecks_StopEndsThem(t *testing.T) {
	f := newFakeChecks()
	early := beginChecks(f, mixedChecks())
	<-f.started
	early.stop()
	select {
	case <-f.ended:
	default:
		t.Fatal("stop returned while the suite was still running")
	}
	early.stop()
}

func TestEarlyChecks_ASmallMachineMakesThemAllAtTheEnd(t *testing.T) {
	var none *earlyChecks
	none.stop()
	f := newFakeChecks()
	close(f.release)
	_, err := none.collect(context.Background(), f, mixedChecks())
	require.NoError(t, err)
	require.Equal(t, [][]string{nil}, f.asked)
}

func TestEarlyChecks_NothingToBegin(t *testing.T) {
	only := &schema.Manifest{Checks: []schema.Check{
		{Name: "probe", Command: "node", Service: "api", Beside: true},
		{Name: "after-the-workflows", Command: "npm"},
	}}
	require.Nil(t, beginChecks(newFakeChecks(), only))
}

// How a check came to its answer is in the report, not only on the terminal.
func TestRunCIChecks_TheNoteOfACheckIsInTheReport(t *testing.T) {
	var run report.Run
	e := withRedactor()
	e.Clock, e.Out = clock.New(), NewOutput(&strings.Builder{}, &strings.Builder{})
	runCIChecks(context.Background(), e, notedChecks{}, mixedChecks(), nil, &run)
	require.Equal(t, []string{"the check unit passed on its own"}, run.Notes)
}

type notedChecks struct{}

func (notedChecks) RunChecks(context.Context, []string) ([]check.Result, error) {
	return []check.Result{{Name: "unit", Verdict: check.VerdictPass, Note: "passed on its own"}, {Name: "types", Verdict: check.VerdictPass}}, nil
}
