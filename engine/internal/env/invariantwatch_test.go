package env

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func healedReport() *TestReport {
	from := time.Date(2026, 12, 22, 9, 0, 3, 0, time.UTC)
	return &TestReport{
		Invariants: []InvariantResult{{
			Name: "no-debt", Held: true,
			Healed: &HealedBreak{
				From: from, Until: from.Add(3 * time.Second), Rows: 1,
				Columns: []string{"id", "balance"}, Evidence: [][]string{{"7", "-20"}},
			},
		}, {Name: "no-orphans", Held: true}},
		MustHappen: []MustHappenResult{
			{Name: "refunded", WasThere: 4},
			{Name: "paid", Happened: true},
			{Name: "shipped", Error: "no such table shipments"},
			{Name: "returned", NotJudged: "only some workflows ran"},
		},
	}
}

func TestInvariantFindings_AreWarningsByDefaultAndNameWhatWasSeen(t *testing.T) {
	r := healedReport()
	r.InvariantFindings = InvariantFindings(r, report.Configure(nil))
	require.Len(t, r.InvariantFindings, 3)

	healed := r.InvariantFindings[0]
	require.Equal(t, RuleInvariantHealed, healed.Rule)
	require.Equal(t, report.LevelWarn, healed.Level)
	require.Contains(t, healed.Detail, "from 09:00:03 to 09:00:06 UTC (3s)")
	require.Contains(t, healed.Detail, report.SeeRows)
	require.Equal(t, 1, healed.Count)

	never := r.InvariantFindings[1]
	require.Equal(t, RuleMustHappen, never.Rule)
	require.Equal(t, "refunded", never.Where)
	require.Contains(t, never.Title, "This run never did it")
	require.Contains(t, never.Detail, "The 4 it returned were there before")
	require.False(t, never.NotChecked)

	require.Equal(t, "shipped", r.InvariantFindings[2].Where)
	require.True(t, r.InvariantFindings[2].NotChecked, "not asked is not the same as never done")

	require.False(t, r.AnyFailed(), "a warning does not fail a run")
}

// Words that are ours go to the pull request. What the database said can quote a
// customer, and one that counted as ours would go there too.
func TestInvariantResults_OnlyOurOwnWordsAreShared(t *testing.T) {
	out := SharedInvariants(InvariantResults(invariant.Summary{Results: []invariant.Result{
		{Name: "asked", Err: errors.New("Key (email)=(ada@example.com) already exists")},
		{Name: "unwatched", Held: true, Err: invariant.UnwatchedError{Name: "unwatched", Reason: "the watch could not be opened."}},
	}}, redact.New()))
	require.Equal(t, report.SeeError, out[0].Error)
	require.False(t, out[0].OwnError)
	require.Contains(t, out[1].Error, "it is not known if it always did: the watch could not be opened.")
}

func TestInvariantFindings_FollowThePolicyKeys(t *testing.T) {
	r := healedReport()
	r.InvariantFindings = InvariantFindings(r, report.Configure(&schema.Policy{MustHappen: schema.PolicyFail}))
	require.True(t, r.AnyFailed())
	require.Equal(t, "refunded", r.InvariantsFailed().Where)

	only := InvariantFindings(r, report.Configure(&schema.Policy{MustHappen: schema.PolicyIgnore}))
	require.Len(t, only, 1)
	require.Equal(t, RuleInvariantHealed, only[0].Rule)
	for _, f := range InvariantFindings(r, report.Configure(&schema.Policy{InvariantHealed: schema.PolicyIgnore})) {
		require.Equal(t, RuleMustHappen, f.Rule)
	}
}

func TestWatchNotes_SayInOurWordsWhatWasNotAsked(t *testing.T) {
	plain, always := []schema.Invariant{{Name: "x"}}, []schema.Invariant{{Name: "x", Always: true}}
	seen := func(s invariant.Seen) invariant.Watched {
		s.Name = "x"
		return invariant.Watched{Rules: []invariant.Seen{s}}
	}
	require.Empty(t, watchNotes(seen(invariant.Seen{Asks: 9}), nil, always))
	require.Contains(t, watchNotes(seen(invariant.Seen{Unwatched: "the reason"}), nil, plain)[0], "x was not watched all the time, because the reason")
	slow := seen(invariant.Seen{Asks: 4, Slow: true, LongestGap: 12 * time.Second})
	require.Contains(t, watchNotes(slow, nil, always)[0], "asked 4 times while the workflows ran, at most 12s apart")
	require.Empty(t, watchNotes(slow, nil, plain), "an ordinary rule has its answer at the end")
	require.Empty(t, watchNotes(invariant.Watched{}, nil, []schema.Invariant{{Name: "later", Timeout: "30s"}}))

	secret := errors.New("Key (email)=(ada@example.test)")
	for _, notes := range [][]string{watchNotes(invariant.Watched{Unreachable: secret}, nil, plain), watchNotes(invariant.Watched{}, secret, plain)} {
		require.Len(t, notes, 1)
		require.Contains(t, notes[0], "could not be reached")
		require.NotContains(t, notes[0], "ada@example.test")
	}
}

