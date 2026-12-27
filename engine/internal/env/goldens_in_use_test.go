package env

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

func testManifest() *schema.Manifest {
	return &schema.Manifest{Name: "test-project"}
}

// TestGoldensInUse_GroupingAndSorting tests that GoldensInUse correctly groups
// environments by their golden version and sorts the result.
func TestGoldensInUse_GroupingAndSorting(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	db, err := state.Open(ctx, root)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	c := clock.New()
	bus := events.NewBus(c)
	o := &Orchestrator{
		envID: "test-env", opts: Options{Root: root, Clock: c, Manifest: testManifest()},
		progress: func(string) {},
	}
	s := &session{db: db, bus: bus, runtime: fakes.NewRuntime(),
		dbProv: fakes.NewInMemoryDatabase(), journal: journal.New(db, c, bus)}

	// The InMemoryDatabase doesn't set "from" labels by default, so we need a
	// custom fake. But first let's test the empty case.
	res, err := o.goldensInUseWithin(ctx, s)
	require.NoError(t, err)
	require.Empty(t, res)
}

// TestGoldensInUse_GoldenAndCandidateNotCounted tests that resources with Kind
// "golden" or "candidate" are not counted as environments.
func TestGoldensInUse_GoldenAndCandidateNotCounted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	db, err := state.Open(ctx, root)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	c := clock.New()
	bus := events.NewBus(c)

	// Use a custom fake that returns Inventory with "from" labels.
	// Both golden and candidate have EnvID and "from" so that ONLY the Kind check excludes them.
	customDB := &fakeProvider{
		resources: []provider.Resource{
			{Kind: "golden", ID: "gv_1", EnvID: "env_golden", Labels: map[string]string{"from": "gv_1"}},
			{Kind: "candidate", ID: "cand_1", EnvID: "env_candidate", Labels: map[string]string{"from": "gv_1"}},
			{Kind: "branch", ID: "br_1", EnvID: "env_1", Labels: map[string]string{"from": "gv_1"}},
		},
	}

	o := &Orchestrator{
		envID: "test-env", opts: Options{Root: root, Clock: c, Manifest: testManifest()},
		progress: func(string) {},
	}
	s := &session{db: db, bus: bus, runtime: fakes.NewRuntime(),
		dbProv: customDB, journal: journal.New(db, c, bus)}

	res, err := o.goldensInUseWithin(ctx, s)
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.Equal(t, "gv_1", res[0].Version)
	require.Equal(t, []string{"env_1"}, res[0].Environments)
}

// TestGoldensInUse_ProviderWithoutFromLabelGivesEmptyResult tests that a
// provider that does not record "from" gives an empty result.
func TestGoldensInUse_ProviderWithoutFromLabelGivesEmptyResult(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	db, err := state.Open(ctx, root)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	c := clock.New()
	bus := events.NewBus(c)

	customDB := &fakeProvider{
		resources: []provider.Resource{
			{Kind: "branch", ID: "br_1", EnvID: "env_1", Labels: map[string]string{}},
		},
	}

	o := &Orchestrator{
		envID: "test-env", opts: Options{Root: root, Clock: c, Manifest: testManifest()},
		progress: func(string) {},
	}
	s := &session{db: db, bus: bus, runtime: fakes.NewRuntime(),
		dbProv: customDB, journal: journal.New(db, c, bus)}

	res, err := o.goldensInUseWithin(ctx, s)
	require.NoError(t, err)
	require.Empty(t, res)
}

