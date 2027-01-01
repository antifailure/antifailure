package env

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/datastore/clickhouse"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/fault"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/lease"
	"github.com/antifailure/antifailure/engine/internal/lock"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// checkoutAt is a checkout of the project shop on branch main in its own folder.
func checkoutAt(t *testing.T, root string) *Orchestrator {
	t.Helper()
	o, err := New(Options{Root: root, Branch: "main", Manifest: &schema.Manifest{Name: "shop"},
		Clock: clock.New(), Redactor: redact.New(), Getenv: func(string) string { return "" }})
	require.NoError(t, err)
	return o
}

// environmentOf is what an environment of a checkout leaves on the daemon. With
// no checkout it is what an older af left.
func environmentOf(o *Orchestrator, owned bool) []fakes.Held {
	mark := func(kind string) map[string]string {
		labels := dockerutil.Managed(kind, o.envID, clock.New().Now())
		if owned {
			o.Owner().Mark(labels)
		}
		return labels
	}
	return []fakes.Held{
		{Kind: "containers", Name: "web-" + o.envID, Labels: mark(dockerutil.KindService)},
		{Kind: "containers", Name: "af-db-" + o.envID, Labels: mark(dockerutil.KindBranch)},
		{Kind: "networks", Name: "af-" + o.envID, Labels: mark(dockerutil.KindNetwork)},
	}
}

func isolatedOwners(t *testing.T) {
	t.Helper()
	stub := platformMachineID
	platformMachineID = func() string { return "" }
	t.Cleanup(func() { platformMachineID = stub })
	dir := t.TempDir()
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "APPDATA"} {
		t.Setenv(name, dir)
	}
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("GITLAB_CI", "")
}

// Force a name collision to exercise the ownership checks independently of naming.
func collidingCheckouts(t *testing.T) (*Orchestrator, *Orchestrator) {
	t.Helper()
	ours, clone := checkoutAt(t, t.TempDir()), checkoutAt(t, t.TempDir())
	clone.envID = ours.envID
	return ours, clone
}

func TestSharedEnvironmentIDsDoNotDependOnTheCheckout(t *testing.T) {
	opts := checkoutAt(t, t.TempDir()).opts
	want := EnvID(opts.Manifest.Name, opts.Branch)
	opts.Manifest.Runtime = &schema.Runtime{Provider: schema.RuntimeKubernetes}
	require.Equal(t, want, opts.EnvironmentID())
	opts.Manifest.Runtime = nil
	vars := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "acme/shop", "GITHUB_REF": "refs/heads/main"}
	opts.Getenv = func(k string) string { return vars[k] }
	require.Equal(t, want, opts.EnvironmentID())
}

func TestUpgradeUsesOnlyThisCheckoutsStandingCopy(t *testing.T) {
	isolatedOwners(t)
	a, b := checkoutAt(t, t.TempDir()), checkoutAt(t, t.TempDir())
	for _, o := range []*Orchestrator{a, b} {
		db, err := state.Open(t.Context(), filepath.Join(o.opts.Root, StateDir))
		require.NoError(t, err)
		require.NoError(t, db.Close())
	}
	a.envID = EnvID("shop", "main")
	b.opts.TakeOver = true
	daemon := func(resources ...fakes.Held) *fakes.Daemon {
		d := fakes.NewDaemon(t, resources...)
		t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
		return d
	}
	daemon(environmentOf(a, false)...)
	require.NotEqual(t, a.envID, a.opts.EnvironmentID(), "no owner")
	mixed := environmentOf(a, true)
	b.Owner().Mark(mixed[1].Labels)
	daemon(mixed...)
	require.NotEqual(t, a.envID, a.opts.EnvironmentID(), "foreign database")
	require.Equal(t, b.envID, b.opts.EnvironmentID(), "foreign app")
	d := daemon(append(environmentOf(a, true), environmentOf(b, true)...)...)
	require.Equal(t, b.envID, b.opts.EnvironmentID())
	upgraded := checkoutAt(t, a.opts.Root)
	require.Equal(t, a.envID, upgraded.envID)
	td, err := upgraded.Down(t.Context())
	require.NoError(t, err)
	require.Empty(t, td.Pending)
	require.ElementsMatch(t, []string{"web-" + b.envID, "af-db-" + b.envID, "af-" + b.envID}, d.Names())
	require.Equal(t, LocalEnvID(a.opts.Root, "shop", "main"), a.opts.EnvironmentID(), "fresh starts use scoped IDs")
}

