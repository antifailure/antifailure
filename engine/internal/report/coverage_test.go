package report_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// coverageAt is a report that exercised exercised of total routes, with the
// ratio computed the way coverage.Compute computes it.
func coverageAt(exercised, total int) *coverage.Report {
	c := &coverage.Report{Total: total, Exercised: exercised, Untouched: total - exercised}
	if total > 0 {
		c.Ratio = float64(exercised) / float64(total)
	}
	return c
}

func policyWith(level report.Level, minRatio float64) report.Policy {
	p := report.Configure(nil)
	p.Coverage = level
	p.CoverageMinRatio = minRatio
	return p
}

func TestCoverageFindings_BelowTheMinimumAtWarnIsAWarning(t *testing.T) {
	t.Parallel()
	fs := report.CoverageFindings(coverageAt(2, 5), policyWith(report.LevelWarn, 0.6))
	require.Len(t, fs, 1)
	f := fs[0]
	require.Equal(t, "route_coverage_below_minimum", f.Rule)
	require.Equal(t, report.LevelWarn, f.Level)
	require.Equal(t, "Route coverage is below the minimum", f.Title)
	require.Contains(t, f.Detail, "2 of 5 routes were exercised (40%)")
	require.Contains(t, f.Detail, "under the 60% antifailure.yaml asks for")
	require.Contains(t, f.Detail, "3 routes were not reached")
	require.Equal(t, 3, f.Count)
	require.NotEmpty(t, f.Fix)
}

func TestCoverageFindings_BelowTheMinimumAtFailIsAFailure(t *testing.T) {
	t.Parallel()
	fs := report.CoverageFindings(coverageAt(1, 4), policyWith(report.LevelFail, 0.5))
	require.Len(t, fs, 1)
	require.Equal(t, report.LevelFail, fs[0].Level)
}

func TestCoverageFindings_IgnoreDropsTheFinding(t *testing.T) {
	t.Parallel()
	require.Nil(t, report.CoverageFindings(coverageAt(1, 4), policyWith(report.LevelIgnore, 0.5)))
}

func TestCoverageFindings_NoMinimumNeverRaisesAnything(t *testing.T) {
	t.Parallel()
	// A project that has not asked for a minimum sees the section and no
	// finding, whatever its level says.
	require.Nil(t, report.CoverageFindings(coverageAt(0, 40), policyWith(report.LevelFail, 0)))
	require.Nil(t, report.CoverageFindings(coverageAt(0, 40), report.Configure(nil)))
}

func TestCoverageFindings_EmptyInventoryIsNotAFraction(t *testing.T) {
	t.Parallel()
	require.Nil(t, report.CoverageFindings(coverageAt(0, 0), policyWith(report.LevelFail, 0.6)))
}

func TestCoverageFindings_NilReportIsNothing(t *testing.T) {
	t.Parallel()
	require.Nil(t, report.CoverageFindings(nil, policyWith(report.LevelFail, 0.6)))
}

func TestCoverageFindings_ARatioEqualToTheMinimumPasses(t *testing.T) {
	t.Parallel()
	// Three of five is exactly 0.6, so the comparison has to be strict or a run
	// that met the minimum would be failed for meeting it.
	require.Nil(t, report.CoverageFindings(coverageAt(3, 5), policyWith(report.LevelFail, 0.6)))
	require.Len(t, report.CoverageFindings(coverageAt(2, 5), policyWith(report.LevelFail, 0.6)), 1)
}

func TestCoverageFindings_ADecimalPercentageIsNotRoundedIntoAFalsePass(t *testing.T) {
	t.Parallel()
	// 59.6 percent is below a 60 percent minimum. Rounding it to a whole number
	// would print "60" beside "60" and make the finding look wrong.
	fs := report.CoverageFindings(coverageAt(149, 250), policyWith(report.LevelWarn, 0.6))
	require.Len(t, fs, 1)
	require.Contains(t, fs[0].Detail, "(59.6%)")
}

func TestVerdict_AFailingCoverageFindingFailsTheRun(t *testing.T) {
	t.Parallel()
	fs := report.CoverageFindings(coverageAt(1, 10), policyWith(report.LevelFail, 0.6))
	r := run(report.Workflow{Name: "checkout", Verdict: "pass"})
	r.Findings = fs
	require.Equal(t, report.VerdictFail, r.Verdict())
}

func TestVerdict_AWarningCoverageFindingDoesNotFailTheRun(t *testing.T) {
	t.Parallel()
	fs := report.CoverageFindings(coverageAt(1, 10), policyWith(report.LevelWarn, 0.6))
	r := run(report.Workflow{Name: "checkout", Verdict: "pass"})
	r.Findings = fs
	require.Equal(t, report.VerdictWarn, r.Verdict())
	require.NotEqual(t, report.VerdictFail, r.Verdict())
}

func TestMarkdown_CoverageSectionFollowsTheWorkflowTable(t *testing.T) {
	t.Parallel()
	r := run(report.Workflow{Name: "checkout", Verdict: "pass"})
	r.Coverage = coverageAt(1, 10)
	body := r.Markdown()
	require.Contains(t, body, "## Route coverage")
	require.Less(t, strings.Index(body, "`checkout`"), strings.Index(body, "## Route coverage"))

	bare := run(report.Workflow{Name: "checkout", Verdict: "pass"})
	require.NotContains(t, bare.Markdown(), "## Route coverage")
}
