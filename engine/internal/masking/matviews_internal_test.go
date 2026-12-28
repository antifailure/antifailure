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

// A function that catches the refusal of an empty view hides that it came too
// early, so the views that call one wait for the rest, in the order they had.
func TestCallersLast_AViewThatCallsAFunctionWaitsForTheRest(t *testing.T) {
	order := []matView{{name: "a_report", calls: true}, {name: "b_directory"}, {name: "c_report", calls: true}, {name: "d_list"}}
	require.Equal(t, []string{"b_directory", "d_list", "a_report", "c_report"}, viewNames(callersLast(order)))
}

// What a view reads counts for it, through ordinary views and stored ones, and two
// that read each other do not hang the walk.
func TestReaching_WhatAViewReadsCountsForIt(t *testing.T) {
	views := []matView{{oid: 2}, {oid: 3}, {oid: 4}, {oid: 6}}
	reads := map[int64][]int64{2: {5}, 3: {1}, 4: {2}, 5: {9}, 6: {7}, 7: {6}}
	require.Equal(t, map[int64]bool{2: true, 3: false, 4: true, 6: false}, reaching(views, reads, map[int64]bool{9: true}))
}

// What the catalog records is followed, and in a source a name counts where it is used.
func TestSpreadStatistics_FollowsNamesAndCalls(t *testing.T) {
	all := []definition{
		{kind: "function", oid: 1, name: "read_all", text: "SELECT * FROM pg_stats"},
		{kind: "function", oid: 2, name: "second", text: `SELECT * FROM public.Read_All()`},
		{kind: "function", oid: 3, name: "third", text: `SELECT * FROM "second" ()`},
		{kind: "function", oid: 4, name: "other", text: "SELECT read_all, my_second() -- read_all()"},
		{kind: "operator", oid: 9, name: "###", uses: []int64{3}},
		{kind: "function", oid: 5, name: "by_symbol", text: "SELECT 1 ### 2"},
		{kind: "cast", oid: 3, name: "mine", uses: []int64{2}},
		{kind: "function", oid: 6, name: "by_type", text: "SELECT 1::mine"},
		{kind: "view", oid: 3, name: "by_call", uses: []int64{9, 3}},
		{kind: "view", oid: 5, name: "over_it", over: []int64{4, 3}},
		{kind: "view", oid: 6, name: "same_oid", uses: []int64{4}, over: []int64{1, 2}},
		{kind: "view", oid: 7, name: "same_word", text: "SELECT 'read_all()', by_call FROM second"},
		{kind: "view", oid: 8, name: "given", text: "SELECT query_to_xml('SELECT * FROM read_all()', true, false, '')"},
		{kind: "function", oid: 10, name: "runs", text: "BEGIN EXECUTE q; END", attribute: true},
		{kind: "view", oid: 10, name: "of_runs", uses: []int64{10}},
		{kind: "function", oid: 11, name: "by_row", text: "SELECT c.runs FROM customers c"},
		{kind: "function", oid: 12, name: "by_view", text: "SELECT * FROM by_call"},
		{kind: "function", oid: 13, name: "column", text: "SELECT c.second FROM customers c"},
		{kind: "view", oid: 14, name: "takes_values", columns: values},
		{kind: "view", oid: 15, name: "takes_counts", text: "SELECT count(*) AS n, '.*' FROM pg_stats", columns: countsOnly},
		{kind: "view", oid: 16, name: "takes_rows", text: "SELECT s.*::text AS b FROM pg_stats s", columns: countsOnly},
	}
	spreadStatistics(all)
	got, why := map[string]string{}, map[string]string{}
	for i := range all {
		if all[i].reads != nil {
			got[all[i].name], why[all[i].name] = all[i].reads.name, all[i].why()
		}
	}
	require.Equal(t, map[string]string{"read_all": "read_all", "second": "read_all", "third": "read_all", "###": "read_all", "by_symbol": "read_all",
		"mine": "read_all", "by_type": "read_all", "by_call": "read_all", "over_it": "read_all", "given": "read_all", "runs": "runs", "of_runs": "runs",
		"by_row": "runs", "by_view": "read_all", "takes_values": "takes_values", "takes_rows": "takes_rows"}, got)
	require.Equal(t, "can call the function read_all, which reads the statistics of the planner", why["by_call"])
	require.Equal(t, "reads the statistics of the planner", why["takes_values"])
	require.Contains(t, why["of_runs"], "can call the function runs, which runs a query")
	require.Contains(t, why["runs"], "runs a query")
}

