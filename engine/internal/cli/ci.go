package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/codehost"
	"github.com/antifailure/antifailure/engine/internal/egress"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// af ci is the whole check in one command, because that is how it is used.
//
// A workflow file that calls five commands and threads their output together
// is a workflow file every user copies, edits slightly, and gets subtly wrong.
// One command that brings the environment up, runs the agents, writes the
// comment, and tears down whatever happens is a workflow file nobody has to
// understand.
//
// Teardown is not a later step, because a step that runs after a failing step
// does not run, and an environment that outlives its pull request is the leak
// this product exists to prevent. It is called explicitly before the report is
// written, with a deferred call behind it as the safety net for a panic or an
// interrupt. Deferred alone was the old shape, and it put the teardown after
// the report, which is why a run that could not remove its database reported
// pass.

func newCICommand(e *Env) *cobra.Command {
	var branch, output, jsonOutput, docsBase, runner, baseline, saveBaseline string
	var skipTeardown, withLoad, withLoadDuringAgents, noCache bool
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "ci",
		Short: "Start an app copy, run every check, write a report, clean up",
		Long: strings.TrimSpace(`
The whole check in one command, for a pull request. It checks:

` + checkedList() + `

The agents drive the tasks, your data rules are checked against the data, the
migrations are rehearsed against a temporary copy of the database, and what the
app copy reached for is summed up. Every finding is ranked by the policy block
in antifailure.yaml, which decides what fails the check and what is only
reported.

Reports written to a file leave out private rows returned by data checks.
Run 'af ci -o json' on your own computer to see those rows.

Web services get a short traffic test after all other checks. It uses the pages
that tasks opened in this run. Set load.enabled to false to skip it, or to true
for the full load run. If there is no traffic source, the full load run sends
only read requests, to the exact pages listed under load.safe_routes, or to the
home page if none are listed. This does not measure production traffic.

The short test always runs last and needs 90 seconds left. Only the full load run
can run at the same time as the agents, with load.during_agents or
--load-during-agents. The database insights then include the queries it made.

A change to code is compared with the commit it is based on, in a second app
copy driven the same way. With eight processors free the two run side by side,
and with sixteen the pages are checked beside them in a third. The others are
gone before load is measured. With fewer free they run one after another.

Every phase is timed. The run ends with a table of where the time went, the JSON
report carries the same list under phases, and each phase is on the event stream
as phase.started and phase.finished.

Cleanup happens whatever the outcome, including a failure and including an
interrupt, because an app copy that outlives its pull request is the leak this
product exists to prevent. It happens before the report is written, so a clean
up that left something behind is in the report rather than after it.

A real finding exits non zero, and so does a run that checked nothing, with a
code of its own. If setup blocks a task with an expectation, the default
policy returns 9 even when another task passed. Optional skips can still exit zero.
A browser dialog that stops the last step counts under policy.unevaluated,
which defaults to fail.
`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, timeout)
				defer cancel()
			}

			// Before the orchestrator, which is before anything at all.
			// A pull request from a fork the policy does not allow gets a
			// report saying nothing ran and no environment, and the order
			// is the security property: an orchestrator resolves providers
			// and names an environment, so refusing after building one is
			// refusing after doing part of what was refused.
			//
			// A refused run still checks tracked files for leaked keys and
			// vulnerable packages. It can fetch the public advisory database
			// without sending package names or running code from the fork.
			if fork := forkGate(e); fork.Refused {
				announceComment(e)
				return refusedRun(ctx, e, forkRun(e, branch, docsBase, fork), output, jsonOutput)
			}
			if why := nothingToCheck(ctx, e); why != "" {
				announceComment(e)
				run := report.Run{Branch: branchName(e, branch), Commit: commitSHA(e), DocsBase: docsBase, NothingToCheck: why}
				return nothingCheckedRun(ctx, e, run, output, jsonOutput)
			}

			o, m, err := orchestratorWithManifest(e, branch)
			var drafted *draft
			if isNoManifest(err) {
				// No manifest is not the end of the check. The repository
				// has the workflow file, which is the one thing that could
				// not be drafted for it, and everything else can be. A
				// draft that cannot be made is a skipped run, which exits as
				// not judged and never as a pass: nothing was learned about
				// the change.
				drafted, err = draftManifest(ctx, e, gitRoot(e.WorkDir))
				if err != nil {
					announceComment(e)
					return refusedRun(ctx, e, undraftableRun(e, branch, docsBase, err), output, jsonOutput)
				}
				o, m, err = orchestratorWithManifest2(e, lifecycleOptions{
					branch: branch, manifest: drafted.Manifest, root: drafted.Root,
				})
			}
			if err != nil {
				announceComment(e)
				return unusableManifest(ctx, e, cleanError(err, cleanerFor(e)), branch, docsBase, output, jsonOutput)
			}
			// github.comment, which nothing read until now. Resolved before
			// each place a report is written, so that no two exits from this
			// command can disagree about whether there is a comment.
			announceComment(e)
			out := runChangeCheck(ctx, e, liveTarget{Orchestrator: o, getenv: e.Getenv}, m, checkOptions{
				command: "af ci", plan: everything(m, withLoad),
				branch: branch, docsBase: docsBase, runner: runner,
				baseline: baseline, saveBaseline: saveBaseline, timeout: timeout,
				loadWithAgents: withLoadDuringAgents, noCache: noCache, attempts: defaultAttempts,
				history: o, drafted: drafted, throwaway: true, fresh: true, keep: skipTeardown,
				report: func(run report.Run) { writeReport(e, run, output, jsonOutput) },
			})
			return ciEnd(e, out)
		},
	}
	// --report, not --output.
	//
	// A local --output shadows the persistent one, so on this command alone
	// -o meant "a file to write" while everywhere else it means "text or
	// json". `af ci -o json` wrote the pull request comment to a file called
	// `json`, silently, and af ci had no machine readable output at all,
	// which is notable for the one command written for CI. Renaming it frees
	// -o to mean here what it means everywhere.
	cmd.Flags().StringVar(&output, "report", "", "Write the report here as well as to the terminal")
	// The same report, as JSON, for something that has to read it rather than
	// display it. Not -o json, which is the whole terminal's format: a step
	// that prints progress and captures a machine readable result cannot use
	// one switch for both, and redirecting stdout to a file gives up the
	// progress a person watching the job is there for.
	//
	// It exists because the hosted control plane's pull request check needs
	// the counts and the environment name, and reading them back out of the
	// Markdown would be a parser for prose.
	cmd.Flags().StringVar(&jsonOutput, "report-json", "",
		"Write the same report here as JSON, for a program to read")
	cmd.Flags().BoolVar(&skipTeardown, "keep", false, "Leave the app copy up, for debugging a failure")
	cmd.Flags().BoolVar(&noCache, "no-cache", false,
		"Run every check again, even when nothing it reads has changed since its last run")
	cmd.Flags().BoolVar(&withLoad, "load", false,
		"Generate load even when the manifest's load block is off")
	cmd.Flags().BoolVar(&withLoadDuringAgents, "load-during-agents", false,
		"Overlap only the full load run with the agents. The short test runs last")
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "Give up after this long")
	cmd.Flags().StringVar(&docsBase, "docs", "", "Where documentation links point")
	cmd.Flags().StringVar(&runner, "runner", "", "Path to the runner's entry point")
	cmd.Flags().StringVar(&branch, "branch", "", "Name of the branch, defaulting to the checked out one. The files checked are always the ones checked out")
	cmd.Flags().StringVar(&baseline, "baseline", "",
		"Compare queries and plans against a report saved on the base branch")
	cmd.Flags().StringVar(&saveBaseline, "save-baseline", "",
		"Save this run's queries and plans, to compare a later branch against")
	return cmd
}