// A run narrowed to some workflows was never asked to do the rest.
func TestAskAfterWorkflows_ANarrowedRunIsNotToldWhatItDidNotDo(t *testing.T) {
	o := chaosInvOrchestrator(t, []schema.Invariant{{Name: "refunded", SQL: "SELECT id FROM orders", MustHappen: true}})
	o.connectInvariants = func(context.Context) (invariant.Conn, func(), error) {
		return nil, nil, errors.New("nothing should be asked")
	}
	r := &TestReport{}
	o.askAfterWorkflows(t.Context(), r, o.watchInvariants(t.Context(), TestOptions{Only: []string{"browse"}}))
	require.Len(t, r.MustHappen, 1)
	require.False(t, r.MustHappen[0].Never())
	require.NotEmpty(t, r.MustHappen[0].NotJudged)
	require.Empty(t, r.InvariantFindings)
}

// The error of a connection can quote a password that is too short for the
// redactor, and it is printed in the terminal.
func TestAskAfterWorkflows_AShortPasswordInTheErrorIsHidden(t *testing.T) {
	o := chaosInvOrchestrator(t, []schema.Invariant{ruleNoDebt})
	o.learn("DATABASE_PASSWORD", "8k2qz1")
	o.connectInvariants = func(context.Context) (invariant.Conn, func(), error) {
		return nil, nil, errors.New("refused for 8k2qz1 at db")
	}
	r := &TestReport{}
	o.askAfterWorkflows(t.Context(), r, nil)
	require.Len(t, r.Invariants, 1)
	require.Equal(t, "refused for [redacted] at db", r.Invariants[0].Error)
	require.False(t, r.Invariants[0].Violated())
}

// None of those notes is one that a healthy run carries, so the report cannot
// say ready to merge above them.
func TestWatchNotes_KeepTheReportFromSayingReadyToMerge(t *testing.T) {
	comment := func(notes ...string) string {
		return report.Run{Workflows: []report.Workflow{{Name: "a", Verdict: "pass"}}, Declared: 1, Notes: notes}.Comment()
	}
	require.Contains(t, comment(), "Ready to merge")
	for _, w := range []invariant.Watched{
		{Unreachable: errors.New("connection refused")},
		{Rules: []invariant.Seen{{Name: "x", Unwatched: "slow"}}},
		{Rules: []invariant.Seen{{Name: "x", Slow: true, Asks: 2}}},
	} {
		notes := watchNotes(w, nil, []schema.Invariant{{Name: "x", Always: true}})
		require.Len(t, notes, 1)
		require.NotContains(t, comment(notes...), "Ready to merge")
	}
}

// Without workflows there was nothing to watch. The rule is asked, it holds,
// and that is the whole answer, for always too.
func TestAskAfterWorkflows_AlwaysHoldsInARunWithoutWorkflows(t *testing.T) {
	url := watchedDatabase(t)
	chaosInvExec(t, url, watchedShop)
	always := ruleNoDebt
	always.Always = true
	connect := func(ctx context.Context) (invariant.Conn, func(), error) {
		c, err := pgx.Connect(ctx, url)
		if err != nil {
			return nil, nil, err
		}
		return c, func() { _ = c.Close(context.Background()) }, nil
	}

	// The early return of Test: nothing to drive and nothing to inspect.
	off := false
	o, runner := standInRun(t, false, "", &schema.Manifest{Name: "shop", UI: &schema.UI{Enabled: &off}, Invariants: []schema.Invariant{always}})
	o.connectInvariants = connect
	r, err := o.Test(t.Context(), TestOptions{RunnerPath: runner})
	require.NoError(t, err)
	require.True(t, r.Invariants[0].Held, "%+v", r.Invariants[0])
	require.False(t, r.AnyFailed())

	r, err = o.Test(t.Context(), TestOptions{Decisions: &DecisionPath{}, Before: o.AskBeforeWorkflows(t.Context())})
	require.NoError(t, err)
	require.True(t, r.Invariants[0].Held)
	require.Empty(t, r.Invariants[0].WatchError)

	// An inspection of the interface with no workflows never starts a watch.
	r = &TestReport{}
	o.askAfterWorkflows(t.Context(), r, nil)
	require.True(t, r.Invariants[0].Held)
	require.Empty(t, r.Notes)

	// And it still says no.
	chaosInvExec(t, url, "UPDATE accounts SET balance = -1 WHERE id = 7")
	r, err = o.Test(t.Context(), TestOptions{RunnerPath: runner})
	require.NoError(t, err)
	require.True(t, r.Invariants[0].Violated())
}

func TestFeatureWatchesOnlyItsExpectedWritesButEveryBadRow(t *testing.T) {
	o := chaosInvOrchestrator(t, []schema.Invariant{
		{Name: "profile-saved", SQL: "SELECT 1", MustHappen: true},
		{Name: "profiles-created", SQL: "SELECT 2", MustHappen: true},
		{Name: "unique-name", SQL: "SELECT 3"},
	})
	o.connectInvariants = func(context.Context) (invariant.Conn, func(), error) {
		return nil, nil, errors.New("database unavailable")
	}
	r := &TestReport{}
	o.askAfterWorkflows(t.Context(), r, o.watchInvariants(t.Context(), TestOptions{Only: []string{"profile-save"}, Feature: "profile"}))
	require.Len(t, r.MustHappen, 1)
	require.Equal(t, "profile-saved", r.MustHappen[0].Name)
	require.NotEmpty(t, r.MustHappen[0].Error)
	require.Len(t, r.Invariants, 1)
	require.Equal(t, "unique-name", r.Invariants[0].Name)
}
