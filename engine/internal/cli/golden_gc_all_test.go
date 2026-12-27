package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/golden"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func goldenGCEnv(buf *bytes.Buffer) *Env {
	out := NewOutput(buf, buf)
	out.Format = FormatText
	return &Env{Out: out, Clock: clock.NewFake(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))}
}

// TestGoldenGCAll_PlanListsEveryGoldenAndRemovesNothing tests that --all plan
// lists every golden and removes nothing without --yes.
func TestGoldenGCAll_PlanListsEveryGoldenAndRemovesNothing(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := goldenGCEnv(&buf)

	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	goldens := []golden.Version{
		{ID: "gv_unverified", CreatedAt: base.Add(3 * time.Hour), Verified: false},
		{ID: "gv_new", CreatedAt: base.Add(2 * time.Hour), Verified: true},
		{ID: "gv_mid", CreatedAt: base.Add(1 * time.Hour), Verified: true},
		{ID: "gv_old", CreatedAt: base, Verified: true},
	}
	inUse := []env.GoldenUse{}

	destroyed := []string{}
	err := runGoldenGC(context.Background(), e, goldenSweep{
		decisions:   golden.SweepAll(goldens),
		keep:        0,
		source:      "--all",
		skipped:     0,
		all:         true,
		inUse:       inUse,
		withEnvs:    false,
		destroyEnvs: nil,
	}, func(ctx context.Context, id string) error {
		destroyed = append(destroyed, id)
		return nil
	}, false)
	require.NoError(t, err)
	require.Empty(t, destroyed)

	text := buf.String()
	require.Contains(t, text, "Would remove 4 database copies (all of them)")
	require.Contains(t, text, "gv_new")
	require.Contains(t, text, "gv_mid")
	require.Contains(t, text, "gv_old")
	require.Contains(t, text, "gv_unverified")
	require.Contains(t, text, "Nothing has been removed")
	// The newest verified (gv_new) should have the special reason
	require.Contains(t, text, "newest verified one included")
}

// TestGoldenGCAll_YesRemovesTheNewestVerifiedToo tests that --all --yes
// removes the newest verified golden.
func TestGoldenGCAll_YesRemovesTheNewestVerifiedToo(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := goldenGCEnv(&buf)

	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	goldens := []golden.Version{
		{ID: "gv_new", CreatedAt: base.Add(2 * time.Hour), Verified: true},
		{ID: "gv_mid", CreatedAt: base.Add(1 * time.Hour), Verified: true},
		{ID: "gv_old", CreatedAt: base, Verified: true},
	}
	inUse := []env.GoldenUse{}

	destroyed := []string{}
	err := runGoldenGC(context.Background(), e, goldenSweep{
		decisions:   golden.SweepAll(goldens),
		keep:        0,
		source:      "--all",
		skipped:     0,
		all:         true,
		inUse:       inUse,
		withEnvs:    false,
		destroyEnvs: nil,
	}, func(ctx context.Context, id string) error {
		destroyed = append(destroyed, id)
		return nil
	}, true)
	require.NoError(t, err)

	require.Equal(t, []string{"gv_new", "gv_mid", "gv_old"}, destroyed)
	text := buf.String()
	require.Contains(t, text, "Removed 3 database copies. This project has none now. The next af golden refresh makes one.")
}

// TestGoldenGCAll_RefusesBeforeRemovingAnythingWhileAnEnvironmentUsesAGolden tests that
// --all --yes refuses before removing anything when an environment uses a golden.
func TestGoldenGCAll_RefusesBeforeRemovingAnythingWhileAnEnvironmentUsesAGolden(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := goldenGCEnv(&buf)

	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	goldens := []golden.Version{
		{ID: "gv_new", CreatedAt: base.Add(2 * time.Hour), Verified: true},
		{ID: "gv_mid", CreatedAt: base.Add(1 * time.Hour), Verified: true},
	}
	inUse := []env.GoldenUse{
		{Version: "gv_new", Environments: []string{"env_1", "env_2"}},
	}

	destroyed := []string{}
	err := runGoldenGC(context.Background(), e, goldenSweep{
		decisions:   golden.SweepAll(goldens),
		keep:        0,
		source:      "--all",
		skipped:     0,
		all:         true,
		inUse:       inUse,
		withEnvs:    false,
		destroyEnvs: nil,
	}, func(ctx context.Context, id string) error {
		destroyed = append(destroyed, id)
		return nil
	}, true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "AF-DB-005")
	require.Contains(t, err.Error(), "gv_new")
	require.Contains(t, err.Error(), "2")
	require.Empty(t, destroyed, "destroy should not be called when refusing")

	text := buf.String()
	require.Contains(t, text, "in use: gv_new is used by app copies (2): env_1, env_2")
}

