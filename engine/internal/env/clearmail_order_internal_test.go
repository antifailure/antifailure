package env

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// These tests run the real Up and the real previous release path with fakes,
// and record the order of the steps that matter to the mail clear. Nothing
// here needs Docker or Postgres: the database, the runtime and the persona
// step are the only things faked, and the build is the same stub the platform
// tests use. The order each test asserts is the order the code runs in.
//
// The two paths differ, and the tests say so. Up starts its services before
// the persona step, because the personas are written to a running database
// that the services have just migrated. The previous release path creates its
// personas before its services start, because it applies the migrations
// itself and the personas are rows in those migrated tables.

// orderLog is the one shared record of what happened, in the order it happened.
type orderLog struct {
	mu     sync.Mutex
	events []string
}

func (l *orderLog) add(event string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

func (l *orderLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.events...)
}

// orderDB is a database provider with the mail capability. Branch, ConnString
// and the rest come from the fake database. The clear records its steps in the
// shared log: "clear" when the request is sent, and "readback" when the
// provider reads the settings back and they show the mail cleared.
type orderDB struct {
	*fakeDB
	log      *orderLog
	clearErr error // the clear request fails before any read back
	stale    bool  // the read back still shows production's mail provider
	emptyRef bool  // Branch returns a branch with no provider reference
}

func (d *orderDB) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	b, err := d.fakeDB.Branch(ctx, version, envID)
	if err != nil {
		return b, err
	}
	if d.emptyRef {
		b.ProviderRef = ""
	}
	return b, nil
}

func (d *orderDB) Destroy(ctx context.Context, b provider.Branch) error {
	d.log.add("destroy")
	return d.fakeDB.Destroy(ctx, b)
}

func (d *orderDB) ClearAuthMail(_ context.Context, _ provider.Branch) error {
	d.log.add("clear")
	if d.clearErr != nil {
		return d.clearErr
	}
	d.log.add("readback")
	if d.stale {
		return errors.New("the branch's mail settings still name production's provider")
	}
	return nil
}

// orderRuntime is the fake runtime, which records "runtime.up" when a service
// start is asked for. The record is taken before the fake's own Up, so a start
// that the fake then refuses still shows up.
type orderRuntime struct {
	*fakeRT
	log *orderLog
}

func (r *orderRuntime) Up(ctx context.Context, spec provider.EnvSpec) (provider.Env, error) {
	r.log.add("runtime.up")
	return r.fakeRT.Up(ctx, spec)
}

type orderRuntimeProvider struct {
	name string
	rt   *orderRuntime
}

func (p *orderRuntimeProvider) Name() string { return p.name }

func (p *orderRuntimeProvider) Open(
	_ context.Context, _ extension.RuntimeConfig,
) (provider.Runtime, error) {
	return p.rt, nil
}

type orderEnv struct {
	o   *Orchestrator
	log *orderLog
	rt  *orderRuntime
}

// orderFixture is confinedOrchestrator with the runtime and the step hook
// replaced, so the order of the runtime start and the persona step can be seen.
// It uses the same manifest and repository the platform tests use.
func orderFixture(t *testing.T, db provider.Database) *orderEnv {
	t.Helper()
	dir := t.TempDir()
	for name, body := range builtFiles {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(builtManifest+"\n"), 0o644))
	m, err := manifest.Load(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)

	log := &orderLog{}
	rt := &orderRuntime{fakeRT: &fakeRT{name: "acmert"}, log: log}
	reg := extension.NewRegistry()
	reg.AddDatabaseProvider(&anyDBProvider{name: "acmedb", db: db})
	reg.AddRuntimeProvider(&orderRuntimeProvider{name: "acmert", rt: rt})

	o, err := New(Options{
		Root: dir, Manifest: m, Branch: "feature/order",
		Clock: clock.New(), Redactor: redact.New(),
		Progress:   func(string) {},
		Extensions: reg,
		Getenv:     func(string) string { return "" },
		Secrets:    secrets.NewChain(secrets.NewProvidedSource("production", productionSecrets)),
	})
	require.NoError(t, err)
	o.buildWith = func(_ context.Context, req build.Request) (build.Result, error) {
		return build.Result{Service: req.Service, ImageRef: build.ImageRef(req)}, nil
	}
	o.onStep = func(step string) { log.add(step) }
	return &orderEnv{o: o, log: log, rt: rt}
}

