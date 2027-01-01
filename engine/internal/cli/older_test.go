package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
)

func TestAfTest_OlderProblemsDoNotUseUpTheWarningLimit(t *testing.T) {
	ui := &uiinspect.Report{Verdict: "fail"}
	for i := range maxInterfaceWarnings + 1 {
		ui.Findings = append(ui.Findings, uiinspect.Finding{
			Kind: "dead_control", URL: fmt.Sprintf("/page%d", i), Severity: "defect",
			Before: &uiinspect.Answer{Before: uiinspect.BeforeSeen},
			Detail: "No response.", Reproduction: []string{"Press Pay"}, Fix: "Connect Pay.",
		})
	}
	ui.Findings = append(ui.Findings, uiinspect.Finding{Kind: "low_contrast", Severity: "advice", URL: "/cart"})
	fs := uiinspect.Findings(ui, nil, report.Configure(nil))
	out := &checked{Test: &env.TestReport{UI: ui, UIFindings: fs}, Run: report.Run{InterfaceInspected: true, Findings: fs}}
	var b bytes.Buffer
	e := checkEnv(t, &b)
	require.NoError(t, finishTest(e, nil, out))
	above, below, ok := strings.Cut(b.String(), "Older problems")
	require.True(t, ok, b.String())
	require.Contains(t, above, "Low contrast on /cart")
	require.NotContains(t, above, "Dead control")
	require.NotContains(t, above, "smaller finding")
	require.Equal(t, maxInterfaceWarnings+1, strings.Count(below, "Dead control"))
	require.Equal(t, maxInterfaceWarnings+1, strings.Count(below, "Press Pay"))
	require.Equal(t, maxInterfaceWarnings+1, strings.Count(below, "Connect Pay."))
	require.Contains(t, below, "Nothing failed, with 1 warning.")

	b.Reset()
	e.Out.Format = FormatJSON
	require.NoError(t, finishTest(e, nil, out))
	var doc testDocument
	require.NoError(t, json.Unmarshal(b.Bytes(), &doc))
	require.Len(t, doc.Findings, maxInterfaceWarnings+1)
	for i, f := range doc.Findings {
		require.True(t, f.Older)
		require.Equal(t, fs[i].Where, f.Where)
		require.Contains(t, f.Detail, "Press Pay")
		require.Equal(t, "Connect Pay.", f.Fix)
	}
	require.NotNil(t, doc.UI)
	require.Len(t, doc.UI.Findings, len(fs))
}

func TestOlderProblemsReachBothCommandsAndKeepTheExitCode(t *testing.T) {
	old := report.Finding{Rule: "ui.dead_control", Title: "Pay did nothing", Level: report.LevelWarn, Older: true, FromPage: true}
	fresh := report.Finding{Rule: "ui.blank_page", Title: "Empty cart", Level: report.LevelFail, FromPage: true}
	for _, fs := range [][]report.Finding{{old}, {old, fresh}, {fresh, old}} {
		forTest, forCI := newFakeCopy("app/main.go"), newFakeCopy("app/main.go")
		forTest.inspected, forCI.inspected = fs, fs
		printed, out, err := afTest(t, t.Context(), forTest, CheckOptions{})
		ci, ciErr := afCI(t, t.Context(), forCI)
		want := exitOf(nil)
		if len(fs) > 1 {
			want = exitOf(gateError(fresh))
			require.Error(t, err)
			require.Error(t, ciErr)
			require.Equal(t, report.MayMergeNo, out.Run.Answer().MayMerge)
			require.Equal(t, report.MayMergeNo, ci.Run.Answer().MayMerge)
		}
		require.Equal(t, want, exitOf(ciErr))
		require.Equal(t, want, exitOf(err))
		require.Contains(t, printed, "Pay did nothing")
		for name, body := range runOutputs(t, ci.Run) {
			require.Contains(t, body, "Pay did nothing", name)
			if name == "report JSON" || name == "terminal, "+string(FormatJSON) {
				var back report.Run
				require.NoError(t, json.Unmarshal([]byte(body), &back))
				require.Contains(t, back.Markdown(), "**Older problems**", name)
			} else {
				require.Contains(t, body, "**Older problems**", name)
			}
		}
	}
}

