package masking_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// requireScratchPostgres skips a test that needs a database when none was
// named. openLiveDatabase would otherwise fall back to starting Docker, which
// this suite must not do on a machine that has none.
func requireScratchPostgres(t *testing.T) {
	t.Helper()
	if os.Getenv("AF_MASKING_TEST_PG") == "" {
		t.Skip("skipped: AF_MASKING_TEST_PG is not set, and these tests need a scratch Postgres")
	}
}

// TestDecideRule_PlannerRoundTripHasNoProblemsAfterDecisions writes the file
// af mask init drafts, answers the two columns the plan refuses with
// DecideRule, and reloads the file the way the engine does. The plan must then
// have nothing to refuse.
func TestDecideRule_PlannerRoundTripHasNoProblemsAfterDecisions(t *testing.T) {
	requireScratchPostgres(t)
	conn, done := openLiveDatabase(t, setupFixtureDDL)
	defer done()
	seedFixture(t, conn)
	draft := draftFixture(t, conn)

	columns := 0
	for _, tb := range draft.tables {
		columns += len(tb.Columns)
	}
	path := filepath.Join(t.TempDir(), "masking.yaml")
	body := masking.RulesFile(draft.rules, "the setup fixture", len(draft.tables), columns)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	for _, d := range []masking.Rule{
		{Table: "public.maker_accounts", Column: "id", Transform: masking.PreserveTransform,
			Why: "A provider and a short id, kept as the account name."},
		{Table: "public.mcp_oauth_codes", Column: "hash", Transform: masking.PreserveTransform,
			Why: "The key the token table refers to, which must not change."},
	} {
		_, err := masking.DecideRule(path, d)
		require.NoError(t, err)
	}

	loaded := readRules(t, path)
	rs, err := masking.NewRuleSet(loaded)
	require.NoError(t, err)
	after := rs.Probing(masking.NewPostgresProber(conn)).Assign(draft.tables)
	require.Empty(t, masking.Problems(after), "the decisions answer every refusal")
}

// TestAutomatic_FixtureColumnsAreChosenByThePlanner checks that the planner's
// own choices on the fixture are the seven columns the draft writes without a
// rule, and that the two columns the planner refuses are not among them.
func TestAutomatic_FixtureColumnsAreChosenByThePlanner(t *testing.T) {
	requireScratchPostgres(t)
	conn, done := openLiveDatabase(t, setupFixtureDDL)
	defer done()
	seedFixture(t, conn)
	draft := draftFixture(t, conn)

	chosen := map[string]string{}
	for _, a := range masking.Automatic(draft.assignments) {
		chosen[a.Table.String()+"."+a.Column.Name] = a.Transform
	}

	require.Equal(t, "uuid_remap", chosen["public.posts.lease_token"])
	require.Equal(t, "uuid_remap", chosen["public.ai_conversations.run_token"])
	// The CHECK-driven columns are chosen by the probe, which picks the winner
	// from sampled rows. On this fixture that pick has come out as free_text
	// about one run in five, so the test asserts that each is a planner choice
	// with a transform the probe proved, and not which transform. Pinning the
	// matches: name here would be a flaky test, not a check of the planner.
	for _, c := range []string{
		"public.brands.accent",
		"public.posts.slot_key",
		"public.analytics_events.name",
		"public.analytics_recording_chunks.path",
		"public.spend_snapshots.source",
	} {
		require.Contains(t, chosen, c)
		require.NotEqual(t, masking.PreserveTransform, chosen[c], c)
		require.NotEqual(t, "nullify", chosen[c], c)
	}
	require.Len(t, chosen, 7, "the fixture has exactly seven planner choices: %v", chosen)
	require.NotContains(t, chosen, "public.maker_accounts.id")
	require.NotContains(t, chosen, "public.mcp_oauth_codes.hash")
}
