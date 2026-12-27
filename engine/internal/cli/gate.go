package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/egress"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
)

// The release gate: everything a run measured, turned into findings a policy
// has already ranked.
//
// These are pure functions on purpose. The decision about whether a change
// ships is the part of af ci most worth testing and the part hardest to reach
// through a command that wants Docker, a Postgres and a browser, so the
// decision lives here with the I/O left in ci.go.
//
// Rule names are the stable identifiers and they carry no error code. A
// finding is evidence rather than an error, and the seventeen migration lint rules
// already established that the thing somebody greps for six months later is
// the rule name. Every rule below is also a key in the manifest's policy
// block, so the answer to "why did this fail" is always a key a person can go
// and read.
const (
	ruleMigrationFailed  = gate.RuleMigrationFailed
	ruleMigrationLock    = gate.RuleMigrationLock
	ruleMigrationRewrite = gate.RuleMigrationRewrite
	rulePlanRegression   = gate.RulePlanRegression
	ruleQueryRegression  = gate.RuleQueryRegression
	ruleLoadRegression   = "load_regression"
	ruleEgressSurprise   = egress.RuleSurprise
	ruleMasking          = "masking"
	ruleCleanup          = "cleanup"

	ruleWorkflowsUnverified = "workflows_unverified"
	ruleCheckFailed         = "check_failed"
	ruleUnevaluated         = "unevaluated"
)

// migrationFindings delegates to the deterministic evaluator.
//
// The evaluator moved to engine/internal/gate so that af ci and the MCP server
// rank a migration identically. This wrapper is what keeps the call sites and
// the tests in this package reading as they did.
func migrationFindings(full insights.Full, p report.Policy) ([]report.Finding, *report.Migration) {
	return gate.MigrationFindings(full, p)
}

// egressFinding delegates to the shared reader, so that af ci and the MCP
// server cannot disagree about what a surprise host is.
func egressFinding(e *report.Egress, p report.Policy) *report.Finding {
	return egress.Finding(e, p)
}

// workflowsUnverifiedFinding is a whole run that reached no verdict about the
// application.
//
// The per workflow rule is deliberately untouched: one blocked workflow is a
// gap in our tooling and is never counted against the application, because an
// incomplete environment must not be indistinguishable from a broken one.
//
// This is the other claim, and the two were being conflated. A run in which
// every workflow was blocked has not declined to blame the application; it has
// not looked at it, and exiting zero tells the pipeline that it did. Both of
// this repository's own answers were the wrong half of that: `af ci` on the
// control plane reported "6 workflows could not be carried through" and exited
// zero on every run, and the whole example corpus reported "Nothing ran" and
// went green.
//
// Counted from the workflows rather than from the count of results, so a
// manifest that declares none lands here too. That is the same failure wearing
// a different hat: nothing was tested either way.
//
// Three states reach here and they used to be described by two sentences, one
// of which was a guess. A manifest with no workflows and a run that never
// reached the workflows it does declare both arrive with no results, and the
// detail told both of them "the manifest declares no workflows". For the
// second that is false, and a false reason is worse than a vague one: it sends
// somebody to add workflows to a manifest that already has them while the real
// cause, an environment or a runner that never came up, goes unread. It sent
// somebody there. Three legs of this repository's own nightly reported it,
// each of the three manifests declares a workflow, and the cause in all three
// was AF-AGT-004 warned about earlier in the same output.
//
// So the manifest's own count is carried on the run and the two are told
// apart by it rather than by the absence of results, which is evidence for
// neither.
// budgetStoppedTitle is the title of the finding a budget-stopped workflow
// produces, and what gateError recognises it by.
const budgetStoppedTitle = "A workflow was stopped by its budget before it reached a verdict."

