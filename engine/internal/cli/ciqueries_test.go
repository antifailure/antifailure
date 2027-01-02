package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const eachOrder = "SELECT * FROM orders WHERE id = $1"

func asked(calls int64) insights.Work {
	return insights.Work{Took: time.Minute, Statements: map[string]insights.Query{
		eachOrder: {Text: eachOrder, Calls: calls},
	}}
}

// onMachine is af ci on a machine that brings the base twin up beside this copy,
// or on one that has to wait until the security phase.
func onMachine(t *testing.T, f *fakeCopy, beside bool, change func(*checkOptions)) *checked {
	t.Helper()
	opts := checkOptions{
		command: "af ci", plan: everything(f.m, false), throwaway: true, fresh: true, attempts: defaultAttempts,
	}
	if opts.cpus = 1; beside {
		opts.cpus = overlapCPUs
	}
	if change != nil {
		change(&opts)
	}
	e := checkEnv(t, &bytes.Buffer{})
	f.commit = gitOut(t, e.WorkDir, "rev-parse", "HEAD")
	return runChangeCheck(context.Background(), e, f, f.m, opts)
}

func regressions(run report.Run) []report.Finding {
	var out []report.Finding
	for _, f := range run.Findings {
		if f.Rule == ruleQueryRegression {
			out = append(out, f)
		}
	}
	return out
}

func notCompared(run report.Run) []string {
	var out []string
	for _, n := range run.Notes {
		if strings.HasPrefix(n, strings.TrimSpace(noQueryBaseline)) {
			out = append(out, n)
		}
	}
	return out
}

func eachMachine(t *testing.T, test func(t *testing.T, beside bool)) {
	t.Run("twin beside", func(t *testing.T) { test(t, true) })
	t.Run("twin afterwards", func(t *testing.T) { test(t, false) })
}

// A change to what the app is built from or signs in with asks for no family that
// reads a base, and it alters the app all the same.
func TestAfCI_AChangeToTheAppStartsOneBaseTwinWhoeverReadsIt(t *testing.T) {
	for _, path := range []string{"Dockerfile", "package.json"} {
		f := newFakeCopy(path)
		p, err := f.Change(context.Background(), env.ChangeOptions{})
		require.NoError(t, err)
		require.False(t, security.SelectionsWantBaseline(security.Select(securityFamilies(), p)), "%s proves nothing here", path)
	}
	for _, path := range []string{"Dockerfile", "package.json", "app/main.go", "views/cart.erb", "views/cart.slim", "views/cart.tmpl"} {
		t.Run(path, func(t *testing.T) {
			eachMachine(t, func(t *testing.T, beside bool) {
				f := newFakeCopy(path)
				f.m.Load = &schema.Load{Enabled: true}
				onMachine(t, f, beside, nil)
				require.Len(t, f.baseAsked, 1)
				require.Equal(t, "gv_newest", f.seenGolden)
				if beside {
					require.NotContains(t, []string{"after migrations", "after load"}, f.baseAsked[0], "nothing is timed beside it")
				} else {
					require.Equal(t, "after load", f.baseAsked[0], "nothing is timed beside it")
				}
			})
		})
	}
}

func TestAfCI_AChangeThatCannotAlterTheAppStartsNoBaseTwin(t *testing.T) {
	for _, path := range []string{"docs/guide.md", "README.md", "web/site.css", "web/logo.svg", ".github/workflows/ci.yml", "test/cart_test.go"} {
		t.Run(path, func(t *testing.T) {
			eachMachine(t, func(t *testing.T, beside bool) {
				f := newFakeCopy(path)
				f.queries, f.baseQueries = asked(400), asked(4)
				out := onMachine(t, f, beside, nil)
				require.Empty(t, f.baseAsked)
				require.Empty(t, regressions(out.Run))
				require.Len(t, notCompared(out.Run), 1)
				require.Contains(t, notCompared(out.Run)[0], "This change does not touch")
			})
		})
	}
}

func TestAfCI_NoTasksOnEitherSide(t *testing.T) {
	eachMachine(t, func(t *testing.T, beside bool) {
		f := newFakeCopy("app/main.go")
		f.m.Workflows, f.m.Invariants, f.results = nil, nil, nil
		f.testErr = errors.New("no tasks to run")
		out := onMachine(t, f, beside, nil)
		require.NoError(t, out.TestErr)
		require.Len(t, f.baseAsked, 1)
		require.Empty(t, notCompared(out.Run))
		require.NotContains(t, out.Run.Markdown(), "not put through the same steps")
	})
}