// TestGoldenGCAll_WithEnvironmentsRemovesTheirDatabasesFirstThenTheGoldens tests that
// --all --yes --with-environments removes environment databases first, then goldens.
func TestGoldenGCAll_WithEnvironmentsRemovesTheirDatabasesFirstThenTheGoldens(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := goldenGCEnv(&buf)

	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	goldens := []golden.Version{
		{ID: "gv_new", CreatedAt: base.Add(2 * time.Hour), Verified: true},
		{ID: "gv_mid", CreatedAt: base.Add(1 * time.Hour), Verified: true},
	}
	inUse := []env.GoldenUse{
		{Version: "gv_new", Environments: []string{"env_1", "env_2"}},
		{Version: "gv_mid", Environments: []string{"env_3"}},
	}

	destroyedGoldens := []string{}
	destroyedEnvs := []string{}
	destroyEnvsCalled := false

	err := runGoldenGC(context.Background(), e, goldenSweep{
		decisions: golden.SweepAll(goldens),
		keep:      0,
		source:    "--all",
		skipped:   0,
		all:       true,
		inUse:     inUse,
		withEnvs:  true,
		destroyEnvs: func(ctx context.Context, envIDs []string) (int, error) {
			destroyEnvsCalled = true
			destroyedEnvs = append(destroyedEnvs, envIDs...)
			return len(envIDs), nil
		},
	}, func(ctx context.Context, id string) error {
		// This should only be called AFTER destroyEnvs
		require.True(t, destroyEnvsCalled, "destroy golden called before destroyEnvs")
		destroyedGoldens = append(destroyedGoldens, id)
		return nil
	}, true)
	require.NoError(t, err)

	// Environments should be destroyed first
	require.Equal(t, []string{"env_1", "env_2", "env_3"}, destroyedEnvs)
	// Then goldens
	require.Equal(t, []string{"gv_new", "gv_mid"}, destroyedGoldens)

	text := buf.String()
	require.Contains(t, text, "Removed 3 app copy database(s) first.")
	require.Contains(t, text, "Removed 2 database copies. This project has none now. The next af golden refresh makes one.")
}

// TestGoldenGCAll_StopsBeforeAnyGoldenWhenAnEnvironmentDatabaseWillNotGo tests that
// if an environment database fails to be removed, no goldens are removed.
func TestGoldenGCAll_StopsBeforeAnyGoldenWhenAnEnvironmentDatabaseWillNotGo(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := goldenGCEnv(&buf)

	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	goldens := []golden.Version{
		{ID: "gv_new", CreatedAt: base.Add(2 * time.Hour), Verified: true},
		{ID: "gv_mid", CreatedAt: base.Add(1 * time.Hour), Verified: true},
	}
	inUse := []env.GoldenUse{
		{Version: "gv_new", Environments: []string{"env_1"}},
	}

	destroyedGoldens := []string{}

	err := runGoldenGC(context.Background(), e, goldenSweep{
		decisions: golden.SweepAll(goldens),
		keep:      0,
		source:    "--all",
		skipped:   0,
		all:       true,
		inUse:     inUse,
		withEnvs:  true,
		destroyEnvs: func(ctx context.Context, envIDs []string) (int, error) {
			return 0, fmt.Errorf("failed to destroy env")
		},
	}, func(ctx context.Context, id string) error {
		destroyedGoldens = append(destroyedGoldens, id)
		return nil
	}, true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to destroy env")
	require.Empty(t, destroyedGoldens, "no goldens should be destroyed when env destruction fails")
}

// TestGoldenGC_WithoutAllStillKeepsTheNewestVerified tests that without --all
// the behavior is exactly as before (byte for byte output).
func TestGoldenGC_WithoutAllStillKeepsTheNewestVerified(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := goldenGCEnv(&buf)

	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	goldens := []golden.Version{
		{ID: "gv_new", CreatedAt: base.Add(2 * time.Hour), Verified: true},
		{ID: "gv_mid", CreatedAt: base.Add(1 * time.Hour), Verified: true},
		{ID: "gv_old", CreatedAt: base, Verified: true},
		{ID: "gv_unverified", CreatedAt: base.Add(3 * time.Hour), Verified: false},
	}

	err := runGoldenGC(context.Background(), e, goldenSweep{
		decisions: golden.Sweep(goldens, 1),
		keep:      1,
		source:    "database.golden.retain",
		skipped:   0,
		all:       false,
		inUse:     []env.GoldenUse{},
	}, func(context.Context, string) error { return nil }, false)
	require.NoError(t, err)

	text := buf.String()
	// Sweep with keep=1: gv_unverified (newest, unverified) always removed.
	// gv_new (newest verified) always kept.
	// gv_mid and gv_old removed (past keep=1).
	// Total removed: 3 (gv_unverified, gv_mid, gv_old)
	require.Contains(t, text, "Would remove 3")
	require.Contains(t, text, "gv_old")
	require.Contains(t, text, "gv_unverified")
	require.Contains(t, text, "gv_new: it is the newest safe database copy")
	require.Contains(t, text, "gv_mid: this project retains 1 and there are newer ones")
	require.NotContains(t, text, "gv_new would be removed")
}

// TestGoldenGCAll_RefusesKeep tests that --all with --keep returns a usage error.
func TestGoldenGCAll_RefusesKeep(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := goldenGCEnv(&buf)

	cmd := newGoldenGCCommand(e)
	cmd.SetArgs([]string{"--all", "--keep", "1"})
	cmd.SetContext(context.Background())
	err := cmd.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "--all removes every database copy, so --keep has nothing to count")
}

