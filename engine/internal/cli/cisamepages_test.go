package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/samepage"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func pageOf(status int, revenue string, rows int) *samepage.Side {
	r := samepage.Read{Answer: "met", Status: status, Landed: "/orders", Text: strings.Repeat("The orders of this shop. ", 9)}
	r.Facts = []samepage.Fact{{Kind: "pair", Label: "Revenue", Value: revenue}}
	for _, name := range []string{"Harbour", "Station", "Orchard"}[:rows] {
		r.Facts = append(r.Facts, samepage.Fact{Kind: "cell", Label: "Shop", Row: name, Value: name, Named: true})
	}
	if rows == 0 {
		r.Empty = []string{"No shops yet"}
	}
	return &samepage.Side{Visits: []samepage.Visit{{Address: "/orders", Route: "/orders", Reads: []samepage.Read{r, r}}}, Rows: map[string]int64{"shops": 3}}
}

func pageNotes(run report.Run) (compared, not []string) {
	for _, n := range run.Notes {
		if strings.HasPrefix(n, "Pages compared") {
			compared = append(compared, n)
		}
		if strings.HasPrefix(n, strings.TrimSpace(pagesNotCompared)) {
			not = append(not, n)
		}
	}
	return compared, not
}

func pageFindings(run report.Run) (out []report.Finding) {
	for _, f := range run.Findings {
		if strings.HasPrefix(f.Rule, "ui.") {
			out = append(out, f)
		}
	}
	return out
}

func TestAfCI_AChangedNumberIsAskedAboutAndStopsNothing(t *testing.T) {
	eachMachine(t, func(t *testing.T, beside bool) {
		f := newFakeCopy("Dockerfile")
		f.pages, f.basePages = pageOf(200, "82.50", 3), pageOf(200, "75.00", 3)
		out := onMachine(t, f, beside, nil)
		require.Len(t, out.Run.PageChanges, 1)
		require.Equal(t, "75.00", out.Run.PageChanges[0].Before)
		require.Empty(t, pageFindings(out.Run))
		require.Contains(t, out.Run.Comment(), "**75.00** before, **82.50** now")
		require.Equal(t, "masking", f.pagesAfter, "nothing may write before the pages are read")
		compared, not := pageNotes(out.Run)
		require.Len(t, compared, 1)
		require.Empty(t, not)
	})
}

func TestAfCI_ThePagesOfTheSameAppSayNothing(t *testing.T) {
	eachMachine(t, func(t *testing.T, beside bool) {
		f := newFakeCopy("Dockerfile")
		f.pages, f.basePages = pageOf(200, "75.00", 3), pageOf(200, "75.00", 3)
		out := onMachine(t, f, beside, nil)
		require.Empty(t, out.Run.PageChanges)
		require.Empty(t, pageFindings(out.Run))
		compared, _ := pageNotes(out.Run)
		require.Len(t, compared, 1)
	})
}