func TestLocalCopiesOnOneDaemon(t *testing.T) {
	isolatedOwners(t)
	a, b := checkoutAt(t, t.TempDir()), checkoutAt(t, t.TempDir())
	require.NotEqual(t, a.envID, b.envID)
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(a.opts.Root, link))
	require.Equal(t, a.envID, checkoutAt(t, link).envID)
	for _, pair := range [][2]*Orchestrator{{a, b}, {b, a}} {
		stop, keep := pair[0], pair[1]
		first, second := environmentOf(stop, true), environmentOf(keep, true)
		d := fakes.NewDaemon(t, append(first, second...)...)
		t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
		td, err := checkoutAt(t, stop.opts.Root).Down(t.Context())
		require.NoError(t, err)
		require.Empty(t, td.Pending)
		require.ElementsMatch(t, []string{second[0].Name, second[1].Name, second[2].Name}, d.Names())
	}
}

// The clone of a stranger that uses the same project name, on the same branch.
func TestACloneWithTheSameProjectAndBranchDoesNotTouchTheEnvironment(t *testing.T) {
	isolatedOwners(t)
	ctx := context.Background()
	ours, clone := collidingCheckouts(t)
	d := fakes.NewDaemon(t, environmentOf(ours, true)...)
	t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
	require.NoError(t, os.MkdirAll(filepath.Join(ours.opts.Root, StateDir), 0o755))
	require.NoError(t, ours.recordEnvOwner(ctx))
	before := d.Names()

	_, err := clone.Up(ctx)
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN057))
	require.Contains(t, err.Error(), ours.opts.Root)
	records, err := clone.journaled(ctx)
	require.NoError(t, err)
	require.Empty(t, records, "a refused start writes nothing in the cleanup log")

	for _, takeOver := range []bool{false, true} {
		clone.opts.TakeOver = takeOver
		sink := events.NewMemorySink(64)
		clone.sinks = []events.Sink{sink}
		td, err := clone.Down(ctx)
		require.NoError(t, err)
		require.Zero(t, td.Removed)
		require.Len(t, td.Pending, 1, "one message and not one for each resource")
		require.Contains(t, td.Pending[0].Reason, ours.opts.Root)
		require.Empty(t, sink.OfType(events.EnvDestroyed), "nobody is told that it is gone")
	}
	require.Equal(t, before, d.Names())
	require.Empty(t, d.Changes())

	td, err := ours.Down(ctx)
	require.NoError(t, err)
	require.Empty(t, td.Pending)
	require.Empty(t, d.Names())
}

// A person who updates af while an environment is up.
func TestAnEnvironmentFromAnOlderAfIsRemovedOnRequest(t *testing.T) {
	isolatedOwners(t)
	ctx := context.Background()
	o := checkoutAt(t, t.TempDir())
	d := fakes.NewDaemon(t, environmentOf(o, false)...)
	t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])

	_, err := o.Up(ctx)
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN058))
	td, err := o.Down(ctx)
	require.NoError(t, err)
	require.Len(t, td.Pending, 1)
	require.Contains(t, td.Pending[0].Reason, "af down --take-over")
	require.Contains(t, td.Pending[0].Reason, "older af")
	require.Empty(t, d.Changes())

	o.opts.TakeOver = true
	td, err = o.Down(ctx)
	require.NoError(t, err)
	require.Empty(t, td.Pending)
	require.Empty(t, d.Names())
}