// TestGoldenGCAll_WithEnvironmentsNeedsAll tests that --with-environments without --all returns a usage error.
func TestGoldenGCAll_WithEnvironmentsNeedsAll(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := goldenGCEnv(&buf)

	cmd := newGoldenGCCommand(e)
	cmd.SetArgs([]string{"--with-environments"})
	cmd.SetContext(context.Background())
	err := cmd.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "--with-environments only applies with --all")
}

// TestPlanGoldenGC_LeavesAnotherProjectsGoldensAlone tests that planGoldenGC
// filters out other projects' goldens from decisions and counts them as skipped.
func TestPlanGoldenGC_LeavesAnotherProjectsGoldensAlone(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	// Provider returns goldens from two projects
	goldens := []provider.GoldenVersion{
		{ID: "gv_ours_new", CreatedAt: base.Add(3 * time.Hour), Verified: true, Provenance: "proj-ours"},
		{ID: "gv_ours_old", CreatedAt: base.Add(1 * time.Hour), Verified: true, Provenance: "proj-ours"},
		{ID: "gv_theirs_new", CreatedAt: base.Add(2 * time.Hour), Verified: true, Provenance: "proj-theirs"},
		{ID: "gv_theirs_old", CreatedAt: base, Verified: true, Provenance: "proj-theirs"},
	}

	// With --all: all our goldens removed, theirs skipped
	plan := planGoldenGC(goldens, "proj-ours", true, 0, nil)
	require.Equal(t, 2, plan.skipped, "skipped should count other project's goldens")
	require.Len(t, plan.decisions, 2, "decisions should only contain our goldens")
	for _, d := range plan.decisions {
		require.True(t, d.Remove, "all our goldens should be marked for removal with --all")
		require.Contains(t, []string{"gv_ours_new", "gv_ours_old"}, d.Version.ID)
	}

	// Without --all (keep=1): our oldest removed, theirs skipped
	plan = planGoldenGC(goldens, "proj-ours", false, 1, nil)
	require.Equal(t, 2, plan.skipped, "skipped should count other project's goldens")
	require.Len(t, plan.decisions, 2, "decisions should only contain our goldens")
	removed := 0
	for _, d := range plan.decisions {
		if d.Remove {
			removed++
			require.Equal(t, "gv_ours_old", d.Version.ID, "only our oldest should be removed")
		}
	}
	require.Equal(t, 1, removed, "exactly one of our goldens should be removed")
}

