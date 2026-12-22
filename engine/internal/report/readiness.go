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
	ready        readiness = "Ready to merge"
	notReady     readiness = "Not ready to merge"
	couldNotTell readiness = "Could not tell if this is ready to merge"
)

// couldNotLook reports whether a rule means nobody looked, rather than somebody
// looked and it was wrong. The chaos rules are the ones gate.ChaosUnverified
// names. This package cannot import gate, which imports it, so a test holds the
// two lists to one answer.
func couldNotLook(rule string) bool {
	switch rule {
	case "workflows_unverified", "unevaluated", "ui.unverified",
		"chaos.recovery.no_crash", "chaos.recovery.no_replay",
		"chaos.recovery.control_unreadable", "chaos.integrity.amcheck_unavailable",
		"chaos.integrity.checksums_off", "chaos.durability.inconsistent_ledger",
		"chaos.invariant.already_violated", "chaos.invariant.unevaluated",
		"chaos.fault.refused", "chaos.fault.unsafe", "chaos.fault.not_undone":
		return true
	}
	return false
}

// readiness never says ready while something the run set out to check has no
// answer, whatever the policy let through. A project that sets
// workflows_unverified to warn has accepted the gap, and has not closed it.
func (r Run) readiness() readiness {
	switch {
	case r.Skipped != "":
		return couldNotTell
	case r.blockers() > 0:
		return notReady
	case r.Stopped != "", len(r.gaps()) > 0, len(r.findingsAt(LevelFail, true)) > 0:
		return couldNotTell
	}
	return ready
}

// blockers counts what was looked at and found wrong, and stops the merge.
func (r Run) blockers() int {
	return len(r.workflowsWith(VerdictFail)) + r.InvariantsViolated() + len(r.findingsAt(LevelFail, false))
}

// because is the sentence under the answer.
func (r Run) because(answer readiness) string {
	switch answer {
	case ready:
		return r.Headline()
	case notReady:
		var parts []string
		if n := len(r.workflowsWith(VerdictFail)); n > 0 {
			parts = append(parts, plural(n, "workflow", "workflows")+" failed")
		}
		if n := r.InvariantsViolated(); n > 0 {
			parts = append(parts, plural(n, "invariant", "invariants")+" did not hold")
		}
		if n := len(r.findingsAt(LevelFail, false)); n > 0 {
			noun := []string{"problem", "problems"}
			if len(parts) > 0 {
				noun = []string{"other problem", "other problems"}
			}
			parts = append(parts, plural(n, noun[0], noun[1])+" to fix")
		}
		return andList(parts) + "."
	}
	const notAPass = " This is not a pass."
	if r.Stopped != "" {
		return "The environment did not start." + notAPass
	}
	switch r.Verdict() {
	case VerdictBlocked, VerdictUnverified, VerdictFail:
		return r.Headline() + notAPass
	}
	// A warning or a flaky workflow outranks a gap in Verdict, so its headline
	// says nothing about the gap.
	return "Nothing failed, and part of it could not be checked." + notAPass
}

// gaps is one line for each thing the run set out to check and has no answer for.
func (r Run) gaps() []string {
	var out []string
	if len(r.Workflows) == 0 && r.Stopped == "" && r.Skipped == "" && !r.checksStandIn() {
		if r.Declared > 0 {
			out = append(out, plural(r.Declared, "workflow", "workflows")+" never ran.")
		} else if len(r.Checks) == 0 {
			out = append(out, "No workflow ran, because the manifest declares none.")
		}
	}
	out = append(out, r.unfinishedWorkflows()...)
	if len(r.workflowsWith(VerdictFlaky)) > 0 && len(r.workflowsWith(VerdictPass)) == 0 {
		out = append(out, "No workflow passed every time it was tried.")
	}
	// A check has two answers. Any other word is no answer.
	for _, c := range r.Checks {
		if v := read(c.Verdict); v != VerdictPass && v != VerdictFail {
			line := fmt.Sprintf("Check %s could not be run.", codeSpan(c.Name))
			if c.Detail != "" {
				line += " " + AsText(flatten(c.Detail))
			}
			out = append(out, line)
		}
	}
	for _, i := range r.Invariants {
		if i.Error != "" {
			out = append(out, fmt.Sprintf(
				"Invariant `%s` could not be checked%s: %s policy.unevaluated decides whether that counts against the change.",
				i.Name, checksNote(i), flatten(i.Error)))
		}
	}
	if l := r.Load; l != nil {
		if l.Unavailable != "" {
			out = append(out, "Load was inconclusive: "+flatten(l.Unavailable))
		} else if l.Sent == 0 {
			out = append(out, "Load sent no requests, so it measured nothing.")
		}
	}
	if r.Exploration.Incomplete() {
		out = append(out, r.Exploration.unfinished())
	}
	return out
}