// browserNotes adds what the browsers of the whole run have to say, once each. Why
// something was not watched is said with the counts it is missing from.
func browserNotes(notes, said, unwatched []string) []string {
	notes = slices.DeleteFunc(notes, func(n string) bool { return slices.Contains(said, n) || slices.Contains(unwatched, n) })
	return append(notes, said...)
}

// showData prints here what the report has no place for: the rows of a break that
// healed, and why something could not be asked while the workflows ran. The report
// sends its reader to a run on their own machine for them. The log of a CI job is
// read by more people than that, so there nothing is printed.
func showData(e *Env, rep *env.TestReport, clean func(string) string) {
	if sharedLog(e) {
		return
	}
	here, shown := e.besideTheReport(), redact.Copy(rep, clean, printedAsWritten)
	shown.Invariants = slices.DeleteFunc(slices.Clone(shown.Invariants), func(i env.InvariantResult) bool {
		return i.Violated() || i.Healed == nil && i.WatchError == ""
	})
	printInvariants(here, shown)
	printMustHappen(here, shown)
}

// besideTheReport is where a sentence goes that only this machine may have. It is
// the output, and the error stream when the output is a document or is kept quiet.
func (e *Env) besideTheReport() *Env {
	if e.Out.Format != FormatJSON && !e.Out.Quiet {
		return e
	}
	beside := *e
	beside.Out = NewOutput(e.Out.Err, e.Out.Err)
	return &beside
}

func recordChaosFailure(run *report.Run, chaos *env.ChaosRun, err error, gate report.Policy) []report.Finding {
	var findings []report.Finding
	if chaos != nil {
		run.Chaos = &chaos.Report
		findings = append(findings, chaos.Findings...)
	} else {
		run.Chaos = &report.Chaos{Skipped: "Fault injection did not complete: " + err.Error()}
	}
	return append(findings, report.Finding{
		Rule: env.RuleFaultRefused, Level: gate.ChaosUnverified,
		Title:  "Fault injection did not complete",
		Detail: err.Error(),
		Fix:    "Fix the fault setup error and run the check again.",
	})
}

// ciRunGrace is how long after a run's budget the environment is left before
// the reaper may take it.
//
// It is not slack in the run. The run is over by its budget or it has crashed;
// this is the window between "the budget passed" and "the reaper's next sweep
// noticed", plus enough margin that a sweep does not race a teardown that is
// still finishing. An hour is comfortably more than any sweep interval and
// still an order of magnitude below the day-long default it replaces. The env
// lock is the real protection against reaping live work, and it holds
// regardless of this value; this only sets how long a CRASHED run's husk sits
// before collection.
const ciRunGrace = time.Hour

