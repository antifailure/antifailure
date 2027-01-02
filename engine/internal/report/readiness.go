package report

import (
	"fmt"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/explore"
)

// readiness is the answer a pull request comment opens with.
//
// It is not Verdict. Verdict decides the exit status, and by default it says fail
// for a run that looked at nothing, because that run must not go green. A person
// reading the comment has to be told which of the two happened: a check that
// failed is something to fix in the change, and a check that did not run is not.
type readiness string

const (
	adapterReady readiness = "Merge checks rely on adapter-reported effects"
	ready        readiness = "Ready to merge"
	notReady     readiness = "Not ready to merge"
	couldNotTell readiness = "Could not tell if this is ready to merge"
)

// readiness never says ready while something the run set out to check has no
// answer, whatever the policy let through. A project that sets
// workflows_unverified to warn has accepted the gap, and has not closed it.
func (r Run) readiness() readiness {
	switch {
	case r.Skipped != "":
		return couldNotTell
	case r.blockers() > 0:
		return notReady
	case slices.ContainsFunc(r.openGaps(), func(g gap) bool { return !g.expected() }):
		return couldNotTell
	}
	return ready
}

// Recommendation qualifies the human headline without changing the three
// readiness values that callers of Answer use.
func (r Run) Recommendation() string { return r.heading(r.readiness()) }

func (r Run) heading(answer readiness) string {
	if answer == ready && r.hasAdapterEvidence() {
		return string(adapterReady)
	}
	return string(answer)
}

func (r Run) hasAdapterEvidence() bool {
	return slices.ContainsFunc(r.Checks, func(c Check) bool { return c.AdapterReported })
}

// nothingNeeded reports a run that needed no check. A run that was refused, that
// stopped, or that has a result of its own is judged by that instead, whatever
// the field says.
func (r Run) nothingNeeded() bool {
	return r.NothingToCheck != "" && r.Skipped == "" && r.Stopped == "" &&
		r.Declared == 0 && len(r.Workflows)+len(r.Checks) == 0
}

// openGaps is gaps without the one that says no workflow ran, on a run that
// needed none. Every other gap still counts.
func (r Run) openGaps() []gap {
	return slices.DeleteFunc(r.gaps(), func(g gap) bool {
		return g.kind == gapNoWorkflow && r.nothingNeeded()
	})
}

// blockers counts what was looked at and found wrong, and stops the merge.
func (r Run) blockers() int {
	return len(r.workflowsWith(VerdictFail)) + r.InvariantsViolated() + len(r.findingsAt(LevelFail, false))
}

// because is the sentence under the answer.
func (r Run) because(answer readiness) string {
	switch answer {
	case ready:
		if slices.Contains(r.Notes, VisitorLimit) {
			return r.Headline() + " The page checks covered visitors only."
		}
		return r.Headline()
	case notReady:
		if r.ReplayCommand != "" && r.ReplaySummary != "" {
			return prose(r.ReplaySummary)
		}
		var parts []string
		if n := len(r.workflowsWith(VerdictFail)); n > 0 {
			parts = append(parts, plural(n, "task", "tasks")+" failed")
		}
		if n := r.blockingChecks(); n > 0 {
			parts = append(parts, plural(n, "check", "checks")+" failed")
		}
		if n := r.InvariantsViolated(); n > 0 {
			parts = append(parts, plural(n, "data rule", "data rules")+" did not hold")
		}
		if n := r.otherProblems(); n > 0 {
			noun := []string{"problem", "problems"}
			if len(parts) > 0 {
				noun = []string{"other problem", "other problems"}
			}
			parts = append(parts, plural(n, noun[0], noun[1])+" to fix")
		}
		return strings.TrimSpace(andList(parts) + ". " + r.EvidenceSource())
	}
	const notAPass = " This is not a pass."
	if r.Stopped != "" {
		return "The app copy did not start." + notAPass
	}
	switch r.Verdict() {
	case VerdictBlocked, VerdictUnverified, VerdictFail:
		return r.Headline() + notAPass
	}
	// A warning or a flaky workflow outranks a gap in Verdict, so its headline
	// says nothing about the gap.
	if n := r.allowedChecks(); n > 0 {
		return checksAllowed(n) + ", and some checks have no answer." + notAPass
	}
	return "Nothing failed, but some checks have no answer." + notAPass
}

// blockingChecks counts the failed checks that stop the merge. One finding stands
// for all of them, so counting findings made one problem out of six failed checks.
func (r Run) blockingChecks() int {
	if !slices.ContainsFunc(r.findingsAt(LevelFail, false), isCheckFailed) {
		return 0
	}
	return r.checksWith(VerdictFail)
}

// allowedChecks counts the failed checks that the policy lets through.
func (r Run) allowedChecks() int { return r.checksWith(VerdictFail) - r.blockingChecks() }

// checksAllowed says that checks failed in a run that does not fail for them.
func checksAllowed(n int) string {
	return plural(n, "check", "checks") + " failed, which policy.check_failed allows"
}

// otherProblems counts the findings that stop the merge, without the one that
// stands for checks which are counted by themselves.
func (r Run) otherProblems() int {
	n := len(r.findingsAt(LevelFail, false))
	if r.blockingChecks() > 0 {
		n--
	}
	return n
}

// otherWarnings is the warnings without the one that stands for failed checks,
// which are counted by themselves.
func (r Run) otherWarnings() []Finding {
	if r.allowedChecks() == 0 {
		return r.warnings()
	}
	return slices.DeleteFunc(r.warnings(), isCheckFailed)
}