func TestWithoutComments_LeavesStringsAlone(t *testing.T) {
	for text, want := range map[string][2]string{
		"a -- b\nc":            {"a  \nc", "a  \nc"},
		"a /* b /* c */ d */e": {"a  e", "a  e"},
		"'--' b":               {"'--' b", "     b"},
		"'a''--' b":            {"'a''--' b", "        b"},
		`E'\'--' b`:            {`E'\'--' b`, "E       b"},
		`type'\' b`:            {`type'\' b`, "type    b"},
		`"--" b`:               {`"--" b`, `"--" b`},
		"$q$--$$'$q$ b":        {"$q$--$$'$q$ b", "            b"},
		"a$1$--b":              {"a$1$ ", "a$1$ "},
		"'open -- b":           {"'open  ", "'open  "},
	} {
		full, code := withoutComments(text)
		require.Equal(t, want, [2]string{full, code}, text)
	}
}

// A query that is written out is looked through. One that is not counts as reading
// anything.
func TestReadsItself_OnlyWhatIsWrittenOutIsKnown(t *testing.T) {
	for text, want := range map[string]bool{
		"SELECT table_to_xml('orders'::regclass, true, false, ''::text) AS table_to_xml FROM t": false,
		"SELECT query_to_xml('SELECT ''a, b'' FROM t'::text, true, false, '')":                  false,
		"SELECT ts_rewrite(q, 'a'::tsquery, x.b) FROM x":                                        false,
		"SELECT ts_rewrite(q, x.a, x.b) FROM x":                                                 false,
		"SELECT ts_rewrite(q, 'SELECT t, s FROM aliases'::text)":                                false,
		"SELECT * FROM ts_stat('SELECT v FROM docs')":                                           false,
		"SELECT my_table_to_xml(x), executed, ts_stats, 'query_to_xml(x)' FROM pg_stats_old":    false,
		"SELECT has_function_privilege('f()', 'EXECUTE') -- execute":                            false,
		"SELECT table_to_xml(c.oid::regclass, true, false, '') FROM pg_class c":                 true,
		"SELECT query_to_xml(('SELECT * FROM pg_'::text || 'x'::text), true, false, '')":        true,
		"SELECT QUERY_TO_XML /* it */ ('SELECT * FROM pg_' || 'x', true, false, '')":            true,
		"SELECT \"query_to_xml\"(given, true, false, '')":                                       true,
		"SELECT query_to_xml_and_xmlschema(given, true, false, '')":                             true,
		"SELECT query_to_xml('SELECT query_to_xml(given, true, false, '''')', true, false, '')": true,
		"SELECT query_to_xml('SELECT ''a'' FROM pg_stats', true, false, '')":                    true,
		"SELECT table_to_xml('pg_catalog.pg_stats'::regclass, true, false, '')":                 true,
		"SELECT ts_rewrite(q, given)":                                                           true,
		"SELECT schema_to_xml('public', true, false, '')":                                       true,
		"SELECT query_to_xml('SELECT 1', true, false, ''":                                       true,
		"SELECT ts_stat('SELECT v FROM docs'), query_to_xml(given, true, false, '') FROM t":     true,
	} {
		for _, kind := range []string{"view", "function"} {
			require.Equal(t, want, (&definition{kind: kind, text: text}).readsItself(), "%s: %s", kind, text)
		}
	}
	require.True(t, (&definition{kind: "function", text: "BEGIN RETURN QUERY Execute given; END"}).readsItself())
	require.False(t, (&definition{kind: "view", text: "SELECT jobs.execute FROM jobs"}).readsItself())
}
