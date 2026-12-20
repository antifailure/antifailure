package insights_test

// What a baseline remembers under its cut.
//
// A report shows the twenty costliest statements. A baseline saved exactly
// that list, and the comparison called anything in this run's twenty that was
// not in the baseline's twenty a new statement. Which statement is twentieth
// moves between two runs of the same code, so a statement that had been twenty
// first was reported as one the change introduced. These hold the comparison
// to what the baseline can actually know.

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

// costly is the baseline's shown list: three statements, the cheapest at 4ms.
func costly() []insights.Query {
	return []insights.Query{
		{ID: 1, Text: "SELECT * FROM runs WHERE org_id = $1", Calls: 40, TotalMs: 160, MeanMs: 4},
		{ID: 2, Text: "SELECT * FROM users WHERE id = $1", Calls: 100, TotalMs: 30, MeanMs: 0.3},
		{ID: 3, Text: "UPDATE environments SET seen_at = $1", Calls: 8, TotalMs: 4.0, MeanMs: 0.5},
	}
}

// signIn is the statement that sat just under the cut.
func signIn(calls int64, totalMs float64) insights.Query {
	return insights.Query{
		ID: 9, Text: "INSERT INTO sessions (id, user_id) VALUES ($1, $2)",
		Calls: calls, TotalMs: totalMs, MeanMs: totalMs / float64(calls),
	}
}

func TestCompareTo_AStatementTheBaselineKeptUnderItsCutIsNotNew(t *testing.T) {
	t.Parallel()
	baseline := insights.Report{
		Queries: costly(), Below: []insights.Query{signIn(21, 3.9)}, Reach: insights.ReachAll,
	}
	// The same statement, the same calls, a little slower this time, and now
	// it is in the list a person reads.
	now := insights.Report{Queries: append(costly()[:2:2], signIn(21, 4.1))}

	diff := now.CompareTo(baseline, insights.Thresholds{})
	require.Empty(t, diff.NewQueries,
		"the baseline ran this statement; it was only under the cut of what the baseline showed")
	require.True(t, diff.Empty(), "and nothing about it got worse by any threshold")
}

func TestCompareTo_AStatementTheWholeBaselineNeverRanIsStillNew(t *testing.T) {
	t.Parallel()
	baseline := insights.Report{
		Queries: costly(), Below: []insights.Query{signIn(21, 3.9)}, Reach: insights.ReachAll,
	}
	added := insights.Query{ID: 77, Text: "SELECT * FROM audit_log", Calls: 1, TotalMs: 0.2, MeanMs: 0.2}
	now := insights.Report{Queries: append(costly(), added)}

	diff := now.CompareTo(baseline, insights.Thresholds{})
	require.Len(t, diff.NewQueries, 1,
		"a baseline that holds everything it recorded can say a statement is new however cheap it is")
	require.Contains(t, diff.NewQueries[0].Text, "audit_log")
}

// A statement that climbed into the shown list because it runs far more often
// was reported as new, which named the wrong problem. It is the N+1.
func TestCompareTo_AStatementThatClimbedBecauseItGotBusierIsBusierAndNotNew(t *testing.T) {
	t.Parallel()
	baseline := insights.Report{
		Queries: costly(), Below: []insights.Query{signIn(21, 3.9)}, Reach: insights.ReachAll,
	}
	now := insights.Report{Queries: append(costly(), signIn(2100, 390))}

	diff := now.CompareTo(baseline, insights.Thresholds{})
	require.Empty(t, diff.NewQueries)
	require.Len(t, diff.Busier, 1)
	require.Equal(t, 21.0, diff.Busier[0].Before)
	require.Equal(t, 2100.0, diff.Busier[0].After)
}

// A baseline file saved before the reach was written down kept only what it
// showed. It cannot say whether a statement cheaper than everything it kept
// was absent or merely cut, so the comparison does not say either.
func TestCompareTo_ABaselineFromBeforeTheReachDoesNotCallACheaperStatementNew(t *testing.T) {
	t.Parallel()
	old := insights.Report{Queries: costly()}

	under := insights.Report{Queries: append(costly()[:2:2], signIn(21, 3.9))}
	require.Empty(t, under.CompareTo(old, insights.Thresholds{}).NewQueries,
		"3.9ms against a baseline whose cheapest kept statement cost 4.0ms could have been under its cut")

	skipped := under.CompareTo(old, insights.Thresholds{})
	require.Equal(t, 1, skipped.Unjudged, "and it is counted, so the run can say it left one out")

	over := insights.Report{Queries: append(costly(), signIn(21, 9))}
	diff := over.CompareTo(old, insights.Thresholds{})
	require.Len(t, diff.NewQueries, 1,
		"9ms is more than the baseline's cheapest kept statement cost, so it is new or it costs more than it did, and either is worth a line")
	require.Zero(t, diff.Unjudged)
}