func workflowsUnverifiedFinding(run report.Run, p report.Policy) *report.Finding {
	if p.WorkflowsUnverified == report.LevelIgnore {
		return nil
	}
	if !run.NothingVerified() {
		return nil
	}
	title := "No workflow reached a verdict about the application."
	detail := "Every workflow was blocked or proved nothing either way, so this run " +
		"says nothing about whether the application works."
	fix := "Read the workflow rows for what stopped each one. If the project has no " +
		"workflows yet, set policy.workflows_unverified to warn so the choice is " +
		"recorded rather than assumed."
	// A workflow its own budget stopped is a reason nothing was verified that
	// the reader can fix in the manifest, so it is named, with the budget, ahead
	// of the general sentence, and it exits with the budget's own code.
	for _, w := range run.Workflows {
		if w.Cause == budgetExhausted {
			return &report.Finding{
				Rule: ruleWorkflowsUnverified, Level: p.WorkflowsUnverified,
				Count: len(run.Workflows), Where: w.Name,
				Title:  budgetStoppedTitle,
				Detail: w.Detail,
				Fix: "Raise budget.steps or budget.duration for " + w.Name + " if the flow is " +
					"genuinely that long, or read its trace to see where it waited or went in " +
					"circles. A workflow stopped by its budget is blocked, never a pass and " +
					"never a failure of the change.",
			}
		}
	}
	if len(run.Workflows) == 0 {
		// A manifest that declares checks and no workflows has nothing verified
		// only when every check was blocked: a check that passed or failed is a
		// verdict, and NothingVerified reads it as one. So this names the checks,
		// the first blocked reason among them, and says nothing was checked.
		if run.Declared == 0 && len(run.Checks) > 0 {
			return &report.Finding{
				Rule: ruleWorkflowsUnverified, Level: p.WorkflowsUnverified,
				Count: len(run.Checks), Where: "the checks",
				Title:  "No check could be run, so nothing about the change was checked.",
				Detail: fmt.Sprintf("Every check was blocked, so this run says nothing about whether the change is sound. The first one said: %s.", firstBlockedDetail(run.Checks)),
				Fix:    "Read the check rows for what stopped each one, usually a program that is not installed on the machine running the check. If the project is not meant to have checks yet, set policy.workflows_unverified to warn so the choice is recorded.",
			}
		}
		title = "No workflows ran, so nothing about the application was checked."
		switch {
		case run.Declared > 0:
			detail = fmt.Sprintf(
				"The manifest declares %s and none of them produced a result, so the "+
					"run stopped before the application was reached. The manifest is "+
					"not the thing to change.",
				plural(run.Declared, "workflow", "workflows"))
			fix = "Read the errors above this line for what stopped the run before the " +
				"workflows. An environment that did not come up and a runner that " +
				"could not be found both land here."
		default:
			detail = "The manifest declares no workflows, so there was nothing to carry through."
			fix = "Add a workflow to the manifest. If the project has no workflows yet, " +
				"set policy.workflows_unverified to warn so the choice is recorded " +
				"rather than assumed."
		}
	}
	return &report.Finding{
		Rule: ruleWorkflowsUnverified, Level: p.WorkflowsUnverified,
		Count: len(run.Workflows), Where: "the workflows",
		Title: title, Detail: detail,
		Fix: fix,
	}
}

// firstBlockedDetail is the reason the first blocked check gave, for the detail
// of a run in which no check could be run. A blocked check that recorded no
// reason says so, rather than leaving an empty sentence.
func firstBlockedDetail(checks []report.Check) string {
	for _, c := range checks {
		if c.Verdict == report.VerdictBlocked {
			if c.Detail == "" {
				return "no reason was recorded"
			}
			return c.Detail
		}
	}
	return "no reason was recorded"
}