// withWarnings ends a sentence with the warnings. A question is no warning and is
// asked above the fold, so a run can have the verdict warn and none to count.
func (r Run) withWarnings() string {
	n := len(r.otherWarnings())
	switch {
	case n == 0:
		return "."
	case n < len(r.warnings()):
		return ", with " + plural(n, "other warning", "other warnings") + "."
	}
	return ", with " + plural(n, "warning", "warnings") + "."
}

func isCheckFailed(f Finding) bool { return f.Rule == ruleCheckFailed }

func (r Run) workflowsWith(verdict string) []Workflow {
	var out []Workflow
	for _, w := range r.Workflows {
		if read(w.Verdict) == verdict {
			out = append(out, w)
		}
	}
	return out
}

// findingsAt is the findings at one level, split into the ones that found
// something wrong and the ones that could not look.
func (r Run) findingsAt(level Level, unlooked bool) []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if f.Level == level && couldNotLook(f) == unlooked {
			out = append(out, f)
		}
	}
	return out
}

// notCompared counts the problems on the pages that would stop the merge and that
// nobody looked for on the target branch.
func (r Run) notCompared() int {
	n := 0
	for _, f := range r.findingsAt(LevelFail, true) {
		if f.NotChecked && strings.HasPrefix(f.Rule, "ui.") {
			n++
		}
	}
	return n
}

// tally is the one line of counts: what was checked and how it came out, what was
// meant to run and did not, and what a healthy run leaves out as well. The last
// two are kept apart. A run where every check finished used to say that five
// things were not checked, on every pull request, and nobody reads a line that
// always says the same.
func (r Run) tally() string {
	var did, not []string
	count := func(to *[]string, n int, one, many string) {
		if n > 0 {
			*to = append(*to, plural(n, one, many))
		}
	}
	count(&did, len(r.workflowsWith(VerdictPass)), "task passed", "tasks passed")
	count(&did, len(r.workflowsWith(VerdictFail)), "task failed", "tasks failed")
	count(&did, len(r.workflowsWith(VerdictFlaky)), "task passed only sometimes", "tasks passed only sometimes")
	if n := r.checksWith(VerdictPass); n > 0 {
		did = append(did, plural(n, "check passed", "checks passed")+cachedClause(r.cachedPasses()))
	}
	count(&did, r.checksWith(VerdictFail), "check failed", "checks failed")
	count(&did, r.invariantsHeld(), "data rule held", "data rules held")
	count(&did, r.InvariantsViolated(), "data rule did not hold", "data rules did not hold")
	count(&did, r.otherProblems(), "problem found", "problems found")
	count(&did, len(r.asked()), "question to answer", "questions to answer")
	count(&did, len(r.otherWarnings()), "warning", "warnings")
	count(&did, len(r.olderProblems()), "older problem", "older problems")

	// One phrase for each sort of gap, in the order the gaps come.
	total := map[string]int{}
	many := map[string]string{}
	var order []string
	var named []string
	limits := 0
	for _, g := range r.openGaps() {
		if g.kind == gapRoutes || g.kind == gapAccess {
			named = append(named, g.one)
			continue
		}
		if g.expected() {
			limits += g.n
			continue
		}
		if g.one == "" {
			continue
		}
		if _, seen := many[g.one]; !seen {
			order = append(order, g.one)
			many[g.one] = g.many
		}
		total[g.one] += g.n
	}
	for _, one := range order {
		if many[one] == "" {
			not = append(not, one)
			continue
		}
		count(&not, total[one], one, many[one])
	}

	if r.nothingNeeded() && len(did)+len(not) == 0 {
		return "**Checked:** which files changed. No app copy was started."
	}
	line := "**Checked:** nothing."
	if len(did) > 0 {
		line = "**Checked:** " + strings.Join(did, ", ") + "."
	} else if r.Migration != nil && r.Migration.TotalMS > 0 {
		line = "**Checked:** the migration ran on the copy."
	}
	if len(not) > 0 {
		line += " **Not checked:** " + strings.Join(not, "; ") + "."
	} else {
		line += " Every check that was meant to run has an answer."
	}
	more := plural(limits, "more is", "more are") + " listed below"
	switch {
	case len(named) > 0 && limits > 0:
		line += " **Normal limits:** " + strings.Join(named, ", ") + ", and " + more + "."
	case len(named) > 0:
		line += " **Normal limits:** " + andList(named) + "."
	case limits > 0:
		line += fmt.Sprintf(" **Normal limits:** %d, listed below.", limits)
	}
	return line
}

// unfinished says which goals have no complete result.
func (e *Exploration) unfinished() string {
	var names []string
	for _, name := range e.Declared {
		complete := slices.ContainsFunc(e.Results, func(x explore.Exploration) bool {
			return x.Name == name && completeResult(x)
		})
		if !complete {
			names = append(names, codeSpan(name))
		}
	}
	line := "The exploration did not finish."
	if len(names) > 0 {
		line = "The exploration has no complete result for " + andList(names) + "."
	}
	if e.Unavailable != "" {
		line += " " + AsText(flatten(e.Unavailable))
	}
	return line
}

// andList joins words the way a sentence does.
func andList(parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	case 2:
		return parts[0] + " and " + parts[1]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + ", and " + parts[len(parts)-1]
}