// unfinishedWorkflows names the workflows with no answer, one line for each
// reason. A sign in page that did not load stops every workflow behind it for
// the same reason, and nineteen copies of one sentence hide the other one.
func (r Run) unfinishedWorkflows() []string {
	type reason struct{ said, detail string }
	names := map[reason][]string{}
	var order []reason
	for _, w := range r.Workflows {
		var said string
		switch read(w.Verdict) {
		case VerdictBlocked:
			said = "did not finish"
		case VerdictUnverified:
			said = "ran and proved nothing either way"
		default:
			continue
		}
		k := reason{said, w.Detail}
		if _, seen := names[k]; !seen {
			order = append(order, k)
		}
		names[k] = append(names[k], codeSpan(w.Name))
	}
	out := make([]string, 0, len(order))
	for _, k := range order {
		var line string
		switch n := len(names[k]); {
		case n == 1:
			line = "Workflow " + names[k][0]
		case n <= 3:
			line = "Workflows " + andList(names[k])
		default:
			line = fmt.Sprintf("%d workflows, named in the table below,", n)
		}
		line += " " + k.said
		if k.detail != "" {
			line += ": " + AsText(flatten(k.detail))
		} else {
			line += "."
		}
		out = append(out, line)
	}
	return out
}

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
		if f.Level == level && couldNotLook(f.Rule) == unlooked {
			out = append(out, f)
		}
	}
	return out
}

// tally is the one line of counts: what was checked and how it came out, then
// what was not checked.
func (r Run) tally() string {
	var did, not []string
	count := func(to *[]string, n int, one, many string) {
		if n > 0 {
			*to = append(*to, plural(n, one, many))
		}
	}
	count(&did, len(r.workflowsWith(VerdictPass)), "workflow passed", "workflows passed")
	count(&did, len(r.workflowsWith(VerdictFail)), "workflow failed", "workflows failed")
	count(&did, len(r.workflowsWith(VerdictFlaky)), "workflow passed only sometimes", "workflows passed only sometimes")
	if n := r.checksWith(VerdictPass); n > 0 {
		did = append(did, plural(n, "check passed", "checks passed")+cachedClause(r.cachedPasses()))
	}
	count(&did, r.checksWith(VerdictFail), "check failed", "checks failed")
	count(&did, r.invariantsHeld(), "invariant held", "invariants held")
	count(&did, r.InvariantsViolated(), "invariant did not hold", "invariants did not hold")
	count(&did, len(r.findingsAt(LevelFail, false)), "problem found", "problems found")
	_, warns := r.Counts()
	count(&did, warns, "warning", "warnings")

	unfinished := len(r.workflowsWith(VerdictBlocked)) + len(r.workflowsWith(VerdictUnverified))
	count(&not, unfinished, "workflow that did not reach an answer", "workflows that did not reach an answer")
	count(&not, r.Declared-len(r.Workflows), "workflow that never ran", "workflows that never ran")
	count(&not, r.checksWith(VerdictBlocked), "check that could not be run", "checks that could not be run")
	count(&not, r.invariantsErrored(), "invariant that could not be asked", "invariants that could not be asked")
	if r.Load != nil && (r.Load.Unavailable != "" || r.Load.Sent == 0) {
		not = append(not, "behaviour under load")
	}
	if r.Exploration.Incomplete() {
		not = append(not, "all of the exploration")
	}
	if r.Verification != nil && r.Verification.Unavailable != "" {
		not = append(not, "whether the data is masked")
	}
	if r.Chaos != nil && r.Chaos.Skipped != "" {
		not = append(not, "recovery from a fault")
	}
	if c := r.Coverage; c != nil && c.Total > c.Exercised {
		not = append(not, fmt.Sprintf("%d of %d routes, which nothing opened", c.Total-c.Exercised, c.Total))
	}
	limits := len(r.Notes)
	if r.Migration != nil {
		limits += len(r.Migration.Notes)
	}
	if len(not) > 0 {
		count(&not, limits, "other thing, named below", "other things, each named below")
	} else {
		count(&not, limits, "thing, named below", "things, each named below")
	}

	line := "**Checked:** nothing."
	if len(did) > 0 {
		line = "**Checked:** " + strings.Join(did, ", ") + "."
	}
	if len(not) == 0 {
		if r.readiness() != ready {
			return line
		}
		return line + " **Not checked:** nothing this run set out to do was left out."
	}
	return line + " **Not checked:** " + strings.Join(not, "; ") + "."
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