// checkFailedFinding is the finding a failing plain command produces, at the
// level the policy gives check_failed. It is nil when no check failed or when
// the policy turns the rule off.
//
// A check that could not start is blocked and is not in this finding. It is a
// gap in the machine running the check, and a missing binary says nothing about
// the code under review, the same reason a blocked workflow is never counted
// against the application. A check that ran past its timeout is a failure and
// is in this finding.
//
// The finding says the first failing check by name and its status, and the
// count in the title says how many more there are without making the reader
// hunt for them. The output is not in the finding: it goes into the comment
// in the report's checks section, where it is fenced, and not into the text
// the finding is posted with.
func checkFailedFinding(run report.Run, p report.Policy) *report.Finding {
	if p.CheckFailed == report.LevelIgnore {
		return nil
	}
	var failing []report.Check
	for _, c := range run.Checks {
		if c.Verdict == report.VerdictFail {
			failing = append(failing, c)
		}
	}
	if len(failing) == 0 {
		return nil
	}
	first := failing[0]
	// The finding is published in the pull request comment, and a check's output
	// is whatever the command printed, which can carry Markdown or text that
	// belongs to nobody but the command. So the detail names the check and its
	// status only; the output stays in the report's own fenced section.
	detail := fmt.Sprintf("The check %q exited with status %d.", first.Name, first.ExitCode)
	if strings.HasPrefix(first.Detail, "timed out") {
		detail = fmt.Sprintf("The check %q timed out.", first.Name)
	} else if strings.HasPrefix(first.Detail, "exited on a signal") {
		detail = fmt.Sprintf("The check %q was killed before it finished.", first.Name)
	}
	return &report.Finding{
		Rule: ruleCheckFailed, Level: p.CheckFailed,
		Count: len(failing), Where: first.Name,
		Title:  fmt.Sprintf("%s failed.", plural(len(failing), "check", "checks")),
		Detail: detail,
		Fix: "Read the output of the failing check in the checks section of the report. Run the same " +
			"command locally with the same arguments; set policy.check_failed to warn only to record that a failing check is accepted.",
	}
}

// unevaluatedFinding is what the run could not look at: an invariant that
// produced no verdict, and a check that was blocked. It is the fail-open gap
// closed. Before this, a blocked invariant or a blocked check exited zero, so a
// run in which nobody read the data read as a pass.
//
// Nil when the policy ignores it or nothing was unevaluated. A blocked
// workflow is not in it: a workflow the runner could not carry through is a
// gap in the tooling and is judged by workflows_unverified, the same as before.
//
// The detail gives the counts and the first reason the engine wrote down. An
// invariant's reason comes before a check's, because the invariants are asked
// first. A check's Detail is the engine's reason only, never the command's
// output, so it is safe to put in the pull request comment.
func unevaluatedFinding(run report.Run, p report.Policy) *report.Finding {
	if p.Unevaluated == report.LevelIgnore {
		return nil
	}
	invariants, checks := run.Unevaluated()
	if invariants+checks == 0 {
		return nil
	}
	where := ""
	reason := ""
	for _, i := range run.Invariants {
		if i.Error != "" {
			where, reason = i.Name, i.Error
			break
		}
	}
	if reason == "" && checks > 0 {
		for _, c := range run.Checks {
			if c.Verdict == report.VerdictBlocked {
				where, reason = c.Name, firstBlockedDetail(run.Checks)
				break
			}
		}
	}
	return &report.Finding{
		// The reason can quote the project: a version, an address, the text of a
		// database error. All of it is written as text, and none of our own words
		// here need markup.
		FromPage: true,
		Rule:     ruleUnevaluated, Level: p.Unevaluated,
		Count: invariants + checks, Where: where,
		Title: "Something could not be checked, so the change is not proven.",
		Detail: fmt.Sprintf("%s could not be evaluated and %s could not run. The first reason given: %s.",
			plural(invariants, "invariant", "invariants"), plural(checks, "check", "checks"), reason),
		Fix: "Read the rows for what stopped each one. To record that unchecked work is accepted, set policy.unevaluated to warn.",
	}
}

// checkFindings is every finding the run's checks produce, for the run's
// finish step to add to the run's findings before the verdict is read. That
// step is where the check runner is wired in, so a check that fails is judged
// by the same arithmetic as a migration or a masking finding and not by a
// separate verdict path.
func checkFindings(run report.Run, p report.Policy) []report.Finding {
	if f := checkFailedFinding(run, p); f != nil {
		return []report.Finding{*f}
	}
	return nil
}