// A baseline that read no statistics at all, from a database that recorded
// nothing or a run that could not see the view, knows nothing about any
// statement. Every statement of this run used to be new against it.
func TestCompareTo_ABaselineThatReadNothingCallsNothingNew(t *testing.T) {
	t.Parallel()
	blind := insights.Report{Missing: []string{"statement timing unavailable"}}
	now := insights.Report{Queries: costly()}

	diff := now.CompareTo(blind, insights.Thresholds{})
	require.Empty(t, diff.NewQueries)
	require.Equal(t, 3, diff.Unjudged)

	// A baseline that says it holds everything and holds nothing is a
	// different thing: its database ran no statement, so every one is new.
	empty := insights.Report{Reach: insights.ReachAll}
	require.Len(t, now.CompareTo(empty, insights.Thresholds{}).NewQueries, 3)
}

// The database can hold one statement twice, once for each role or database
// that ran it. The costlier entry is the one a report shows, and it is the
// one this run's entry is compared with.
func TestCompareTo_AStatementInBothListsIsComparedWithTheOneThatWasShown(t *testing.T) {
	t.Parallel()
	shown := insights.Query{ID: 9, Text: "INSERT INTO sessions (id, user_id) VALUES ($1, $2)", Calls: 100, TotalMs: 40, MeanMs: 0.4}
	again := insights.Query{ID: 9, Text: "INSERT INTO sessions (id, user_id) VALUES ($1, $2)", Calls: 1, TotalMs: 0.4, MeanMs: 0.4}
	baseline := insights.Report{
		Queries: append(costly(), shown), Below: []insights.Query{again}, Reach: insights.ReachAll,
	}
	now := insights.Report{Queries: append(costly(), insights.Query{
		ID: 9, Text: shown.Text, Calls: 150, TotalMs: 60, MeanMs: 0.4,
	})}

	diff := now.CompareTo(baseline, insights.Thresholds{})
	require.Empty(t, diff.Busier,
		"150 calls against the 100 the baseline showed is not a doubling; against the stray single call it would be")
}

// The rare application that records more statements than a report keeps. The
// baseline says it was cut, and below its floor the comparison cannot know.
func TestCompareTo_ABaselineThatWasItselfCutIsReadTheSameWay(t *testing.T) {
	t.Parallel()
	baseline := insights.Report{
		Queries: costly(),
		Below:   []insights.Query{{ID: 5, Text: "SELECT 1", Calls: 3, TotalMs: 0.5, MeanMs: 0.17}},
		Reach:   insights.ReachCut,
	}
	cheaper := insights.Query{ID: 80, Text: "SELECT now()", Calls: 1, TotalMs: 0.1, MeanMs: 0.1}
	dearer := insights.Query{ID: 81, Text: "SELECT * FROM goldens", Calls: 1, TotalMs: 2, MeanMs: 2}
	now := insights.Report{Queries: append(costly(), dearer, cheaper)}

	diff := now.CompareTo(baseline, insights.Thresholds{})
	require.Len(t, diff.NewQueries, 1)
	require.Contains(t, diff.NewQueries[0].Text, "goldens",
		"2ms is above the 0.5ms floor, where the baseline kept everything it saw; 0.1ms is below and unknowable")
	require.Equal(t, 1, diff.Unjudged)
}

