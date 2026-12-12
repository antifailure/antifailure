package env

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
)

// These tests pin the place of the mail clear inside prepare: after the branch
// is returned, before the datastores, the platform values and any build, on
// both the serial and the overlapped path. They use the same fakes and the same
// order log as clearmail_order_internal_test.go. The order each test asserts is
// the order the code runs in, and the recorder steps are the test seams that
// noteStep provides (nil in production).

// prepareFor runs prepare on the orchestrator the way Up does, with a session
// and a phase recorder, and returns what prepare returns.
func prepareFor(t *testing.T, env *orderEnv) (*prepared, error) {
	t.Helper()
	ctx := context.Background()
	s, err := env.o.open(ctx, "test")
	require.NoError(t, err)
	t.Cleanup(s.close)
	rec := phasetime.New(clock.New(), func(phasetime.Event) {})
	return env.o.prepare(ctx, s, rec)
}

// at is the index of the first entry equal to want, or fails the test.
func at(t *testing.T, events []string, want string) int {
	t.Helper()
	for i, got := range events {
		if got == want {
			return i
		}
	}
	t.Fatalf("%q never happened; the order was %v", want, events)
	return -1
}

// count is how many entries equal want.
func count(events []string, want string) int {
	n := 0
	for _, e := range events {
		if e == want {
			n++
		}
	}
	return n
}

// ---------------------------------------------------------------------------
// The serial path: a provider with platform values
// ---------------------------------------------------------------------------

// a. The serial order. The clear is between the database phase and the
// datastores phase, and the build is the last thing, after the platform values.
func TestClearMailPrepare_SerialPathOrder(t *testing.T) {
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}}
	env := orderFixture(t, serialOrderDB{db})
	db.log = env.log

	p, err := prepareFor(t, env)
	require.NoError(t, err)
	require.NotNil(t, p.platform, "the serial path is taken for a provider with platform values")

	require.Equal(t, []string{"database", "clear", "readback", "datastores", "platform", "build"},
		env.log.snapshot())
}

// c. The serial path, clear refused. Up is the caller that matters here, because
// it is the one that removes the environment. Nothing builds and nothing starts,
// and the environment is torn down.
func TestClearMailPrepare_SerialPathRefusedClearStartsNoBuildAndTearsDown(t *testing.T) {
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{},
		clearErr: aferrors.Coded(aferrors.AFDB050, "reason", "refused")}
	env := orderFixture(t, serialOrderDB{db})
	db.log = env.log

	_, err := env.o.Up(context.Background())

	require.Equal(t, aferrors.AFDB050, codeOf(err), "the coded error reaches the caller unchanged")
	events := env.log.snapshot()
	require.Equal(t, []string{"database", "clear"}, prefix(steps(events), 2))
	require.NotContains(t, events, "build", "a build must never start after a refused clear on the serial path")
	require.NotContains(t, events, "datastores")
	require.NotContains(t, events, "platform")
	requireNoStart(t, events)
	require.Contains(t, events, "destroy", "teardown must destroy the branch")
	require.Contains(t, env.rt.down, env.o.envID, "teardown must ask the runtime to remove the environment")
}

// d. The build fails after a successful clear. The clear was recorded exactly
// once and before the build.
func TestClearMailPrepare_SerialPathBuildFailureAfterAGoodClear(t *testing.T) {
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}}
	env := orderFixture(t, serialOrderDB{db})
	db.log = env.log
	env.o.buildWith = func(_ context.Context, req build.Request) (build.Result, error) {
		if req.Service == "web" {
			return build.Result{}, errors.New("the build of web failed")
		}
		return build.Result{Service: req.Service, ImageRef: build.ImageRef(req)}, nil
	}

	_, err := prepareFor(t, env)

	require.Error(t, err)
	events := env.log.snapshot()
	require.Equal(t, 1, count(events, "clear"), "the clear is recorded exactly once")
	require.Equal(t, 1, count(events, "readback"))
	require.Less(t, at(t, events, "clear"), at(t, events, "build"), "the clear comes before the build")
	var refusal *mailClearRefusal
	require.False(t, errors.As(err, &refusal), "a build failure is not a refused clear and does not remove the environment in Up")
}

// e. The datastores phase fails after a good clear. The clear was recorded, and
// the failure is not a refused clear, so Up does not remove the environment for
// it (the normal failure path handles that, as it did before this change).
func TestClearMailPrepare_DatastoreFailureAfterAGoodClear(t *testing.T) {
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}}
	manifest := builtManifest + `
datastores:
  - name: events
    engine: clickhouse
    stance: golden
    source_url_env: PRODUCTION_CLICKHOUSE_URL
`
	env := orderFixtureWith(t, serialOrderDB{db}, manifest)
	db.log = env.log

	_, err := prepareFor(t, env)

	require.Error(t, err, "the datastore must fail for this test to mean anything")
	events := env.log.snapshot()
	require.Equal(t, 1, count(events, "clear"), "the clear was recorded before the datastores phase failed")
	require.Less(t, at(t, events, "clear"), at(t, events, "datastores"))
	require.NotContains(t, events, "platform")
	require.NotContains(t, events, "build")
	var refusal *mailClearRefusal
	require.False(t, errors.As(err, &refusal))
}

