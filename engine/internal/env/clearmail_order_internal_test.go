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
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/antifailure/antifailure/engine/pkg/secret"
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

// serialOrderDB is orderDB with the platform capability, so af up takes the
// serial path for it: the build starts only after the database side returns.
// It is the Supabase shape: it can clear mail and it has platform values.
type serialOrderDB struct{ *orderDB }

func (d serialOrderDB) ServiceEnv(_ context.Context, b provider.Branch) (provider.ServiceEnv, error) {
	return provider.ServiceEnv{
		Vars:   map[string]secret.Value{"SUPABASE_URL": secret.New("https://own-" + b.EnvID + ".platform.test")},
		Public: []string{"SUPABASE_URL"},
	}, nil
}

// steps is the log without the build's entries. On the overlapped path the
// build runs beside the database side, so where its entry lands is not fixed.
// The order of everything else is, and that order is what these tests assert.
func steps(events []string) []string {
	out := []string{}
	for _, e := range events {
		if e != "build" {
			out = append(out, e)
		}
	}
	return out
}

// prefix is the first n entries of s, or all of s when it is shorter.
func prefix(s []string, n int) []string {
	if len(s) < n {
		return s
	}
	return s[:n]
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
	// look, when set, runs at the moment the application would start.
	look func()
	// done, when set, runs once everything is up.
	done func()
	// fail, when set, is what the runtime answers after it has done its work.
	fail error
}

func (r *orderRuntime) Up(ctx context.Context, spec provider.EnvSpec) (provider.Env, error) {
	r.log.add("runtime.up")
	if r.look != nil {
		r.look()
	}
	env, err := r.fakeRT.Up(ctx, spec)
	if r.done != nil {
		r.done()
	}
	if r.fail != nil {
		err = r.fail
	}
	return env, err
}

// Down does nothing for a run that was cancelled, as a real runtime does.
func (r *orderRuntime) Down(ctx context.Context, envID string) (provider.Teardown, error) {
	if err := ctx.Err(); err != nil {
		return provider.Teardown{}, err
	}
	return r.fakeRT.Down(ctx, envID)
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
	// migrate, when set, is what the migrations of the previous release's check do.
	migrate func()
	// previous, when set, is the previous release's manifest. Otherwise it is the same one.
	previous *schema.Manifest
	// s is the session of the previous release, once bringPreviousUp has opened it.
	s   *session
	o   *Orchestrator
	log *orderLog
	rt  *orderRuntime
}

// orderFixture is confinedOrchestrator with the runtime and the step hook
// replaced, so the order of the runtime start and the persona step can be seen.
// It uses the same manifest and repository the platform tests use.
func orderFixture(t *testing.T, db provider.Database) *orderEnv {
	t.Helper()
	return orderFixtureWith(t, db, builtManifest)
}

// orderFixtureWith is orderFixture on a given manifest, for the tests that need
// a declaration the built manifest does not make.
func orderFixtureWith(t *testing.T, db provider.Database, manifestBody string) *orderEnv {
	t.Helper()
	dir := t.TempDir()
	for name, body := range builtFiles {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(manifestBody+"\n"), 0o644))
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

	// The build runs beside the database side here (this provider has no
	// platform values), so it is left out of the order; see steps.
	require.Equal(t, []string{"database", "clear", "readback", "datastores", "platform", "runtime.up", "persona"},
		steps(env.log.snapshot()))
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
	require.Equal(t, []string{"database", "clear"}, prefix(steps(events), 2))
	require.NotContains(t, events, "readback", "a refused clear is never read back as cleared")
	require.NotContains(t, events, "datastores", "nothing after the refused clear may run")
	require.NotContains(t, events, "platform", "nothing after the refused clear may run")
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
	require.Equal(t, []string{"database", "clear", "readback", "destroy"}, prefix(steps(events), 4))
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
	env.s = s

	first, err := env.o.buildPreviousRelease(ctx, s, env.o.opts.Root, env.o.opts.Manifest, nil)
	require.NoError(t, err)
	before := env.previous
	if before == nil {
		before = env.o.opts.Manifest
	}
	in := previousRelease{
		envID: env.o.envID + rollingControlSuffix, tree: env.o.opts.Root,
		manifest: before, specs: first,
		// The migrations are recorded, not run: see applyFn in rolling.go.
		applyFn: func(context.Context, provider.Branch) error {
			env.log.add("migrate")
			if env.migrate != nil {
				env.migrate()
			}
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