// What the comparison could not settle is said where the finding is read. A
// baseline that holds everything has nothing to add.
func TestBaselineCaveats_SayWhatCouldNotBeSettledAndWhy(t *testing.T) {
	t.Parallel()
	whole := insights.Baseline{Reach: insights.ReachAll}
	require.Empty(t, whole.Caveats(insights.Diff{Unjudged: 2, NewQueries: costly()}),
		"a baseline that kept everything leaves no doubt to report")

	old := insights.Baseline{}
	require.Empty(t, old.Caveats(insights.Diff{}), "nothing left out and nothing called new is nothing to say")

	notes := old.Caveats(insights.Diff{Unjudged: 1})
	require.Len(t, notes, 1)
	require.Contains(t, notes[0], "1 statement this run shows could not be compared")
	require.Contains(t, notes[0], "older af")
	require.Contains(t, notes[0], "it costs less")
	require.Contains(t, notes[0], "Save a new baseline")

	notes = old.Caveats(insights.Diff{Unjudged: 3, NewQueries: costly()[:1]})
	require.Len(t, notes, 2)
	require.Contains(t, notes[0], "3 statements this run shows could not be compared")
	require.Contains(t, notes[0], "they cost less")
	require.Contains(t, notes[1], "1 statement reported as new may have run before and cost more now")

	cut := insights.Baseline{Reach: insights.ReachCut}
	notes = cut.Caveats(insights.Diff{Unjudged: 1})
	require.Len(t, notes, 1)
	require.Contains(t, notes[0], "more than 1000 statements")
	for _, note := range append(notes, old.Caveats(insights.Diff{Unjudged: 3, NewQueries: costly()})...) {
		require.NotContains(t, note, "—")
		require.NotContains(t, note, " -- ")
	}
}

// The file is the transport between the base run and the pull request's, so
// what the comparison needs has to survive being written and read back, and a
// published report must not grow by a thousand statements nobody asked for.
func TestBaselineOf_KeepsWhatAReportDoesNotPublish(t *testing.T) {
	t.Parallel()
	stats := insights.Report{
		Queries: costly(), Below: []insights.Query{signIn(21, 3.9)}, Reach: insights.ReachAll,
	}

	published, err := json.Marshal(stats)
	require.NoError(t, err)
	require.NotContains(t, string(published), "sessions",
		"the statements under the cut are not part of the report a run publishes")

	body, err := json.Marshal(insights.BaselineOf(insights.Full{Stats: stats}))
	require.NoError(t, err)
	var read insights.Baseline
	require.NoError(t, json.Unmarshal(body, &read))

	whole := read.Whole()
	require.Equal(t, insights.ReachAll, whole.Reach)
	require.Len(t, whole.Below, 1)
	now := insights.Report{Queries: append(costly()[:2:2], signIn(21, 4.1))}
	require.True(t, now.CompareTo(whole, insights.Thresholds{}).Empty(),
		"read back from the file, the baseline still knows the statement it kept under its cut")
}

// The statements under the cut are the long tail, and the long tail is where
// the database keeps a CREATE ROLE with its password as it was typed. The
// comparison reads their ids and numbers, so the file does not carry their
// text. A statement the database gave no id is matched by its text, and
// keeps it.
func TestBaselineOf_LeavesOutTheTextOfWhatNobodyIsShown(t *testing.T) {
	t.Parallel()
	const secret = "CREATE ROLE reporting LOGIN PASSWORD 'hunter2-not-for-files'"
	stats := insights.Report{
		Queries: costly(),
		Below: []insights.Query{
			{ID: 41, Text: secret, Calls: 1, TotalMs: 0.3, MeanMs: 0.3},
			{ID: 0, Text: "<insufficient privilege>", Calls: 4, TotalMs: 0.2, MeanMs: 0.05},
		},
		Reach: insights.ReachAll,
	}
	saved := insights.BaselineOf(insights.Full{Stats: stats})
	body, err := json.Marshal(saved)
	require.NoError(t, err)
	require.NotContains(t, string(body), "hunter2")
	require.Contains(t, string(body), "insufficient privilege",
		"with no id the text is the only thing two runs can match on")
	require.Equal(t, secret, stats.Below[0].Text, "the run's own report is not altered by being saved")

	// And the comparison still knows the statement by its id.
	var read insights.Baseline
	require.NoError(t, json.Unmarshal(body, &read))
	now := insights.Report{Queries: append(costly(), insights.Query{ID: 41, Text: secret, Calls: 1, TotalMs: 0.4, MeanMs: 0.4})}
	require.Empty(t, now.CompareTo(read.Whole(), insights.Thresholds{}).NewQueries)
}

// A baseline written by an older build has no below and no reach, and has to
// keep loading.
func TestBaseline_AFileFromAnOlderBuildStillReads(t *testing.T) {
	t.Parallel()
	const old = `{"report":{"queries":[{"id":3,"text":"UPDATE environments SET seen_at = $1","calls":8,"total_ms":4,"mean_ms":0.5,"rows":8}],"unused_indexes":null,"sequential_scans":null}}`
	var read insights.Baseline
	require.NoError(t, json.Unmarshal([]byte(old), &read))
	whole := read.Whole()
	require.Empty(t, whole.Reach)
	require.Empty(t, whole.Below)
	require.Len(t, whole.Queries, 1)
}