func TestStartPageOpensAsBefore(t *testing.T) {
	eachMachine(t, func(t *testing.T, beside bool) {
		for _, change := range []string{"same", "another word", "weak contrast",
			"no base", "other page", "changed", "new line", "too many words", "says it is empty", "another part", "not inspected", "cut short", "blocked", "has expect"} {
			f := newFakeCopy("Dockerfile")
			f.m.Personas = []schema.Persona{{Name: "owner"}, {Name: "visitor", Login: schema.LoginNone}}
			f.m.Workflows = []schema.Workflow{{Name: "home", Description: "Open the start page.", StartPath: "/orders", Persona: "visitor"}}
			f.results = []env.WorkflowResult{{Workflow: "home", Visited: []string{"/orders"}}}
			f.results[0].Outcome.Verdict, f.results[0].Outcome.Cause = "unverified", "page-unreadable"
			f.pages, f.basePages = pageOf(200, "75.00", 3), pageOf(200, "75.00", 3)
			f.pages.VisitorOnly, f.basePages.VisitorOnly = true, true
			f.ui = &uiinspect.Report{Verdict: "pass", Pages: []string{"/orders"}, Looked: []string{"/orders"}, VisitorOnly: true}
			switch change {
			case "no base":
				f.baseErr = env.ErrBaselineSameCommit
			case "other page":
				f.basePages.Visits[0].Address = "/elsewhere"
			case "another word", "too many words", "new line", "says it is empty", "another part", "changed":
				for i := range f.pages.Visits[0].Reads {
					now, before := &f.pages.Visits[0].Reads[i], &f.basePages.Visits[0].Reads[i]
					before.Text, now.Text = "Shop\nOrders\nLogin", "Shop\nOrders\nSign in"
					now.Facts = slices.Clone(now.Facts)
					switch change {
					case "new line":
						now.Text += "\nNot now"
					case "says it is empty":
						now.Empty = []string{"Sign in"}
					case "another part":
						now.Facts[0].Place = "elsewhere"
					case "too many words":
						before.Text, now.Text = strings.Repeat("Shop\n", 20)+"a\nb\nc\nd", strings.Repeat("Shop\n", 20)+"e\nf\ng\nh"
					case "changed":
						now.Text = "Oops\nNot now\nLogin"
					}
				}
			case "weak contrast":
				f.ui.Verdict = "fail"
			case "cut short":
				f.ui.Missing = []string{"The time ran out before 3 of 9 checks, starting with /orders."}
			case "blocked":
				f.ui.Verdict = "blocked"
			case "not inspected":
				f.ui.Looked = nil
			case "has expect":
				f.m.Workflows[0].Expect = []string{"Orders"}
			}
			out := onMachine(t, f, beside, nil)
			if change != "same" && change != "another word" && change != "weak contrast" {
				require.Equal(t, 1, out.Test.Unverified, change)
				require.NotEqual(t, report.MayMergeYes, out.Run.Answer().MayMerge, change)
				continue
			}
			require.Equal(t, 1, out.Test.Passed)
			require.Zero(t, out.Test.Unverified)
			require.Equal(t, report.MayMergeYes, out.Run.Answer().MayMerge, out.Run.Markdown())
			require.Equal(t, 1, strings.Count(out.Run.Markdown(), "AF-DB-022"))
			if change == "another word" {
				require.Contains(t, out.Run.Markdown(), "1 of its lines changed, and nobody judged the new words")
				require.NotContains(t, out.Run.Markdown(), "Sign in")
				continue
			}
			require.Contains(t, out.Run.Markdown(), "opens as before")
		}
	})
}

// A new filter looks the same as a list that broke. So it is no problem and no pass.
func TestAfCI_AnEmptiedListHasNoAnswerAndSaysHowToAcceptIt(t *testing.T) {
	f := newFakeCopy("Dockerfile")
	f.pages, f.basePages = pageOf(200, "80.00", 0), pageOf(200, "75.00", 3)
	run := onMachine(t, f, true, nil).Run
	require.Empty(t, pageFindings(run))
	for _, said := range []string{run.Markdown(), run.Comment()} {
		require.Contains(t, said, "### Antifailure: Could not tell if this is ready to merge")
		_, asked, _ := strings.Cut(said, "Did you mean to?**\n\n")
		require.True(t, strings.HasPrefix(asked, "- `/orders` has a list that is empty now and had 3 rows before."), asked)
		require.Contains(t, said, "add kind list_emptied, path `/orders` and a reason under ui.ignore")
		require.Contains(t, said, "A new filter looks the same")
		require.Contains(t, said, "**80.00** now", "the rest of the page is still compared")
	}
	require.Contains(t, run.Markdown(), "No shops yet")
	require.NotContains(t, run.Comment(), "No shops yet")

	f.m.UI = &schema.UI{Ignore: []schema.UIIgnore{{Kind: "list_emptied", Path: "/orders", Reason: "meant"}}}
	require.Contains(t, onMachine(t, f, true, nil).Run.Markdown(), "Ready to merge")
	f.m.UI = &schema.UI{Ignore: []schema.UIIgnore{{Kind: "list_emptied", Path: "/stock", Reason: "meant"}}}
	require.Contains(t, onMachine(t, f, true, nil).Run.Markdown(), "Could not tell", "accepted on another page only")
	f.m.UI, f.m.Policy = nil, &schema.Policy{UI: schema.PolicyLevel("warn")}
	run = onMachine(t, f, true, nil).Run
	require.Contains(t, run.Markdown(), "Ready to merge", "the project lets nothing about its pages stop a merge")
	require.Contains(t, run.Markdown(), "3 of 3 rows in a list")
}

