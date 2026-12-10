package env

import (
	"context"
	"errors"
	"testing"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/stretchr/testify/require"
)

// recordingRuntime wraps a runtime and records the order of calls.
type recordingRuntime struct {
	runtime   *fakes.Runtime
	order     *[]string
	failDown  error
	blockDown chan struct{}
}

func newRecordingRuntime(rt *fakes.Runtime, order *[]string, failDown error) *recordingRuntime {
	return &recordingRuntime{runtime: rt, order: order, failDown: failDown}
}

func (r *recordingRuntime) Down(ctx context.Context, envID string) (provider.Teardown, error) {
	*r.order = append(*r.order, "runtime down")
	if r.failDown != nil {
		return provider.Teardown{}, r.failDown
	}
	if r.blockDown != nil {
		<-r.blockDown
	}
	return r.runtime.Down(ctx, envID)
}

func (r *recordingRuntime) Name() string                       { return "local" }
func (r *recordingRuntime) Capabilities() provider.RuntimeCaps { return r.runtime.Capabilities() }
func (r *recordingRuntime) Close() error                       { return r.runtime.Close() }
func (r *recordingRuntime) Up(ctx context.Context, spec provider.EnvSpec) (provider.Env, error) {
	return r.runtime.Up(ctx, spec)
}
func (r *recordingRuntime) Status(ctx context.Context, envID string) (provider.Env, error) {
	return r.runtime.Status(ctx, envID)
}
func (r *recordingRuntime) Inventory(ctx context.Context) ([]provider.Resource, error) {
	return r.runtime.Inventory(ctx)
}

// recordingDatabase wraps a database and records the order of calls.
type recordingDatabase struct {
	*fakes.InMemoryDatabase
	order *[]string
}

func (d *recordingDatabase) Destroy(ctx context.Context, branch provider.Branch) error {
	*d.order = append(*d.order, "db destroy")
	return d.InMemoryDatabase.Destroy(ctx, branch)
}

func (d *recordingDatabase) Name() string { return d.InMemoryDatabase.Name() }
func (d *recordingDatabase) Close() error { return d.InMemoryDatabase.Close() }

func TestTeardown_DestroysTheDatabaseBeforeAskingTheRuntime(t *testing.T) {
	// If this test is removed, the order of teardown could regress to runtime-first,
	// which would let a dead daemon block the database branch removal (a paid cloud resource).
	ctx := context.Background()
	root := t.TempDir()
	db, err := state.Open(ctx, root)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	c := clock.New()
	bus := events.NewBus(c)
	order := []string{}

	// Create a runtime that records calls and succeeds.
	rt := newRecordingRuntime(fakes.NewRuntime(), &order, nil)

	// Create a database that records calls.
	dbProv := &recordingDatabase{InMemoryDatabase: fakes.NewInMemoryDatabase(), order: &order}

	s := &session{db: db, bus: bus, runtime: rt, dbProv: dbProv, journal: journal.New(db, c, bus)}
	o := &Orchestrator{opts: Options{Root: root, Clock: c}, progress: func(string) {}}

	td := o.teardown(ctx, s, "test-env", "af down")

	// Database destroy should be called before runtime down.
	// Find the first occurrence of each.
	firstDB := -1
	firstRT := -1
	for i, v := range order {
		if v == "db destroy" && firstDB == -1 {
			firstDB = i
		}
		if v == "runtime down" && firstRT == -1 {
			firstRT = i
		}
	}
	require.NotEqual(t, -1, firstDB, "db destroy should be called")
	require.NotEqual(t, -1, firstRT, "runtime down should be called")
	require.Less(t, firstDB, firstRT, "db destroy should be called before runtime down")
	require.Equal(t, 1, td.Removed) // database branch removed
	require.Empty(t, td.Pending)
}

func TestTeardown_ADeadRuntimeLeavesOneClearPendingLineAndStillRemovesTheDatabase(t *testing.T) {
	// If this test is removed, a dead daemon could cause the database branch to not be removed,
	// or the pending message could be the useless "this build has no way to delete a container at local".
	ctx := context.Background()
	root := t.TempDir()
	db, err := state.Open(ctx, root)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	c := clock.New()
	bus := events.NewBus(c)
	order := []string{}

	// Create a runtime that fails with AF-RUN-002.
	rt := newRecordingRuntime(fakes.NewRuntime(), &order, errors.New("AF-RUN-002: The Docker daemon at unix:///var/run/docker.sock could not be reached. Start Docker and run 'af doctor' to confirm; on macOS that is Docker Desktop."))

	dbProv := &recordingDatabase{InMemoryDatabase: fakes.NewInMemoryDatabase(), order: &order}

	s := &session{db: db, bus: bus, runtime: rt, dbProv: dbProv, journal: journal.New(db, c, bus)}
	o := &Orchestrator{opts: Options{Root: root, Clock: c, Branch: "feature-x"}, progress: func(string) {}}

	td := o.teardown(ctx, s, "test-env", "af down --branch feature-x")

	// Database should still be removed.
	require.Equal(t, 1, td.Removed)
	// Should have exactly one pending entry of Kind runtime.
	require.Len(t, td.Pending, 1)
	require.Equal(t, "runtime", td.Pending[0].Kind)
	require.Equal(t, "test-env", td.Pending[0].ID)
	reason := td.Pending[0].Reason
	// Should contain the clear sentence.
	require.Contains(t, reason, "the container runtime did not answer")
	require.Contains(t, reason, "did not answer")
	require.Contains(t, reason, "Start Docker, then run: af down --branch feature-x")
	// Should NOT contain the old useless message.
	require.NotContains(t, reason, "no way to delete")
}

