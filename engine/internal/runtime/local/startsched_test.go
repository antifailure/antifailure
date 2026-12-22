package local

import (
	"context"
	"errors"
	"net"
	"net/http"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// The scheduler tests do not start a daemon. Every gate is a channel, so each
// ordering is forced rather than hoped for. The only timed step is the settle
// below, and it is used to show that something did NOT happen, which no channel
// can show on its own. These tests are not parallel: some count goroutines, and
// the fake docker used by the readiness test sets process environment.

// schedSettle is how long a negative check waits for an event that must not
// happen. A positive wait never uses it.
const schedSettle = 50 * time.Millisecond

// schedWait is the longest any positive wait may take before the test fails
// instead of hanging.
const schedWait = 5 * time.Second

func awaitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(schedWait):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func requireStillOpen(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("%s happened too early", what)
	case <-time.After(schedSettle):
	}
}

func awaitResult(t *testing.T, res <-chan error) error {
	t.Helper()
	select {
	case err := <-res:
		return err
	case <-time.After(schedWait):
		t.Fatal("runScheduled did not return")
		return nil
	}
}

func schedCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*schedWait)
	t.Cleanup(cancel)
	return ctx
}

// Independent services start together, not one after the other.
func TestRunScheduled_IndependentItemsLaunchAtOnce(t *testing.T) {
	items := []schedItem{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	barrier := make(chan struct{})
	var entered sync.WaitGroup
	entered.Add(len(items))
	go func() {
		entered.Wait()
		close(barrier)
	}()

	// Each launch waits for all three to be inside before any returns. A run
	// that started them one at a time would wait here until the timeout.
	attempted, err := runScheduled(schedCtx(t), items, schedFuncs{
		Launch: func(ctx context.Context, i int) error {
			entered.Done()
			select {
			case <-barrier:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	})
	require.NoError(t, err)
	require.Equal(t, []bool{true, true, true}, attempted)
}

// A dependent launches only after its dependency is ready, and an unrelated
// item overlaps the dependency while it is still in flight.
func TestRunScheduled_DependentWaitsForItsDependencyToBeReady(t *testing.T) {
	items := []schedItem{
		{Name: "a"},
		{Name: "b", DependsOn: []string{"a"}},
		{Name: "c"},
	}
	aEntered := make(chan struct{})
	releaseA := make(chan struct{})
	cDone := make(chan struct{})
	bStarted := make(chan struct{})
	var aReturned, bSawAReturned atomic.Bool

	res := make(chan error, 1)
	go func() {
		_, err := runScheduled(schedCtx(t), items, schedFuncs{
			Launch: func(ctx context.Context, i int) error {
				switch items[i].Name {
				case "a":
					close(aEntered)
					select {
					case <-releaseA:
					case <-ctx.Done():
						return ctx.Err()
					}
					aReturned.Store(true)
					return nil
				case "b":
					bSawAReturned.Store(aReturned.Load())
					close(bStarted)
					return nil
				default:
					// c starts while a is in flight, so it is not held back by
					// a's dependents.
					<-aEntered
					close(cDone)
					return nil
				}
			},
		})
		res <- err
	}()

	awaitClosed(t, cDone, "the independent item to finish while its neighbour was in flight")
	requireStillOpen(t, bStarted, "the dependent starting before its dependency was ready")
	close(releaseA)
	awaitClosed(t, bStarted, "the dependent to start once its dependency was ready")
	require.NoError(t, awaitResult(t, res))
	require.True(t, bSawAReturned.Load(), "the dependent launched before its dependency had returned")
}

// Migrations never overlap and run in index order, even when the gates of the
// later ones are opened first.
func TestRunScheduled_MigrationsRunOneAtATimeInIndexOrder(t *testing.T) {
	items := []schedItem{
		{Name: "a", HasMigration: true},
		{Name: "b", HasMigration: true},
		{Name: "c", HasMigration: true},
	}
	gates := make([]chan struct{}, len(items))
	for i := range gates {
		gates[i] = make(chan struct{})
	}
	var mu sync.Mutex
	var order []int
	inFlight, maxInFlight := 0, 0
	firstEntered := make(chan struct{})

	res := make(chan error, 1)
	go func() {
		_, err := runScheduled(schedCtx(t), items, schedFuncs{
			Migrate: func(ctx context.Context, i int) error {
				mu.Lock()
				inFlight++
				if inFlight > maxInFlight {
					maxInFlight = inFlight
				}
				order = append(order, i)
				if i == 0 {
					close(firstEntered)
				}
				mu.Unlock()
				select {
				case <-gates[i]:
				case <-ctx.Done():
					return ctx.Err()
				}
				mu.Lock()
				inFlight -= 1
				mu.Unlock()
				return nil
			},
			Launch: func(context.Context, int) error { return nil },
		})
		res <- err
	}()

	awaitClosed(t, firstEntered, "the first migration to start")
	// Open the later gates first. Neither later migration may start, because
	// the first one has not finished.
	close(gates[2])
	close(gates[1])
	time.Sleep(schedSettle)
	mu.Lock()
	require.Equal(t, []int{0}, order, "a later migration started while the first was running")
	mu.Unlock()

	close(gates[0])
	require.NoError(t, awaitResult(t, res))
	require.Equal(t, []int{0, 1, 2}, order)
	require.Equal(t, 1, maxInFlight, "two migrations overlapped")
}

// A later item with no migration waits for an earlier migration to finish, but
// not for the earlier item to become ready.
func TestRunScheduled_LaterItemWaitsForEarlierMigrationNotEarlierLaunch(t *testing.T) {
	items := []schedItem{
		{Name: "a", HasMigration: true},
		{Name: "b"},
	}
	migrateAEntered := make(chan struct{})
	releaseMigrateA := make(chan struct{})
	aLaunched := make(chan struct{})
	releaseLaunchA := make(chan struct{})
	bLaunched := make(chan struct{})
	var aLaunchReturned, bSawALaunchReturned atomic.Bool

	res := make(chan error, 1)
	go func() {
		_, err := runScheduled(schedCtx(t), items, schedFuncs{
			Migrate: func(ctx context.Context, i int) error {
				close(migrateAEntered)
				select {
				case <-releaseMigrateA:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			},
			Launch: func(ctx context.Context, i int) error {
				if items[i].Name == "a" {
					close(aLaunched)
					select {
					case <-releaseLaunchA:
					case <-ctx.Done():
						return ctx.Err()
					}
					aLaunchReturned.Store(true)
					return nil
				}
				bSawALaunchReturned.Store(aLaunchReturned.Load())
				close(bLaunched)
				return nil
			},
		})
		res <- err
	}()

	awaitClosed(t, migrateAEntered, "a's migration to start")
	requireStillOpen(t, bLaunched, "b launching while a's migration was still running")
	close(releaseMigrateA)

	// a is now in its health wait, and b may go ahead of it.
	awaitClosed(t, aLaunched, "a to launch once its migration finished")
	awaitClosed(t, bLaunched, "b to launch once a's migration finished")
	require.False(t, bSawALaunchReturned.Load(), "b waited for a's health check, which is not required")

	close(releaseLaunchA)
	require.NoError(t, awaitResult(t, res))
}

// The first failure cancels an item that is still running. runScheduled waits
// for that item to return, and the dependents of the failed item never run.
func TestRunScheduled_FailureCancelsSiblingsAndWaitsForThem(t *testing.T) {
	items := []schedItem{
		{Name: "a"},
		{Name: "b"},
		{Name: "c", DependsOn: []string{"a"}},
	}
	errA := errors.New("a failed")
	bEntered := make(chan struct{})
	releaseB := make(chan struct{})
	var bSawCancel, bReturned, cCalled atomic.Bool

	res := make(chan error, 1)
	go func() {
		_, err := runScheduled(schedCtx(t), items, schedFuncs{
			Launch: func(ctx context.Context, i int) error {
				switch items[i].Name {
				case "a":
					<-bEntered
					return errA
				case "b":
					close(bEntered)
					<-ctx.Done()
					bSawCancel.Store(true)
					// Held here so that a runScheduled which stopped waiting
					// early would be seen returning while b is still running.
					<-releaseB
					bReturned.Store(true)
					return ctx.Err()
				default:
					cCalled.Store(true)
					return nil
				}
			},
		})
		res <- err
	}()

	select {
	case <-res:
		t.Fatal("runScheduled returned while b was still running")
	case <-time.After(schedSettle):
	}
	close(releaseB)
	err := awaitResult(t, res)
	require.ErrorIs(t, err, errA)
	require.True(t, bSawCancel.Load(), "b was not cancelled when a failed")
	require.True(t, bReturned.Load(), "runScheduled returned before b had returned")
	require.False(t, cCalled.Load(), "a dependent of the failed item was launched")
}

// Two real failures: the lower index wins, even though the higher one happened
// first. The lower one only fails after it has been cancelled by the other, so
// it is a real failure that arrives late, not an echo.
func TestRunScheduled_ReportsLowestIndexRealFailure(t *testing.T) {
	items := []schedItem{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	errLow := errors.New("low index failed")
	errHigh := errors.New("high index failed")
	// c waits for a to be launched. On a busy machine c failed first, and a was
	// then never launched, so there was one real failure and not two.
	aLaunched := make(chan struct{})

	_, err := runScheduled(schedCtx(t), items, schedFuncs{
		Launch: func(ctx context.Context, i int) error {
			switch items[i].Name {
			case "a":
				close(aLaunched)
				<-ctx.Done()
				return errLow
			case "c":
				<-aLaunched
				return errHigh
			}
			return nil
		},
	})
	require.ErrorIs(t, err, errLow)
	require.NotErrorIs(t, err, errHigh)
}

// A cancelled caller gets its own error back, and nothing hangs.
func TestRunScheduled_ParentCancelReturnsContextError(t *testing.T) {
	items := []schedItem{{Name: "a"}, {Name: "b"}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	aEntered := make(chan struct{})
	bEntered := make(chan struct{})
	var returned atomic.Int32
	res := make(chan struct {
		attempted []bool
		err       error
	}, 1)
	go func() {
		attempted, err := runScheduled(ctx, items, schedFuncs{
			Launch: func(ctx context.Context, i int) error {
				defer returned.Add(1)
				if items[i].Name == "a" {
					close(aEntered)
				} else {
					close(bEntered)
				}
				<-ctx.Done()
				return ctx.Err()
			},
		})
		res <- struct {
			attempted []bool
			err       error
		}{attempted, err}
	}()

	awaitClosed(t, aEntered, "a to launch")
	awaitClosed(t, bEntered, "b to launch")
	cancel()
	var got struct {
		attempted []bool
		err       error
	}
	select {
	case got = <-res:
	case <-time.After(schedWait):
		t.Fatal("runScheduled did not return after its context was cancelled")
	}
	require.ErrorIs(t, got.err, context.Canceled)
	require.Equal(t, []bool{true, true}, got.attempted)
	require.Equal(t, int32(2), returned.Load(), "a launch was still running when runScheduled returned")
}

// startOrder refuses these before anything starts, and the scheduler refuses
// them again so that a hand built list cannot hang it. No step may run.
func TestRunScheduled_RefusesMissingDependencyAndCycle(t *testing.T) {
	never := schedFuncs{
		Migrate: func(context.Context, int) error { panic("a migration ran for an unsatisfiable list") },
		Launch:  func(context.Context, int) error { panic("a launch ran for an unsatisfiable list") },
	}

	_, err := runScheduled(schedCtx(t), []schedItem{{Name: "a", DependsOn: []string{"ghost"}}}, never)
	requireCode(t, err, aferrors.AFRUN042)

	_, err = runScheduled(schedCtx(t), []schedItem{
		{Name: "a", DependsOn: []string{"b"}},
		{Name: "b", DependsOn: []string{"a"}},
	}, never)
	requireCode(t, err, aferrors.AFRUN041)
}

// Every goroutine a run starts is gone when it returns, whether the run
// succeeded or failed.
func TestRunScheduled_LeavesNoGoroutinesBehind(t *testing.T) {
	before := runtime.NumGoroutine()

	_, _ = runScheduled(schedCtx(t), []schedItem{{Name: "a"}, {Name: "b"}, {Name: "c", DependsOn: []string{"a"}}}, schedFuncs{
		Launch: func(ctx context.Context, i int) error {
			if i == 0 {
				return errors.New("fail")
			}
			<-ctx.Done()
			return ctx.Err()
		},
	})
	_, _ = runScheduled(schedCtx(t), []schedItem{{Name: "a", HasMigration: true}, {Name: "b"}}, schedFuncs{
		Migrate: func(context.Context, int) error { return nil },
		Launch:  func(context.Context, int) error { return nil },
	})

	// Polled here rather than with require.Eventually, because testify runs
	// its condition on a goroutine of its own, and that goroutine would be
	// counted against the baseline it is supposed to return to.
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	require.LessOrEqual(t, runtime.NumGoroutine(), before, "goroutines started by runScheduled are still running")
}

// closedLocalPort returns a loopback port with nothing listening on it.
func closedLocalPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := l.Addr().(*net.TCPAddr).Port
	require.NoError(t, l.Close())
	return port
}

// The readiness poll starts at a tenth of a second, grows by half again each
// time, and stops growing at half a second. The still waiting line appears once
// per ten seconds of clock time. Each wait is checked to the nanosecond: it does
// not end a nanosecond early, and it ends on time.
func TestWaitReady_BacksOffToHalfASecondAndReportsEveryTenSeconds(t *testing.T) {
	const inspectKey = "GET /containers/c1/json"
	fd := fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		inspectKey: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"c1","State":{"Running":true,"Status":"running"}}`))
		},
	}, fakes.BehaviorAnswer)

	start := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	fake := clock.NewFake(start)
	r, err := New(Options{Clock: fake})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var reports []time.Time
	progress := func(line string) {
		mu.Lock()
		defer mu.Unlock()
		if line != "web: still waiting" {
			t.Errorf("unexpected progress line %q", line)
			return
		}
		reports = append(reports, fake.Now())
	}

	s := provider.ServiceSpec{Name: "web", Kind: "web", Port: 8080}
	port := closedLocalPort(t)
	done := make(chan error, 1)
	go func() {
		done <- r.waitReady(ctx, s, "c1", port, time.Hour, progress)
	}()

	inspects := func() int {
		n := 0
		for _, k := range fd.Requests() {
			if k == inspectKey {
				n++
			}
		}
		return n
	}
	// The waits the poll is meant to use, from the first one on. Every wait
	// after the fourth is the cap.
	expectedWait := func(step int) time.Duration {
		waits := []time.Duration{
			100 * time.Millisecond,
			150 * time.Millisecond,
			225 * time.Millisecond,
			337500 * time.Microsecond,
		}
		if step < len(waits) {
			return waits[step]
		}
		return 500 * time.Millisecond
	}

	var elapsed time.Duration
	for step := 0; elapsed < 25*time.Second; step++ {
		w := expectedWait(step)
		require.NoError(t, fake.BlockUntil(ctx, 1), "poll %d never started waiting", step)
		require.Equal(t, step+1, inspects(), "poll %d did not probe exactly once", step)
		fake.Advance(w - time.Nanosecond)
		require.Equal(t, 1, fake.WaiterCount(), "poll %d: the wait ended before %v", step, w)
		fake.Advance(time.Nanosecond)
		require.Eventually(t, func() bool { return inspects() == step+2 },
			schedWait, time.Millisecond, "poll %d: the wait did not end at %v", step, w)
		elapsed += w
	}

	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(schedWait):
		t.Fatal("waitReady did not return after its context was cancelled")
	}

	mu.Lock()
	got := append([]time.Time(nil), reports...)
	mu.Unlock()
	require.Len(t, got, 2, "the still waiting line should appear once per ten seconds")
	first := got[0].Sub(start)
	gap := got[1].Sub(got[0])
	require.GreaterOrEqual(t, first, 10*time.Second)
	require.Less(t, first, 10*time.Second+500*time.Millisecond)
	require.GreaterOrEqual(t, gap, 10*time.Second)
	require.Less(t, gap, 10*time.Second+500*time.Millisecond)
}