func TestOlderProblemSurvivesAStoppedTask(t *testing.T) {
	var b bytes.Buffer
	e := checkEnv(t, &b)
	e.Out.Format = FormatJSON
	out := &checked{TestErr: context.Canceled, clean: cleanerFor(e), Run: report.Run{InterfaceInspected: true, Findings: []report.Finding{
		{Rule: "ui.dead_control", Level: report.LevelWarn, Older: true, Title: "Pay did nothing"},
	}}}
	err := finishTest(e, nil, out)
	require.Error(t, err)
	require.Equal(t, exitOf(context.Canceled), exitOf(err))
	require.True(t, json.Valid(b.Bytes()))
	require.Contains(t, b.String(), "Pay did nothing")
	require.Contains(t, b.String(), context.Canceled.Error())
}

// One harmless change to the manifest got 29 problems to fix and "Not ready to merge".
// Nobody had looked whether they were there before. It is no pass either.
func TestAProblemNobodyComparedIsNeitherReadyNorTheChangesOwn(t *testing.T) {
	const tell, not = "### Antifailure: Could not tell if this is ready to merge", "### Antifailure: Not ready to merge"
	uncompared, taskFailed, checkFailed := gateError(report.Finding{Rule: "ui.x", NotChecked: true}),
		aferrors.Coded(aferrors.AFAGT002, "workflow", "buy"), gateError(report.Finding{Rule: "ui.x"})
	require.NotEqual(t, exitOf(uncompared), exitOf(checkFailed))
	defect := func(kind, page string) uiinspect.Finding {
		return uiinspect.Finding{Kind: kind, URL: page, Severity: "defect", Detail: "Seen."}
	}
	looks, broken := defect("low_contrast", "/a"), defect("dead_control", "/b")
	many := []uiinspect.Finding{}
	for i := range 29 {
		many = append(many, defect([]string{"low_contrast", "dead_control"}[i%2], fmt.Sprintf("/page%d", i)))
	}
	for _, reason := range []string{
		"the change touches the manifest, antifailure.yaml",
		"the test data is not the same: the seed as it is now fills public.users differently than before the change",
		"nobody can tell whether the test data is the same: the old seed did not run",
	} {
		for name, c := range map[string]struct {
			found       []uiinspect.Finding
			task        string
			other       []report.Finding
			first, says string
			exit        error
		}{
			"looks wrong":            {found: []uiinspect.Finding{looks}, first: tell, says: "1 problem was found, and nobody knows whether this change made it. This is not a pass.", exit: uncompared},
			"does not work":          {found: []uiinspect.Finding{broken}, first: tell, says: "1 problem was found, and nobody knows whether this change made it. This is not a pass.", exit: uncompared},
			"many":                   {found: many, first: tell, says: "29 problems were found, and nobody knows whether this change made them. This is not a pass.", exit: uncompared},
			"many and a failed task": {found: many, task: report.VerdictFail, first: not, says: "1 task failed.", exit: taskFailed},
			"many and a known one": {found: many, other: []report.Finding{{Rule: "ui.page_lost", Level: report.LevelFail, Title: "Gone"}},
				first: not, says: "1 problem to fix.", exit: checkFailed},
		} {
			t.Run(name+", "+reason, func(t *testing.T) {
				ui := &uiinspect.Report{Verdict: "fail", NotCompared: reason, Findings: c.found}
				run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "buy", Verdict: report.VerdictPass}}}
				if c.task != "" {
					run.Workflows[0].Verdict = c.task
				}
				fs := uiinspect.Findings(ui, nil, report.Configure(nil))
				run.Findings = append(interfaceResult{report: ui, findings: fs}.apply(withRedactor(), &run, nil), c.other...)
				require.Equal(t, exitOf(c.exit), exitOf(ciExit(run)))
				require.NotZero(t, exitOf(ciExit(run)))

				comment := run.Comment()
				lines := strings.Split(comment[strings.Index(comment, "### "):], "\n")
				require.Equal(t, c.first, lines[0])
				require.Equal(t, c.says, lines[2])
				above, _, _ := strings.Cut(comment, "<details>")
				require.Equal(t, 1, strings.Count(comment, report.AsText(reason)), "the reason is said once")
				problems, open, ok := strings.Cut(above, "**Could not be checked")
				require.True(t, ok, above)
				require.NotContains(t, problems, "ui.low_contrast")
				require.NotContains(t, problems, "ui.dead_control")
				require.Contains(t, open, report.AsText(reason))
				require.Equal(t, len(c.found), strings.Count(open, "Nobody knows whether this change made it"))
				require.NotContains(t, comment, "Older problems")

				var b bytes.Buffer
				e := checkEnv(t, &b)
				rep := &env.TestReport{UI: ui, UIFindings: fs}
				if c.task != "" {
					rep.Failed, rep.Results = 1, []env.WorkflowResult{{Workflow: "buy"}}
					rep.Results[0].Outcome.Verdict = report.VerdictFail
				}
				err := finishTest(e, nil, &checked{Test: rep, Run: run})
				require.Equal(t, exitOf(c.exit), exitOf(err), "af test ends as af ci does")
				printed := unwrapped(b.String())
				require.Equal(t, 1, strings.Count(printed, reason))
				_, shown, _ := strings.Cut(printed, "Interface")
				require.NotContains(t, shown, SymbolFail+" ", "none of them is known to be the change's")
			})
		}
	}
}

