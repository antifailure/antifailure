package env

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// codeTools are the four tools whose migrations are code, with the file that
// makes insights recognize each one.
var codeTools = []struct {
	tool insights.Tool
	name string
	tree fstest.MapFS
}{
	{insights.ToolRails, "Rails", fstest.MapFS{"db/migrate/1_a.rb": {Data: []byte("x")}}},
	{insights.ToolDjango, "Django", fstest.MapFS{"manage.py": {Data: []byte("import django")}}},
	{insights.ToolAlembic, "Alembic", fstest.MapFS{"alembic.ini": {Data: []byte("x")}}},
	{insights.ToolKnex, "Knex", fstest.MapFS{"knexfile.js": {Data: []byte("x")}}},
}

// The check itself, from its own entry point. A golden and a narrowing
// statement are given, so nothing else stops it before the question asked here.
func TestRollingCheck_IsBlockedWhenTheMigrationsCannotBeApplied(t *testing.T) {
	t.Parallel()
	for _, c := range codeTools {
		set := insights.Discover(c.tree)
		require.Equal(t, c.tool, set.Tool)
		got := (&Orchestrator{}).rollingCheck(context.Background(), nil, rollingInputs{
			Golden: "gv_1", Set: set,
			Statements: []insights.Statement{{SQL: "ALTER TABLE orders DROP COLUMN note"}},
		})
		require.Equal(t, insights.RollingBlocked, got.Verdict, c.name)
		require.Contains(t, got.Reason, "the new "+c.name+" migrations were not applied")
	}
}

// applyPending is the function that said "nothing is pending". It has to refuse
// on its own, before it opens a connection: the address here answers nobody.
func TestApplyPending_RefusesAnEmptyListFromAToolItCannotRead(t *testing.T) {
	t.Parallel()
	env := orderFixture(t, &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}})
	s, err := env.o.open(context.Background(), "test")
	require.NoError(t, err)
	t.Cleanup(s.close)
	env.o.opts.Manifest.Services[0].Migrate = "migrate"

	for _, c := range codeTools {
		err := env.o.applyPending(context.Background(), s, insights.Discover(c.tree),
			provider.Branch{EnvID: "e"}, secret.New("postgres://nobody@127.0.0.1:1/none"))
		require.ErrorContains(t, err, "the new "+c.name+" migrations were not applied")
	}
}

func TestDecideRolling_AToolNobodyCouldWatchIsBlockedAndNotOff(t *testing.T) {
	t.Parallel()
	d := decide(t, "risky", &insights.Rehearsal{Tool: insights.ToolDjango, Unseen: true})
	require.False(t, d.run)
	require.Equal(t, insights.RollingBlocked, d.verdict)
	require.Contains(t, d.reason, "the Django migrations ran on a copy")

	// The same tool with nothing to run is a normal pull request.
	d = decide(t, "risky", &insights.Rehearsal{Tool: insights.ToolDjango})
	require.Equal(t, insights.RollingOff, d.verdict)
}

// From the check to the first line a person reads. The same run is ready to
// merge when the check passed, so the missing answer is what changes it.
func TestRollingGap_KeepsTheReportFromSayingReadyToMerge(t *testing.T) {
	t.Parallel()
	comment := func(verdict insights.RollingVerdict) string {
		full := insights.Full{
			Rehearsal: &insights.Rehearsal{Tool: insights.ToolRails},
			Rolling:   &insights.Rolling{Verdict: verdict, Reason: notApplied(insights.MigrationSet{Tool: insights.ToolRails})},
		}
		if gap := rollingGap(full); gap != "" {
			full.Missing = append(full.Missing, gap)
		}
		findings, section := gate.MigrationFindings(full, report.Configure(nil))
		return report.Run{
			Findings: findings, Migration: section,
			Workflows: []report.Workflow{{Name: "buy", Verdict: report.VerdictPass}},
		}.Markdown()
	}
	require.Contains(t, comment(insights.RollingPass), "Ready to merge")
	blocked := comment(insights.RollingBlocked)
	require.NotContains(t, blocked, "Ready to merge")
	require.Contains(t, blocked, "the new Rails migrations were not applied")

	require.Empty(t, rollingGap(insights.Full{Rolling: &insights.Rolling{Verdict: insights.RollingBlocked}}),
		"no migration ran, and the report says so already")
	require.Empty(t, rollingGap(insights.Full{
		Rehearsal: &insights.Rehearsal{Failed: true},
		Rolling:   &insights.Rolling{Verdict: insights.RollingBlocked},
	}))
}
