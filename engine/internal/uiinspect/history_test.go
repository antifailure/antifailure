package uiinspect_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func inspected(findings ...uiinspect.Finding) *uiinspect.Report {
	return &uiinspect.Report{Verdict: "fail", Pages: []string{"/orders", "/busy"}, Inspected: []string{"/orders"}, Findings: findings}
}

func broken(control string) uiinspect.Finding {
	return uiinspect.Finding{Kind: "dead_control", Severity: "defect", URL: "/orders", Control: control}
}

func TestHistory_TwoButtonsOnOnePageAreTwoProblems(t *testing.T) {
	policy := report.Configure(nil)
	checks, looked := uiinspect.History(inspected(broken("Pay"), broken("Cancel")), nil, policy)
	require.Len(t, checks, 2)
	require.NotEqual(t, checks[0].Key, checks[1].Key)
	require.Equal(t, `/orders "Pay"`, checks[0].Place)
	require.Equal(t, "fail", checks[0].Result)
	require.Equal(t, "ui:/orders", checks[0].GoneScope)
	require.Equal(t, []string{"ui:/orders"}, looked, "a page that was only opened was not looked at")
	require.Equal(t, uiinspect.Findings(inspected(broken("Pay")), nil, policy)[0], *checks[0].Of,
		"the answer has to find its way back to the finding in the report")
}

func TestHistory_AnOlderProblemKeepsItsKey(t *testing.T) {
	r := inspected(broken("Pay"))
	policy := report.Configure(nil)
	before, _ := uiinspect.History(r, nil, policy)
	require.Len(t, before, 1)
	r.Findings[0].Before = &uiinspect.Answer{Before: uiinspect.BeforeSeen}
	checks, looked := uiinspect.History(r, nil, policy)
	run := report.Run{InterfaceInspected: true, Findings: uiinspect.Findings(r, nil, policy)}
	h := run.History(report.HistoryOptions{Interface: checks, InterfaceLooked: looked, Policy: policy})
	require.Len(t, h.Checks, 1)
	c := h.Checks[0]
	require.Equal(t, before[0].Key, c.Key)
	require.Equal(t, "warn", c.Result)
	require.Equal(t, "Older problem. Dead control on /orders", c.Title)
	require.Equal(t, &run.Findings[0], c.Of)
	run.Compare(h, &report.Comparison{Base: &report.ComparisonBase{Branch: "main"}, Relations: map[string]string{c.Key: "new"}})
	require.NotContains(t, run.Comment(), "New:")
	require.Contains(t, run.Comment(), "Dead control on /orders")
}

func TestHistory_ANumberInAButtonDoesNotMakeItAnotherButton(t *testing.T) {
	one, _ := uiinspect.History(inspected(broken("Cart (3)")), nil, report.Configure(nil))
	two, _ := uiinspect.History(inspected(broken("Cart (12)")), nil, report.Configure(nil))
	require.Equal(t, one[0].Key, two[0].Key)
}

func TestHistory_WhatAFinishedInspectionCanMissIsNeverShownGone(t *testing.T) {
	change := func(f func(*uiinspect.Finding)) uiinspect.Finding {
		x := broken("Pay")
		f(&x)
		return x
	}
	for name, f := range map[string]uiinspect.Finding{
		"a longer walk":          change(func(f *uiinspect.Finding) { f.Measured = map[string]any{"walk": "a then b"} }),
		"said once for several":  change(func(f *uiinspect.Finding) { f.Measured = map[string]any{"pages": 4.0} }),
		"only a simulated user":  change(func(f *uiinspect.Finding) { f.Users = &uiinspect.UserRate{Affected: 1, Exposed: 9} }),
		"while something failed": change(func(f *uiinspect.Finding) { f.Condition = "offline" }),
		"after a press":          change(func(f *uiinspect.Finding) { f.Reproduction = []string{"Open /orders", `Press "Edit"`} }),
		"at the end of a visit":  change(func(f *uiinspect.Finding) { f.Kind = "still_signed_in" }),
	} {
		checks, _ := uiinspect.History(inspected(f), nil, report.Configure(nil))
		require.Len(t, checks, 1, name)
		require.Empty(t, checks[0].GoneScope, name)
		require.Empty(t, checks[0].NewScope, name)
	}
	followed, _ := uiinspect.History(inspected(change(func(f *uiinspect.Finding) {
		f.Reproduction = []string{"Open /", `Follow "Orders"`}
	})), nil, report.Configure(nil))
	require.NotEmpty(t, followed[0].GoneScope, "following a link leads to the page itself")
}

