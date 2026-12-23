package masking

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func viewNames(views []matView) []string {
	out := make([]string, len(views))
	for i, v := range views {
		out[i] = v.name
	}
	return out
}

// A view built on another is refreshed after it, whichever sorts first by name,
// and whether it reads the other directly or through an ordinary view.
func TestRefreshOrder_AViewIsRefreshedAfterTheViewsItReads(t *testing.T) {
	const (
		customers = 1 // a table
		directory = 2 // reads customers
		lookup    = 3 // an ordinary view over directory
		aSummary  = 4 // reads lookup, and sorts before directory
	)
	views := []matView{
		{oid: aSummary, schema: "public", name: "a_summary", populated: true},
		{oid: directory, schema: "public", name: "directory", populated: true},
	}
	reads := map[int64][]int64{
		directory: {customers},
		lookup:    {directory},
		aSummary:  {lookup},
	}
	require.Equal(t, []string{"directory", "a_summary"}, viewNames(refreshOrder(views, reads)))
}

// A view that was never populated holds no rows, so it is not refreshed, which
// would populate it. The views built beside it still are.
func TestRefreshOrder_AViewThatWasNeverPopulatedIsLeftAlone(t *testing.T) {
	views := []matView{
		{oid: 2, schema: "public", name: "empty_one", populated: false},
		{oid: 3, schema: "public", name: "full_one", populated: true},
	}
	require.Equal(t, []string{"full_one"}, viewNames(refreshOrder(views, map[int64][]int64{2: {1}, 3: {1}})))
}

// Two views redefined to read each other are a schema Postgres accepts. The
// walk has to end on it, and still name each view once.
func TestRefreshOrder_ViewsThatReadEachOtherDoNotHangTheWalk(t *testing.T) {
	views := []matView{
		{oid: 2, schema: "public", name: "left", populated: true},
		{oid: 3, schema: "public", name: "right", populated: true},
	}
	got := viewNames(refreshOrder(views, map[int64][]int64{2: {3}, 3: {2}}))
	require.ElementsMatch(t, []string{"left", "right"}, got)
}

// What a function reads is not in the catalog, so a view that calls one may
// have been refreshed too early. It and what is built on it go again.
func TestUnsureOf_AViewThatCallsAFunctionAndWhatIsBuiltOnIt(t *testing.T) {
	order := []matView{
		{oid: 2, name: "a_report", populated: true, calls: true},
		{oid: 3, name: "b_directory", populated: true},
		{oid: 4, name: "c_on_report", populated: true},
	}
	reads := map[int64][]int64{3: {1}, 4: {2}}
	require.Equal(t, []string{"a_report", "c_on_report"}, viewNames(unsureOf(order, reads)))
	require.Empty(t, unsureOf(order[:1], reads), "one view has none to be too early for")
	order[0].calls = false
	require.Empty(t, unsureOf(order, reads), "a schema without functions pays for one refresh of each")
}