func requireNoStart(t *testing.T, events []string) {
	t.Helper()
	require.NotContains(t, events, "runtime.up", "no service may start")
	require.NotContains(t, events, "persona", "no persona may be created")
}

// ---------------------------------------------------------------------------
// Up
// ---------------------------------------------------------------------------

// Success: the clear is sent, read back, and only then does anything start.
func TestClearMailOrder_Up_SuccessClearsBeforeAnyServiceOrPersona(t *testing.T) {
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}}
	env := orderFixture(t, db)
	db.log = env.log

	_, err := env.o.Up(context.Background())
	require.NoError(t, err)

	require.Equal(t, []string{"clear", "readback", "runtime.up", "persona"}, env.log.snapshot())
}

// The clear request fails. Nothing starts, and the environment is torn down:
// the branch is destroyed and the runtime is asked to remove what it made.
func TestClearMailOrder_Up_AFailedClearStopsBeforeAnyStart(t *testing.T) {
	log := &orderLog{}
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: log,
		clearErr: aferrors.Coded(aferrors.AFDB050, "reason", "refused")}
	env := orderFixture(t, db)
	db.log = env.log

	_, err := env.o.Up(context.Background())

	require.Equal(t, aferrors.AFDB050, codeOf(err))
	events := env.log.snapshot()
	require.Equal(t, "clear", events[0])
	require.NotContains(t, events, "readback", "a refused clear is never read back as cleared")
	requireNoStart(t, events)
	require.Contains(t, events, "destroy", "teardown must destroy the branch")
	require.Contains(t, env.rt.down, env.o.envID, "teardown must ask the runtime to remove the environment")
}

// The read back shows the mail still set. Same outcome as a refused clear.
func TestClearMailOrder_Up_AReadBackThatDiffersStopsBeforeAnyStart(t *testing.T) {
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}, stale: true}
	env := orderFixture(t, db)
	db.log = env.log

	_, err := env.o.Up(context.Background())

	require.Equal(t, aferrors.AFDB050, codeOf(err))
	events := env.log.snapshot()
	require.Equal(t, []string{"clear", "readback", "destroy"}, events[:3])
	requireNoStart(t, events)
	require.Contains(t, env.rt.down, env.o.envID)
}

// A branch with no provider reference is refused, not skipped. The provider is
// never asked to clear it, and nothing starts.
func TestClearMailOrder_Up_AnEmptyReferenceIsRefusedBeforeAnyStart(t *testing.T) {
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}, emptyRef: true}
	env := orderFixture(t, db)
	db.log = env.log

	_, err := env.o.Up(context.Background())

	require.Equal(t, aferrors.AFDB050, codeOf(err))
	events := env.log.snapshot()
	require.NotContains(t, events, "clear", "a reference-less branch is never sent to the provider")
	requireNoStart(t, events)
}

// A database with no mail capability has nothing to clear. Up is not refused,
// and it starts as it always did.
func TestClearMailOrder_Up_AProviderWithoutTheCapabilityStillStarts(t *testing.T) {
	env := orderFixture(t, newFakeDB("acmedb"))

	_, err := env.o.Up(context.Background())
	require.NoError(t, err)

	events := env.log.snapshot()
	require.NotContains(t, events, "clear")
	require.Contains(t, events, "runtime.up")
	require.Contains(t, events, "persona")
}

// ---------------------------------------------------------------------------
// The previous release path
// ---------------------------------------------------------------------------

