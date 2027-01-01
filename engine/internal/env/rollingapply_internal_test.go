package env

import (
	"go/token"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// The order inside rollingCheck, read from the code: the release comes up, the
// new migrations run under it, and only then does anybody use it. The control
// never gets the new migrations, or the two runs would not differ in them.
func TestRollingWiring_TheNewMigrationsRunBetweenTheStartAndTheWorkflows(t *testing.T) {
	t.Parallel()
	_, files := parsePackage(t)
	one := func(in, name string) token.Pos {
		calls := callsIn(files, in, name, "")
		require.Len(t, calls, 1, "%s calls %s", in, name)
		return calls[0].Pos()
	}
	up, migrate, drive := one("rollingCheck", "bringUpPreviousRelease"), one("rollingCheck", "migrateUnder"), one("rollingCheck", "driveRelease")
	require.Less(t, up, migrate)
	require.Less(t, migrate, drive)
	one("rollingControl", "driveRelease")
	one("driveRelease", "driveRunner")
	require.Empty(t, callsIn(files, "rollingControl", "migrateUnder", ""))

	// Each copy gets the files that the rehearsal chose, which knows the base branch.
	for _, in := range []string{"rolling", "rollingCheck", "rollingControl"} {
		one(in, "Files")
		require.Empty(t, callsIn(files, in, "Locate", ""), in)
	}
}

// A database that does not show what the tool changed. Nobody can say that the
// change is harmless, so the previous release is asked.
func TestDecideRolling_AToolNobodyCouldWatchStillRunsTheCheck(t *testing.T) {
	t.Parallel()
	d := decide(t, "risky", &insights.Rehearsal{Tool: insights.ToolDjango, Unseen: true})
	require.True(t, d.run)
	require.Empty(t, d.statements)
	require.False(t, d.asksOnlyAboutNew(insights.RollingConfig{When: insights.RollingRisky}), "an empty list does not say that the previous release has them all")

	// The same tool with nothing to run is a normal pull request.
	d = decide(t, "risky", &insights.Rehearsal{Tool: insights.ToolDjango})
	require.Equal(t, insights.RollingOff, d.verdict)
}

// From the check to the first line a person reads. The same run is ready to
// merge when the check passed, so the missing answer is what changes it.
func TestRollingBlocked_KeepsTheReportFromSayingReadyToMerge(t *testing.T) {
	t.Parallel()
	comment := func(verdict insights.RollingVerdict) string {
		full := insights.Full{
			Rehearsal: &insights.Rehearsal{Tool: insights.ToolRails},
			Rolling:   &insights.Rolling{Verdict: verdict, Reason: notApplied(insights.MigrationSet{Tool: insights.ToolRails})},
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
	require.Contains(t, blocked, "he new Rails migrations were not applied")

	require.Equal(t, 1, strings.Count(blocked, "Nobody could check whether the previous release"), "said once")
}

// The first page is often a redirect. One inside the app is followed, and one to
// a sign in service somewhere else is not.
func TestWarm_FollowsARedirectOnlyInsideTheRelease(t *testing.T) {
	t.Parallel()
	var inside, outside atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { outside.Add(1) }))
	t.Cleanup(other.Close)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, "/orders", http.StatusFound)
		case "/orders":
			inside.Add(1)
			http.Redirect(w, r, other.URL, http.StatusFound)
		}
	}))
	t.Cleanup(app.Close)
	require.True(t, warm(t.Context(), &stagedRelease{url: app.URL, workflows: []workflowDoc{{Name: "a"}, {Name: "b", StartPath: "/"}}}))
	require.EqualValues(t, warmRequests, inside.Load())
	require.Zero(t, outside.Load())
}

// The same host and port under another scheme is another place.
func TestWarm_DoesNotFollowARedirectToAnotherScheme(t *testing.T) {
	t.Parallel()
	var dialled atomic.Int32
	var app *httptest.Server
	app = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://"+app.Listener.Addr().String()+"/", http.StatusFound)
	}))
	app.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			dialled.Add(1)
		}
	}
	app.Start()
	t.Cleanup(app.Close)
	warm(t.Context(), &stagedRelease{url: app.URL, workflows: []workflowDoc{{Name: "a"}}})
	require.EqualValues(t, 1, dialled.Load(), "a second connection is the attempt to speak TLS")
}

// A journal that lost a file gives no applier, so the check is blocked and the
// report says why.
func TestApplierFor_ADrizzleSetThatCannotBeTrustedIsNotRehearsed(t *testing.T) {
	t.Parallel()
	set := insights.MigrationSet{Tool: insights.ToolDrizzle, Reason: "the journal names 0001_a"}
	applier, why, err := (&Orchestrator{}).applierFor(t.Context(), nil, set, provider.Branch{})
	require.NoError(t, err)
	require.Nil(t, applier)
	require.Equal(t, "the migrations were not rehearsed: the journal names 0001_a", why)
}

func TestWarm_SaysWhenNoStartPageOpened(t *testing.T) {
	t.Parallel()
	status := http.StatusInternalServerError
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	up := &stagedRelease{url: app.URL, workflows: []workflowDoc{{Name: "a"}}}
	require.False(t, warm(t.Context(), up), "a server error is not an open page")
	status = http.StatusUnauthorized
	require.True(t, warm(t.Context(), up), "the release answered")
	app.Close()
	require.False(t, warm(t.Context(), up), "nobody answers")
	require.Equal(t, []string{"a", "c"}, notMeasured("a", "", "c"))
}