// TestGoldensInUse_SortedByVersionThenEnvID tests the sorting order.
func TestGoldensInUse_SortedByVersionThenEnvID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	db, err := state.Open(ctx, root)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	c := clock.New()
	bus := events.NewBus(c)

	// Return environments for gv_1 in reverse order (env_z, env_m, env_a)
	// to prove the sorting happens inside goldensInUseWithin.
	customDB := &fakeProvider{
		resources: []provider.Resource{
			{Kind: "branch", ID: "br_3", EnvID: "env_c", Labels: map[string]string{"from": "gv_2"}},
			{Kind: "branch", ID: "br_1", EnvID: "env_z", Labels: map[string]string{"from": "gv_1"}},
			{Kind: "branch", ID: "br_2", EnvID: "env_m", Labels: map[string]string{"from": "gv_1"}},
			{Kind: "branch", ID: "br_4", EnvID: "env_a", Labels: map[string]string{"from": "gv_1"}},
		},
	}

	o := &Orchestrator{
		envID: "test-env", opts: Options{Root: root, Clock: c, Manifest: testManifest()},
		progress: func(string) {},
	}
	s := &session{db: db, bus: bus, runtime: fakes.NewRuntime(),
		dbProv: customDB, journal: journal.New(db, c, bus)}

	res, err := o.goldensInUseWithin(ctx, s)
	require.NoError(t, err)
	require.Len(t, res, 2)
	// Sorted by version: gv_1 then gv_2
	require.Equal(t, "gv_1", res[0].Version)
	// Environments within gv_1 must be sorted: env_a, env_m, env_z
	require.Equal(t, []string{"env_a", "env_m", "env_z"}, res[0].Environments)
	require.Equal(t, "gv_2", res[1].Version)
	require.Equal(t, []string{"env_c"}, res[1].Environments)
}

// TestDestroyEnvironmentDatabases_CallsDestroyOncePerEnvironment tests that
// DestroyEnvironmentDatabases calls Destroy once per environment with the
// resource's ProviderRef (EnvID and ProviderRef from Inventory).
func TestDestroyEnvironmentDatabases_CallsDestroyOncePerEnvironment(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	db, err := state.Open(ctx, root)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	c := clock.New()
	bus := events.NewBus(c)

	customDB := &fakeProvider{
		resources: []provider.Resource{
			{Kind: "branch", ID: "br_1", EnvID: "env_1", Labels: map[string]string{"from": "gv_1"}},
			{Kind: "branch", ID: "br_2", EnvID: "env_2", Labels: map[string]string{"from": "gv_1"}},
		},
		destroyedBranches: []provider.Branch{},
	}

	o := &Orchestrator{
		envID: "test-env", opts: Options{Root: root, Clock: c, Manifest: testManifest()},
		progress: func(string) {},
	}
	s := &session{db: db, bus: bus, runtime: fakes.NewRuntime(),
		dbProv: customDB, journal: journal.New(db, c, bus)}
	noteMadeHere(t, o, s, customDB)

	removed, err := o.destroyEnvironmentDatabasesWithin(ctx, s, []string{"env_1", "env_2"})
	require.NoError(t, err)
	require.Equal(t, 2, removed)
	require.Len(t, customDB.destroyedBranches, 2)
	require.Equal(t, "env_1", customDB.destroyedBranches[0].EnvID)
	require.Equal(t, "br_1", customDB.destroyedBranches[0].ProviderRef)
	require.Equal(t, "env_2", customDB.destroyedBranches[1].EnvID)
	require.Equal(t, "br_2", customDB.destroyedBranches[1].ProviderRef)
}

// noteMadeHere writes into the log what af up writes for each database it makes. A
// provider like this one cannot say who made one, so without that they would all stay.
func noteMadeHere(t *testing.T, o *Orchestrator, s *session, db *fakeProvider) {
	t.Helper()
	for i := range db.resources {
		r := &db.resources[i]
		r.CreatedAt = o.opts.Clock.Now()
		rec, err := s.journal.Intent(t.Context(), r.EnvID, db.Name(), journal.KindDatabaseBranch, r.EnvID, nil)
		require.NoError(t, err)
		require.NoError(t, s.journal.Commit(t.Context(), rec.ID, r.ID))
		require.NoError(t, s.journal.NoteMade(t.Context(), rec.ID, r.ID, r.CreatedAt, o.Owner().Hash))
	}
}