func TestTheCleanupLogDoesNotReachAnotherCheckoutsResource(t *testing.T) {
	isolatedOwners(t)
	ctx := context.Background()
	ours, clone := collidingCheckouts(t)
	d := fakes.NewDaemon(t, environmentOf(ours, true)...)
	t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
	cli, err := dockerutil.Client()
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	reg, err := clone.deleters(&session{}, cli, nil)
	require.NoError(t, err)
	remove, ok := reg.Lookup("local", journal.KindNetwork)
	require.True(t, ok)
	require.Error(t, remove.Delete(ctx, journal.Record{Env: clone.envID, IdemKey: "af-" + clone.envID}))
	require.Empty(t, d.Changes())
}

func TestTheOwnerOfAnEnvironment(t *testing.T) {
	isolatedOwners(t)
	ctx := context.Background()
	root := t.TempDir()
	o := checkoutAt(t, root)
	require.NoError(t, os.MkdirAll(filepath.Join(root, StateDir), 0o755))
	require.NoError(t, o.recordEnvOwner(ctx))
	own := o.Owner()
	registry, _, err := registryAndMachine()
	require.NoError(t, err)

	other := checkoutAt(t, t.TempDir())
	require.NotEqual(t, own.Hash, other.Owner().Hash)
	require.Equal(t, root, other.Owner().Folder(own.Hash))

	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(root, link))
	labels := own.Mark(map[string]string{})
	require.NoError(t, checkoutAt(t, link).Owner().Check(ctx, labels, "it"), "one folder by two paths is one checkout")

	require.NoError(t, os.RemoveAll(filepath.Join(root, StateDir)))
	require.Empty(t, checkoutOf(registry, own.Hash), "a checkout that is gone is not named")

	job := func(o *Orchestrator, repository, run string) string {
		vars := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": repository,
			"GITHUB_REF": "refs/heads/" + run, "GITHUB_RUN_ID": run, "GITHUB_JOB": run, "RUNNER_NAME": run}
		o.opts.Getenv = func(k string) string { return vars[k] }
		return o.Owner().Hash
	}
	require.Equal(t, job(o, "acme/shop", "1"), job(other, "acme/shop", "2"), "the job that removes is not the run that started")
	require.NotEqual(t, job(o, "acme/shop", "1"), job(o, "stranger/shop", "1"))
	vars := map[string]string{"GITLAB_CI": "true", "CI_PROJECT_PATH": "acme/shop", "CI_COMMIT_REF_NAME": "main"}
	o.opts.Getenv = func(k string) string { return vars[k] }
	gitlab := o.Owner().Hash
	vars["CI_PROJECT_PATH"] = "stranger/shop"
	require.NotEqual(t, gitlab, o.Owner().Hash)

	blocked := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocked, nil, 0o600))
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "APPDATA"} {
		t.Setenv(name, blocked)
	}
	a, b := checkoutAt(t, root), checkoutAt(t, t.TempDir())
	require.Equal(t, a.Owner().Hash, a.Owner().Hash, "the next command finds its own environment")
	require.NotEqual(t, a.Owner().Hash, b.Owner().Hash)
	require.NoError(t, a.recordEnvOwner(ctx))
}

// inventoried is a runtime that holds one environment of a given owner.
type inventoried struct {
	*fakes.Runtime
	owner string
	ctx   context.Context //nolint:containedctx // what the removal was given
}

func (r *inventoried) Inventory(context.Context) ([]provider.Resource, error) {
	return []provider.Resource{{EnvID: "shop-main-1", Labels: map[string]string{"owner": r.owner}}}, nil
}

func (r *inventoried) Down(ctx context.Context, envID string) (provider.Teardown, error) {
	r.ctx = ctx
	return r.Runtime.Down(ctx, envID)
}