// maskingFinding is the environment's own branch reading back with something
// in it that still parses as real data.
func maskingFinding(v *report.Verification, p report.Policy) *report.Finding {
	if v == nil || v.Unavailable != "" || v.Clean || p.Masking == report.LevelIgnore {
		return nil
	}
	return &report.Finding{
		Rule: ruleMasking, Level: p.Masking,
		Title: fmt.Sprintf("The branch read back with %s that still parses as real data.",
			plural(len(v.Findings), "column", "columns")),
		Detail: strings.Join(v.Findings, " "),
		Fix:    "Add a masking rule for each column and refresh the golden. The value itself is never printed.",
	}
}

// cleanupFinding is teardown leaving something behind.
//
// Nil when teardown was not attempted, which is what --keep asks for. A run
// that deliberately kept its environment has not failed to clean up.
func cleanupFinding(c *report.Cleanup, p report.Policy) *report.Finding {
	if c == nil || p.Cleanup == report.LevelIgnore {
		return nil
	}
	if c.Error == "" && len(c.Pending) == 0 {
		return nil
	}
	title := fmt.Sprintf("Teardown left %s behind.", plural(len(c.Pending), "resource", "resources"))
	detail := strings.Join(c.Pending, "; ")
	if c.Error != "" {
		title = "Teardown failed."
		detail = c.Error
	}
	count := len(c.Pending)
	if c.Error != "" {
		count++
	}
	return &report.Finding{
		Rule: ruleCleanup, Level: p.Cleanup, Count: count, Title: title, Detail: detail,
		Fix: "Run 'af down' against this environment once the provider is reachable. The " +
			"journal remembers what is left.",
	}
}

// loadFinding is a load threshold from the manifest being exceeded.
//
// The thresholds were already compared and the breaches were already listed;
// what was missing is that they changed nothing. A run whose p95 doubled
// reported pass.
func loadFinding(l *report.Load, p report.Policy) *report.Finding {
	if l == nil || len(l.Regressed) == 0 || p.LoadRegression == report.LevelIgnore {
		return nil
	}
	var slower []string
	for _, r := range l.Routes {
		if r.Slower && !r.Production {
			slower = append(slower, fmt.Sprintf("%s p95 was %.2fms before and %.2fms after.", r.Route, r.PairedBeforeP95Ms, r.PairedAfterP95Ms))
		}
	}
	if len(slower) > 0 {
		return &report.Finding{Rule: ruleLoadRegression, Level: p.LoadRegression, Count: len(l.Regressed),
			Where: strings.Join(l.Regressed, ", "), Title: "Pages took longer under the same traffic.",
			Detail: strings.Join(slower, " "), Fix: "Check the affected pages and their queries."}
	}
	if l.Clients == 2 && len(l.Regressed) > 0 && strings.HasPrefix(l.Regressed[len(l.Regressed)-1], "error rate on ") {
		return &report.Finding{Rule: ruleLoadRegression, Level: p.LoadRegression, Count: len(l.Regressed), Where: strings.Join(l.Regressed, ", "), Title: "More requests failed after the change.", Detail: "At least two requests failed on a page and its failure rate rose by at least five percentage points.", Fix: "Check the page errors in the traffic results."}
	}
	return &report.Finding{
		Rule: ruleLoadRegression, Level: p.LoadRegression,
		Count: len(l.Regressed), Where: strings.Join(l.Regressed, ", "),
		Title: fmt.Sprintf("Load crossed %s the manifest sets.",
			plural(len(l.Regressed), "threshold", "thresholds")),
		Detail: fmt.Sprintf("%d requests at %.1f a second, p95 %.0fms, %.1f%% failed.",
			l.Sent, l.Rate, l.P95Ms, l.ErrorRate*100),
		Fix: "Raise the threshold in load.thresholds, or fix the regression.",
	}
}