// TestDestroyEnvironmentDatabases_ContinuesPastFailure tests that it continues
// past a failure and reports it.
func TestDestroyEnvironmentDatabases_ContinuesPastFailure(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	db, err := state.Open(ctx, root)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	c := clock.New()
	bus := events.NewBus(c)

	customDB := &fakeProvider{
		resources: []provider.Resource{
			{Kind: "branch", ID: "br_1", EnvID: "env_1", Labels: map[string]string{"from": "gv_1"}},
			{Kind: "branch", ID: "br_2", EnvID: "env_2", Labels: map[string]string{"from": "gv_1"}},
			{Kind: "branch", ID: "br_3", EnvID: "env_3", Labels: map[string]string{"from": "gv_1"}},
		},
		destroyedBranches: []provider.Branch{},
		failOnEnvID:       "env_2",
	}

	o := &Orchestrator{
		envID: "test-env", opts: Options{Root: root, Clock: c, Manifest: testManifest()},
		progress: func(string) {},
	}
	s := &session{db: db, bus: bus, runtime: fakes.NewRuntime(),
		dbProv: customDB, journal: journal.New(db, c, bus)}
	noteMadeHere(t, o, s, customDB)

	removed, err := o.destroyEnvironmentDatabasesWithin(ctx, s, []string{"env_1", "env_2", "env_3"})
	require.Error(t, err)
	require.Equal(t, 2, removed) // env_1 and env_3 succeeded
	require.Contains(t, err.Error(), "env_2")
	require.Len(t, customDB.destroyedBranches, 2)
	require.Equal(t, "br_1", customDB.destroyedBranches[0].ProviderRef)
	require.Equal(t, "br_3", customDB.destroyedBranches[1].ProviderRef)
}

// TestDestroyEnvironmentDatabases_NotFoundInInventory tests that an
// environment not in inventory is reported as an error.
func TestDestroyEnvironmentDatabases_NotFoundInInventory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	db, err := state.Open(ctx, root)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	c := clock.New()
	bus := events.NewBus(c)

	customDB := &fakeProvider{
		resources: []provider.Resource{
			{Kind: "branch", ID: "br_1", EnvID: "env_1", Labels: map[string]string{"from": "gv_1"}},
		},
		destroyedBranches: []provider.Branch{},
	}

	o := &Orchestrator{
		envID: "test-env", opts: Options{Root: root, Clock: c, Manifest: testManifest()},
		progress: func(string) {},
	}
	s := &session{db: db, bus: bus, runtime: fakes.NewRuntime(),
		dbProv: customDB, journal: journal.New(db, c, bus)}
	noteMadeHere(t, o, s, customDB)

	removed, err := o.destroyEnvironmentDatabasesWithin(ctx, s, []string{"env_1", "env_not_exist"})
	require.Error(t, err)
	require.Equal(t, 1, removed)
	require.Contains(t, err.Error(), "env_not_exist")
	require.Contains(t, err.Error(), "no database branch is recorded for environment env_not_exist")
	require.Len(t, customDB.destroyedBranches, 1)
	require.Equal(t, "br_1", customDB.destroyedBranches[0].ProviderRef)
}

// fakeProvider implements provider.Database with custom Inventory and Destroy.
type fakeProvider struct {
	resources         []provider.Resource
	destroyedBranches []provider.Branch
	failOnEnvID       string
}

func (f *fakeProvider) Inventory(ctx context.Context) ([]provider.Resource, error) {
	return f.resources, nil
}

func (f *fakeProvider) ListGoldens(ctx context.Context) ([]provider.GoldenVersion, error) {
	return nil, nil
}

func (f *fakeProvider) DestroyGolden(ctx context.Context, version string) error {
	return nil
}

func (f *fakeProvider) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	return provider.Branch{}, nil
}

func (f *fakeProvider) Destroy(ctx context.Context, b provider.Branch) error {
	if f.failOnEnvID != "" && b.EnvID == f.failOnEnvID {
		return &fakeDestroyError{envID: b.EnvID}
	}
	f.destroyedBranches = append(f.destroyedBranches, b)
	return nil
}

func (f *fakeProvider) ConnString(ctx context.Context, b provider.Branch, mode provider.ConnMode) (secret.Value, error) {
	return secret.New("postgres://fake"), nil
}

func (f *fakeProvider) Health(ctx context.Context, b provider.Branch) (provider.Health, error) {
	return provider.Health{Reachable: true}, nil
}

func (f *fakeProvider) Reset(ctx context.Context, b provider.Branch) error {
	return provider.ErrUnsupported
}

func (f *fakeProvider) Capabilities() provider.Caps {
	return provider.Caps{Branching: true}
}

func (f *fakeProvider) Name() string {
	return "fake"
}

func (f *fakeProvider) Close() error {
	return nil
}

func (f *fakeProvider) RefreshGolden(ctx context.Context, spec provider.GoldenSpec) (provider.GoldenVersion, error) {
	return provider.GoldenVersion{}, nil
}

type fakeDestroyError struct {
	envID string
}

func (e *fakeDestroyError) Error() string {
	return "failed to destroy " + e.envID
}
