package uiinspect_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// thrown is an error on a page. same is what the runner says of it, and empty when it
// could not tell which error it is. before is what the target branch answered.
func thrown(page, same string, before uiinspect.Before) uiinspect.Finding {
	f := finding("uncaught_error", "defect", page)
	f.Same, f.Control, f.Detail = same, "Failed to load", "The page threw an error on "+page+"."
	if before != "" {
		f.Before = &uiinspect.Answer{Before: before, Why: "the reason"}
	}
	return f
}

func said(t *testing.T, findings ...uiinspect.Finding) []report.Finding {
	t.Helper()
	return uiinspect.Findings(&uiinspect.Report{Verdict: "fail", Findings: findings}, nil, report.Configure(nil))
}

const (
	isNew = uiinspect.BeforeNotSeen
	older = uiinspect.BeforeSeen
	open  = uiinspect.BeforeUnknown
)

func TestOneErrorOnSeveralPagesIsSaidOnceAndNamesEveryPage(t *testing.T) {
	var many []uiinspect.Finding
	for i := range 12 {
		many = append(many, thrown(fmt.Sprintf("/page-%c", 'a'+i), "x", isNew))
	}
	got := said(t, many...)
	require.Len(t, got, 1)
	require.Equal(t, "/page-a", got[0].Where)
	require.Equal(t, report.LevelFail, got[0].Level)
	require.Equal(t, "Uncaught error on /page-a and 11 other pages", got[0].Title)
	for _, f := range many {
		require.Contains(t, got[0].Detail, f.URL+"", "no page is left out")
	}
	require.True(t, strings.HasPrefix(got[0].Detail, "The same error is on /page-a, /page-b, "), "a comment leaves out the end: %s", got[0].Detail)
	require.Contains(t, got[0].Detail, "It is new: the reason.")

	two := said(t, thrown("/a", "x", isNew), thrown("/b", "x", isNew))
	require.Equal(t, "Uncaught error on /a and 1 other page", two[0].Title)

	// Seen twice on one page, it is on one page.
	twice := said(t, thrown("/a", "x", isNew), thrown("/a", "x", isNew))
	require.Len(t, twice, 1)
	require.Equal(t, "Uncaught error on /a", twice[0].Title)
	require.NotContains(t, twice[0].Detail, "The same error")
}

func TestSharedErrorCommentKeepsLongPageListsAndTheError(t *testing.T) {
	var many []uiinspect.Finding
	for i := range 20 {
		many = append(many, thrown(fmt.Sprintf("/orders/awaiting-confirmation/%d", i), "x", isNew))
	}
	run := report.Run{InterfaceInspected: true, Findings: said(t, many...)}
	comment := run.Comment()
	for _, f := range many {
		require.Contains(t, comment, f.URL)
	}
	require.Contains(t, comment, "The page threw an error")
}

func TestTwoErrorsAreNeverOne(t *testing.T) {
	require.Len(t, said(t, thrown("/a", "x", isNew), thrown("/b", "y", isNew)), 2)
	require.Len(t, said(t, thrown("/a", "", isNew), thrown("/b", "", isNew)), 2, "the same words alone are not the same error")

	// One page did not get what it asked for, so there the application may be right.
	held := thrown("/b", "x", "")
	held.Measured = map[string]any{"without": "cdn.example.test"}
	r := &uiinspect.Report{Verdict: "fail", Findings: []uiinspect.Finding{thrown("/a", "x", isNew), held}, Unruled: []string{"cdn.example.test"}}
	got := uiinspect.Findings(r, nil, report.Configure(nil))
	require.Len(t, got, 2)
	require.Contains(t, got[1].Detail, "Add a rule with mode allow")
	require.True(t, got[1].NotChecked)
}