func TestAfCI_AListThatFailsToLoadStopsTheMerge(t *testing.T) {
	f := newFakeCopy("Dockerfile")
	f.pages, f.basePages = pageOf(200, "75.00", 0), pageOf(200, "75.00", 3)
	for i := range f.pages.Visits[0].Reads {
		f.pages.Visits[0].Reads[i].Failure = []string{"Could not load the shops"}
	}
	run := onMachine(t, f, true, nil).Run
	found := pageFindings(run)
	require.Len(t, found, 1)
	require.Equal(t, []any{"ui.list_emptied", report.LevelFail, "/orders", true}, []any{found[0].Rule, found[0].Level, found[0].Where, found[0].NewHere})
	require.Contains(t, found[0].Quoted, "Could not load the shops")
	require.NotContains(t, run.Comment(), "Could not load the shops")
	require.Contains(t, found[0].Fix, "kind list_emptied, path /orders and a reason under ui.ignore")
}

// The change is always read first, so it is younger than the base was. A page that is well
// a little later proves nothing about the change.
func TestAfCI_AProblemIsLookedAtOnceMore(t *testing.T) {
	// and adds a page that is well on both sides, so that something was compared.
	and := func(s *samepage.Side) *samepage.Side {
		v := pageOf(200, "1", 3).Visits[0]
		v.Address, v.Route = "/stock", "/stock"
		for i := range v.Reads {
			v.Reads[i].Landed = "/stock"
		}
		s.Visits = append(s.Visits, v)
		return s
	}
	eachMachine(t, func(t *testing.T, beside bool) {
		f := newFakeCopy("Dockerfile")
		f.pages, f.basePages, f.pagesLater = and(pageOf(500, "75.00", 3)), and(pageOf(200, "75.00", 3)), pageOf(200, "75.00", 3)
		run := onMachine(t, f, beside, nil).Run
		require.Equal(t, []samepage.Visit{{Address: "/orders"}}, f.reopened)
		require.Empty(t, pageFindings(run))
		require.Empty(t, run.Unfinished)
		compared, _ := pageNotes(run)
		require.Contains(t, compared[0], "data: 1. Not well when the copy had just started, and well both times later: 1 (/orders).")
		require.Contains(t, run.Markdown(), "Ready to merge")

		f.pagesLater.Visits[0].Reads[1].Status = 500
		run = onMachine(t, f, beside, nil).Run
		require.Len(t, run.Unfinished, 1)
		require.Equal(t, "The page /orders could not be judged", run.Unfinished[0].Check)
		require.Contains(t, run.Unfinished[0].Reason, "it was well one time of two")
		require.Contains(t, run.Markdown(), "Could not tell")
		for _, level := range []string{"warn", "ignore"} {
			f.m.Policy = &schema.Policy{UI: schema.PolicyLevel(level)}
			run = onMachine(t, f, beside, nil).Run
			require.Empty(t, run.Unfinished, level)
			compared, _ = pageNotes(run)
			require.Contains(t, compared[0], "The page /orders could not be judged", level)
			require.Contains(t, run.Markdown(), "Ready to merge", level)
		}
		f.m.Policy = nil

		f.pagesLater = nil
		require.Len(t, pageFindings(onMachine(t, f, beside, nil).Run), 1, "it is still broken")

		f.reopened, f.pages = nil, and(pageOf(200, "80.00", 3))
		onMachine(t, f, beside, nil)
		require.Equal(t, []samepage.Visit{{Address: "/orders"}}, f.reopened, "a difference is looked at once more")
	})
}