func TestASweepWaitsForTheCheckoutThatWorksOnTheEnvironment(t *testing.T) {
	isolatedOwners(t)
	ctx := context.Background()
	theirs, ours := checkoutAt(t, t.TempDir()), checkoutAt(t, t.TempDir())
	theirState := filepath.Join(theirs.opts.Root, StateDir)
	require.NoError(t, os.MkdirAll(theirState, 0o755))
	require.NoError(t, theirs.recordEnvOwner(ctx))
	db, err := state.Open(ctx, filepath.Join(ours.opts.Root, StateDir))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	c := clock.New()
	rt := &inventoried{Runtime: fakes.NewRuntime(), owner: theirs.Owner().Hash}
	bus := events.NewBus(c)
	defer func() { _ = bus.Close() }()
	w := &sweeper{o: ours, stateDir: filepath.Join(ours.opts.Root, StateDir), leases: lease.NewStore(db, c),
		s:      &session{db: db, bus: bus, runtime: rt, dbProv: fakes.NewInMemoryDatabase(), journal: journal.New(db, c, bus)},
		result: &ReapResult{Teardowns: map[string]*Teardown{}}}

	held, err := lock.Acquire(filepath.Join(theirState, "shop-main-1.lock"), c, "af test")
	require.NoError(t, err)
	_, err = w.Destroy(ctx, "shop-main-1")
	require.ErrorIs(t, err, ErrInUse)
	require.Nil(t, rt.ctx, "nothing was removed")
	require.Len(t, w.result.Deferred, 1)
	require.Equal(t, "af test", w.result.Deferred[0].Holder)

	require.NoError(t, held.Release())
	_, err = w.Destroy(ctx, "shop-main-1")
	require.NoError(t, err)
	theirLabels := theirs.Owner().Mark(map[string]string{})
	require.NoError(t, ours.Owner().Check(rt.ctx, theirLabels, "it"), "an environment past its own lifetime goes, whoever made it")
}

func TestAFaultDoesNotReachAnotherCheckoutsEnvironment(t *testing.T) {
	isolatedOwners(t)
	ours, clone := collidingCheckouts(t)
	d := fakes.NewDaemon(t, environmentOf(ours, true)...)
	t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
	cli, err := dockerutil.Client()
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	inj, err := clone.injector(cli)
	require.NoError(t, err)
	_, err = inj.Resolve(context.Background(), fault.Target{Role: fault.RoleDatabase})
	require.Error(t, err)
	inj, err = ours.injector(cli)
	require.NoError(t, err)
	_, err = inj.Resolve(context.Background(), fault.Target{Role: fault.RoleDatabase})
	require.NoError(t, err)

	older := fakes.NewDaemon(t, environmentOf(ours, false)...)
	t.Setenv("DOCKER_HOST", "tcp"+older.URL[len("http"):])
	oldCli, err := dockerutil.Client()
	require.NoError(t, err)
	defer func() { _ = oldCli.Close() }()
	inj, err = ours.injector(oldCli)
	require.NoError(t, err)
	_, err = inj.Resolve(context.Background(), fault.Target{Role: fault.RoleDatabase})
	require.ErrorContains(t, err, "run 'af down --take-over' to remove it",
		"a report about a fault carries the message and not the next step")
}

func TestTheClusterRuntimeIsGivenTheOwner(t *testing.T) {
	isolatedOwners(t)
	o := checkoutAt(t, t.TempDir())
	cluster := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"one","labels":{%q:"true"}}}`, dockerutil.LabelManaged)
	}))
	defer cluster.Close()
	config := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(config, []byte(`{"clusters":[{"name":"c","cluster":{"server":"`+cluster.URL+
		`"}}],"contexts":[{"name":"c","context":{"cluster":"c"}}],"current-context":"c"}`), 0o600))
	t.Setenv("KUBECONFIG", config)
	rt, err := o.newKubernetesRuntime(nil)
	require.NoError(t, err)
	defer func() { _ = rt.Close() }()
	refusal, unsure := o.whose(context.Background(), &session{runtime: rt}, o.envID)
	require.ErrorIs(t, refusal, aferrors.Coded(aferrors.AFRUN058))
	require.NoError(t, unsure)
	cluster.Close()
	refusal, unsure = o.whose(context.Background(), &session{runtime: rt}, o.envID)
	require.NoError(t, refusal)
	require.Error(t, unsure, "a cluster that does not answer says nothing about the owner")
}

// storeOf is a datastore that remembers what it was told to destroy.
type storeOf struct {
	provider.Datastore
	envID     string
	created   time.Time
	destroyed int
}