func TestMayAlterApp(t *testing.T) {
	facts := func(s ...change.Surface) *change.Profile {
		p := &change.Profile{Files: 1}
		for _, one := range s {
			p.Facts = append(p.Facts, change.Fact{Path: "x", Surface: one})
		}
		return p
	}
	require.False(t, mayAlterApp(facts(change.SurfaceService, change.SurfaceDocs)), "the README of a service")
	require.True(t, mayAlterApp(facts(change.SurfaceService, change.SurfaceCode)))
	require.True(t, mayAlterApp(facts(change.SurfaceDocs, change.SurfaceSchema)))
	require.True(t, mayAlterApp(&change.Profile{Everything: true}), "nobody knows what it is")
}

// af test answers a person who waits, so it starts no copy nobody asked for.
func TestAfTest_StartsNoBaseTwinOfItsOwn(t *testing.T) {
	f := newFakeCopy("Dockerfile")
	_, _, err := afTest(t, context.Background(), f, CheckOptions{})
	require.NoError(t, err)
	require.Empty(t, f.baseAsked)
	require.NotContains(t, f.reads, "query counts")
}

func TestAfCI_AQueryInALoopIsFoundAgainstTheBaseTwin(t *testing.T) {
	eachMachine(t, func(t *testing.T, beside bool) {
		f := newFakeCopy("app/main.go")
		f.queries, f.baseQueries = asked(400), asked(4)
		out := onMachine(t, f, beside, nil)
		found := regressions(out.Run)
		require.Len(t, found, 1)
		require.Equal(t, report.LevelWarn, found[0].Level)
		require.Contains(t, found[0].Detail, "4 then and 400 now: "+eachOrder)
		require.NotContains(t, found[0].Fix, "saved", "nobody saved anything")
		require.Empty(t, notCompared(out.Run))
		require.True(t, f.countsLater, "or the database check says that there is no baseline")
		require.Len(t, f.baseAsked, 1)
	})
}

func TestAfCI_TheSameQueriesSayNothing(t *testing.T) {
	eachMachine(t, func(t *testing.T, beside bool) {
		f := newFakeCopy("app/main.go")
		f.queries, f.baseQueries = asked(400), asked(400)
		out := onMachine(t, f, beside, nil)
		require.Empty(t, regressions(out.Run))
		require.Empty(t, notCompared(out.Run))
	})
}

func TestAfCI_ASavedBaselineWinsOverTheBaseTwin(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.queries, f.baseQueries = asked(400), asked(4)
	out := onMachine(t, f, true, func(o *checkOptions) { o.baseline = "baseline.json" })
	require.Empty(t, regressions(out.Run), "only the file is compared")
	require.Empty(t, notCompared(out.Run))
	require.False(t, f.countsLater, "the database check compares with the file")
	require.NotContains(t, f.reads, "query counts")
	require.Len(t, f.baseAsked, 1, "the other checks still read the base")
}

func TestAfCI_AProjectThatTurnedTheComparisonOffHearsNothing(t *testing.T) {
	off := false
	f := newFakeCopy("app/main.go")
	f.m.Insights = &schema.Insights{QueryRegression: &off}
	f.queries, f.baseQueries = asked(400), asked(4)
	out := onMachine(t, f, true, nil)
	require.Empty(t, regressions(out.Run))
	require.Empty(t, notCompared(out.Run))
}