// What the comparison began and could not end is no pass, and it says where.
func TestAfCI_WhatCouldNotBeComparedHoldsTheMerge(t *testing.T) {
	for name, c := range map[string]struct {
		edit        func(change, base *samepage.Side)
		check, says string
	}{
		"it hangs": {func(c, _ *samepage.Side) { c.Visits[0].Reads[0].Answer, c.Visits[0].Reads[1].Answer = "none", "none" },
			"The page /orders could not be judged", "no answer in time"},
		"one signed in before": {func(c, _ *samepage.Side) { c.Absent = map[string]string{"ann": "no"} },
			"The pages of ann were not compared", "ann could not sign in with this change, and could before."},
		"too fast here": {func(c, _ *samepage.Side) {
			c.TooFast = map[string]samepage.Slowed{"ann": {Page: "/busy?q=Smith", Left: []string{"/busy?q=Smith", "/a"}, More: 3}}
		}, "The pages were not all compared", "The app with this change asked us to slow down at /busy?q= (HTTP 429), so no more pages were opened as ann: 5. Nobody saw these kinds of page: 2 (/busy?q=, /a)."},
		"too fast before": {func(_, b *samepage.Side) {
			b.TooFast = map[string]samepage.Slowed{"": {Page: "/busy", Left: []string{"/busy"}}}
		}, "The pages were not all compared", "The app without this change asked us to slow down at /busy (HTTP 429), so no more pages were opened: 1."},
	} {
		f := newFakeCopy("Dockerfile")
		f.pages, f.basePages = pageOf(200, "75.00", 3), pageOf(200, "75.00", 3)
		c.edit(f.pages, f.basePages)
		run := onMachine(t, f, true, nil).Run
		require.Len(t, run.Unfinished, 1, name)
		require.Equal(t, c.check, run.Unfinished[0].Check, name)
		require.Contains(t, run.Unfinished[0].Reason, c.says, name)
		require.Contains(t, run.Markdown(), "Could not tell if this is ready to merge", name)

		f.m.Policy = &schema.Policy{UI: schema.PolicyLevel("warn")}
		run = onMachine(t, f, true, nil).Run
		require.Empty(t, run.Unfinished, name)
		require.Contains(t, run.Markdown(), "Ready to merge", name)
		compared, _ := pageNotes(run)
		require.Contains(t, compared[0], c.says, name)
	}
}

// A page that asks people to sign in now looks the same as a page that broke.
func TestAfCI_AnAlmostEmptyPageThatSaysSomethingNewHasNoAnswer(t *testing.T) {
	f := newFakeCopy("Dockerfile")
	f.pages, f.basePages = pageOf(200, "75.00", 3), pageOf(200, "75.00", 3)
	for i := range f.pages.Visits[0].Reads {
		f.pages.Visits[0].Reads[i].Text = "Anna, sign in"
	}
	run := onMachine(t, f, true, nil).Run
	require.Empty(t, pageFindings(run))
	require.Contains(t, run.Comment(), "Could not tell if this is ready to merge")
	require.Contains(t, run.Comment(), "`/orders` has almost no text now, and a line that it did not have before.")
	require.Contains(t, run.Comment(), "add kind page_lost, path `/orders` and a reason")
	require.NotContains(t, run.Comment(), "Anna")
	require.Contains(t, run.Markdown(), "Anna, sign in")

	f.m.UI = &schema.UI{Ignore: []schema.UIIgnore{{Kind: "page_lost", Path: "/orders", Reason: "meant"}}}
	require.Contains(t, onMachine(t, f, true, nil).Run.Markdown(), "Ready to merge")
	f.m.UI, f.m.Policy = nil, &schema.Policy{UI: schema.PolicyLevel("warn")}
	run = onMachine(t, f, true, nil).Run
	require.Contains(t, run.Markdown(), "Ready to merge")
	require.Contains(t, run.Markdown(), "`/orders` has almost no text now")
}