func (p *storeOf) Name() string { return "clickhouse" }
func (p *storeOf) Destroy(context.Context, provider.Branch) error {
	p.destroyed++
	return nil
}
func (p *storeOf) Inventory(context.Context) ([]provider.Resource, error) {
	return []provider.Resource{{ID: "af_events_1", EnvID: p.envID, CreatedAt: p.created}, {ID: "af_golden"}}, nil
}
func (p *storeOf) Close() error { return nil }

// asking is a runtime with one answer to the question of the owner.
type asking struct {
	*fakes.Runtime
	answer error
}

func (r asking) CheckOwner(context.Context, string) error { return r.answer }

func TestADatastoreGoesOnlyWithAnOwnRecordAndAnAnswer(t *testing.T) {
	down := aferrors.Coded(aferrors.AFRUN002, "endpoint", "nowhere")
	for name, c := range map[string]struct {
		answer    error
		recorded  bool
		elsewhere bool
		ageless   bool
		destroyed bool
		says      string
	}{
		"ours, in the log":                      {recorded: true, destroyed: true},
		"in the log, but nobody knows how old":  {recorded: true, ageless: true, says: "af_events_1"},
		"ours, not in the log":                  {says: "af_events_1"},
		"no answer, in the log":                 {answer: down, recorded: true, says: "could not be reached"},
		"no answer, not in the log":             {answer: down, says: "af_events_1"},
		"no answer, in the log, hosted":         {answer: down, recorded: true, elsewhere: true, destroyed: true},
		"no answer, not in the log, and hosted": {answer: down, elsewhere: true, says: "af_events_1"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, c0 := context.Background(), clock.New()
			o := checkoutAt(t, t.TempDir())
			db, err := state.Open(ctx, t.TempDir())
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			store := &storeOf{envID: o.envID, created: time.Now()}
			if c.ageless {
				store.created = time.Time{}
			}
			h := &datastoreHandle{decl: schema.Datastore{Name: "events"}, prov: store}
			if !c.elsewhere {
				h.server = &clickhouse.LocalServer{}
			}
			s := &session{db: db, runtime: asking{fakes.NewRuntime(), c.answer}, dbProv: onDocker{fakes.NewInMemoryDatabase()},
				journal: journal.New(db, c0, nil), stores: []*datastoreHandle{h}}
			if c.recorded {
				rec, err := s.journal.Intent(ctx, o.envID, "clickhouse", journal.KindDatastoreBranch, o.envID+"/events", nil)
				require.NoError(t, err)
				require.NoError(t, s.journal.NoteMade(ctx, rec.ID, "af_events_1", store.created, o.Owner().Hash))
			}
			var refusal error
			refusal, s.unsure = o.whose(ctx, s, o.envID)
			require.NoError(t, refusal)

			td := &Teardown{EnvID: o.envID}
			o.datastoreTeardown(ctx, s, o.envID, td, "af down --branch main")
			o.reconcile(ctx, s, o.envID, td, false, "af down --branch main")
			require.Equal(t, c.destroyed, store.destroyed > 0)
			left, err := s.journal.Pending(ctx, o.envID)
			require.NoError(t, err)
			require.Equal(t, c.recorded && !c.destroyed, len(left) == 1, "what is left stays in the log")
			if c.says == "" {
				require.Empty(t, td.Pending)
				return
			}
			require.Len(t, td.Pending, 1)
			require.Equal(t, "datastore/events", td.Pending[0].Kind)
			require.Contains(t, td.Pending[0].Reason, c.says)
		})
	}
}

func TestADatabaseWithoutAnOwnerCheckNeedsARecordWhenNobodyAnswers(t *testing.T) {
	ctx := context.Background()
	o := checkoutAt(t, t.TempDir())
	db, err := state.Open(ctx, t.TempDir())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	s := &session{db: db, dbProv: fakes.NewInMemoryDatabase(), journal: journal.New(db, clock.New(), nil),
		unsure: aferrors.Coded(aferrors.AFRUN002, "endpoint", "nowhere")}
	destroyed := 0
	destroy := func(context.Context) error { destroyed++; return nil }
	require.ErrorContains(t, o.guardedDestroy(ctx, s, o.envID, "", destroy), "could not be reached")
	require.Zero(t, destroyed)
	_, err = s.journal.Intent(ctx, o.envID, "memory", journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, o.guardedDestroy(ctx, s, o.envID, "", destroy))
	require.Equal(t, 1, destroyed)
}

