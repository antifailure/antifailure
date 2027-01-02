package uiinspect

import (
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// lookedAt opens the name of a page this inspection read from end to end.
const lookedAt = "ui:"

// History is each finding of the inspection under a name that stays the same
// between runs, and the pages whose inspection was finished.
//
// The name is the kind of finding, the page, the control and the condition. A
// report.Finding has only the first two, and two broken buttons on one page are
// two problems. So are two on the same page of two web services, and each service
// answers only for the pages that were read in it.
func History(r *Report, cfg *schema.UI, policy report.Policy) (checks []report.HistoryCheck, looked []string) {
	if r == nil {
		return nil, nil
	}
	checks, looked = historyOf(r, cfg, policy)
	for _, other := range r.Also {
		c, l := History(other, cfg, policy)
		checks, looked = append(checks, c...), append(looked, l...)
	}
	return checks, looked
}

func historyOf(r *Report, cfg *schema.UI, policy report.Policy) (checks []report.HistoryCheck, looked []string) {
	if r.Verdict != "pass" && r.Verdict != "fail" {
		return nil, nil
	}
	// The first service has no name, so a project with one keeps the names it had.
	at, before := lookedAt, ""
	if r.Service != "" {
		at, before = lookedAt+r.Service+":", r.Service+" "
	}
	for _, page := range r.Inspected {
		looked = append(looked, at+page)
	}
	var rules []schema.UIIgnore
	if cfg != nil {
		rules = cfg.Ignore
	}
	kept, known := Ignored(r.Findings, rules)
	row := func(f Finding) report.HistoryCheck {
		place := before + f.URL
		if f.Control != "" {
			place += ` "` + f.Control + `"`
		}
		scope := at + f.URL
		if !foundEveryTime(f) {
			scope = ""
		}
		rule := RulePrefix + f.Kind
		name := []string{rule, f.URL, report.SteadyWords(f.Control), f.Condition}
		if r.Service != "" {
			name = append(name, r.Service)
		}
		return report.HistoryCheck{
			Key:  report.HistoryKey("finding", name...),
			Kind: "finding", Name: rule, Place: place, Title: TitleIn(r.Service, Title(f)), NewScope: scope, GoneScope: scope,
		}
	}
	// The page was read and the finding is still on it. Without a row its
	// absence would say that somebody repaired it.
	silenced := func(f Finding, reason string) {
		c := row(f)
		c.Result, c.Reason = "none", reason
		checks = append(checks, c)
	}
	one := *r
	// What the report says, so that what is known of the past is found again beside it.
	found, place := told(r, kept, policy)
	for i, f := range kept {
		// Asked of Findings one at a time, so the level is the one the report has.
		one.Findings = []Finding{f}
		made := Findings(&one, cfg, policy)
		if len(made) == 0 || report.HistoryResult(made[0].Level) == "" {
			silenced(f, "policy.ui is set to ignore")
			continue
		}
		c := row(f)
		of := made[0]
		if place[i] >= 0 {
			of = found[place[i]]
		}
		of.Title = TitleIn(r.Service, of.Title)
		c.Result, c.Of = report.HistoryResult(made[0].Level), &of
		if made[0].Older {
			// History needs the same key and result to tell when the problem goes away.
			c.Title = "Older problem. " + c.Title
		}
		checks = append(checks, c)
	}
	for _, f := range known {
		silenced(f, "accepted under ui.ignore")
	}
	return checks, looked
}

// foundEveryTime is false for what a finished inspection of the same page can
// miss: what only a simulated user or a longer walk came upon, what needs a
// control to be pressed while something is failing, because only some controls
// are, a page as it is after a press, which the next map may not reach, and what
// is said once for several pages.
func foundEveryTime(f Finding) bool {
	_, walk := f.Measured["walk"]
	_, several := f.Measured["pages"]
	pressed := slices.ContainsFunc(f.Reproduction, func(step string) bool { return strings.HasPrefix(step, "Press ") })
	// Tried from three pages at most, after everything else.
	leaving := f.Kind == "still_signed_in"
	return !walk && !several && !pressed && !leaving && f.Users == nil && f.Condition == ""
}