// Reading the pages signs people in, which sends mail and calls others. When one side did
// not, the two are not compared by that. The rest is.
func TestAfCI_WithPagesReadOnOneSideNoCallsAreCompared(t *testing.T) {
	eachMachine(t, func(t *testing.T, beside bool) {
		for name, unread := range map[string]func(*fakeCopy){
			"":           func(*fakeCopy) {},
			"the base":   func(f *fakeCopy) { f.basePages = nil },
			"the change": func(f *fakeCopy) { f.pagesErr = errors.New("no browser") },
		} {
			f := losing(migrationPath)
			f.pages, f.basePages = pageOf(200, "75.00", 3), pageOf(200, "75.00", 3)
			f.decisions, f.baseDecisions = refusedAt("a.corp"), refusedAt("a.corp")
			f.queries, f.baseQueries = asked(40), asked(4)
			unread(f)
			run := onMachine(t, f, beside, nil).Run
			notCompared, lost := 0, 0
			for _, one := range run.Findings {
				switch one.Rule {
				case ruleNotCompared:
					notCompared++
					require.Contains(t, one.Detail, "the pages could not be read on both sides")
				case gate.RuleRecordLoss:
					lost++
				}
			}
			require.Equal(t, 1, lost, name)
			require.Len(t, surprises(run), 1)
			level, want := surprises(run)[0].Level, report.LevelFail
			if name == "" {
				want = report.LevelWarn
			}
			require.Equal(t, want, level, name)
			require.Equal(t, name != "", notCompared == 1, name)
		}
	})
}

func TestAfCI_ADeadPageIsSaidOnce(t *testing.T) {
	f := newFakeCopy("Dockerfile")
	f.pages, f.basePages = pageOf(500, "75.00", 3), pageOf(200, "75.00", 3)
	require.Equal(t, "ui.page_lost", pageFindings(onMachine(t, f, true, nil).Run)[0].Rule)
	f.inspected = []report.Finding{{Rule: "ui.server_error", Level: report.LevelFail, Title: "x", Where: "/orders"}}
	require.Len(t, pageFindings(onMachine(t, f, true, nil).Run), 1, "the inspection said it already")
	f.inspected[0].Where = "/stock"
	require.Len(t, pageFindings(onMachine(t, f, true, nil).Run), 2, "that was another page")
	f.inspected[0].Where, f.inspected[0].NotChecked = "/orders", true
	require.Len(t, pageFindings(onMachine(t, f, true, nil).Run), 2, "nobody knows whose that one is, and this one is new")
	f.inspected[0].NotChecked, f.inspected[0].Level = false, report.LevelWarn
	require.Len(t, pageFindings(onMachine(t, f, true, nil).Run), 2, "a warning does not stand for a problem")
}

// A comparison that cannot say what the change did says that, and never that all is
// well.
func TestAfCI_PagesThatCannotBeComparedAreNot(t *testing.T) {
	for name, c := range map[string]struct {
		setup func(*fakeCopy)
		says  string
	}{
		"other settings":                     {func(f *fakeCopy) { f.baseSettings = "antifailure.yaml is different in this change" }, "antifailure.yaml is different"},
		"only images that nobody built here": {func(f *fakeCopy) { f.baseSameCode = "both versions ran the same code" }, "both versions ran the same code"},
		"one image that nobody built here":   {func(f *fakeCopy) { f.basePublished = []string{"web"} }, "web ran the same published image"},
		"the same commit":                    {func(f *fakeCopy) { f.baseErr = env.ErrBaselineSameCommit }, "the same commit"},
		"the base did not start":             {func(f *fakeCopy) { f.baseErr = errors.New("no image for Anna") }, "could not be measured: the log of this run"},
		"the base was not read":              {func(f *fakeCopy) { f.basePages = nil }, "without the change"},
	} {
		t.Run(name, func(t *testing.T) {
			eachMachine(t, func(t *testing.T, beside bool) {
				f := newFakeCopy("Dockerfile")
				f.pages, f.basePages = pageOf(500, "75.00", 0), pageOf(200, "80.00", 3)
				c.setup(f)
				out := onMachine(t, f, beside, nil)
				require.Empty(t, pageFindings(out.Run))
				require.Empty(t, out.Run.PageChanges)
				compared, not := pageNotes(out.Run)
				require.Empty(t, compared)
				require.Len(t, not, 1)
				require.Contains(t, not[0], c.says)
				require.NotContains(t, not[0], "Anna", "an error can quote the data")
			})
		})
	}
}

