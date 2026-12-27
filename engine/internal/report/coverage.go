package report

import (
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/coverage"
)

// RuleRouteCoverage is the rule a route coverage shortfall is reported under. It
// is also the name a reader greps for, and the manifest key that decides what it
// does is policy.coverage, which is why the two read alike.
const RuleRouteCoverage = "route_coverage_below_minimum"

// CoverageFindings turns a coverage report into the finding that says the run
// fell short of the minimum the manifest asks for, or nil when there is nothing
// to say.
//
// Nothing is raised without a minimum. A project that has not asked for one gets
// the coverage section in its report and no finding, because a share of routes
// is only a claim about the application once somebody has said what share they
// expect a run to reach. An empty inventory is nil too: zero routes is not a
// fraction of anything, and the coverage section already says the framework was
// not recognised. A ratio equal to the minimum passes, and the comparison is
// strict, so a run that exercised exactly the share asked for is not failed for
// it.
//
// The level is the policy's, so a fail finding fails the run's verdict the way
// every other fail finding does, and an ignore level drops it here while the
// section is still shown.
func CoverageFindings(c *coverage.Report, p Policy) []Finding {
	if c == nil || c.Total == 0 || p.Coverage == LevelIgnore || p.CoverageMinRatio <= 0 {
		return nil
	}
	if c.Ratio >= p.CoverageMinRatio {
		return nil
	}
	return []Finding{{
		Rule:  RuleRouteCoverage,
		Level: p.Coverage,
		Title: "Route coverage is below the minimum",
		Detail: fmt.Sprintf(
			"%d of %d routes were exercised (%s%%), under the %s%% the manifest asks for. "+
				"%d routes were not reached by any workflow, exploration, load run or cron fire.",
			c.Exercised, c.Total, percentWord(c.Ratio), percentWord(p.CoverageMinRatio), c.Untouched),
		Fix:   "Add a workflow for the routes listed under Not exercised, or run `af coverage --draft` to draft stubs for them.",
		Count: c.Untouched,
	}}
}

// CoverageUnfinished is the check of a minimum that had nothing to measure. The project
// asked for a share, and with no route in the service that is opened there is none. That
// is no pass and no failure. Without a minimum nobody asked, and the note in the
// coverage section says enough.
func CoverageUnfinished(c *coverage.Report, p Policy) []Unfinished {
	if c == nil || c.Total > 0 || p.Coverage == LevelIgnore || p.CoverageMinRatio <= 0 {
		return nil
	}
	return []Unfinished{{Check: fmt.Sprintf(
		"The minimum share of routes (%s%%) could not be checked, because no route was found in the service the workflows open",
		percentWord(p.CoverageMinRatio))}}
}

// percentWord prints a fraction as a percentage with one decimal place, and drops
// the decimal when it is zero. Rounding to a whole number would print 59.6 as
// "60" beside a minimum of "60", and a reader would ask why the run was failed.
func percentWord(r float64) string {
	s := fmt.Sprintf("%.1f", r*100)
	return strings.TrimSuffix(s, ".0")
}