// The page where it is new stops the change in every order, and the others keep their answer.
func TestAnErrorThatIsNewOnOnePageStaysNew(t *testing.T) {
	a, b, c := thrown("/a", "x", older), thrown("/b", "x", isNew), thrown("/c", "x", open)
	for _, order := range [][]uiinspect.Finding{{a, b, c}, {b, a, c}, {c, a, b}, {a, c, b}} {
		got := said(t, order...)
		require.Len(t, got, 1)
		require.Equal(t, report.LevelFail, got[0].Level)
		require.Equal(t, "/b", got[0].Where)
		require.False(t, got[0].Older)
		require.False(t, got[0].NotChecked)
		require.Contains(t, got[0].Detail, "It is new on /b. Nobody could tell whether it is new on /c. It was there before this change on /a.\n")
		run := report.Run{InterfaceInspected: true, Findings: got}
		require.Equal(t, report.MayMergeNo, run.Answer().MayMerge)
	}

	// Nobody could tell about one page. The older ones do not answer for it.
	got := said(t, a, c)
	require.Len(t, got, 1)
	require.Equal(t, "/c", got[0].Where)
	require.True(t, got[0].NotChecked)
	require.False(t, got[0].Older)

	// Older everywhere is older.
	got = said(t, a, thrown("/d", "x", older))
	require.Len(t, got, 1)
	require.True(t, got[0].Older)
	require.Equal(t, report.LevelWarn, got[0].Level)

	// The same page shows it as new once. That is what is said of the page.
	got = said(t, a, thrown("/a", "x", isNew), thrown("/d", "x", older))
	require.Contains(t, got[0].Detail, "It is new on /a. It was there before this change on /d.\n")
}

// A page the project accepts is not named, and does not take the others along.
func TestAnAcceptedPageLeavesTheErrorOnTheOthers(t *testing.T) {
	r := &uiinspect.Report{Verdict: "fail", Findings: []uiinspect.Finding{thrown("/a", "x", isNew), thrown("/b", "x", isNew), thrown("/c", "x", isNew)}}
	got := uiinspect.Findings(r, &schema.UI{Ignore: []schema.UIIgnore{{Kind: "uncaught_error", Path: "/a", Reason: "known"}}}, report.Configure(nil))
	require.Len(t, got, 1)
	require.Equal(t, "/b", got[0].Where)
	require.NotContains(t, got[0].Detail, "/a")
	require.Empty(t, uiinspect.Findings(r, nil, report.Configure(&schema.Policy{UI: schema.PolicyIgnore})))
}

// The history knows each page by itself, and finds what the report says of it.
func TestTheHistoryOfOneErrorIsKeptForEachPage(t *testing.T) {
	r := &uiinspect.Report{Verdict: "fail", Service: "shop", Inspected: []string{"/a", "/b"},
		Findings: []uiinspect.Finding{thrown("/a", "x", older), thrown("/b", "x", isNew), thrown("/c", "y", isNew)}}
	found := uiinspect.Findings(r, nil, report.Configure(nil))
	require.Len(t, found, 2)
	checks, _ := uiinspect.History(r, nil, report.Configure(nil))
	require.Len(t, checks, 3)
	require.NotEqual(t, checks[0].Key, checks[1].Key)
	require.Equal(t, []string{"warn", "fail", "fail"}, []string{checks[0].Result, checks[1].Result, checks[2].Result})
	for i, want := range []int{0, 0, 1} {
		require.Equal(t, found[want].Detail, checks[i].Of.Detail)
		require.Equal(t, uiinspect.TitleIn("shop", found[want].Title), checks[i].Of.Title)
	}
}

// What tells two errors apart is for the engine, and is written nowhere.
func TestTheRunnerSaysWhichErrorItIs(t *testing.T) {
	r, err := uiinspect.Decode([]byte(`{"verdict":"fail","findings":[
		{"kind":"uncaught_error","severity":"defect","url":"/a","detail":"d","same":"abc"},{"kind":"uncaught_error","severity":"defect","url":"/b","detail":"d","same":"abc"}]}`))
	require.NoError(t, err)
	require.Len(t, uiinspect.Findings(r, nil, report.Configure(nil)), 1)
	raw, err := json.Marshal(r)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "abc")
}