// Each thing the two sides can show, from the runner's answer to the first line and the exit
// code. A page that moves now and then made a changed comment "not ready".
func TestWhatShowsNowAndThenIsAWarningWhenItOnlyLooksWrong(t *testing.T) {
	const (
		ready, tell, not = "Ready to merge", "Could not tell if this is ready to merge", "Not ready to merge"
		once             = "it showed in 1 of 2 more looks at this change and in 0 of 4 looks at the target branch"
		never            = "it showed in 0 of 2 more looks at this change and in 0 of 2 looks at the target branch"
	)
	fails := gateError(report.Finding{Rule: "ui.x"})
	for name, c := range map[string]struct {
		kind, answer, why, first string
		level                    report.Level
		exit                     error
	}{
		"looks wrong, once here":           {"layout_shift", "no answer", once, ready, report.LevelWarn, nil},
		"looks wrong, not again":           {"layout_shift", "no answer", never, ready, report.LevelWarn, nil},
		"looks wrong, both times here":     {"layout_shift", "not seen", "it was looked for twice", not, report.LevelFail, fails},
		"looks wrong, on the target too":   {"layout_shift", "seen", "", ready, report.LevelWarn, nil},
		"does not work, once here":         {"dead_control", "not seen", "it was looked for four times", not, report.LevelFail, fails},
		"does not work, not again":         {"dead_control", "no answer", "it did not show again", tell, report.LevelWarn, nil},
		"does not work, both times here":   {"dead_control", "not seen", "it was looked for twice", not, report.LevelFail, fails},
		"does not work, on the target too": {"dead_control", "seen", "", ready, report.LevelWarn, nil},
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{"answers": []map[string]string{{"key": "0", "answer": c.answer, "why": c.why}}})
			require.NoError(t, err)
			answer := uiinspect.DecodeAnswers(raw)["0"]
			ui := &uiinspect.Report{Verdict: "fail", Findings: []uiinspect.Finding{{Kind: c.kind, URL: "/a", Severity: "defect", Detail: "Seen.", Before: &answer}}}
			fs := uiinspect.Findings(ui, nil, report.Configure(nil))
			require.Len(t, fs, 1)
			require.Equal(t, c.level, fs[0].Level)
			require.Equal(t, c.answer == "seen", fs[0].Older)
			run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "buy", Verdict: report.VerdictPass}}}
			run.Findings = interfaceResult{report: ui, findings: fs}.apply(withRedactor(), &run, nil)
			comment := run.Comment()
			require.Contains(t, comment, "### Antifailure: "+c.first+"\n")
			require.Contains(t, comment, c.why)
			require.Equal(t, c.level == report.LevelFail, strings.Contains(comment, "It is new"))
			require.Equal(t, c.why == once || c.why == never, strings.Contains(comment, "A warning is worth a look and does not fail the check. This change is not always its cause."))
			require.NotContains(t, comment, "real finding about this change")
			require.Equal(t, exitOf(c.exit), exitOf(ciExit(run)))
			var b bytes.Buffer
			require.Equal(t, exitOf(c.exit), exitOf(finishTest(checkEnv(t, &b), nil, &checked{Test: &env.TestReport{UI: ui, UIFindings: fs}, Run: run})))
			require.Contains(t, unwrapped(b.String()), c.why)
		})
	}
}