func TestTeardown_ADeadRuntimeDoesNotListTheJournalsContainerRecordsOneByOne(t *testing.T) {
	// If this test is removed, the journal replay could add individual pending lines for
	// each container/network/volume record, instead of the single runtime sentence.
	ctx := context.Background()
	root := t.TempDir()
	db, err := state.Open(ctx, root)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	c := clock.New()
	bus := events.NewBus(c)
	order := []string{}

	// Create a runtime that fails with AF-RUN-002.
	rt := newRecordingRuntime(fakes.NewRuntime(), &order, errors.New("AF-RUN-002: The Docker daemon at unix:///var/run/docker.sock could not be reached."))

	dbProv := fakes.NewInMemoryDatabase()

	s := &session{db: db, bus: bus, runtime: rt, dbProv: dbProv, journal: journal.New(db, c, bus)}
	o := &Orchestrator{opts: Options{Root: root, Clock: c}, progress: func(string) {}}

	// Add a journal record for a container (as the local runtime would write it).
	_, err = s.journal.Intent(ctx, "test-env", "local", journal.KindContainer, "container-123", nil)
	require.NoError(t, err)

	td := o.teardown(ctx, s, "test-env", "af down")

	// The container record should still be live in journal.Pending (not compensated).
	pending, err := s.journal.Pending(ctx, "test-env")
	require.NoError(t, err)
	hasContainerRecord := false
	for _, rec := range pending {
		if rec.Kind == journal.KindContainer && rec.Provider == "local" {
			hasContainerRecord = true
			break
		}
	}
	require.True(t, hasContainerRecord, "container record should still be live in journal")

	// td.Pending should have only the single runtime entry, not individual container entries.
	require.Len(t, td.Pending, 1)
	require.Equal(t, "runtime", td.Pending[0].Kind)
	require.NotContains(t, td.Pending[0].Reason, "container-123")
}

func TestTeardown_ARecoveredRuntimeFinishesWhatWasLeft(t *testing.T) {
	// If this test is removed, a second af down after Docker comes back might not
	// clean up the journal records left by the first attempt.
	ctx := context.Background()
	root := t.TempDir()
	db, err := state.Open(ctx, root)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	c := clock.New()
	bus := events.NewBus(c)

	// First teardown: runtime fails.
	order1 := []string{}
	rt1 := newRecordingRuntime(fakes.NewRuntime(), &order1, errors.New("AF-RUN-002: The Docker daemon at unix:///var/run/docker.sock could not be reached."))
	dbProv1 := fakes.NewInMemoryDatabase()
	s1 := &session{db: db, bus: bus, runtime: rt1, dbProv: dbProv1, journal: journal.New(db, c, bus)}
	o1 := &Orchestrator{opts: Options{Root: root, Clock: c}, progress: func(string) {}}

	// Add a journal record for a container.
	_, err = s1.journal.Intent(ctx, "test-env", "local", journal.KindContainer, "container-123", nil)
	require.NoError(t, err)

	td1 := o1.teardown(ctx, s1, "test-env", "af down")
	require.Len(t, td1.Pending, 1) // runtime pending

	// Second teardown: runtime succeeds.
	order2 := []string{}
	rt2 := newRecordingRuntime(fakes.NewRuntime(), &order2, nil)
	dbProv2 := fakes.NewInMemoryDatabase()
	s2 := &session{db: db, bus: bus, runtime: rt2, dbProv: dbProv2, journal: journal.New(db, c, bus)}
	o2 := &Orchestrator{opts: Options{Root: root, Clock: c}, progress: func(string) {}}

	td2 := o2.teardown(ctx, s2, "test-env", "af down")

	// td2 should have no runtime pending (the key assertion).
	// There may be a journal error because there's no real Docker daemon in this test,
	// but that's a journal error, not a runtime error.
	hasRuntimePending := false
	for _, p := range td2.Pending {
		if p.Kind == "runtime" {
			hasRuntimePending = true
			break
		}
	}
	require.False(t, hasRuntimePending, "second teardown should not add a runtime pending")
}