// TestPlanGoldenGC_AllRemovesTheNewestVerifiedAndDefaultKeepsIt tests that
// --all removes the newest verified golden, while the default sweep keeps it.
func TestPlanGoldenGC_AllRemovesTheNewestVerifiedAndDefaultKeepsIt(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	goldens := []provider.GoldenVersion{
		{ID: "gv_new", CreatedAt: base.Add(2 * time.Hour), Verified: true, Provenance: "proj-ours"},
		{ID: "gv_mid", CreatedAt: base.Add(1 * time.Hour), Verified: true, Provenance: "proj-ours"},
		{ID: "gv_old", CreatedAt: base, Verified: true, Provenance: "proj-ours"},
	}

	// With --all: all three removed, including newest verified
	planAll := planGoldenGC(goldens, "proj-ours", true, 0, nil)
	require.Equal(t, 0, planAll.skipped)
	require.Len(t, planAll.decisions, 3)
	allRemoved := true
	for _, d := range planAll.decisions {
		if !d.Remove {
			allRemoved = false
		}
		if d.Version.ID == "gv_new" {
			require.True(t, d.Remove, "newest verified should be removed with --all")
			require.Contains(t, d.Reason, "newest verified one included")
		}
	}
	require.True(t, allRemoved, "all goldens should be marked for removal with --all")

	// Without --all (keep=1): newest verified kept, others removed
	planDefault := planGoldenGC(goldens, "proj-ours", false, 1, nil)
	require.Equal(t, 0, planDefault.skipped)
	require.Len(t, planDefault.decisions, 3)
	for _, d := range planDefault.decisions {
		if d.Version.ID == "gv_new" {
			require.False(t, d.Remove, "newest verified should be kept by default")
			require.Contains(t, d.Reason, "newest safe database copy")
		}
		if d.Version.ID == "gv_mid" || d.Version.ID == "gv_old" {
			require.True(t, d.Remove, "older verified goldens should be removed past keep=1")
		}
	}
}

// TestPlanGoldenGC_AnotherProjectsEnvironmentsAreNotInUse tests that
// inUse entries for other projects' goldens are filtered out.
func TestPlanGoldenGC_AnotherProjectsEnvironmentsAreNotInUse(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	goldens := []provider.GoldenVersion{
		{ID: "gv_ours", CreatedAt: base.Add(2 * time.Hour), Verified: true, Provenance: "proj-ours"},
		{ID: "gv_theirs", CreatedAt: base.Add(1 * time.Hour), Verified: true, Provenance: "proj-theirs"},
	}
	inUse := []env.GoldenUse{
		{Version: "gv_ours", Environments: []string{"env_ours_1"}},
		{Version: "gv_theirs", Environments: []string{"env_theirs_1", "env_theirs_2"}},
	}

	plan := planGoldenGC(goldens, "proj-ours", true, 0, inUse)
	require.Equal(t, 1, plan.skipped)
	require.Len(t, plan.projectInUse, 1, "only our project's inUse should be kept")
	require.Equal(t, "gv_ours", plan.projectInUse[0].Version)
	require.Equal(t, []string{"env_ours_1"}, plan.projectInUse[0].Environments)
}

// TestGoldenGCAll_JSONHasInUseAllAndNoRetention tests that JSON output for --all
// has keep=5 (from database.golden.retain, overridden to 0 by runGoldenGC when --all),
// keep_from="database.golden.retain" (the retention source, overridden to "--all" by runGoldenGC when --all),
// in_use as empty array when nothing in use, and filled when something is in use.
func TestGoldenGCAll_JSONHasInUseAllAndNoRetention(t *testing.T) {
	t.Parallel()

	// Case 1: nothing in use
	var buf1 bytes.Buffer
	e1 := goldenGCEnv(&buf1)
	e1.Out.Format = FormatJSON

	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	goldens := []golden.Version{
		{ID: "gv_new", CreatedAt: base.Add(2 * time.Hour), Verified: true},
		{ID: "gv_mid", CreatedAt: base.Add(1 * time.Hour), Verified: true},
	}
	inUseEmpty := []env.GoldenUse{}

	err := runGoldenGC(context.Background(), e1, goldenSweep{
		decisions:   golden.SweepAll(goldens),
		keep:        5,
		source:      "database.golden.retain",
		skipped:     0,
		all:         true,
		inUse:       inUseEmpty,
		withEnvs:    false,
		destroyEnvs: nil,
	}, func(ctx context.Context, id string) error { return nil }, false)
	require.NoError(t, err)

	var raw1 map[string]any
	require.NoError(t, json.Unmarshal(buf1.Bytes(), &raw1))
	require.Equal(t, float64(0), raw1["keep"])
	require.Equal(t, "--all", raw1["keep_from"])
	allVal, ok := raw1["all"].(bool)
	require.True(t, ok)
	require.True(t, allVal)
	inUse1, ok := raw1["in_use"].([]any)
	require.True(t, ok, "in_use should be an array")
	require.Len(t, inUse1, 0, "in_use should be empty array, not null")

	// Case 2: something in use
	var buf2 bytes.Buffer
	e2 := goldenGCEnv(&buf2)
	e2.Out.Format = FormatJSON

	inUseFilled := []env.GoldenUse{
		{Version: "gv_new", Environments: []string{"env_1"}},
	}

	err = runGoldenGC(context.Background(), e2, goldenSweep{
		decisions:   golden.SweepAll(goldens),
		keep:        5,
		source:      "database.golden.retain",
		skipped:     0,
		all:         true,
		inUse:       inUseFilled,
		withEnvs:    false,
		destroyEnvs: nil,
	}, func(ctx context.Context, id string) error { return nil }, false)
	require.NoError(t, err)

	var doc2 GoldenGCJSON
	require.NoError(t, json.Unmarshal(buf2.Bytes(), &doc2))
	require.Equal(t, 0, doc2.Keep)
	require.Equal(t, "--all", doc2.KeepFrom)
	require.True(t, doc2.All)
	require.Len(t, doc2.InUse, 1)
	require.Equal(t, "gv_new", doc2.InUse[0].Version)
	require.Equal(t, []string{"env_1"}, doc2.InUse[0].Environments)
}