func TestAfCI_AnAppWithoutPagesHearsNothingOfThem(t *testing.T) {
	out := onMachine(t, newFakeCopy("Dockerfile"), true, nil)
	compared, not := pageNotes(out.Run)
	require.Empty(t, append(compared, not...))
	f := newFakeCopy("README.md")
	f.pages = pageOf(200, "1", 1)
	onMachine(t, f, true, nil)
	require.NotContains(t, f.reads, "pages", "a change that cannot alter the app costs no reading")
}

// A pull request can be read by anybody. An address can hold a customer, and so can the
// words beside a number.
func TestAfCI_ACommentNamesNobody(t *testing.T) {
	at := func(route, label string, status int, total string) *samepage.Side {
		s := pageOf(status, total, 3)
		s.Visits[0].Address, s.Visits[0].Route = route, route
		for i := range s.Visits[0].Reads {
			s.Visits[0].Reads[i].Facts[0].Label = label
		}
		return s
	}
	for _, route := range []string{"/people/anna.smith@example.test", "/people/Anna%20Smith", "/people/Smith,Anna", "/people?q=Smith"} {
		f := newFakeCopy("Dockerfile")
		f.pages, f.basePages = at(route, "Anna Smith", 200, "82.50"), at(route, "Anna Smith", 200, "75.00")
		run := onMachine(t, f, true, nil).Run
		require.Contains(t, run.Markdown(), "**Anna Smith** on `/people", "a person at this machine may read it")
		require.Contains(t, run.Comment(), "A number on `/people")

		f.pages, f.basePages = at(route, "Anna Smith", 500, "75.00"), at(route, "Anna Smith", 200, "75.00")
		dead := onMachine(t, f, true, nil).Run
		require.Len(t, pageFindings(dead), 1)
		for _, said := range []string{run.Comment(), dead.Comment(), pageFindings(dead)[0].Where, pageFindings(dead)[0].Fix, run.PageChanges[0].Page} {
			require.NotContains(t, strings.ToLower(said), "anna", route)
			require.NotContains(t, said, "Smith", route)
		}
	}
}

// A name in other letters is escaped, and so is a page of a site that is not in Latin
// letters. This machine tells such pages apart, and a comment shows neither.
func TestAfCI_AnEscapedAddressIsOnlySaidHere(t *testing.T) {
	const where = "/people/Ren%C3%A9"
	both := func(status int, total string) (change, base *samepage.Side) {
		change, base = pageOf(status, total, 3), pageOf(200, "1", 3)
		change.Visits[0].Route, base.Visits[0].Route = where, where
		return change, base
	}
	f := newFakeCopy("Dockerfile")
	f.pages, f.basePages = both(500, "1")
	run := onMachine(t, f, true, nil).Run
	require.Equal(t, where, pageFindings(run)[0].Where)
	require.Contains(t, pageFindings(run)[0].Fix, "path "+where)
	shared := pageFindings(run.ForSharing())[0]
	require.Equal(t, "/people/:token", shared.Where)
	require.Contains(t, shared.Fix, "path /people/:token")
	require.NotContains(t, run.Comment(), "%C3")

	f.pages, f.basePages = both(200, "2")
	run = onMachine(t, f, true, nil).Run
	require.Contains(t, run.Markdown(), where)
	require.Contains(t, run.Comment(), "/people/:token")
	require.NotContains(t, run.Comment(), "%C3")

	// Well once and not well once: this goes to the list of what nobody could check.
	f.pages, f.basePages = both(200, "1")
	f.pages.Visits[0].Reads[1].Status = 500
	run = onMachine(t, f, true, nil).Run
	require.Contains(t, run.Comment(), "The page /people/:token could not be judged")
	require.NotContains(t, run.Comment(), "%C3")
}