// ciFallbackBudget is the run budget assumed when the deadline was switched off
// with --timeout 0. A run with no deadline still gets a bounded environment,
// because the alternative is the day-long default and a day of paying for a
// crash. Generous, because a run that removed its deadline expects to be long,
// and the env lock defers the reaper for as long as the run is actually alive
// no matter how short this is.
const ciFallbackBudget = 2 * time.Hour

// ciRunTTL is the lifetime af ci stamps on its throwaway environment: the run's
// own budget plus a grace, never longer than the environment would ordinarily
// live.
//
// The budget is af ci's own --timeout, which is the hard deadline the run will
// not exceed and so is exactly the right bound. The environment cannot usefully
// outlive the run by more than the grace, and a day-long lifetime on a run that
// is over in thirty minutes is the difference between a reaper that collects a
// crashed run within the hour and one that collects it tomorrow.
//
// Capped at the manifest's ordinary lifetime because the only direction this
// moves is shorter: a repository that already chose a lifetime below
// budget+grace meant it, and a throwaway run has no business living longer than
// a real environment on the same machine.
func ciRunTTL(timeout time.Duration, m *schema.Manifest) time.Duration {
	budget := timeout
	if budget <= 0 {
		budget = ciFallbackBudget
	}
	ttl := budget + ciRunGrace
	if mt := manifestTTL(m); mt > 0 && ttl > mt {
		ttl = mt
	}
	return ttl
}