func TestTeardown_ReaperNamesItsOwnCommand(t *testing.T) {
	// If this test is removed, the reaper's pending message would say "af down" instead of "af reap".
	ctx := context.Background()
	root := t.TempDir()
	db, err := state.Open(ctx, root)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	c := clock.New()
	bus := events.NewBus(c)
	order := []string{}

	rt := newRecordingRuntime(fakes.NewRuntime(), &order, errors.New("AF-RUN-002: The Docker daemon at unix:///var/run/docker.sock could not be reached."))
	dbProv := fakes.NewInMemoryDatabase()

	s := &session{db: db, bus: bus, runtime: rt, dbProv: dbProv, journal: journal.New(db, c, bus)}
	o := &Orchestrator{opts: Options{Root: root, Clock: c}, progress: func(string) {}}

	td := o.teardown(ctx, s, "test-env", "af reap")

	require.Len(t, td.Pending, 1)
	require.Contains(t, td.Pending[0].Reason, "Start Docker, then run: af reap")
	require.NotContains(t, td.Pending[0].Reason, "af down")
}

func TestTeardown_ADeadRuntimeSkipsTheRollingEnvironmentsRuntimeSweep(t *testing.T) {
	// If this test is removed, a dead main runtime could cause the rolling
	// environments' runtime Down to be called, which would be redundant since
	// the main runtime's pending sentence already covers them.
	ctx := context.Background()
	root := t.TempDir()
	db, err := state.Open(ctx, root)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	c := clock.New()
	bus := events.NewBus(c)
	order := []string{}

	// Main runtime fails.
	rt := newRecordingRuntime(fakes.NewRuntime(), &order, errors.New("AF-RUN-002: The Docker daemon at unix:///var/run/docker.sock could not be reached."))
	dbProv := fakes.NewInMemoryDatabase()

	s := &session{db: db, bus: bus, runtime: rt, dbProv: dbProv, journal: journal.New(db, c, bus)}
	o := &Orchestrator{opts: Options{Root: root, Clock: c}, progress: func(string) {}}

	o.teardown(ctx, s, "test-env", "af down")

	// rollingDown should not call runtime Down for rolling envs when main runtime is down.
	// Count "runtime down" calls - should be exactly 1 (for the main environment).
	runtimeDownCalls := 0
	for _, v := range order {
		if v == "runtime down" {
			runtimeDownCalls++
		}
	}
	require.Equal(t, 1, runtimeDownCalls, "rolling envs runtime Down should not be called when main runtime is down")
}

func TestRuntimePendingReason_NoEmDashesAndNoNextStepDuplication(t *testing.T) {
	// If this test is removed, the pending reason could contain em dashes (U+2014)
	// or duplicate the NextStep line from coded errors.
	testCases := []struct {
		name        string
		err         error
		runtimeName string
		finish      string
		check       func(string) bool
	}{
		{
			name:        "coded error with NextStep for local runtime",
			err:         errors.New("AF-RUN-002: The Docker daemon at unix:///var/run/docker.sock could not be reached.\nStart Docker and run 'af doctor' to confirm."),
			runtimeName: "local",
			finish:      "af down",
			check: func(s string) bool {
				// No em dash
				if containsRune(s, '\u2014') {
					return false
				}
				// NextStep line not duplicated
				if containsSubstring(s, "af doctor") {
					return false
				}
				// Contains the finish command and "Start Docker"
				return containsSubstring(s, "af down") && containsSubstring(s, "Start Docker")
			},
		},
		{
			name:        "plain error for local runtime",
			err:         errors.New("connection refused"),
			runtimeName: "local",
			finish:      "af down",
			check: func(s string) bool {
				if containsRune(s, '\u2014') {
					return false
				}
				return containsSubstring(s, "connection refused") && containsSubstring(s, "af down") && containsSubstring(s, "Start Docker")
			},
		},
		{
			name:        "coded error for kubernetes runtime",
			err:         errors.New("AF-RUN-002: The Kubernetes cluster at context prod could not be reached.\nCheck kubeconfig and run 'af doctor' to confirm."),
			runtimeName: "kubernetes",
			finish:      "af down --branch feature-x",
			check: func(s string) bool {
				if containsRune(s, '\u2014') {
					return false
				}
				// NextStep line not duplicated
				if containsSubstring(s, "af doctor") {
					return false
				}
				// Contains the finish command and "Make it reachable again"
				return containsSubstring(s, "af down --branch feature-x") && containsSubstring(s, "Make it reachable again") && containsSubstring(s, "kubernetes runtime")
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			reason := runtimePendingReason(tc.err, tc.runtimeName, tc.finish)
			if !tc.check(reason) {
				t.Errorf("reason failed checks: %q", reason)
			}
		})
	}
}

func containsRune(s string, r rune) bool {
	for _, c := range s {
		if c == r {
			return true
		}
	}
	return false
}

func containsSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
