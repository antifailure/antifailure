package cli

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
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
	results, err := early.collect(context.Background(), f, mixedChecks(), nil)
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
		r, _ := early.collect(context.Background(), f, mixedChecks(), nil)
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
		results, err := early.collect(context.Background(), f, mixedChecks(), nil)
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
	_, err := none.collect(context.Background(), f, mixedChecks(), nil)
	require.NoError(t, err)
	_, err = none.collect(context.Background(), f, mixedChecks(), []string{"probe"})
	require.NoError(t, err)
	require.Equal(t, [][]string{nil, {"probe"}}, f.asked)
}

func TestEarlyChecks_NothingToBegin(t *testing.T) {
	only := &schema.Manifest{Checks: []schema.Check{
		{Name: "probe", Command: "node", Service: "api", Beside: true},
		{Name: "after-the-workflows", Command: "npm"},
		{Name: "in-an-image", Command: "npm", Image: "node:24", Beside: true},
	}}
	require.Nil(t, beginChecks(newFakeChecks(), only))
}

// suiteCopy is a copy whose workflows end only once the unit suite has begun, or
// after a moment when it never does.
type suiteCopy struct {
	*fakeCopy
	begun  chan struct{}
	beside bool
	mu     sync.Mutex
	asked  [][]string
}

func (f *suiteCopy) Test(ctx context.Context, opts env.TestOptions) (*env.TestReport, error) {
	select {
	case <-f.begun:
		f.beside = true
	case <-time.After(300 * time.Millisecond):
	}
	return f.fakeCopy.Test(ctx, opts)
}

func (f *suiteCopy) RunChecks(_ context.Context, only []string) ([]check.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, only)
	if len(f.asked) == 1 {
		close(f.begun)
	}
	var out []check.Result
	for _, c := range f.m.Checks {
		if only == nil || slices.Contains(only, c.Name) {
			out = append(out, check.Result{Name: c.Name, Verdict: check.VerdictPass, Note: map[string]string{"unit": "passed on its own"}[c.Name]})
		}
	}
	return out, nil
}

// The whole run: a suite marked beside is at work while the workflows are, on a
// machine with room, and each check is in the report once. How it came to its
// answer is in the report too, not only on the terminal.
func TestAfCI_ASuiteMarkedBesideRunsWhileTheWorkflowsDo(t *testing.T) {
	for name, c := range map[string]struct {
		cpus   int
		only   []string
		beside bool
		asked  [][]string
		rows   int
	}{
		"room":              {cpus: hostCheckCPUs, beside: true, asked: [][]string{{"unit", "types"}, {"probe"}}, rows: 3},
		"a small machine":   {cpus: hostCheckCPUs - 1, asked: [][]string{nil}, rows: 3},
		"only some of them": {cpus: hostCheckCPUs, only: []string{"probe"}, asked: [][]string{{"probe"}}, rows: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := &suiteCopy{fakeCopy: newFakeCopy("app/main.go"), begun: make(chan struct{})}
			f.m.Checks = mixedChecks().Checks
			plan := everything(f.m, false)
			plan.Checks = c.only
			out := runChangeCheck(t.Context(), checkEnv(t, &bytes.Buffer{}), f, f.m, checkOptions{
				command: "af ci", plan: plan, throwaway: true, fresh: true, attempts: defaultAttempts, freeCPUs: c.cpus,
			})
			require.Equal(t, c.beside, f.beside)
			require.Equal(t, c.asked, f.asked)
			require.Len(t, out.Run.Checks, c.rows)
			if c.only == nil {
				require.Contains(t, out.Run.Notes, "the check unit passed on its own")
			}
		})
	}
}