// bringPreviousUp runs bringUpPreviousRelease the way the rolling check does.
func bringPreviousUp(t *testing.T, env *orderEnv) (*stagedRelease, func(), error) {
	t.Helper()
	ctx := context.Background()
	s, err := env.o.open(ctx, "test")
	require.NoError(t, err)
	t.Cleanup(s.close)

	first, err := env.o.buildPreviousRelease(ctx, s, env.o.opts.Root, env.o.opts.Manifest, nil)
	require.NoError(t, err)
	in := previousRelease{
		envID: env.o.envID + rollingControlSuffix, tree: env.o.opts.Root,
		manifest: env.o.opts.Manifest, specs: first,
		// The migrations are recorded, not run: see applyFn in rolling.go.
		applyFn: func(context.Context, provider.Branch) error {
			env.log.add("migrate")
			return nil
		},
	}
	return env.o.bringUpPreviousRelease(ctx, s, in)
}

func TestClearMailOrder_Previous_SuccessClearsBeforeAnyStart(t *testing.T) {
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}}
	env := orderFixture(t, db)
	db.log = env.log

	_, release, err := bringPreviousUp(t, env)
	require.NoError(t, err)
	require.NotNil(t, release)

	// The migrations and the personas come before the services here, unlike in
	// Up. See the note at the top of this file. The clear is before all three.
	require.Equal(t, []string{"clear", "readback", "migrate", "persona", "runtime.up"}, env.log.snapshot())
}

// The clear request fails. Nothing starts, and the release it returns destroys
// the branch and asks the runtime to remove the environment.
func TestClearMailOrder_Previous_AFailedClearStopsAndReleaseDestroys(t *testing.T) {
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{},
		clearErr: aferrors.Coded(aferrors.AFDB050, "reason", "refused")}
	env := orderFixture(t, db)
	db.log = env.log

	_, release, err := bringPreviousUp(t, env)

	require.Equal(t, aferrors.AFDB050, codeOf(err))
	require.NotNil(t, release, "a refusal must return the release so the branch is destroyed")
	events := env.log.snapshot()
	require.Equal(t, []string{"clear"}, events)
	require.NotContains(t, events, "migrate", "nothing is migrated before the clear succeeds")
	requireNoStart(t, events)

	release()
	require.Contains(t, env.log.snapshot(), "destroy")
	require.Contains(t, env.rt.down, env.o.envID+rollingControlSuffix)
}

func TestClearMailOrder_Previous_AReadBackThatDiffersStopsAndReleaseDestroys(t *testing.T) {
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}, stale: true}
	env := orderFixture(t, db)
	db.log = env.log

	_, release, err := bringPreviousUp(t, env)

	require.Equal(t, aferrors.AFDB050, codeOf(err))
	require.NotNil(t, release)
	events := env.log.snapshot()
	require.Equal(t, []string{"clear", "readback"}, events)
	require.NotContains(t, events, "migrate")
	requireNoStart(t, events)

	release()
	require.Contains(t, env.log.snapshot(), "destroy")
}

func TestClearMailOrder_Previous_AnEmptyReferenceIsRefusedBeforeAnyStart(t *testing.T) {
	db := &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}, emptyRef: true}
	env := orderFixture(t, db)
	db.log = env.log

	_, release, err := bringPreviousUp(t, env)

	require.Equal(t, aferrors.AFDB050, codeOf(err))
	require.NotNil(t, release)
	events := env.log.snapshot()
	require.NotContains(t, events, "clear")
	require.NotContains(t, events, "migrate")
	requireNoStart(t, events)
}

func TestClearMailOrder_Previous_AProviderWithoutTheCapabilityStillStarts(t *testing.T) {
	env := orderFixture(t, newFakeDB("acmedb"))

	_, release, err := bringPreviousUp(t, env)
	require.NoError(t, err)
	require.NotNil(t, release)

	events := env.log.snapshot()
	require.NotContains(t, events, "clear")
	require.Equal(t, []string{"migrate", "persona", "runtime.up"}, events)
}