// TestGoldenGCAll_PlanHintAddsWithEnvironmentsWhenSomethingIsInUse tests that
// the proceed hint includes --with-environments when inUse is non-empty (not
// only when the flag was passed).
func TestGoldenGCAll_PlanHintAddsWithEnvironmentsWhenSomethingIsInUse(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := goldenGCEnv(&buf)
	e.Out.Format = FormatJSON

	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	goldens := []golden.Version{
		{ID: "gv_new", CreatedAt: base.Add(2 * time.Hour), Verified: true},
		{ID: "gv_mid", CreatedAt: base.Add(1 * time.Hour), Verified: true},
	}
	inUse := []env.GoldenUse{
		{Version: "gv_new", Environments: []string{"env_1"}},
	}

	err := runGoldenGC(context.Background(), e, goldenSweep{
		decisions:   golden.SweepAll(goldens),
		keep:        0,
		source:      "--all",
		skipped:     0,
		all:         true,
		inUse:       inUse,
		withEnvs:    false, // flag not passed, but inUse is non-empty
		destroyEnvs: nil,
	}, func(ctx context.Context, id string) error { return nil }, false)
	require.NoError(t, err)

	var doc GoldenGCJSON
	require.NoError(t, json.Unmarshal(buf.Bytes(), &doc))
	require.Equal(t, "af golden gc --all --yes --with-environments", doc.Proceed)
}

// TestGoldenGCAll_DoesNotClaimTheProjectIsEmptyWhenAGoldenWasRefused tests that
// when some goldens were refused, the output says "Removed N goldens, M refused."
// instead of "This project has no golden now".
func TestGoldenGCAll_DoesNotClaimTheProjectIsEmptyWhenAGoldenWasRefused(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := goldenGCEnv(&buf)

	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	goldens := []golden.Version{
		{ID: "gv_new", CreatedAt: base.Add(2 * time.Hour), Verified: true},
		{ID: "gv_mid", CreatedAt: base.Add(1 * time.Hour), Verified: true},
		{ID: "gv_old", CreatedAt: base, Verified: true},
	}
	inUse := []env.GoldenUse{}

	destroyCallCount := 0
	err := runGoldenGC(context.Background(), e, goldenSweep{
		decisions:   golden.SweepAll(goldens),
		keep:        0,
		source:      "--all",
		skipped:     0,
		all:         true,
		inUse:       inUse,
		withEnvs:    false,
		destroyEnvs: nil,
	}, func(ctx context.Context, id string) error {
		destroyCallCount++
		if destroyCallCount == 1 {
			// Fail on the first golden (gv_new)
			return fmt.Errorf("AF-DB-005: version gv_new is in use")
		}
		return nil
	}, true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "AF-RUN-030")

	text := buf.String()
	// Should say "Removed 2 goldens, 1 refused." not "This project has no golden now"
	require.Contains(t, text, "Removed 2 database copies. 1 could not be removed.")
	require.NotContains(t, text, "This project has none now")
}

func TestGoldenGCAll_NamesTheDatastoreItCouldNotLookAt(t *testing.T) {
	var buf bytes.Buffer
	e := goldenGCEnv(&buf)
	err := runGoldenGC(context.Background(), e, goldenSweep{
		decisions: golden.SweepAll([]golden.Version{{ID: "gv_new", Verified: true}}),
		source:    "--all", all: true,
		unseen: &env.UnseenStores{Names: []string{"visits"}, Reasons: []string{"visits: no answer"}},
	}, func(context.Context, string) error { return nil }, true)
	require.Error(t, err)
	require.Contains(t, buf.String(), "Removed 1 database copies. Not looked at: visits.")
	require.NotContains(t, buf.String(), "could not be removed")
	require.NotContains(t, buf.String(), "has none now")
}
