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
	// MustHappen is what the run was meant to do at least once.
	MustHappen []env.MustHappenResult `json:"mustHappen,omitempty"`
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
		Short: "Test your change in the environment",
		Long: strings.TrimSpace(`
Agents use your app in a real browser and follow the workflows in
antifailure.yaml. Each workflow gives you a result, a video, a trace and steps
to repeat it. Workflows for terminal programs run in the same way.

It also opens the pages your change can reach. It checks their layout, submits
their forms and makes their requests fail on purpose. This needs no setup. A
defect your change can reach fails the run. --only skips this part.

Your checks run next. A check is a command that passes or fails by its exit
code. policy.check_failed decides whether a failed check fails the run, and
policy.unevaluated decides the same for a check that could not run.

A workflow is blocked when it could not be tested, for example because the
browser crashed. Blocked does not count as a failure of your app. The command
exits 8 when a workflow or an invariant fails, and 9 when nothing could be
tested.

If you use a control plane and your organization turned on artifact storage,
videos, traces and screenshots are uploaded to it. Set AF_ARTIFACTS=local to
keep them on this machine.`),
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
					MustHappen: rep.MustHappen,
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
				for _, line := range r.Outcome.Reproduction {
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

			printInvariants(e, rep)
			printMustHappen(e, rep)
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
		"Run only these workflows, by name")
	cmd.Flags().IntVar(&attempts, "attempts", 2, "How many times to try a workflow before deciding its result")
	cmd.Flags().IntVar(&concurrency, "concurrency", 0,
		"The most workflows marked independent to run at once. 0 uses AF_CONCURRENCY when it is set, or else the smaller of 4 and your CPU count")
	cmd.Flags().BoolVar(&headed, "headed", false, "Show the browser window")
	cmd.Flags().BoolVar(&noCache, "no-cache", false,
		"Run every check again, even when nothing it reads has changed")
	cmd.Flags().BoolVar(&ci, "ci", false, "Run in CI mode, which always uses a new database")
	cmd.Flags().StringVar(&runner, "runner", "", "Path to the runner's entry point")
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose environment to test (default: the current branch)")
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
			if inv.WatchError != "" {
				e.Out.Printf("      %s\n", e.Out.Wrap("While the workflows ran: "+inv.WatchError, 6))
			}
			if inv.Healed != nil {
				e.Out.Printf("      %s\n", e.Out.Wrap("It was "+inv.Healed.Text()+".", 6))
				printRows(e, inv.Healed.Columns, inv.Healed.Evidence)
			}
		case inv.Held && inv.Healed != nil:
			e.Out.Status(e.Out.S(StyleWarn, SymbolWarn), inv.Name, inv.Healed.Text())
			if inv.Description != "" {
				e.Out.Printf("      %s\n", e.Out.Wrap(inv.Description, 6))
			}
			printRows(e, inv.Healed.Columns, inv.Healed.Evidence)
		case inv.Held && inv.Attempts > 1:
			e.Out.Status(e.Out.S(StyleGood, SymbolOK), inv.Name,
				fmt.Sprintf("held after %d checks in %s", inv.Attempts, inv.WaitedText()))
		case inv.Held && inv.Asked > 0:
			e.Out.Status(e.Out.S(StyleGood, SymbolOK), inv.Name,
				fmt.Sprintf("held at the end, asked %d times while the workflows ran", inv.Asked))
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

func printRows(e *Env, columns []string, rows [][]string) {
	if len(rows) == 0 {
		return
	}
	e.Out.Printf("      %s\n", e.Out.S(StyleDim, strings.Join(columns, "  ")))
	for _, row := range rows {
		e.Out.Printf("      %s\n", strings.Join(row, "  "))
	}
}

// printMustHappen writes what the run was meant to do and whether it did.
func printMustHappen(e *Env, rep *env.TestReport) {
	if len(rep.MustHappen) == 0 {
		return
	}
	e.Out.Println("")
	e.Out.Printf("  %s\n", e.Out.S(StyleDim, "must happen"))
	for _, m := range rep.MustHappen {
		switch {
		case m.NotJudged != "":
			e.Out.Status(e.Out.S(StyleDim, SymbolSkip), m.Name, "not asked: "+m.NotJudged)
		case m.Error != "":
			e.Out.Status(e.Out.S(StyleAccent, SymbolSkip), m.Name, "could not be asked")
			e.Out.Printf("      %s\n", e.Out.Wrap(m.Error, 6))
		case m.Happened:
			e.Out.Status(e.Out.S(StyleGood, SymbolOK), m.Name, "happened")
		default:
			text := "this run never did it"
			if m.WasThere > 0 {
				text += fmt.Sprintf("; %s there before it started", plural(int(m.WasThere), "row was", "rows were"))
			}
			e.Out.Status(e.Out.S(StyleWarn, SymbolWarn), m.Name, text)
			if m.Description != "" {
				e.Out.Printf("      %s\n", e.Out.Wrap(m.Description, 6))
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
	if f := report.InvariantsFailed(); f != nil && report.InvariantsViolated() == 0 {
		return aferrors.Coded(aferrors.AFAGT012, "invariant", f.Where, "detail", f.Title+" "+f.Detail)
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