// Well once and not well once is no proof, and it is no pass.
func TestAfCI_APageThatIsWellOneTimeOfTwoHasNoAnswer(t *testing.T) {
	f := newFakeCopy("Dockerfile")
	f.pages, f.basePages = pageOf(500, "75.00", 3), pageOf(200, "75.00", 3)
	f.pages.Visits[0].Reads[1] = f.basePages.Visits[0].Reads[0]
	out := onMachine(t, f, true, nil)
	require.Empty(t, pageFindings(out.Run))
	require.Len(t, out.Run.Unfinished, 1)
	require.Contains(t, out.Run.Comment(), "Could not tell")
}

// What nobody compared is said, with the first names.
func TestAfCI_TheReportSaysWhatWasLeftOut(t *testing.T) {
	notes := func(edit func(change, base *samepage.Side)) report.Run {
		f := newFakeCopy("Dockerfile")
		f.pages, f.basePages = pageOf(200, "75.00", 3), pageOf(200, "75.00", 3)
		edit(f.pages, f.basePages)
		return onMachine(t, f, true, nil).Run
	}
	one := func(run report.Run) string {
		compared, not := pageNotes(run)
		require.Len(t, append(compared, not...), 1)
		return append(compared, not...)[0]
	}
	require.Equal(t, "Pages compared with the version before this change, over the same data: 1.", one(notes(func(_, _ *samepage.Side) {})))
	for name, c := range map[string]struct {
		edit func(change, base *samepage.Side)
		says string
	}{
		"nobody counted": {func(c, _ *samepage.Side) { c.Rows = nil }, "change: 1. Nobody could show that both had the same data"},
		"more rows here": {func(c, _ *samepage.Side) { c.Rows = map[string]int64{"shops": 4} }, "change: 1. Nobody could show that both had the same data"},
		"counted in part": {func(c, b *samepage.Side) {
			c.Rows = map[string]int64{"shops": samepage.MostRows}
			b.Rows = c.Rows
		}, "Nobody could show that both had the same data"},
		"pages":      {func(c, _ *samepage.Side) { c.Left = []string{"/a", "/b?q=Smith", "/c", "/d"} }, "have a limit: 4 (/a, /b?q=, /c and more)."},
		"more alike": {func(c, _ *samepage.Side) { c.Alike = 7 }, "of a kind that was opened: 7."},
		"people":     {func(c, _ *samepage.Side) { c.LeftPeople = []string{"eve", "finn"} }, "Nobody opened a page as eve, finn"},
		"only more of the same after too many requests": {func(c, _ *samepage.Side) {
			c.TooFast = map[string]samepage.Slowed{"ann": {Page: "/orders/:id", More: 7}}
		}, "The app with this change asked us to slow down at /orders/:id (HTTP 429), so no more pages were opened as ann: 7."},
		"nobody signs in": {func(c, b *samepage.Side) {
			c.Absent, b.Absent = map[string]string{"ann": "no"}, map[string]string{"ann": "no"}
		}, "ann could not sign in on either side"},
		"one signs in now": {func(_, b *samepage.Side) { b.Absent = map[string]string{"ann": "no"} }, "ann could not sign in without this change"},
	} {
		run := notes(c.edit)
		require.Contains(t, one(run), c.says, name)
		require.Contains(t, run.Markdown(), "Ready to merge", name)
	}
	// Not one page: that is no comparison, and no pass.
	run := notes(func(_, b *samepage.Side) { b.Visits[0].Reads[0].Status, b.Visits[0].Reads[1].Status = 500, 500 })
	require.Contains(t, one(run), pagesNotCompared+"Not one of them could be. Not compared, because they were not well before the change either: 1 (/orders).")
	require.Contains(t, run.Markdown(), "Could not tell if this is ready to merge")
}