// The daemon can stop before the question, and between it and the removal.
func TestADaemonThatStopsAnsweringLosesNothing(t *testing.T) {
	for name, lists := range map[string]int{"before the question": 0, "after the question": 3} {
		t.Run(name, func(t *testing.T) {
			isolatedOwners(t)
			ctx := context.Background()
			o := checkoutAt(t, t.TempDir())
			d := fakes.NewDaemon(t, environmentOf(o, true)...)
			t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
			sink := events.NewMemorySink(64)
			o.sinks = []events.Sink{sink}
			before := d.Names()
			d.CutAfter(lists)

			td, err := o.Down(ctx)
			require.NoError(t, err)
			require.Zero(t, td.Removed)
			require.Equal(t, before, d.Names())
			require.Empty(t, d.Changes())
			said := ""
			for _, p := range td.Pending {
				said += p.Reason + "\n"
			}
			require.Contains(t, said, "Start Docker, then run: af down --branch main")
			if lists == 0 {
				require.Empty(t, sink.OfType(events.EnvDestroyed), "nobody knows whose it is, so nobody says that it is gone")
				_, err = o.Up(ctx)
				require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN002), "a start needs the answer as well")
			} else {
				require.Len(t, sink.OfType(events.EnvDestroyed), 1, "the question was answered")
			}
		})
	}
}

// Each kind of resource is enough on its own to say whose environment it is.
func TestOneResourceOfAnotherCheckoutIsEnough(t *testing.T) {
	isolatedOwners(t)
	ctx := context.Background()
	ours, clone := collidingCheckouts(t)
	empty := fakes.NewDaemon(t)
	t.Setenv("DOCKER_HOST", "tcp"+empty.URL[len("http"):])
	_, err := ours.Up(ctx)
	require.Error(t, err, "this daemon creates nothing")
	for _, held := range environmentOf(ours, true) {
		d := fakes.NewDaemon(t, held)
		t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
		td, err := clone.Down(ctx)
		require.NoError(t, err)
		require.Len(t, td.Pending, 1, held.Name)
		require.Contains(t, td.Pending[0].Reason, ours.opts.Root, "a start records where its checkout is")
		td, err = ours.Down(ctx)
		require.NoError(t, err)
		require.Empty(t, td.Pending, held.Name)
	}
}

// ownedStore is a datastore whose branch names its owner, as the built in ones do.
type ownedStore struct {
	storeOf
	by *dockerutil.Owner
	// labels are on the branch, and nil is no branch.
	labels map[string]string
	silent error
}

func (p *ownedStore) CheckBranch(ctx context.Context, _ string) (bool, error) {
	if p.silent != nil || p.labels == nil {
		return false, p.silent
	}
	return true, p.by.Check(ctx, p.labels, "the database af_env_1")
}

func (p *ownedStore) Destroy(ctx context.Context, b provider.Branch) error {
	if _, err := p.CheckBranch(ctx, b.EnvID); err != nil {
		return err
	}
	p.labels = nil
	return p.storeOf.Destroy(ctx, b)
}