// Each of these made two runs of one version count differently. The 400 against 4
// would be a finding in all of them.
func TestAfCI_WhatCannotBeComparedIsSaidAndNotCompared(t *testing.T) {
	ran := func(change func(*env.WorkflowResult)) []env.WorkflowResult {
		w := passing("sign-in")
		change(&w)
		return []env.WorkflowResult{w, passing("pay")}
	}
	trace := func(n string) func(*env.WorkflowResult) {
		return func(w *env.WorkflowResult) { w.Evidence.Trace = "/art/sign-in-" + n + ".trace.zip" }
	}
	verdict := func(v string) func(*env.WorkflowResult) {
		return func(w *env.WorkflowResult) { w.Outcome.Verdict = v }
	}
	for name, c := range map[string]struct {
		path  string
		setup func(*fakeCopy)
		opts  func(*checkOptions)
		says  string
	}{
		"the base did not start": {path: "Dockerfile", says: "The version before this change could not be measured. Run af ci on your own computer to see why.",
			setup: func(f *fakeCopy) { f.baseErr = errors.New("no image") }},
		"the same commit": {path: "Dockerfile", says: "This change and the base branch are the same commit.",
			setup: func(f *fakeCopy) { f.baseErr = env.ErrBaselineSameCommit }},
		"one image on both sides": {says: "The comparison would say nothing, because both versions ran the same code.",
			setup: func(f *fakeCopy) { f.baseSameCode = "both versions ran the same code" }},
		"load beside the workflows": {says: "Load ran beside the tasks here",
			setup: func(f *fakeCopy) { f.m.Load = &schema.Load{Enabled: true} },
			opts:  func(o *checkOptions) { o.loadWithAgents = true }},
		"exploration": {says: "The exploration does not take the same way twice", setup: func(f *fakeCopy) {
			f.m.Explore = &schema.Explore{Enabled: true, Goals: []schema.Goal{{Name: "g"}}}
		}},
		"an access check that did not run": {says: "the access check did not run on this change", setup: func(f *fakeCopy) {
			f.m.Security = &schema.Security{Access: &schema.SecurityAccess{Objects: []schema.AccessObject{{ID: "1"}}}}
		}},
		"the workflows did not run": {says: "The tasks did not run on this change",
			setup: func(f *fakeCopy) { f.testErr = errors.New("no browser") }},
		"tried again on this change": {says: "task sign-in did not pass at the first try on this change", setup: func(f *fakeCopy) {
			f.results, f.baseResults = ran(trace("2")), ran(trace("1"))
		}},
		"tried again on the base": {says: "task sign-in did not pass at the first try on the base branch", setup: func(f *fakeCopy) {
			f.results, f.baseResults = ran(trace("1")), ran(trace("2"))
		}},
		"flaky on both": {says: "task sign-in did not pass at the first try", setup: func(f *fakeCopy) {
			f.results = ran(verdict(report.VerdictFlaky))
		}},
		"not finished on the base": {says: "task sign-in did not pass at the first try on the base branch", setup: func(f *fakeCopy) {
			f.baseResults = ran(verdict(report.VerdictBlocked))
		}},
		"other steps": {says: "task sign-in took other steps on the base branch", setup: func(f *fakeCopy) {
			f.results = ran(func(w *env.WorkflowResult) { w.Steps = []string{"Press Save: it is there"} })
			f.baseResults = ran(func(w *env.WorkflowResult) { w.Steps = []string{"Press Cancel: it is there"} })
		}},
		"another personality": {says: "task sign-in took other steps on the base branch", setup: func(f *fakeCopy) {
			f.baseResults = ran(func(w *env.WorkflowResult) { w.Personality = "hasty" })
		}},
		"a workflow less": {says: "one of them ran more tasks",
			setup: func(f *fakeCopy) { f.baseResults = []env.WorkflowResult{passing("pay")} }},
		"another workflow": {says: "task sign-in did not run on the base branch",
			setup: func(f *fakeCopy) { f.baseResults = []env.WorkflowResult{passing("pay"), passing("zoom")} }},
		"not counted here": {says: "The queries could not be counted: no extension.",
			setup: func(f *fakeCopy) { f.queriesErr = errors.New("no extension.") }},
		"not counted on the base": {says: "The queries could not be counted: reset.",
			setup: func(f *fakeCopy) { f.baseQueriesErr = errors.New("reset") }},
		"extra visitor reads": {says: "Only this change tried alternative views", setup: func(f *fakeCopy) {
			f.asked.Journeys = []env.Journey{{Task: 1, Status: 200}}
		}},
		"nothing recorded": {says: "The database recorded no query",
			setup: func(f *fakeCopy) { f.queries, f.baseQueries = insights.Work{}, insights.Work{} }},
	} {
		t.Run(name, func(t *testing.T) {
			eachMachine(t, func(t *testing.T, beside bool) {
				path := c.path
				if path == "" {
					path = "app/main.go"
				}
				f := newFakeCopy(path)
				f.queries, f.baseQueries = asked(400), asked(4)
				c.setup(f)
				out := onMachine(t, f, beside, c.opts)
				require.Empty(t, regressions(out.Run))
				notes := notCompared(out.Run)
				require.Len(t, notes, 1)
				require.Contains(t, notes[0], c.says)
				require.NotContains(t, notes[0], "..")
				require.LessOrEqual(t, len(f.baseAsked), 1)
				above, below, _ := strings.Cut(out.Run.Markdown(), "<details>")
				require.NotContains(t, above, "query counts", "a comparison nobody could make is no fault of the change")
				require.Contains(t, below, "query counts are not compared")
			})
		})
	}
}

func TestAfCI_AChangeNobodyCouldReadStartsNoBaseTwin(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.changeErr = errors.New("no merge base")
	out := onMachine(t, f, false, nil)
	require.Empty(t, f.baseAsked)
	require.Len(t, notCompared(out.Run), 1)
	require.Contains(t, notCompared(out.Run)[0], "Nobody could read what this change touches.")
}

