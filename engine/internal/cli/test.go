package cli

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
)

// TestJSON is the machine readable result of a run.
type TestJSON struct {
	Passed     int                   `json:"passed"`
	Failed     int                   `json:"failed"`
	Flaky      int                   `json:"flaky"`
	Blocked    int                   `json:"blocked"`
	Unverified int                   `json:"unverified"`
	Duration   string                `json:"duration"`
	Results    []env.WorkflowResult  `json:"results"`
	Invariants []env.InvariantResult `json:"invariants,omitempty"`
	// Phases is where the time went during the run, one entry per phase.
	// Always an array, never null, so a consumer can read it without a check.
	Phases []phasetime.Timing `json:"phases"`
	// Usage is what the model calls in this run cost, summed across every
	// workflow result. Absent when no result carried usage.
	Usage    *env.Usage        `json:"usage,omitempty"`
	Coverage *coverage.Report  `json:"coverage,omitempty"`
	Checks   []env.CheckResult `json:"checks,omitempty"`
	// UI is the inspection of the interface, absent when there was none.
	UI *uiinspect.Report `json:"ui,omitempty"`
}

func newTestCommand(e *Env) *cobra.Command {
	var branch, runner string
	var only []string
	var attempts, concurrency int
	var headed, noCache, ci bool
	cmd := &cobra.Command{
		Use:   "test",
		Short: "Run the manifest's workflows against the environment",
		Long: strings.TrimSpace(`
Agents drive the application the way a person does, through the accessibility
tree, and return a verdict with a video, a trace, and steps to reproduce it.

The manifest's terminal workflows run in the same pass and are counted in the
same verdict. A terminal's rendered cells are its accessibility tree, so a
program that draws a full screen is driven on a real pseudo terminal and judged
on what it drew rather than on the bytes it wrote.

Five verdicts, not two. The one that matters is blocked: a browser that
crashed, a page that never loaded, or a persona with no password is not
evidence about the application, and charging it to the application is how
people learn to ignore the results. Only a real failure exits non zero.

It also maps every flow it can reach from the pages the change touches, and
inspects the interface along them: each screen is measured, the requests behind
it are failed, and it keeps walking until its time is spent. There is nothing to
set up. A defect the change can reach fails the run, and naming workflows with
--only skips it.

The manifest's checks run after the workflows, each one a plain command judged
by its exit status. A check that fails fails the run only when policy.check_failed
is fail; a check that cannot start is blocked, and a blocked check or an invariant that could not be evaluated fails the run unless policy.unevaluated is warn or ignore. A
manifest with checks and no workflows runs no browser at all, and needs no
environment, when it declares nothing else that needs one.

A run that reports to a control plane uploads each workflow's video, trace and
screenshot once it finishes, if the organization has turned on artifact
storage, and the run's page in the console shows them. AF_ARTIFACTS=local keeps
them on this machine whatever the organization decided.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if fork := forkGate(e); fork.Refused {
				return refuseFork(fork)
			}
			o, m, err := orchestratorWithManifest(e, branch)
			if err != nil {
				return err
			}
			if noCache {
				o.MarkNoCache()
			}
			if ci {
				o.MarkFreshDatabase()
			}

			// A checks-only project has no environment to drive and nothing to
			// bring up, so Test is not called at all: calling it would ask the
			// environment for a URL that a project with no service never has.
			started := e.Clock.Now()
			rep := &env.TestReport{}
			if !m.ChecksOnly() {
				e.Out.Section("Running workflows")
				rep, err = o.Test(cmd.Context(), env.TestOptions{
					Only: only, Attempts: attempts, Headed: headed, RunnerPath: runner,
					Concurrency: concurrency,
				})
				if err != nil {
					return err
				}
			}
			// Coverage never fails the command: it is a report about the run, and
			// the run's verdict is decided by the workflows alone.
			// A project with only checks has no routes and no workflows to count.
			var cov *coverage.Report
			if !m.ChecksOnly() {
				cov = testCoverage(e, m, rep.Results, started)
			}
			checks, err := o.RunChecks(cmd.Context(), only)
			if err != nil {
				return err
			}
			rep.Checks = env.CheckResultsOf(checks)
			checksOnly := m.ChecksOnly()
			warning, failure := checksVerdict(m, checks, e.Clock.Now())
			unevalWarning, unevalFailure := unevaluatedVerdict(m, rep.Invariants, checks, e.Clock.Now())
			if warning == "" {
				warning = unevalWarning
			}
			if failure == nil {
				failure = unevalFailure
			}

			if e.Out.Format == FormatJSON {
				if err := e.Out.JSON(TestJSON{
					Passed: rep.Passed, Failed: rep.Failed, Flaky: rep.Flaky,
					Blocked: rep.Blocked, Unverified: rep.Unverified,
					Duration:   rep.Duration.Round(time.Millisecond).String(),
					Results:    rep.Results,
					Invariants: rep.Invariants,
					Checks:     rep.Checks,
					Phases:     phasesOrEmpty(rep.Phases),
					Usage:      rep.Usage,
					Coverage:   cov,
					UI:         rep.UI,
				}); err != nil {
					return err
				}
				return testVerdict(rep, failure, checksOnly)
			}

			e.Out.Println("")
			for _, r := range rep.Results {
				printWorkflowResult(e, r)
			}

			printInvariants(e, rep)
			printInterface(e, rep)

			// What the run noticed that belongs to no single workflow. A
			// note nobody prints is a note nobody has.
			for _, n := range rep.Notes {
				e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), e.Out.Wrap(n, 4))
			}

			if len(checks) > 0 {
				e.Out.Section("Checks")
				printCheckRows(e, checks, e.Clock.Now())
			}
			if warning != "" {
				e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), warning)
			}

			e.Out.Println("")
			if !checksOnly {
				e.Out.Printf("  %d passed, %d failed, %d flaky, %d blocked, %d unverified, in %s\n",
					rep.Passed, rep.Failed, rep.Flaky, rep.Blocked,
					rep.Unverified, rep.Duration.Round(time.Second))
			}
			if rep.Usage != nil {
				e.Out.Printf("  %s\n", formatUsage(rep.Usage))
			}
			if len(checks) > 0 {
				printChecksSummary(e, checks)
			}
			if cov == nil {
			} else if text := cov.Text(10); text != "" {
				e.Out.Println("")
				e.Out.Raw(text)
			}
			if rep.Blocked > 0 || rep.Unverified > 0 {
				e.Out.Println(e.Out.Wrap(
					"  Blocked is the runner or the environment failing to carry a workflow "+
						"through. Unverified is a workflow that ran and proved nothing either "+
						"way. Neither counts against the application, and a run made only of "+
						"them has not tested it.", 2))
			}
			renderPhases(e, rep.Phases)
			return testVerdict(rep, failure, checksOnly)
		},
	}
	cmd.Flags().StringArrayVar(&only, "only", nil,
		"Run just these workflows, by name, from either list")
	cmd.Flags().IntVar(&attempts, "attempts", 2, "How many times to try a workflow before deciding")
	cmd.Flags().IntVar(&concurrency, "concurrency", 0,
		"At most this many workflows marked independent run at once. 0 uses the runner's "+
			"default: the smaller of 4 and the CPU count, or AF_CONCURRENCY when that is set")
	cmd.Flags().BoolVar(&headed, "headed", false, "Show the browser rather than running it hidden")
	cmd.Flags().BoolVar(&noCache, "no-cache", false,
		"Run every check again, even when nothing it reads has changed since its last run")
	cmd.Flags().BoolVar(&ci, "ci", false, "Run in CI mode: always use a fresh database branch")
	cmd.Flags().StringVar(&runner, "runner", "", "Path to the runner's entry point")
	cmd.Flags().StringVar(&branch, "branch", "", "Branch to run against, defaulting to the checked out one")
	return cmd
}

// formatUsage says what the model calls in a run cost, and where the numbers
// came from. It is empty for a nil Usage, so a caller that prints it
// unconditionally prints nothing for a run that never touched a model.
func formatUsage(u *env.Usage) string {
	if u == nil {
		return ""
	}
	calls := "calls"
	if u.Calls == 1 {
		calls = "call"
	}
	s := fmt.Sprintf("model: %s input and %s output tokens in %s %s",
		groupDigits(u.InputTokens), groupDigits(u.OutputTokens), groupDigits(u.Calls), calls)
	switch u.Source {
	case "cassette":
		s += " (replayed from a recording, not billed this run)"
	case "mixed":
		s += " (part live, part replayed)"
	}
	if u.UnreportedCalls > 0 {
		if u.UnreportedCalls == 1 {
			s += "; 1 call reported no usage and counts as zero"
		} else {
			s += fmt.Sprintf("; %s calls reported no usage and count as zero", groupDigits(u.UnreportedCalls))
		}
	}
	return s
}

// groupDigits writes n with a comma between each group of three digits.
func groupDigits(n int64) string {
	if n < 0 {
		return "-" + groupDigits(-n)
	}
	digits := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i, c := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// testVerdict is the exit status of af test once everything it ran is printed.
//
// Order matters. A failed workflow or invariant is the strongest statement, then
// a failing check the policy fails on, and only then the run that verified
// nothing. A checks-only project that verified nothing is not an error: its
// blocked checks already said so, and nothing about the change was tested that
// could have failed.
func testVerdict(rep *env.TestReport, checkFailure error, checksOnly bool) error {
	if rep.AnyFailed() {
		return silent(failure(rep))
	}
	if checkFailure != nil {
		return checkFailure
	}
	if !checksOnly && rep.NothingVerified() {
		return silent(nothingVerified(rep))
	}
	return nil
}

func verdictStyle(e *Env, verdict string) (string, string) {
	// A word the engine cannot read is blocked, which is what report.Verdict
	// rolls it up as. This arm used to render it as unverified, so a runner
	// ahead of this engine produced a terminal line and a pull request comment
	// that disagreed about the same workflow.
	if !report.Known(verdict) {
		verdict = "blocked"
	}
	switch verdict {
	case "pass":
		return e.Out.S(StyleGood, SymbolOK), "passed"
	case "fail":
		return e.Out.S(StyleBad, SymbolFail), "failed"
	case "flaky":
		return e.Out.S(StyleWarn, SymbolWarn), "flaky"
	case "blocked":
		return e.Out.S(StyleAccent, SymbolSkip), "blocked"
	default:
		return e.Out.S(StyleDim, SymbolSkip), "unverified"
	}
}

// printInvariants writes what the data said, under the workflows.
//
// The violating rows are printed rather than summarised, because the rows are
// the diagnosis. "no-orphan-orders does not hold" tells somebody to go and
// look; the two order ids that have no user tell them where.
func printInvariants(e *Env, report *env.TestReport) {
	if len(report.Invariants) == 0 {
		return
	}
	e.Out.Println("")
	e.Out.Printf("  %s\n", e.Out.S(StyleDim, "invariants"))
	for _, inv := range report.Invariants {
		switch {
		case inv.Error != "":
			text := "could not be checked"
			if inv.Attempts > 1 {
				text = fmt.Sprintf("could not be checked (after %d checks)", inv.Attempts)
			}
			e.Out.Status(e.Out.S(StyleAccent, SymbolSkip), inv.Name, text)
			e.Out.Printf("      %s\n", e.Out.Wrap(inv.Error, 6))
		case inv.Held && inv.Attempts > 1:
			e.Out.Status(e.Out.S(StyleGood, SymbolOK), inv.Name,
				fmt.Sprintf("held after %d checks in %s", inv.Attempts, inv.WaitedText()))
		case inv.Held:
			e.Out.Status(e.Out.S(StyleGood, SymbolOK), inv.Name,
				fmt.Sprintf("held in %s", (time.Duration(inv.DurationMs)*time.Millisecond).Round(time.Millisecond)))
		default:
			text := "does not hold"
			if inv.TimedOut {
				text = fmt.Sprintf("does not hold after %s (%d checks)", inv.WaitedText(), inv.Attempts)
			}
			e.Out.Status(e.Out.S(StyleBad, SymbolFail), inv.Name, text)
			if inv.Description != "" {
				e.Out.Printf("      %s\n", e.Out.Wrap(inv.Description, 6))
			}
			if len(inv.Columns) > 0 {
				e.Out.Printf("      %s\n", e.Out.S(StyleDim, strings.Join(inv.Columns, "  ")))
			}
			if inv.Note != "" {
				e.Out.Printf("      %s\n", e.Out.S(StyleDim, e.Out.Wrap(inv.Note, 6)))
			}
			for _, row := range inv.Rows {
				e.Out.Printf("      %s\n", strings.Join(row, "  "))
			}
			if inv.More {
				e.Out.Printf("      %s\n", e.Out.S(StyleDim, "and more; run the statement to see them all"))
			}
		}
	}
}

// firstViolated names an invariant that does not hold, for the error message.
func firstViolated(report *env.TestReport) string {
	for _, inv := range report.Invariants {
		if inv.Violated() {
			return inv.Name
		}
	}
	return ""
}

// nothingVerified is the run level outcome, distinct from a failing workflow.
//
// A separate code, and therefore a separate exit code, because a pipeline can
// only read the number and "tests failed" and "nothing was tested" call for
// opposite responses: the first blocks the merge on evidence, the second says
// the setup is broken and there is no evidence at all. Sharing AF-AGT-002's
// exit 8 between them would have made the distinction unreadable exactly where
// it is needed.
func nothingVerified(r *env.TestReport) error {
	// A workflow stopped by its budget is a reason nothing was verified, and it
	// is the one reason whose fix is in the manifest the reader is holding, so
	// it gets its own code naming the budget rather than the general one.
	for _, res := range r.Results {
		if res.Outcome.Cause == budgetExhausted {
			return aferrors.Coded(aferrors.AFAGT024, "workflow", res.Workflow, "detail", res.Outcome.Detail)
		}
	}
	detail := fmt.Sprintf(
		"%d blocked and %d unverified, and none passed, failed or was flaky",
		r.Blocked, r.Unverified)
	if len(r.Results) == 0 {
		detail = "the manifest declares no workflows to run"
	}
	return aferrors.Coded(aferrors.AFAGT007, "detail", detail)
}

// budgetExhausted is the runner's cause for a workflow its budget stopped.
const budgetExhausted = "budget-exhausted"

// failure turns a failed run into the error that names its cause.
//
// A run can fail two ways now, and naming a workflow when every workflow
// passed and the data is broken sends somebody to read a trace that shows
// nothing wrong. AF-AGT-002 used to say every failed workflow had "exhausted
// its budget of its attempts", so a plain failure read as a budget problem and
// sent people to raise a number that was never the cause. The workflows are named first because a
// broken flow usually explains a broken invariant, and not the other way
// round.
func failure(report *env.TestReport) error {
	if report.Failed > 0 {
		return aferrors.Coded(aferrors.AFAGT002, "workflow", firstFailing(report))
	}
	if f := report.UIFailed(); f != nil && report.InvariantsViolated() == 0 {
		return aferrors.Coded(aferrors.AFAGT026, "check", "the interface", "detail", f.Title+". "+f.Detail)
	}
	name := firstViolated(report)
	detail := "the statement returned rows"
	for _, inv := range report.Invariants {
		if inv.Name == name && inv.Description != "" {
			detail = inv.Description
			break
		}
	}
	return aferrors.Coded(aferrors.AFAGT012, "invariant", name, "detail", detail)
}

func firstFailing(report *env.TestReport) string {
	for _, r := range report.Results {
		if r.Outcome.Verdict == "fail" {
			return r.Workflow
		}
	}
	return "a workflow"
}

// printWorkflowResult writes one workflow's verdict, its detail when it did not
// pass, and the steps that reproduce it, the way af test shows them.
func printWorkflowResult(e *Env, r env.WorkflowResult) {
	symbol, style := verdictStyle(e, r.Outcome.Verdict)
	// The personality that drove this run, when several agents
	// with different behavioral lenses drove one workflow, so a
	// verdict reads against the personality that produced it.
	label := r.Workflow
	if r.Personality != "" {
		label = fmt.Sprintf("%s [%s]", r.Workflow, r.Personality)
	}
	took := fmt.Sprintf("%s in %s", style, (time.Duration(r.DurationMs) * time.Millisecond).Round(time.Millisecond))
	if r.Usage != nil {
		took += ", " + groupDigits(r.Usage.InputTokens+r.Usage.OutputTokens) + " tokens"
	}
	e.Out.Status(symbol, label, took)
	if r.Outcome.Verdict != "pass" {
		e.Out.Printf("      %s\n", e.Out.Wrap(r.Outcome.Detail, 6))
	}
	for _, line := range reproductionBelowDetail(r) {
		e.Out.Printf("      %s\n", e.Out.S(StyleDim, line))
	}
	if r.Evidence.Trace != "" {
		e.Out.Printf("      %s %s\n", e.Out.S(StyleDim, "trace"), e.Out.S(StyleDim, r.Evidence.Trace))
	}
	if len(r.Evidence.Failed) > 0 {
		// Usually the egress policy, and saying so beats leaving
		// somebody to guess why a page half loaded.
		e.Out.Printf("      %s %d requests the page could not make, the first was %s\n",
			e.Out.S(StyleDim, "network"), len(r.Evidence.Failed), r.Evidence.Failed[0])
	}
}

// reproductionBelowDetail is the reproduction as it reads under the detail af
// test has just printed. A runner ends its reproduction with a Got: line that
// repeats the detail word for word, and printing it again directly below the
// detail would show every failing workflow's longest paragraph twice. The line
// is dropped only when it is exactly that repetition, so a Got: that says
// something the detail does not is still shown. The JSON report and the PR
// comment keep it: there the detail is cut short and Got: is the full text.
func reproductionBelowDetail(r env.WorkflowResult) []string {
	if r.Outcome.Verdict == "pass" {
		return r.Outcome.Reproduction
	}
	return withoutRepeatedGot(r.Outcome.Reproduction, r.Outcome.Detail)
}

// withoutRepeatedGot drops a reproduction's closing Got: line when it is the
// detail already printed above it, word for word. af test and af explore both
// print the detail first, so the line would only say the same paragraph again.
func withoutRepeatedGot(lines []string, detail string) []string {
	if len(lines) > 0 && detail != "" && lines[len(lines)-1] == "Got: "+detail {
		return lines[:len(lines)-1]
	}
	return lines
}