// A wrong answer that the change takes is no problem as long as nobody saw the version
// before it refuse the same one. So a run without a comparison ends as if none was taken.
func TestATakenWrongAnswerNobodyComparedChangesNoResult(t *testing.T) {
	taken := []uiinspect.Finding{{Kind: uiinspect.NoLongerRefused, URL: "/new", Severity: "defect", Detail: "Seen."}}
	result := func(ui *uiinspect.Report, unknown bool) (string, string, aferrors.ExitCode) {
		if unknown {
			ui.WasRefused(0, uiinspect.Answer{Before: uiinspect.BeforeUnknown, Why: "it did not start"})
		}
		fs := uiinspect.Findings(ui, nil, report.Configure(nil))
		run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "buy", Verdict: report.VerdictPass}}}
		run.Findings = interfaceResult{report: ui, findings: fs}.apply(withRedactor(), &run, nil)
		raw, err := json.Marshal(run)
		require.NoError(t, err)
		return run.Comment(), string(raw), exitOf(ciExit(run))
	}
	for name, unknown := range map[string]bool{"not asked": false, "no answer": true} {
		t.Run(name, func(t *testing.T) {
			comment, raw, exit := result(&uiinspect.Report{Verdict: "pass", Taken: taken}, unknown)
			plain, plainRaw, plainExit := result(&uiinspect.Report{Verdict: "pass"}, false)
			require.Equal(t, plain, comment)
			require.Equal(t, plainRaw, raw)
			require.Equal(t, plainExit, exit)
			require.Zero(t, exit)
			require.Contains(t, comment, "### Antifailure: Ready to merge")
			require.NotContains(t, comment, "Could not be checked")
		})
	}
	refused := &uiinspect.Report{Verdict: "pass", Taken: taken}
	refused.WasRefused(0, uiinspect.Answer{Before: uiinspect.BeforeNotSeen})
	comment, _, exit := result(refused, false)
	require.Contains(t, comment, "### Antifailure: Not ready to merge")
	require.NotZero(t, exit)
}

// Something seen once is not new for a wrong answer, and a page that moves now and then
// beside it takes nothing from one that was refused twice.
func TestAWrongAnswerIsNewOnlyWhenItWasRefusedEachTime(t *testing.T) {
	const once = "it showed in 1 of 2 more looks at this change and in 0 of 4 looks at the target branch"
	const refused = `the version before this change refused it and said "Enter a valid email address"`
	result := func(answer, why string) (map[string]report.Level, string, aferrors.ExitCode) {
		raw, err := json.Marshal(map[string]any{"answers": []map[string]string{
			{"key": "moves", "answer": "no answer", "why": once}, {"key": "0", "answer": answer, "why": why}}})
		require.NoError(t, err)
		answers := uiinspect.DecodeAnswers(raw)
		moves := answers["moves"]
		ui := &uiinspect.Report{Verdict: "fail", Findings: []uiinspect.Finding{{Kind: "layout_shift", URL: "/a", Severity: "defect", Detail: "Seen.", Before: &moves}},
			Taken: []uiinspect.Finding{{Kind: uiinspect.NoLongerRefused, URL: "/new", Severity: "defect", Detail: "It was taken."}}}
		ui.WasRefused(0, answers["0"])
		fs := uiinspect.Findings(ui, nil, report.Configure(nil))
		levels := map[string]report.Level{}
		for _, f := range fs {
			levels[f.Rule] = f.Level
			require.False(t, f.NotChecked, f.Rule)
		}
		run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "buy", Verdict: report.VerdictPass}}}
		run.Findings = interfaceResult{report: ui, findings: fs}.apply(withRedactor(), &run, nil)
		return levels, run.Comment(), exitOf(ciExit(run))
	}
	for _, why := range []string{once, "it was not seen to refuse it or to take it"} {
		levels, comment, exit := result("no answer", why)
		require.Equal(t, map[string]report.Level{"ui.layout_shift": report.LevelWarn}, levels)
		require.Contains(t, comment, "### Antifailure: Ready to merge\n")
		require.NotContains(t, comment, "It was taken.")
		require.Zero(t, exit)
	}
	levels, comment, exit := result("not seen", refused)
	require.Equal(t, map[string]report.Level{"ui.layout_shift": report.LevelWarn, "ui.no_longer_refused": report.LevelFail}, levels)
	require.Contains(t, comment, "### Antifailure: Not ready to merge\n")
	require.Contains(t, comment, "It was taken. It is new: "+report.AsText(refused))
	require.Contains(t, comment, "1 problem to fix.")
	require.Equal(t, exitOf(gateError(report.Finding{Rule: "ui.x"})), exit)
}