// The page was read and the finding is still on it. Left out, it would read as
// repaired by the line that silenced it.
func TestHistory_ASilencedFindingHasNoAnswerAndIsNotGone(t *testing.T) {
	loud, _ := uiinspect.History(inspected(broken("Pay")), nil, report.Configure(nil))
	accepted := &schema.UI{Ignore: []schema.UIIgnore{{Kind: "dead_control"}}}
	off := report.Configure(nil)
	off.UI = report.LevelIgnore
	for name, get := range map[string]func() ([]report.HistoryCheck, []string){
		"accepted under ui.ignore": func() ([]report.HistoryCheck, []string) {
			return uiinspect.History(inspected(broken("Pay")), accepted, report.Configure(nil))
		},
		"policy.ui is set to ignore": func() ([]report.HistoryCheck, []string) { return uiinspect.History(inspected(broken("Pay")), nil, off) },
	} {
		checks, looked := get()
		require.Len(t, checks, 1, name)
		require.Equal(t, loud[0].Key, checks[0].Key, name)
		require.Equal(t, "none", checks[0].Result, name)
		require.Equal(t, name, checks[0].Reason)
		require.Nil(t, checks[0].Of, name)
		require.Equal(t, []string{"ui:/orders"}, looked, name)
	}
}

func TestHistory_AnInspectionThatDidNotHappenLookedNowhere(t *testing.T) {
	for _, r := range []*uiinspect.Report{nil, {Verdict: "blocked", Inspected: []string{"/orders"}}, {Verdict: "skipped"}} {
		checks, looked := uiinspect.History(r, nil, report.Configure(nil))
		require.Empty(t, checks)
		require.Empty(t, looked)
	}
}

func TestDecode_AnInspectedPageIsWrittenAsAFindingsPageIs(t *testing.T) {
	r, err := uiinspect.Decode([]byte(`{"verdict":"fail","inspected":["/orders/8123?tab=2"],
		"findings":[{"kind":"dead_control","severity":"defect","url":"/orders/8123?tab=2"}]}`))
	require.NoError(t, err)
	require.Equal(t, r.Findings[0].URL, r.Inspected[0])
	checks, looked := uiinspect.History(r, nil, report.Configure(nil))
	require.Equal(t, looked[0], checks[0].GoneScope)
}

func TestHistory_EachWebServiceAnswersForItsOwnPages(t *testing.T) {
	policy := report.Configure(nil)
	first, docs := inspected(broken("Pay")), inspected(broken("Pay"))
	docs.Service, docs.Inspected = "docs", []string{"/orders", "/guide"}
	alone, _ := uiinspect.History(inspected(broken("Pay")), nil, policy)

	checks, looked := uiinspect.History(uiinspect.Join([]*uiinspect.Report{first, docs}), nil, policy)
	require.Len(t, checks, 2)
	require.Equal(t, alone[0].Key, checks[0].Key, "a second web service does not rename the problems of the first")
	require.NotEqual(t, checks[0].Key, checks[1].Key, "one page name in two services is two pages")
	require.Equal(t, []string{"ui:/orders", "ui:docs:/orders", "ui:docs:/guide"}, looked)
	require.Equal(t, "ui:docs:/orders", checks[1].GoneScope)
	require.Equal(t, `docs /orders "Pay"`, checks[1].Place)
	require.Equal(t, uiinspect.TitleIn("docs", checks[0].Title), checks[1].Title)
	require.Equal(t, checks[1].Title, checks[1].Of.Title, "the report finds its finding again by the title it gave it")
}

func TestHistory_AServiceThatWasNotReadDoesNotSilenceTheOthers(t *testing.T) {
	docs := inspected(broken("Pay"))
	docs.Service = "docs"
	checks, looked := uiinspect.History(uiinspect.Join([]*uiinspect.Report{{Verdict: "blocked"}, docs}), nil, report.Configure(nil))
	require.Len(t, checks, 1)
	require.Equal(t, []string{"ui:docs:/orders"}, looked)
}
