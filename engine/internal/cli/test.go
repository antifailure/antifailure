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
	var scope, savePath, replayPath string
	var journey journeyOptions
	var attempts, concurrency int
	var headed, noCache, ci bool
	cmd := &cobra.Command{
		Use:   "test",
		Short: "Check your change and say if it is ready to merge",
		Long: strings.TrimSpace(`
Checks your change and gives one answer: ready to merge, not ready to merge, or
could not tell.

It reads what you changed since your branch left main, committed or not. It uses
the app copy that is up and restarts the services whose code changed. If none is
up, it starts one. The app copy stays up. Run af down to remove it.

It checks:

` + checkedList() + `

The change decides which of these run. A change to your app runs your tasks, your
data rules, the screens and the security checks. A migration is also applied to
a second copy of your data. Web services get a short traffic test unless
load.enabled is false. With load.enabled set to true the full load run follows
the change, as do faults you turned on. One line names what
was left out and why. A change to your tests, or to a file it cannot classify,
runs everything. A change to nothing but documentation that no check reads starts
nothing.

Your checks run as well. A check is a command that passes or fails by its exit
code. A project that has only checks needs no app copy.

Use --scope app to check the whole app even when only prose changed.
Use --scope feature:profile for tasks and checks named profile or starting
with profile-. It checks all rules against bad data, but only expects new
rows for rules in that group. It does not judge the whole change.

--only is the quick path. It runs the tasks and checks you name on the app copy
as it is, and it does not say if the change is ready to merge. If that copy is
older than the code on disk, one line says so.

af ci makes the same checks on an app copy of its own, runs all of them, and
removes the app copy.

A task is blocked when it could not be tested, for example because the browser
crashed. Blocked does not count as a failure of your app, and it is never a pass.
The command exits 8 when a task or a data rule fails, and 9 when nothing could be
tested. Under the default policy, missing setup for a task with an expectation
also exits 9. Any other problem exits as it does in af ci.

If you use a control plane and your organization turned on Artifact storage,
videos, traces and screenshots are uploaded to it. Set AF_ARTIFACTS=local to keep
them on this machine.
`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts := CheckOptions{
				Branch: branch, Scope: scope, Only: only, Fresh: ci, NoCache: noCache, Runner: runner,
				Attempts: attempts, Concurrency: concurrency, Headed: headed,
			}
			for _, flag := range []string{"save-journey", "replay-journey", "save-decisions", "replay-decisions"} {
				if cmd.Flags().Changed(flag) && strings.TrimSpace(cmd.Flag(flag).Value.String()) == "" {
					return &usageError{err: fmt.Errorf("provide a decision file path")}
				}
			}
			if cmd.Flags().Changed("journey-number") && (journey.save == "" || journey.number <= 0) {
				return &usageError{err: fmt.Errorf("use a positive --journey-number with --save-journey")}
			}
			if cmd.Flags().Changed("journey-part") && (journey.part == "" || savePath == "" || journey.save != "" || opts.NoCache || opts.Fresh) {
				return &usageError{err: fmt.Errorf("use --journey-part ID:NUMBER with the original --save-decisions command and cache, without --save-journey")}
			}
			if journey.save != "" && savePath == "" {
				return &usageError{err: fmt.Errorf("use --save-journey alongside --save-decisions")}
			}
			if savePath != "" || replayPath != "" || journey.read != "" {
				return runDecisions(cmd.Context(), e, opts, savePath, replayPath, journey)
			}
			return runTest(cmd.Context(), e, opts)
		},
	}
	cmd.Flags().StringVar(&savePath, "save-decisions", "", "Save web tasks and data checks from a disposable local copy to a new file")
	cmd.Flags().StringVar(&replayPath, "replay-decisions", "", "Compare the same scope on a new local copy with a saved decision file")
	cmd.Flags().StringVar(&journey.part, "journey-part", "", "Continue one group of waiting paths with ID:NUMBER from a stopped local recording")
	cmd.Flags().StringVar(&journey.save, "save-journey", "", "Alongside --save-decisions, save one completed path to a separate file, preferring a failure")
	cmd.Flags().IntVar(&journey.number, "journey-number", 0, "Choose a completed path by number, starting at 1, with --save-journey")
	cmd.Flags().StringVar(&journey.read, "replay-journey", "", "Compare one completed path on fresh copies without continuing the full run")
	cmd.MarkFlagsMutuallyExclusive("save-decisions", "replay-decisions", "replay-journey")
	cmd.Flags().StringVar(&scope, "scope", "change", "Check the change, the whole app (app), or a group of tasks and checks (feature:NAME)")
	cmd.Flags().StringArrayVar(&only, "only", nil,
		"Run only these tasks, by name")
	cmd.Flags().IntVar(&attempts, "attempts", defaultAttempts, "How many times to try a task before deciding its result")
	cmd.Flags().IntVar(&concurrency, "concurrency", 0,
		"The most tasks marked independent to run at once. 0 uses AF_CONCURRENCY when it is set, or else the smaller of 4 and your CPU count")
	cmd.Flags().BoolVar(&headed, "headed", false, "Show the browser window")
	cmd.Flags().BoolVar(&noCache, "no-cache", false,
		"Run every check again, even when nothing it reads has changed")
	cmd.Flags().BoolVar(&ci, "ci", false, "Run in CI mode, which always uses a new database")
	cmd.Flags().StringVar(&runner, "runner", "", "Path to the runner's entry point")
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to test (default: the current branch)")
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
			s += ". 1 call reported no usage and counts as zero"
		} else {
			s += fmt.Sprintf(". %s calls reported no usage and count as zero", groupDigits(u.UnreportedCalls))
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
	e.Out.Printf("  %s\n", e.Out.S(StyleDim, "data rules"))
	for _, inv := range report.Invariants {
		switch {
		case inv.Error != "":
			text := "could not be checked"
			if inv.Attempts > 1 {
				text = fmt.Sprintf("could not be checked (after %d checks)", inv.Attempts)
			}
			e.Out.Status(e.Out.S(StyleAccent, SymbolSkip), inv.Name, text)
			e.Out.Printf("      %s\n", asData(e.Out.Wrap(inv.Error, 8), 6))
			if inv.WatchError != "" {
				e.Out.Printf("      %s\n", asData(e.Out.Wrap("While the workflows ran: "+inv.WatchError, 8), 6))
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
			printNote(e, inv)
			printRows(e, inv.Healed.Columns, inv.Healed.Evidence)
		case inv.Held:
			text := fmt.Sprintf("held in %s", (time.Duration(inv.DurationMs) * time.Millisecond).Round(time.Millisecond))
			if inv.Attempts > 1 {
				text = fmt.Sprintf("held after %d checks in %s", inv.Attempts, inv.WaitedText())
			} else if inv.Asked > 0 {
				text = fmt.Sprintf("held at the end, asked %d times while the workflows ran", inv.Asked)
			}
			e.Out.Status(e.Out.S(StyleGood, SymbolOK), inv.Name, text)
			if inv.WatchError != "" {
				printNote(e, inv)
			}
		default:
			text := "does not hold"
			if inv.TimedOut {
				text = fmt.Sprintf("does not hold after %s (%d checks)", inv.WaitedText(), inv.Attempts)
			}
			e.Out.Status(e.Out.S(StyleBad, SymbolFail), inv.Name, text)
			if inv.Description != "" {
				e.Out.Printf("      %s\n", e.Out.Wrap(inv.Description, 6))
			}
			printNote(e, inv)
			printRows(e, inv.Columns, inv.Rows)
			if inv.More {
				e.Out.Printf("      %s\n", e.Out.S(StyleDim, "and more. Run the query to see them all"))
			}
		}
	}
}

// printNote writes what is ours to say about a result, and under it what the
// database said.
func printNote(e *Env, inv env.InvariantResult) {
	if inv.Note != "" {
		e.Out.Printf("      %s\n", e.Out.S(StyleDim, e.Out.Wrap(inv.Note, 6)))
	}
	if inv.WatchError != "" {
		e.Out.Printf("      %s\n", asData(e.Out.Wrap("The database said: "+inv.WatchError, 8), 6))
	}
}

func printRows(e *Env, columns []string, rows [][]string) {
	if len(rows) == 0 {
		return
	}
	e.Out.Printf("      %s\n", e.Out.S(StyleDim, asData(strings.Join(columns, "  "), 6)))
	for _, row := range rows {
		e.Out.Printf("      %s\n", asData(strings.Join(row, "  "), 6))
	}
}

// asData marks every line of text that a database had a part in, for a place that is
// indent wide. What we print goes into the log of a CI job, and GitHub Actions and
// Azure Pipelines obey some lines of it: "::name::" at the start of one, and "##[name]"
// or "##vso[name]" anywhere. Nobody who can write a row may do that, so each line goes
// through oneLineOnly. Wrap the text for indent+2 before this and colour it after: a
// change to it in between could put a command together again.
func asData(text string, indent int) string {
	pad := strings.Repeat(" ", indent)
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = "| " + oneLineOnly(strings.TrimPrefix(line, pad+"  "))
	}
	return strings.Join(lines, "\n"+pad)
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
			e.Out.Printf("      %s\n", asData(e.Out.Wrap(m.Error, 8), 6))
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
		detail = "antifailure.yaml lists no tasks to run"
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
		return gateError(*f)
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
	return "(name unknown)"
}