// ---------------------------------------------------------------------------
// The overlapped path: a provider without platform values
// ---------------------------------------------------------------------------

// b. The overlapped order. The build may start first; the clear is recorded
// before the datastores and the platform values; and the build request holds no
// value from the branch.
func TestClearMailPrepare_OverlappedPathOrderAndNoBranchValueInTheBuild(t *testing.T) {
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}}
	env := orderFixture(t, db)
	db.log = env.log

	var mu sync.Mutex
	var requests []build.Request
	env.o.buildWith = func(_ context.Context, req build.Request) (build.Result, error) {
		env.log.add("build")
		mu.Lock()
		requests = append(requests, req)
		mu.Unlock()
		return build.Result{Service: req.Service, ImageRef: build.ImageRef(req)}, nil
	}

	p, err := prepareFor(t, env)
	require.NoError(t, err)
	require.Nil(t, p.platform, "the overlapped path gives the build no platform values")

	events := env.log.snapshot()
	require.Less(t, at(t, events, "database"), at(t, events, "clear"))
	require.Less(t, at(t, events, "clear"), at(t, events, "datastores"))
	require.Less(t, at(t, events, "clear"), at(t, events, "platform"))
	require.Equal(t, 1, count(events, "clear"))

	// What the build can see, as far as the fakes make it observable: the
	// request's build arguments and its generated Dockerfile, if there is one.
	// The branch's reference and connection string must not be in either.
	branchRef := p.branch.ProviderRef
	require.NotEmpty(t, branchRef)
	secretDB := p.dbURL.Reveal()
	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, requests)
	for _, req := range requests {
		for name, value := range req.Args {
			require.NotContains(t, value, branchRef, "build argument %s carries the branch reference", name)
			if secretDB != "" {
				require.NotContains(t, value, secretDB, "build argument %s carries the branch connection string", name)
			}
		}
		require.NotContains(t, req.Dockerfile, branchRef, "the generated Dockerfile for %s carries the branch reference", req.Service)
	}
}

// b2. The overlapped path, clear refused. The speculative build is cancelled and
// waited for before prepare returns, so no build outlives it, and nothing after
// the clear runs.
func TestClearMailPrepare_OverlappedRefusedClearCancelsTheBuildAndWaitsForIt(t *testing.T) {
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{},
		clearErr: aferrors.Coded(aferrors.AFDB050, "reason", "refused")}
	env := orderFixture(t, db)
	db.log = env.log

	var started, returned atomic.Int32
	var sawCancel atomic.Bool
	env.o.buildWith = func(ctx context.Context, req build.Request) (build.Result, error) {
		started.Add(1)
		defer returned.Add(1)
		select {
		case <-ctx.Done():
			sawCancel.Store(true)
			return build.Result{}, ctx.Err()
		case <-time.After(5 * time.Second):
			return build.Result{Service: req.Service, ImageRef: build.ImageRef(req)}, nil
		}
	}

	p, err := prepareFor(t, env)

	require.Equal(t, aferrors.AFDB050, codeOf(err), "the refusal reaches the caller with its code")
	require.NotNil(t, p)
	require.Equal(t, started.Load(), returned.Load(), "every build that started has returned when prepare does")
	if started.Load() > 0 {
		require.True(t, sawCancel.Load(), "the speculative build must see its cancellation")
	}
	events := env.log.snapshot()
	require.NotContains(t, events, "datastores", "nothing after the refused clear may run")
	require.NotContains(t, events, "platform")
	requireNoStart(t, events)
}

// ---------------------------------------------------------------------------
// The previous release path with platform values
// ---------------------------------------------------------------------------

// The previous release rebuilds its services with the branch's platform values
// after the clear, in previousSpec. A provider with platform values is the only
// one that makes that rebuild, so this test uses the serial provider.
func TestClearMailOrder_Previous_PlatformRebuildComesAfterTheClear(t *testing.T) {
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}}
	env := orderFixture(t, serialOrderDB{db})
	db.log = env.log
	env.o.buildWith = func(_ context.Context, req build.Request) (build.Result, error) {
		env.log.add("build")
		return build.Result{Service: req.Service, ImageRef: build.ImageRef(req)}, nil
	}

	_, release, err := bringPreviousUp(t, env)
	require.NoError(t, err)
	require.NotNil(t, release)

	events := env.log.snapshot()
	// The first build is the caller's, before the branch exists, with no
	// platform values. Everything from the clear on is the bring up.
	require.Equal(t, "build", events[0], "the first build has no branch and runs before the clear")
	require.Equal(t, []string{"clear", "readback", "migrate", "persona", "runtime.up"}, steps(events))
	clearAt := at(t, events, "clear")
	require.Less(t, 0, clearAt)
	personaAt := at(t, events, "persona")
	upAt := at(t, events, "runtime.up")
	rebuilt := false
	for i := personaAt; i < upAt; i++ {
		if events[i] == "build" {
			rebuilt = true
		}
	}
	require.True(t, rebuilt, "the platform rebuild happens after the clear and before the runtime starts; order %v", events)
}