// manifestTTL is the manifest's own runtime.ttl as a duration, or zero when
// there is no manifest, no runtime block, or an unparseable value. Zero means
// "no ceiling to cap against", which is the safe reading here: it leaves the
// budget-derived lifetime in force rather than lengthening it.
func manifestTTL(m *schema.Manifest) time.Duration {
	if m == nil || m.Runtime == nil {
		return 0
	}
	d, err := manifest.ParseDuration(m.Runtime.TTL)
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

// undraftableRun is the report for a repository with no manifest and nothing
// a manifest could be drafted from.
//
// Skipped, not failed, and the next command is named. The reader is somebody
// who installed the workflow and opened a pull request, and what they need
// is the one command that finishes the setup rather than a code.
func undraftableRun(e *Env, branch, docsBase string, cause error) report.Run {
	// Drafted stays false. The sentence it turns on says a drafted manifest
	// was used, and none was.
	return report.Run{
		Branch: branchName(e, branch), Commit: commitSHA(e), DocsBase: docsBase,
		Skipped: "There is no antifailure.yaml in this repository and one could not be " +
			"drafted from it: " + validationDetail(cause) + " Run `af init` in the repository " +
			"root, answer what it asks, and commit the file.",
	}
}

// explorer is the one method exploreConfigured needs, so the wiring below has
// a test of its own. The defect being repaired was a capability with no caller
// at all, and a call site inside a command body that needs Docker to reach is
// a call site nothing can assert.
type explorer interface {
	Explore(context.Context, env.ExploreOptions) (*explore.Report, error)
}

// declaredExploration is the report field an enabled manifest requires.
//
// Nil when the manifest did not ask for exploration, because an absent field
// and an empty one mean different things: nothing was configured, against a
// configured experiment that produced nothing. Only the second is incomplete.
func declaredExploration(m *schema.Manifest) *report.Exploration {
	if m == nil || m.Explore == nil || !m.Explore.Enabled {
		return nil
	}
	x := &report.Exploration{}
	for _, goal := range m.Explore.Goals {
		x.Declared = append(x.Declared, goal.Name)
	}
	return x
}

// exploreConfigured runs the goals and folds what the browser saw into the
// report. A refusal is recorded rather than returned, because an exploration
// that could not run is an incomplete experiment and not a failed change, and
// whatever it did manage to observe before refusing is still evidence.
func exploreConfigured(
	ctx context.Context, x explorer, opts env.ExploreOptions, into *report.Exploration,
) {
	observed, err := x.Explore(ctx, opts)
	if err != nil {
		into.Unavailable = err.Error()
	}
	if observed != nil {
		into.Results = observed.Explorations
		into.VisitorOnly = slices.Contains(observed.Notes, report.VisitorLimit)
	}
}

// declaredWorkflows is how many workflows a run has to give an answer for. The
// results hold both kinds, so counting only the ones in a browser let a terminal
// result stand in for a missing one.
func declaredWorkflows(m *schema.Manifest) int {
	return len(m.Workflows) + len(m.TerminalWorkflows)
}

// accessProber runs the security access-probe pass. An interface for the same
// reason explorer is: the call site is reachable only through a live
// environment, so the ci wiring is tested against a fake prober rather than only
// through Docker. *env.Orchestrator satisfies it.
type accessProber interface {
	AccessProbe(context.Context, env.AccessProbeOptions) (*explore.Report, error)
}

// accessProbeConfigured runs the access-probe pass and folds the observations it
// made into the run's own access-probe channel, which the security collector
// reads for the authz differential. A refusal is a note rather than a failure,
// exactly as an exploration's is: an access probe that could not run is our
// tooling's gap and not a verdict about the change, and it must never redden a
// build. The observations ride a separate channel from the exploration so they
// are not judged by the exploration's completeness rules; nothing renders this
// channel as an exploration section.
func accessProbeConfigured(
	ctx context.Context, x accessProber, opts env.AccessProbeOptions, clean func(string) string, run *report.Run,
) {
	unfinished := func(reason string) {
		run.Unfinished = append(run.Unfinished, report.Unfinished{
			Check:  "The access check could not run, so nobody checked if one account can open another account's data",
			Reason: clean(reason),
		})
	}
	observed, err := x.AccessProbe(ctx, opts)
	if aferrors.Is(err, personas.ErrNoUsersTable) {
		// Somebody wrote this check, so it is not a normal limit.
		run.AccessProbe = &report.Exploration{Unavailable: report.NoUsersTable}
		run.VisitorsOnly()
		unfinished(report.NoUsersTable)
		return
	}
	if err != nil {
		unfinished(err.Error())
		return
	}
	if observed == nil || len(observed.Explorations) == 0 {
		unfinished("it returned no result")
		return
	}
	run.AccessProbe = &report.Exploration{Results: observed.Explorations}
	for _, r := range observed.Explorations {
		skipped := false
		for _, step := range r.Steps {
			// One account that could not sign in leaves every object untried as
			// that account, and the others still return a result that looks whole.
			if who, ok := strings.CutPrefix(step, accessSkipped); ok {
				skipped = true
				run.Unfinished = append(run.Unfinished, report.Unfinished{
					Check:  "The access check did not try every account",
					Reason: clean(who),
				})
			}
		}
		if r.Outcome.Verdict != report.VerdictPass && !skipped {
			unfinished(r.Outcome.Detail)
		}
	}
}

// accessSkipped opens the step runner/src/access.ts writes for an account it
// could not sign in as.
const accessSkipped = "Skipped "

// shouldRunLoad honors the manifest and permits an explicit upward override.
// The flag cannot silently disable a check the manifest requires.
func shouldRunLoad(m *schema.Manifest, forced bool) bool {
	return forced || m.AutomaticLoad() || (m != nil && m.Load != nil && m.Load.Enabled)
}

// ciExit turns the verdict into an exit status.
//
// Missing setup for required expectations has its own incomplete exit.
// Optional skips and budget gaps beside a pass can still exit zero.
// A last-step dialog, an unevaluated invariant and a check that could not run are
// different. Nobody looked at the data or ran the command, so they are a
// finding at policy.unevaluated, which defaults to fail; only a project that
// sets it to warn or ignore exits zero on them. Warn exits zero because that
// is what warn means. Flaky and unverified exit zero as they always have.
//
// The code names the worst finding, because the exit code is the only part of
// this a pipeline keeps and "1" tells it nothing.
func ciExit(run report.Run) error {
	if run.Verdict() != report.VerdictFail {
		if run.RequiredBlocked > 0 {
			return silent(aferrors.Coded(aferrors.AFAGT007, "detail", "a required task lacks setup or a verified response"))
		}
		// An unconfirmed resource code cannot turn a failure into exit zero.
		for _, f := range run.Findings {
			if f.NotChecked && insights.InterruptionFor(f.Title) == insights.UnconfirmedResource {
				return silent(gateError(f))
			}
		}
		return nil
	}
	if run.InvariantsViolated() > 0 {
		var first string
		for _, i := range run.Invariants {
			if i.Violated() {
				first = i.Name
				break
			}
		}
		return silent(aferrors.Coded(aferrors.AFAGT012,
			"invariant", first, "detail", "the statement returned rows"))
	}
	for _, w := range run.Workflows {
		if w.Verdict == report.VerdictFail {
			return silent(aferrors.Coded(aferrors.AFAGT002, "workflow", w.Name))
		}
	}
	if worst, ok := run.Worst(); ok && worst.Level == report.LevelFail {
		return silent(gateError(worst))
	}
	// Unreachable while Verdict only says fail for these three, and a return
	// rather than a panic because being wrong about that must not crash a
	// check that has already written its report.
	return silent(aferrors.Coded(aferrors.AFAGT002, "workflow", "(name unknown)"))
}

// verifyMasking reads the environment's own branch back.
//
// It is the branch rather than the golden it came from, because the branch is
// the database the agents used and it is the one somebody is being asked to
// trust. report.Verification existed with zero producers before this, which
// is exactly the shape that reads as a working feature from every angle except
// the one that counts: the field was declared, the renderer handled it, and no
// run ever filled it.
//
// A scan costs a sample of every text column, so policy.masking set to ignore
// skips it entirely rather than running it and discarding the answer.
func verifyMasking(
	ctx context.Context, e *Env, o *env.Orchestrator, gate report.Policy, run *report.Run,
) *report.Verification {
	if gate.Masking == report.LevelIgnore {
		return nil
	}
	e.Out.Section("Scanning the app copy's database")
	rep, err := o.MaskVerify(ctx)
	if err != nil {
		// Not a finding. A scan that could not run is a fact about us, and
		// counting it against the change is the thing blocked exists to
		// prevent.
		return &report.Verification{Unavailable: err.Error()}
	}
	return reportScan(e, run, rep)
}

func reportScan(e *Env, run *report.Run, rep verify.Report) *report.Verification {
	v, note := verificationOf(rep)
	if note != "" {
		// A column nobody could read is not a column that passed.
		run.Notes = append(run.Notes, note)
	}
	if why := v.NothingToScan(); why != "" {
		e.Out.Println("  " + why)
	} else if v.Clean {
		e.Out.Status(SymbolOK, "scan passed",
			fmt.Sprintf("%d columns, %d rows sampled", v.Columns, v.RowsSampled))
	}
	return v
}

// cleanupOf is what a teardown says in the comment. A provider's own words are
// in it, so they are redacted.
func cleanupOf(clean func(string) string, td *env.Teardown, downErr error) *report.Cleanup {
	cl := &report.Cleanup{}
	if td != nil {
		cl.Removed = td.Removed
		for _, p := range td.Pending {
			cl.Pending = append(cl.Pending,
				clean(fmt.Sprintf("%s %s: %s", p.Kind, p.ID, p.Reason)))
			cl.Kinds = append(cl.Kinds, p.Kind)
			if p.Unproven {
				cl.Unproven++
			}
		}
	}
	if downErr != nil {
		cl.Error = clean(downErr.Error())
	}
	return cl
}

// verificationOf turns a scan into what the comment says about it, and the
// note a scan that could not read a column owes the reader.
//
// Split out of verifyMasking, which reads a live environment, so that the one
// step deciding whether a leaked column reaches the comment can be driven by a
// scan of a real database without one. saysno_test.go is the caller that
// exercises it, and the reason it has to exist is the whole subject of that
// file: a check whose refusal path is only ever described is a check nobody
// has watched refuse.
//
// The empty note rather than a slice, because there is at most one and a
// caller that appends a slice of length zero reads as though there could be
// several.
func verificationOf(rep verify.Report) (*report.Verification, string) {
	v := &report.Verification{
		Clean: rep.Clean(), Columns: rep.Columns, RowsSampled: rep.RowsSampled,
	}
	for _, f := range rep.Findings {
		v.Findings = append(v.Findings, f.String())
		v.Open = append(v.Open, f.Schema+"."+f.Table+"."+f.Column)
	}
	for _, s := range rep.Skipped {
		column, _, _ := strings.Cut(s, ": ")
		v.Unread = append(v.Unread, column)
	}
	if len(rep.Skipped) == 0 {
		return v, ""
	}
	return v, fmt.Sprintf("the scan could not read %d columns: %s",
		len(rep.Skipped), strings.Join(rep.Skipped, ", "))
}

// Platform drivers can quote an entire private screen in both the diagnostic
// and the reproduction. Keep the original result available to local af test.
func sharedPlatformResults(m *schema.Manifest, results []env.WorkflowResult) []env.WorkflowResult {
	platforms := make(map[string]schema.Surface)
	for _, w := range m.TerminalWorkflows {
		platforms[w.Name] = schema.SurfaceTerminal
	}
	for _, w := range m.Workflows {
		switch w.Surface {
		case schema.SurfaceDesktop, schema.SurfaceIOS, schema.SurfaceAndroid:
			platforms[w.Name] = w.Surface
		}
	}
	if len(platforms) == 0 {
		return results
	}
	shared := slices.Clone(results)
	for i, r := range shared {
		surface, ok := platforms[r.Workflow]
		if !ok {
			continue
		}
		safe := env.WorkflowResult{Workflow: r.Workflow, DurationMs: r.DurationMs, Personality: r.Personality, Usage: r.Usage}
		safe.Outcome.Verdict = r.Outcome.Verdict
		safe.Outcome.Cause = r.Outcome.Cause
		switch {
		case r.Outcome.Cause == "expectation-not-met":
			safe.Outcome.Detail = "The " + string(surface) + " screen did not meet the declared expectation. Run this task locally to inspect the result."
		case r.Outcome.Verdict == report.VerdictBlocked:
			safe.Outcome.Detail = "Check the " + string(surface) + " driver, application and required controls locally."
		case r.Outcome.Verdict != report.VerdictPass:
			safe.Outcome.Detail = "Run the " + string(surface) + " task locally to inspect the result."
		}
		shared[i] = safe
	}
	return shared
}

// reportWorkflows carries the runner's results into the comment.
//
// Its own function for the same reason as verificationOf: the runner is a
// subprocess with a JSON boundary, so a test can drive the real one and needs
// the real translation afterwards rather than a copy of it written beside the
// assertion. A copy would agree with itself forever.
func reportWorkflows(results []env.WorkflowResult) []report.Workflow {
	out := make([]report.Workflow, 0, len(results))
	for _, r := range results {
		out = append(out, report.Workflow{
			Name: r.Workflow, Verdict: r.Outcome.Verdict, Cause: r.Outcome.Cause, Detail: r.Outcome.Detail,
			Steps: r.Outcome.Reproduction, Trace: r.Evidence.Trace, Watch: r.Watch,
			Visited: r.Visited, Requests: exploreRequests(r.Requests),
		})
	}
	return out
}

// reportInvariants carries what the data said into the comment.
func reportInvariants(in []env.InvariantResult) []report.Invariant {
	out := make([]report.Invariant, 0, len(in))
	for _, i := range in {
		out = append(out, report.Invariant{
			Name: i.Name, Description: i.Description, Held: i.Held,
			Columns: i.Columns, Rows: i.Rows, WithheldRows: i.WithheldRows, More: i.More,
			Error: i.Error, OwnError: i.OwnError, WatchError: i.WatchError, Note: i.Note,
			Attempts: i.Attempts, Waited: i.Waited(), TimedOut: i.TimedOut,
		})
	}
	return out
}

// The note of a run that compared no queries, and what a person can do about it.
const (
	noQueryBaseline   = "no baseline, so query counts are not compared. "
	saveQueryBaseline = "Save one on the base branch with " +
		"'af ci --save-baseline baseline.json' and pass it here with --baseline"
)

// readDatabase runs the Postgres native checks and turns them into findings.
//
// This is the headline promise reaching the place a customer sees it. The
// package has rehearsed migrations on a throwaway branch, sampled pg_locks and
// diffed query plans since phase 3; af ci never called it, so none of it ever
// reached a pull request and the only way to see a lock finding was to run
// af insights by hand.
//
// It always runs, including on a change with no migrations, and that is a
// deliberate decision rather than an oversight. There is no cheap way to know
// whether migrations are pending: af up applies the branch's migrations to the
// environment's own database, so asking that database what is pending returns
// nothing on exactly the pull requests that have migrations. Knowing costs a
// branch of the golden, which is the same branch the rehearsal needs, so the
// check is run rather than the question asked. A change with nothing pending
// pays for one branch and says so in a line. insights.migration_rehearsal
// turns it off.
//
// A failure here is a note rather than a finding. The database checks not
// running is a fact about us.
func readDatabase(
	ctx context.Context, e *Env, o *env.Orchestrator, gate report.Policy,
	cfg insights.Config, run *report.Run, baselinePath, savePath string, beside bool,
) []report.Finding {
	if !cfg.Enabled {
		// Said rather than passed over, and said before opening anything. A
		// report that silently omits a check reads exactly like a check that
		// found nothing.
		run.Notes = append(run.Notes,
			"the database checks did not run, because insights.enabled is false")
		return nil
	}
	e.Out.Section("Reading the database")
	opts := env.InsightsOptions{Limit: 20}
	if feature, ok := strings.CutPrefix(run.Scope, "feature:"); ok {
		opts.RollingFeature = feature
	}
	if baselinePath != "" {
		body, rErr := os.ReadFile(baselinePath)
		var prior insights.Baseline
		switch {
		case rErr != nil:
			run.Notes = append(run.Notes,
				"there is no baseline at "+baselinePath+", so queries and plans are not compared")
		case json.Unmarshal(body, &prior) != nil:
			run.Notes = append(run.Notes,
				"the baseline at "+baselinePath+" could not be read, so queries and plans are not compared")
		default:
			opts.Baseline = &prior
		}
	}

	full, err := o.RunInsights(ctx, opts)
	if err != nil {
		run.Notes = append(run.Notes, "the database checks did not run: "+err.Error())
		return nil
	}
	if savePath != "" {
		body, mErr := json.MarshalIndent(
			insights.BaselineOf(full), "", "  ")
		if mErr == nil {
			if wErr := os.WriteFile(savePath, body, 0o644); wErr != nil {
				e.Out.Printf("  could not save the baseline: %v\n", wErr)
			} else {
				e.Out.Printf("  baseline saved to %s\n", savePath)
			}
		}
	}
	// Beside the base twin the counts are compared later, and that says so itself.
	if opts.Baseline == nil && !beside && gate.QueryRegression != report.LevelIgnore {
		run.Notes = append(run.Notes, noQueryBaseline+saveQueryBaseline)
	}

	// From the same run rather than a second one. The statistics and the
	// migration findings come out of one report, and asking for insights twice
	// would rehearse the migrations `af up` has already applied.
	run.Insights = summariseInsights(full.Stats)

	findings, migration := migrationFindings(full, gate)
	run.Migration = migration
	return findings
}

// summariseInsights reduces the full report to what fits in a comment.
//
// Three facts, because the audience has thirty seconds: which tables the run
// read end to end, what the slowest statement cost, and how many indexes
// nothing touched. Everything else is what `af insights` is for.
func summariseInsights(r insights.Report) *report.Insights {
	out := &report.Insights{Missing: r.Missing}
	for _, s := range r.Scans {
		out.Sequential = append(out.Sequential, report.Scan{
			Table: s.Table, Scans: s.SeqScans, Rows: s.LiveRows,
		})
		if len(out.Sequential) == 3 {
			break
		}
	}
	for _, q := range r.Queries {
		if q.TotalMs > out.SlowestMs {
			out.Slowest, out.SlowestMs = q.Text, q.TotalMs
		}
	}
	for _, i := range r.Unused {
		out.Unused = append(out.Unused, i.Table+"."+i.Name)
	}
	if len(out.Sequential) == 0 && out.Slowest == "" && len(out.Unused) == 0 && len(out.Missing) == 0 {
		// Nothing to say and nothing missing. A section reading "no table
		// read end to end" is still worth printing, because it is the
		// difference between checked and not checked.
		return out
	}
	return out
}

// writeReport prints the comment and writes it where a workflow can post it.
func writeReport(e *Env, run report.Run, output, jsonOutput string) {
	// Before anything is rendered: escaping or cutting a secret hides it from
	// the redactor and not from a reader.
	run = redactedReport(e, run)
	if run.Conclusion == nil {
		// Answered before a manifest was read, so there is no policy to name.
		run.Conclusion = run.Conclude(report.Policy{})
	}
	shared := run.ForSharing()
	if output != "" {
		body := run.Comment()
		if err := os.WriteFile(output, []byte(body), 0o644); err != nil {
			e.Out.Printf("  could not write the report to %s: %v\n", output, err)
		}
	}
	if jsonOutput != "" {
		// Marshalled and then written, rather than encoded into the file. A
		// failed marshal that had already truncated the file would leave
		// whatever reads this looking at half a report, which is worse than
		// looking at none: half a report decodes, and the counts it carries
		// are wrong rather than absent.
		if encoded, err := json.MarshalIndent(shared, "", "  "); err != nil {
			e.Out.Printf("  could not encode the report as JSON: %v\n", err)
		} else if err := os.WriteFile(jsonOutput, append(encoded, '\n'), 0o644); err != nil {
			e.Out.Printf("  could not write the report to %s: %v\n", jsonOutput, err)
		}
	}
	// Also appended to the job summary when there is one, so a run shows its
	// result without anybody opening the log.
	if summary := e.Getenv("GITHUB_STEP_SUMMARY"); summary != "" {
		if f, err := os.OpenFile(summary, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644); err == nil {
			_, _ = f.WriteString(shared.Markdown())
			_ = f.Close()
		}
	}
	// A runner writes its terminal to the job log.
	if sharedLog(e) {
		run = shared
	}
	if e.Out.Format == FormatJSON {
		_ = e.Out.JSON(run)
		return
	}
	e.Out.Println("")
	e.Out.Raw(run.Markdown())
}

// summariseEgress delegates to the shared reader.
func summariseEgress(decisions []local.Decision) *report.Egress {
	return egress.Summarise(decisions)
}

func branchName(e *Env, override string) string {
	if override != "" {
		return override
	}
	// The head of a pull request first, because HEAD is a merge commit on no branch
	// there and reporting that helps nobody.
	if ref := e.Getenv("GITHUB_HEAD_REF"); ref != "" {
		return ref
	}
	// GitHub Actions also names a branch for a schedule or a merge queue. There the
	// report goes by what git says.
	job := codehost.Read(e.Getenv)
	named := job.Head != "" && job.System != codehost.GitHubActions
	if named && job.ForPullRequest() {
		return job.Head
	}
	branch, err := currentBranch(e.WorkDir)
	if err != nil {
		return "unknown" // for the report of a run that was refused for it
	}
	if named && branch == codehost.NoBranch {
		return job.Head
	}
	return branch
}

func commitSHA(e *Env) string {
	if head := pullRequestHead(e); head != "" {
		return head
	}
	job := codehost.Read(e.Getenv)
	if job.Commit != "" && (job.System == codehost.GitHubActions || holdsCommit(e, job.Commit)) {
		return job.Commit
	}
	out, err := projectgit.Output(context.Background(), e.WorkDir, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// reportTeardown says what the deferred teardown did, including when it did
// nothing.
//
// This used to be one line inside the defer, guarded by `if downErr == nil`, so
// the two outcomes that matter were both silent. A teardown that could not
// reach the daemon printed nothing whatsoever, which on a green run is
// indistinguishable from --keep. A teardown that ran and left containers behind
// printed only how many it removed, and never that anything stayed. Either way
// a pull request went green with an environment still on the runner, which is
// the leak this command exists to prevent, reported as a success.
//
// It does not change the exit code, and that is a decision rather than an
// oversight. af ci's exit code is the verdict on the change under test; a
// container the daemon refused to remove is a fact about the runner, and
// failing somebody's correct pull request for it sends them to read their own
// diff. The leak check that does gate is G10, which counts what is left after
// the suites rather than trusting any one command's report. What this owes the
// reader is the sentence, and the sentence was missing.
func reportTeardown(e *Env, td *env.Teardown, err error) {
	if err != nil {
		// Named with the same next step the error catalog gives for AF-RUN-030,
		// because the situation is the same one and somebody reading a CI log
		// needs the command, not the diagnosis.
		e.Out.Printf("  %s cleanup did not run: %v\n", e.Out.S(StyleBad, SymbolFail), err)
		e.Out.Printf("    The app copy is still up. Run 'af down' where this ran.\n")
		return
	}
	if td == nil {
		return
	}
	e.Out.Printf("  cleaned up, %d resources removed\n", td.Removed)
	if len(td.Pending) == 0 {
		return
	}
	next := " Run 'af down' where this ran. The journal remembers what is left."
	if !slices.ContainsFunc(td.Pending, func(p provider.PendingResource) bool { return !p.Unproven }) {
		next = " This does not count against the change."
	}
	e.Out.Printf("  %s %d resources are still there.%s\n", e.Out.S(StyleBad, SymbolFail), len(td.Pending), next)
	for _, p := range td.Pending {
		e.Out.Printf("    %s/%s: %s\n", p.Kind, p.ID, p.Reason)
	}
}

// loadReport turns a load result into the report's section, against BOTH
// thresholds the manifest sets.
//
// The error rate threshold used to be thrown away here. The call was
// `p95, _ := o.Thresholds()` and then `res.Breaches(p95, 0)`, and Breaches
// short circuits on `errorRate > 0`, so a zero limit builds no error rate
// breach at all. A change that failed every request under load produced an
// empty Regressed list, never reached policy.load_regression, and merged
// green, while `af load run` on the same manifest and the same result exited
// non zero. Two commands, one manifest, opposite answers.
//
// It was invisible for a specific reason worth recording. `p95_increase` is
// refused under the `access_log` and `none` sources, so those projects passed
// (0, 0) and got nil back from a function that had nothing to compare. This
// repository's OWN manifest is `source: none` with `error_rate: 0.02`, so the
// dogfooding that would have caught it could not.
//
// The inert case is reported rather than passed over, which is the same
// argument `af load run` already makes: a threshold that was in force and
// measured nothing is not a threshold that held, and a report that omits it
// reads exactly like one that checked.
// The `refused` return was the third defect in that block and it was DISCARDED
// at the call site, so `af ci --load` said the same thing whether the safe list
// let through every route or one out of forty. `af load run` has always
// reported it. Found by `loadgolden`, which had the other half of this block.
func incompleteLoadReport(res *load.Result, refused []load.Route, cause error) *report.Load {
	if res == nil {
		res = &load.Result{}
	}
	var run report.Run
	l := loadReport(res, refused, 0, 0, &run)
	l.Unavailable = cause.Error()
	return l
}

func loadReport(
	res *load.Result, refused []load.Route, p95Increase, errorRate float64, run *report.Run,
) *report.Load {
	l := &report.Load{
		Sent: res.Sent, Rate: res.Rate, Clients: res.Clients,
		ErrorRate: res.ErrorRate, P95Ms: res.Overall.P95Ms,

		Source: res.Source,
	}
	l.Refused = refusedRoutes(refused)
	for _, route := range res.Routes {
		l.Routes = append(l.Routes, report.LoadRoute{
			Route: route.Route, Sent: route.Sent, Errors: route.Errors, P95Ms: route.Latency.P95Ms,
			MiddleMs: route.Latency.P50Ms, SlowestMs: route.Latency.MaxMs,
			BeforeMs: route.BaselineP95Ms, Production: route.HasBaseline, Compared: route.HasBaseline,
			Slower: route.HasBaseline && p95Increase > 0 && route.P95Increase > p95Increase,
		})
	}
	if res.Sent == 0 {
		l.Unavailable = "the load test finished without sending any requests"
	}
	for _, b := range res.Breaches(p95Increase, errorRate) {
		l.Regressed = append(l.Regressed, b.What)
	}
	if res.InertP95(p95Increase) {
		l.Unavailable = "no route had a baseline for the p95 limit you set"
		run.Notes = append(run.Notes,
			"load.thresholds sets p95_increase, but no route had a baseline to compare with, "+
				"so this limit was not checked")
	}
	return l
}

// refusedRoutes names the routes the generator would not send.
//
// nil for an empty list rather than an empty slice, so the report's line drops
// out entirely instead of printing a heading over nothing. A section saying
// "0 routes were not sent" is a line the reader pays for and learns nothing
// from.
func refusedRoutes(refused []load.Route) []string {
	if len(refused) == 0 {
		return nil
	}
	out := make([]string, 0, len(refused))
	for _, r := range refused {
		out = append(out, r.String())
	}
	sort.Strings(out)
	return out
}

// mergePhases adds the timings of a command that ran inside one of af ci's
// phases to rec. Each name gets prefix, so "up/database" says which command
// it came from, and each start is moved by offset, which is where that
// command began on af ci's own timeline. The timings are added without events,
// because the command already reported them while it ran.
func mergePhases(rec *phasetime.Recorder, offset float64, prefix string, ts []phasetime.Timing) {
	if len(ts) == 0 {
		return
	}
	out := make([]phasetime.Timing, len(ts))
	for i, t := range ts {
		t.Phase = prefix + t.Phase
		out[i] = t
	}
	rec.Add(offset, out)
}

// topLevelPhases keeps the phases af ci measured itself. A name with a slash
// was merged in from a command that ran inside a phase, and that command has
// already reported it on the event stream.
func topLevelPhases(ts []phasetime.Timing) []phasetime.Timing {
	var out []phasetime.Timing
	for _, t := range ts {
		if !strings.Contains(t.Phase, "/") {
			out = append(out, t)
		}
	}
	return out
}