// A table can have customers across the top. What is shared names a column only with a word
// of the project itself.
func TestAfCI_AHeadingThatIsSomebodyIsNotShared(t *testing.T) {
	heads := []string{"Umsatz (EUR)", "Paid", "Owed", "Dora Finch", "Ann", "Mark", "Grace"}
	table := func(value string) *samepage.Side {
		s := pageOf(200, "75.00", 3)
		for i := range s.Visits[0].Reads {
			for _, head := range heads {
				s.Visits[0].Reads[i].Facts = append(s.Visits[0].Reads[i].Facts,
					samepage.Fact{Kind: "cell", Place: "Sales", Label: head, Row: "May", Value: value, Named: true})
			}
		}
		return s
	}
	run := func(git bool) report.Run {
		e := checkEnv(t, &bytes.Buffer{})
		require.NoError(t, os.WriteFile(filepath.Join(e.WorkDir, "de.json"), []byte(`{"revenue": "Umsatz (EUR)", "note": "annual", "how": "Mark it as paid", "word": "grace"}`), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(e.WorkDir, "sales.html"), []byte("<th>Paid</th><td title='Owed'>a Mark </td>"), 0o600))
		gitOut(t, e.WorkDir, "add", "-A")
		if !git {
			require.NoError(t, os.RemoveAll(filepath.Join(e.WorkDir, ".git")))
		}
		f := newFakeCopy("Dockerfile")
		f.pages, f.basePages = table("20.00"), table("10.00")
		return runChangeCheck(t.Context(), e, f, f.m, checkOptions{command: "af ci", plan: everything(f.m, false), throwaway: true,
			fresh: true, attempts: defaultAttempts, cpus: overlapCPUs}).Run
	}
	got := run(true)
	require.Len(t, got.PageChanges, len(heads))
	for _, head := range heads[:3] {
		require.Contains(t, got.Comment(), "**"+head+"** on `/orders` is different in 1 of 1 row")
	}
	require.Equal(t, 1, strings.Count(got.Comment(), "- A column on `/orders` is different in 1 of 1 row. One of them: **10.00** before, **20.00** now"), "two that read the same are one")
	for _, head := range heads[3:] {
		require.NotContains(t, got.Comment(), head, "a word in a file is not a text of its own")
	}
	for _, head := range heads {
		require.Contains(t, got.Markdown(), "**"+head+"**", "this computer may see it")
	}

	got = run(false)
	require.Len(t, got.PageChanges, len(heads))
	require.NotContains(t, got.Comment(), "Umsatz", "git had no answer")
	require.Contains(t, got.Markdown(), "**Umsatz (EUR)**")
}

// The base stays until both were opened once more, and is gone before anything is broken on
// purpose. What moved by itself meanwhile is not told.
func TestAfCI_ADifferenceIsLookedAtOnceMoreInBothCopies(t *testing.T) {
	eachMachine(t, func(t *testing.T, beside bool) {
		f := newFakeCopy("Dockerfile")
		f.pages, f.basePages, f.baseLeft = pageOf(200, "195", 3), pageOf(200, "196", 3), []env.Leftover{{Line: "a volume of the base"}}
		run := onMachine(t, f, beside, nil).Run
		require.Len(t, run.PageChanges, 1)
		require.Equal(t, []string{"after 2 readings, before false"}, f.baseRemoved)
		require.Contains(t, run.Cleanup.Pending, "a volume of the base")

		f.basePagesLater = pageOf(200, "195", 3)
		run = onMachine(t, f, beside, nil).Run
		require.Empty(t, run.PageChanges)
		compared, _ := pageNotes(run)
		require.Contains(t, compared[0], "because they changed between two readings or the difference was not the same later: 1. A real change can be among them.")

		f.basePagesLater = &samepage.Side{}
		run = onMachine(t, f, beside, nil).Run
		require.Empty(t, run.PageChanges)
		compared, _ = pageNotes(run)
		require.Contains(t, compared[0], "Differences not told, because the pages could not be opened once more: 1.")

		f.pages, f.basePagesLater = pageOf(200, "196", 3), nil
		onMachine(t, f, beside, nil)
		require.Empty(t, f.baseRemoved, "without a difference nothing waits")
		require.Equal(t, 1, f.baseReads)
	})
}
