package report_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/report/reporttest"
)

// The comment and the data are two readings of one answer. Each case is also
// rendered, so that neither can change alone.
func TestAnswer_SaysWhatTheCommentSays(t *testing.T) {
	t.Parallel()
	pass := []report.Workflow{{Name: "sign-up", Verdict: report.VerdictPass}}
	for name, c := range map[string]struct {
		run      report.Run
		mayMerge string
		because  string
		gaps     []string
	}{
		"ready": {report.Run{Declared: 1, Workflows: pass}, report.MayMergeYes, "All 1 tasks passed.", nil},
		"not ready": {report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "pay", Verdict: report.VerdictFail}}},
			report.MayMergeNo, "1 task failed.", nil},
		"a check unrun": {report.Run{Declared: 1, Workflows: pass, Unfinished: []report.Unfinished{{Check: "access", Reason: "why"}}},
			report.MayMergeUnknown, "Some checks have no answer. This is not a pass.", []string{"unfinished access"}},
		"refused": {report.Run{Skipped: "a fork that nobody approved"},
			report.MayMergeUnknown, "Nothing was checked. This is not a pass.", []string{"skipped "}},
		"nothing needed": {report.Run{Skipped: report.NothingNeeded + " This change touches only documentation."},
			report.MayMergeUnknown, "Nothing in this change can reach your app, so nothing was checked. This is not a pass.",
			[]string{"skipped "}},
		"only the project's checks": {report.Run{Skipped: report.OnlyYourChecks + " This change touches only documentation."},
			report.MayMergeUnknown, "Only the project's own checks ran, because nothing in this change can reach your app. Your app was not checked, so this is not a pass.",
			[]string{"skipped "}},
		"not started": {report.Run{Declared: 1, Stopped: "a migration failed"},
			report.MayMergeUnknown, "The app copy did not start. This is not a pass.", []string{"stopped ", "workflows never ran "}},
		"two workflows with no answer": {report.Run{Declared: 3, Workflows: append([]report.Workflow{
			{Name: "a", Verdict: report.VerdictBlocked, Detail: "x"}, {Name: "b", Verdict: report.VerdictBlocked, Detail: "x"}}, pass...)},
			report.MayMergeUnknown, "Some checks have no answer. This is not a pass.", []string{"workflow a", "workflow b"}},
		"a normal limit": {report.Run{Declared: 1, Workflows: pass, Notes: []string{"no baseline, so query counts are not compared"}},
			report.MayMergeYes, "All 1 tasks passed.", nil},
	} {
		got := c.run.Answer()
		require.Equal(t, c.mayMerge, got.MayMerge, name)
		require.Contains(t, c.run.Markdown(), got.Says, name)
		require.Equal(t, c.because, got.Because, name)
		var gaps []string
		for _, g := range got.Gaps {
			require.NotEmpty(t, g.Says, name)
			gaps = append(gaps, g.Kind+" "+g.Name)
		}
		require.Equal(t, c.gaps, gaps, name)
	}
}

// The fixed fields quote nothing, whatever the run holds. Name and Reason are
// what the run carries, not escaped and not cut, so that a caller can still find a
// secret in them.
func TestAnswer_QuotesNothingOutsideNameAndReason(t *testing.T) {
	t.Parallel()
	planted := "sk_" + "live_*planted*_[x] " + strings.Repeat("y", 600)
	model := reporttest.Full()
	model.Skipped, model.Stopped = "", ""
	model.Workflows[0].Verdict, model.Checks[0].Verdict = report.VerdictBlocked, report.VerdictBlocked
	model.Findings[0].Rule = "unevaluated"
	count, carried := len(reporttest.Texts(&model)), 0
	for i := range count {
		run := reporttest.Full()
		run.Skipped, run.Stopped = "", ""
		run.Workflows[0].Verdict, run.Checks[0].Verdict = report.VerdictBlocked, report.VerdictBlocked
		run.Findings[0].Rule = "unevaluated"
		text := reporttest.Texts(&run)[i]
		text.Set(planted)
		got := run.Answer()
		require.NotContains(t, got.MayMerge+got.Says+got.Because, "planted", text.Path)
		for _, g := range got.Gaps {
			require.NotContains(t, g.Kind+g.Says, "planted", text.Path)
			for _, raw := range []string{g.Name, g.Reason} {
				if strings.Contains(raw, "planted") {
					require.Contains(t, raw, planted, "%s was escaped or cut", text.Path)
					carried++
				}
			}
		}
	}
	require.Greater(t, carried, 12, "the reasons did not come through at all")
}

func TestMissingDeliveryEvidence(t *testing.T) {
	run := report.Run{Checks: []report.Check{{Name: "queue", Verdict: report.VerdictBlocked, DeliveryRequired: true}}}
	require.NotContains(t, run.Headline(), "could not be run")
	require.Contains(t, run.Headline(), "project-written")
	require.Contains(t, run.Answer().Gaps[0].Says, "project-written")
}