// A model gives another reason for the same step, and each copy has an address of
// its own. Neither is another way through the app.
func TestAfCI_TheReasonForAStepIsNotAStep(t *testing.T) {
	step := func(port, why string) []env.WorkflowResult {
		w := passing("sign-in")
		w.Steps = []string{"Open http://127.0.0.1:" + port + "/cart: " + why, "Press Pay: " + why}
		return []env.WorkflowResult{w}
	}
	f := newFakeCopy("app/main.go")
	f.m.Workflows = f.m.Workflows[:1]
	f.queries, f.baseQueries = asked(400), asked(4)
	f.results, f.baseResults = step("4001", "the cart is there"), step("4002", "now to the cart")
	require.Len(t, regressions(onMachine(t, f, true, nil).Run), 1)
}

// A database quotes values in its errors. The report and the output of a CI run have
// more readers than the terminal of one person. The second change also asks for the
// comparison of what is sent, which reads the same twin.
func TestAfCI_TheErrorOfTheBaseIsOnlyInAPersonsTerminal(t *testing.T) {
	for _, path := range []string{"Dockerfile", "app/main.go"} {
		for _, ci := range []string{"", "true"} {
			t.Run(path+" CI="+ci, func(t *testing.T) {
				f := newFakeCopy(path)
				f.baseErr = errors.New("Key (email)=(ann@shop.corp) already exists, hunter2-hunter2")
				var terminal bytes.Buffer
				e := checkEnv(t, &terminal)
				require.True(t, e.Redactor.Register("hunter2-hunter2"))
				e.Getenv = func(k string) string {
					if k == "CI" {
						return ci
					}
					return ""
				}
				out := runChangeCheck(context.Background(), e, f, f.m, checkOptions{command: "af ci",
					plan: everything(f.m, false), throwaway: true, fresh: true, attempts: defaultAttempts, cpus: 1})
				require.Len(t, notCompared(out.Run), 1)
				sent := slices.ContainsFunc(out.Run.Findings, func(f report.Finding) bool {
					return f.Rule == ruleNotCompared && strings.Contains(f.Detail, "the base could not be measured")
				})
				require.Equal(t, path == "app/main.go", sent)
				whole, err := json.Marshal(out.Run)
				require.NoError(t, err)
				require.NotContains(t, string(whole)+out.Run.Markdown(), "ann@")
				require.Equal(t, 1, strings.Count(terminal.String(), "The version before this change could not be measured"), "said once")
				require.Equal(t, ci == "", strings.Contains(terminal.String(), "ann@shop.corp"))
				require.NotContains(t, terminal.String(), "hunter2")
			})
		}
	}
}

// slowClock says that every part of the run took two hours.
type slowClock struct{ clock.Clock }

func (slowClock) Since(time.Time) time.Duration { return 2 * time.Hour }

// The base twin takes as long as this side did. When it would use up the time of the
// checks after it, only the comparison is left out.
func TestAfCI_NoTimeForABaseTwinIsSaid(t *testing.T) {
	for left, twins := range map[time.Duration]int{time.Hour: 0, 3 * time.Hour: 1} {
		f := newFakeCopy("Dockerfile")
		f.queries, f.baseQueries, f.records = asked(4), asked(4), true
		f.pages, f.basePages = pageOf(200, "1", 1), pageOf(200, "1", 1)
		e := checkEnv(t, &bytes.Buffer{})
		e.Clock = slowClock{e.Clock}
		ctx, cancel := context.WithTimeout(context.Background(), left)
		out := runChangeCheck(ctx, e, f, f.m, checkOptions{command: "af ci", plan: everything(f.m, false),
			throwaway: true, fresh: true, attempts: defaultAttempts, cpus: 1})
		cancel()
		require.Len(t, f.baseAsked, twins)
		require.Len(t, notCompared(out.Run), 1-twins)
		if twins == 0 {
			require.Contains(t, notCompared(out.Run)[0], "less time was left than this version took.")
			require.Contains(t, strings.Join(out.Run.Migration.RecordNotes, " "), "because less time was left than this version took.")
			require.NotContains(t, out.Run.Markdown(), "No lost record was found in")
			require.Empty(t, lostTables(out.Run))
			require.Empty(t, f.recordsAskFor, "no copy for the records either")
			_, not := pageNotes(out.Run)
			require.Equal(t, []string{pagesNotCompared + "The version before this change was not started, because less time was left than this version took."}, not)
		}
	}
}