// gateError is the error a failing finding exits with.
//
// Every failing class maps to a code from the catalog, because the exit code
// is the only part of this a script keeps and "1" tells a pipeline nothing. The
// codes are reused rather than invented where one already says the right
// thing: unmasked data really is AF-MSK-002 and a teardown that left resources
// behind really is AF-RUN-030, whichever command noticed.
func gateError(f report.Finding) error {
	switch f.Rule {
	case ruleEgressSurprise:
		return aferrors.Coded(aferrors.AFNET013, "hosts", f.Where)
	case ruleMasking:
		return aferrors.Coded(aferrors.AFMSK002,
			"detector", "the verification scan", "table", "the branch", "column", "see above")
	case ruleCleanup:
		return aferrors.Coded(aferrors.AFRUN030, "count", strconv.Itoa(f.Count))
	case ruleLoadRegression:
		return aferrors.Coded(aferrors.AFLOD011, "count", strconv.Itoa(f.Count))
	case ruleCheckFailed:
		// A plain command that failed is its own catalog entry, so the exit names
		// the check and not the migration or security subsystem a generic code
		// would point at.
		return aferrors.Coded(aferrors.AFAGT026, "check", f.Where, "detail", f.Detail)
	case ruleUnevaluated:
		// The catalog's "no workflow reached a verdict" entry is the closest
		// exit this gap has: a declared invariant or check that was never
		// looked at. The detail carries the counts and the first reason.
		return aferrors.Coded(aferrors.AFAGT007, "detail", f.Detail)
	case ruleWorkflowsUnverified:
		if f.Title == budgetStoppedTitle {
			return aferrors.Coded(aferrors.AFAGT024, "workflow", f.Where, "detail", f.Detail)
		}
		return aferrors.Coded(aferrors.AFAGT007, "detail", f.Detail)
	default:
		// A security finding rides the same path as everything else: its rule
		// is "security.<family>.<rule>", and it routes to one of two dynamic
		// security codes by its declared exit. A family that PROVED a
		// vulnerability by exercising the change is a verification failure
		// (exit 7); one that REFUSED the change on policy grounds is a policy
		// denial (exit 6). The exit is read from the security package rather
		// than switched on here, so a new key inherits the right code from its
		// shape and the gate cannot disagree with the key the family declared.
		// A chaos finding routes by what it means rather than by its level,
		// because the level is a policy choice and the two codes are two
		// different facts. A lost commit, a phantom row or a replay that
		// stopped short is a verification failure: the rehearsal exercised the
		// system and the system was wrong. A run that could not establish its
		// claim is a policy denial: nothing was proved either way, and a check
		// that reported that as a verification failure would be claiming to
		// have found something it never looked at.
		if strings.HasPrefix(f.Rule, uiinspect.RulePrefix) {
			return aferrors.Coded(aferrors.AFAGT026, "check", "the interface", "detail", f.Title+". "+f.Detail)
		}
		if f.Rule == servicehealth.RuleNotChecked {
			return aferrors.Coded(aferrors.AFAGT007, "detail", f.Title+". "+f.Detail)
		}
		if strings.HasPrefix(f.Rule, servicehealth.RulePrefix) {
			return aferrors.Coded(aferrors.AFAGT026, "check", "the services", "detail", f.Title+". "+f.Detail)
		}
		if strings.HasPrefix(f.Rule, chaosPrefix) {
			code := aferrors.AFCHS008
			if gate.ChaosUnverified(f.Rule) {
				code = aferrors.AFCHS009
			}
			return aferrors.Coded(code, "fault", f.Where, "detail", f.Title)
		}
		if strings.HasPrefix(f.Rule, security.Prefix()) {
			code := aferrors.AFDSC002
			if security.ExitFor(report.PolicyKey(f.Rule)) == report.ExitVerification {
				code = aferrors.AFDSC001
			}
			return aferrors.Coded(code, "rule", f.Rule, "detail", f.Title)
		}
		// Every migration finding, including the seventeen lint rules, which have
		// rule names of their own.
		return aferrors.Coded(aferrors.AFDB031, "rule", f.Rule, "detail", coverage.Flatten(f.Title))
	}
}

// plural renders a count with its noun, matching the report package's.
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