func storeSession(t *testing.T, o *Orchestrator, h *datastoreHandle, answer error) *session {
	t.Helper()
	db, err := state.Open(context.Background(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return &session{db: db, runtime: asking{fakes.NewRuntime(), answer}, dbProv: onDocker{fakes.NewInMemoryDatabase()},
		journal: journal.New(db, clock.New(), nil), stores: []*datastoreHandle{h}, unsure: answer}
}

func TestABranchThatNamesItsOwnerNeedsNoRecordInTheLog(t *testing.T) {
	type labels = map[string]string
	down, all := aferrors.Coded(aferrors.AFRUN002, "endpoint", "nowhere"), context.Background()
	for name, c := range map[string]struct {
		as               func(context.Context) context.Context
		by               string // who made the branch: here, there, gone, older or nobody
		recorded, github bool
		answer, silent   error
		gone             bool
		says             string
	}{
		"ours":                               {by: "here", recorded: true, gone: true},
		"ours, made by an earlier CI job":    {by: "there", github: true, gone: true},
		"another checkout's":                 {by: "there", says: "AF-RUN-057"},
		"another checkout's, in our log":     {by: "there", recorded: true, says: "AF-RUN-057"},
		"another checkout's, take over":      {by: "there", as: dockerutil.TakeOver, says: "AF-RUN-057"},
		"a checkout that is gone":            {by: "gone", says: "--take-over"},
		"a checkout that is gone, take over": {by: "gone", as: dockerutil.TakeOver, gone: true},
		"an older af's":                      {by: "older", recorded: true, says: "older af"},
		"an older af's, take over":           {by: "older", as: dockerutil.TakeOver, gone: true},
		"another checkout's, a sweep":        {by: "there", as: dockerutil.AnyOwner, gone: true},
		"nobody's":                           {by: "nobody"},
		"nobody's, in our log":               {by: "nobody", recorded: true, gone: true},
		"nobody's, and Docker is silent":     {by: "nobody", answer: down},
		"ours, and Docker is silent":         {by: "here", answer: down, says: "could not be reached"},
		"the store is silent":                {by: "here", recorded: true, silent: down, says: "could not be reached"},
	} {
		t.Run(name, func(t *testing.T) {
			isolatedOwners(t)
			ctx := all
			if c.as != nil {
				ctx = c.as(all)
			}
			o, there, gone := checkoutAt(t, t.TempDir()), checkoutAt(t, t.TempDir()), checkoutAt(t, t.TempDir())
			if c.github {
				for run, job := range map[string]*Orchestrator{"1": there, "2": o} {
					vars := labels{"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "acme/shop",
						"GITHUB_REF": "refs/heads/main", "GITHUB_RUN_ID": run, "GITHUB_JOB": "j", "RUNNER_NAME": "r"}
					job.opts.Getenv = func(k string) string { return vars[k] }
				}
			}
			require.NoError(t, os.MkdirAll(filepath.Join(there.opts.Root, StateDir), 0o755))
			require.NoError(t, there.recordEnvOwner(all))
			store := &ownedStore{storeOf: storeOf{envID: o.envID}, by: o.Owner(), silent: c.silent, labels: map[string]labels{
				"here": o.Owner().Mark(labels{}), "there": there.Owner().Mark(labels{}),
				"gone": gone.Owner().Mark(labels{}), "older": {}}[c.by]}
			h := &datastoreHandle{decl: schema.Datastore{Name: "events"}, prov: store, server: &clickhouse.LocalServer{}}
			s := storeSession(t, o, h, c.answer)
			if c.recorded {
				_, err := s.journal.Intent(all, o.envID, "clickhouse", journal.KindDatastoreBranch, o.envID+"/events", nil)
				require.NoError(t, err)
			}
			td := &Teardown{EnvID: o.envID}
			o.datastoreTeardown(ctx, s, o.envID, td, "af down --branch main")
			removed := td.Removed
			o.reconcile(ctx, s, o.envID, td, false, "af down --branch main")
			require.Equal(t, c.gone, store.destroyed > 0)
			require.Equal(t, c.gone, removed == 1, "only a branch that was there is said to be removed")
			left, err := s.journal.Pending(all, o.envID)
			require.NoError(t, err)
			require.Equal(t, c.recorded && !c.gone, len(left) == 1, "what is left stays in the log")
			if c.says == "" {
				require.Empty(t, td.Pending)
				return
			}
			require.Len(t, td.Pending, 1, "one reason, and not one more from the log")
			require.Contains(t, td.Pending[0].Reason, map[bool]string{true: there.opts.Root, false: c.says}[c.says == "AF-RUN-057"])
		})
	}
}