// A clear difference stands under the answer as a question. A small one stays folded,
// and neither stops the merge.
func TestAfCI_AClearDifferenceIsAskedOnTheFirstScreen(t *testing.T) {
	const small = "SELECT * FROM items WHERE id = $1"
	f := newFakeCopy("app/main.go")
	f.queries, f.baseQueries = asked(400), asked(4)
	f.queries.Statements[small], f.baseQueries.Statements[small] = insights.Query{Text: small, Calls: 40}, insights.Query{Text: small, Calls: 4}
	run := onMachine(t, f, true, nil).Run
	require.Len(t, regressions(run), 2)
	for _, one := range regressions(run) {
		require.Equal(t, report.LevelWarn, one.Level)
	}
	first, folded, _ := strings.Cut(run.Markdown(), "<details>")
	require.Contains(t, first, "**Different from the base branch. Did you mean to?**")
	require.Contains(t, first, "400 now: SELECT \\* FROM orders")
	require.Contains(t, first, "1 question to answer")
	require.NotContains(t, first, "FROM items")
	require.Contains(t, folded, "FROM items")
	require.NotContains(t, folded, "FROM orders")

	f.queries, f.baseQueries = asked(40), asked(4)
	require.NotContains(t, onMachine(t, f, true, nil).Run.Markdown(), "Did you mean to?")
}

// Looking at an app that nobody uses takes ten seconds, so it is done only when a query ran
// more often. What the app asks by itself has to run more than twice as often.
func TestAfCI_WhatTheAppAsksByItselfIsLookedAtOnlyWhenItMatters(t *testing.T) {
	for name, c := range map[string]struct {
		now    int64
		idle   insights.Work
		err    error
		looked bool
		found  int
	}{
		"as often":        {40, asked(9), nil, false, 0},
		"more often":      {70, insights.Work{}, nil, true, 1},
		"by itself":       {70, asked(9), nil, true, 0},
		"nobody can tell": {70, insights.Work{}, errors.New("the counts are gone"), true, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeCopy("app/main.go")
			f.queries, f.baseQueries, f.idle, f.idleErr = asked(c.now), asked(40), c.idle, c.err
			run := onMachine(t, f, true, nil).Run
			require.Equal(t, c.looked, slices.Contains(f.reads, "idle"))
			require.Len(t, regressions(run), c.found)
			if c.err != nil {
				require.Len(t, notCompared(run), 1)
				require.Contains(t, notCompared(run)[0], "The queries could not be counted: the counts are gone.")
			}
		})
	}
}

// The crash report reads the same twin, also when no family asked for it.
func TestHeldBaseline_AsksOnlyOnce(t *testing.T) {
	reader := &fakeReader{baselineTwin: &env.BaselineTwin{Finish: "af down --branch x"}}
	held := &heldBaseline{changeReader: reader}
	var run report.Run
	held.ask(context.Background(), testEnv(), &run, env.BaselineTwinOptions{})
	require.Same(t, reader.baselineTwin, held.twin)
	require.Len(t, run.Notes, 1, "it is still up")
	require.Contains(t, run.Notes[0], "af down --branch x")
	reader.baselineTwin = &env.BaselineTwin{}
	held.ask(context.Background(), testEnv(), &run, env.BaselineTwinOptions{})
	require.NotSame(t, reader.baselineTwin, held.twin)

	failed := &heldBaseline{changeReader: &fakeReader{baselineErr: errors.New("no")}}
	failed.ask(context.Background(), testEnv(), &run, env.BaselineTwinOptions{})
	require.EqualError(t, failed.err, "no")
	require.Len(t, run.Notes, 1)
}

// Whoever can read the project reads the report of a CI run.
func TestAfCI_AValueInWhyQueriesWereNotCountedStaysOut(t *testing.T) {
	for _, onBase := range []bool{false, true} {
		f := newFakeCopy("Dockerfile")
		f.queries, f.baseQueries = asked(4), asked(4)
		if err := errors.New("Key (email)=(ann@shop.corp) already exists"); onBase {
			f.baseQueriesErr = err
		} else {
			f.queriesErr = err
		}
		e := checkEnv(t, &bytes.Buffer{})
		e.Getenv = func(k string) string { return map[string]string{"CI": "true"}[k] }
		out := runChangeCheck(context.Background(), e, f, f.m, checkOptions{command: "af ci",
			plan: everything(f.m, false), throwaway: true, fresh: true, attempts: defaultAttempts, cpus: 1})
		require.Len(t, notCompared(out.Run), 1)
		require.Contains(t, notCompared(out.Run)[0], "The queries could not be counted: ")
		require.NotContains(t, notCompared(out.Run)[0], "ann@")
	}
}
