package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// CheckOptions are what a caller of CheckChange may choose. There is none that
// skips a check, weakens a rule or names a database: what to look at comes from
// the change, and what is a failure comes from the manifest.
type CheckOptions struct {
	Scope string
	// Branch is the branch to check, the checked out one when empty.
	Branch string
	// Only names workflows and checks to run and nothing else. Its report does not
	// answer for the change.
	Only []string
	// Fresh gives the copy a new branch of the masked copy.
	Fresh bool
	// NoCache runs every check again.
	NoCache bool
	// Runner is the path to the runner's entry point, found when empty.
	Runner                string
	Attempts, Concurrency int
	Headed                bool
}

// CheckChange checks the change in this directory and returns the report. It
// uses the copy that is up, or starts one and leaves it up.
//
// The error is why the check could not be made. A change that failed is not an
// error: the report says so, in Verdict and in Answer. A change of nothing but
// prose comes back with NothingToCheck saying so, as it does from af ci.
// Environment is empty when nothing is up afterwards.
//
// Neither the report nor the error carries a secret that this run knows.
//
// e.Out receives what a terminal shows while it runs. A caller whose standard
// output is a protocol passes an Env that writes somewhere else.
func CheckChange(ctx context.Context, e *Env, opts CheckOptions) (report.Run, error) {
	out, _, err := testChange(ctx, e, opts)
	if err != nil {
		return report.Run{}, err
	}
	return reportFor(out), couldNotCheck(out)
}

// reportFor is a run as a caller that prints nothing gets it.
func reportFor(out *checked) report.Run {
	run := out.Run
	if !out.Up {
		// A name here tells the caller that there is something to remove.
		run.Environment = ""
	}
	return run
}

// couldNotCheck is why a run has no answer, when something stopped it.
func couldNotCheck(out *checked) error {
	switch {
	case out.UpErr != nil:
		return out.UpErr
	case out.stopped != nil:
		return out.stopped
	case out.TestErr != nil:
		return out.TestErr
	}
	return out.ChecksErr
}

// ciEnd is what af ci ends with once its report is written. A run that was cut
// short is never a pass, whatever it had found by then.
func ciEnd(e *Env, out *checked) error {
	if out.UpErr != nil {
		if e.Out.Format == FormatJSON {
			// The report already includes the reason. Emit one document.
			if err := fileExit(out.files); err != nil {
				return err
			}
			return silent(out.UpErr)
		}
		return stoppedExit(e, out.UpErr, out.files)
	}
	if err := ciExit(out.Run); err != nil {
		return err
	}
	return out.stopped
}

// testChange is af test up to the point where something is printed.
func testChange(ctx context.Context, e *Env, opts CheckOptions) (*checked, *schema.Manifest, error) {
	if fork := forkGate(e); fork.Refused {
		return endedEarly(ctx, e, opts, forkRun(e, opts.Branch, "", fork), refuseFork(fork)), nil, nil
	}
	// The files of a branch somebody named are not on disk to be asked about.
	if (opts.Scope == "" || opts.Scope == "change") && len(opts.Only) == 0 && opts.Branch == "" {
		if why := nothingToCheckOnDisk(ctx, e); why != "" {
			return proseOnly(ctx, e, why)
		}
	}
	o, m, err := orchestratorWithManifest(e, opts.Branch)
	if err != nil {
		return endedEarly(ctx, e, opts, report.Run{
			Branch: branchName(e, opts.Branch), Commit: commitSHA(e),
			Skipped: "It could not be set up from antifailure.yaml: " + validationDetail(err),
		}, err), nil, nil
	}
	root := e.WorkDir
	if path, err := manifest.Find(e.WorkDir); err == nil {
		root = repoRoot(path)
	}
	out, err := testCopy(ctx, e, liveTarget{
		Orchestrator: o, getenv: e.Getenv, headed: opts.Headed,
		// A branch somebody named is read from its commits. The files on disk are the
		// checked out branch's.
		workingTree: opts.Branch == "",
	}, m, root, opts)
	if out != nil && (out.UpErr != nil && out.Started || out.failedMigration) {
		// Asked for in full, because an interrupt is one way to get here.
		reportStanding(context.WithoutCancel(ctx), e, o)
	}
	return out, m, err
}

// endedEarly is a run that ends before anything starts. It still runs the
// file checks, as af ci does.
func endedEarly(ctx context.Context, e *Env, opts CheckOptions, run report.Run, cause error) *checked {
	clean := cleanerFor(e)
	out := &checked{clean: clean, Plan: checkPlan{Only: opts.Only}, UpErr: cleanError(cause, clean)}
	if len(opts.Only) == 0 {
		out.files = filesWithoutPolicy(ctx, e, &run)
		run.Findings = out.files
	}
	out.Run = redactedReport(e, run)
	return out
}

// proseOnly is the answer for a change that no check reads, with the same words
// af ci has for it.
func proseOnly(ctx context.Context, e *Env, why string) (*checked, *schema.Manifest, error) {
	clean := cleanerFor(e)
	path, err := manifest.Find(e.WorkDir)
	if err != nil {
		return nil, nil, cleanError(err, clean)
	}
	m, err := manifest.Load(path)
	if err != nil {
		return nil, nil, cleanError(err, clean)
	}
	branch, err := environmentBranch(e, repoRoot(path))
	if err != nil {
		return nil, nil, cleanError(err, clean)
	}
	out := &checked{clean: clean, Run: report.Run{
		Environment: (env.Options{Root: repoRoot(path), Manifest: m, Branch: branch, Getenv: e.Getenv}).EnvironmentID(),
		Branch:      branchName(e, ""), Commit: commitSHA(e), NothingToCheck: why,
	}}
	out.files = fileFindings(ctx, e, report.Configure(m.Policy), &out.Run)
	out.Run.Findings = out.files
	out.Run = redactedReport(e, out.Run)
	code, _ := change.Fingerprint(ctx, projectRoot(e))
	keepResult(e, projectRoot(e), code, checkOptions{command: "af test"}, out)
	return out, m, nil
}

// testCopy is the part of testChange that a test can give a copy of its own.
func testCopy(
	ctx context.Context, e *Env, o checkTarget, m *schema.Manifest, root string, opts CheckOptions,
) (*checked, error) {
	run := checkOptions{
		command: "af test", branch: opts.Branch, runner: opts.Runner,
		noCache: opts.NoCache, fresh: opts.Fresh, attempts: opts.Attempts,
		concurrency: opts.Concurrency, headed: opts.Headed,
		oneAtATime: true, quietRows: true,
	}
	if run.attempts == 0 {
		run.attempts = defaultAttempts
	}
	var profile *change.Profile
	plan, err := scopePlan(m, opts)
	if err != nil {
		return nil, err
	}
	run.plan = plan
	if plan.Scope == "" && len(plan.Only) == 0 && !m.ChecksOnly() {
		run.planned = func(ctx context.Context) checkPlan {
			var err error
			profile, err = o.Change(ctx, env.ChangeOptions{Head: opts.Branch, Getenv: e.Getenv})
			plan := planForChange(m, os.DirFS(root), profile)
			printPlan(e, profile, err, plan)
			return plan
		}
	}
	out := runChangeCheck(ctx, e, o, m, run)
	out.Profile = profile
	return out, nil
}

// defaultAttempts is how many times a workflow is tried before it is called
// flaky or failed.
const defaultAttempts = 2

// printPlan says what the change is and what is left out because of it, before
// anything that takes time.
func printPlan(e *Env, p *change.Profile, err error, plan checkPlan) {
	switch {
	case err != nil:
		e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), e.Out.Wrap(
			"The change could not be read, so everything runs. "+cleanerFor(e)(err.Error()), 4))
	case p.Files == 0:
		e.Out.Printf("  %s\n", e.Out.Wrap("Nothing differs from "+p.Base+", so everything runs.", 2))
	case p.Everything && len(p.Unclassified) > 0:
		e.Out.Printf("  %s\n", e.Out.Wrap(fmt.Sprintf("%s changed since %s. No rule knows what %s is, so everything runs.",
			plural(p.Files, "file", "files"), p.Base, p.Unclassified[0]), 2))
	default:
		e.Out.Printf("  %s\n", e.Out.Wrap(fmt.Sprintf("%s changed since %s.", plural(p.Files, "file", "files"), p.Base), 2))
	}
	if line := skippedLine(plan.Skipped); line != "" {
		e.Out.Printf("  %s\n", e.Out.Wrap(line, 2))
	}
}

// testDocument is the JSON of af test: every field TestJSON always had, and what
// it checks now.
type testDocument struct {
	Scope     string            `json:"scope,omitempty"`
	Decisions []report.Decision `json:"decisions,omitempty"`
	Load      *report.Load      `json:"load,omitempty"`
	TestJSON
	// Answer is ready to merge, not ready to merge, or could not tell. Empty for a
	// run of named workflows.
	Answer   string `json:"answer,omitempty"`
	Headline string `json:"headline,omitempty"`
	Because  string `json:"because,omitempty"`
	// Findings are the problems no workflow, invariant or check row names.
	Findings []findingJSON `json:"findings"`
	// Skipped is what this change did not call for, and NotChecked is what it did
	// call for and has no answer.
	Skipped    []skippedPart `json:"skipped"`
	NotChecked []string      `json:"not_checked"`
	// URL is where the copy is, and Started says this run started it.
	URL     string `json:"url,omitempty"`
	Started bool   `json:"started"`
	// Restarted are the services of the copy that was up which got new code.
	Restarted []string `json:"restarted,omitempty"`
	// Degraded is what is wrong with the copy and changes no answer.
	Degraded []string `json:"degraded,omitempty"`
	// LeftOut are calls in the copy's log that were not judged, and why.
	LeftOut []skippedPart `json:"left_out,omitempty"`
}

type findingJSON struct {
	Rule    string `json:"rule"`
	Level   string `json:"level"`
	Older   bool   `json:"older,omitempty"`
	Title   string `json:"title"`
	Where   string `json:"where,omitempty"`
	Detail  string `json:"detail,omitempty"`
	Fix     string `json:"fix,omitempty"`
	FixLine string `json:"fix_line,omitempty"`
}

// ownFindings leaves out what the rows above already say.
func ownFindings(run report.Run) []report.Finding {
	var out []report.Finding
	for _, f := range run.Findings {
		switch {
		case f.Level == report.LevelIgnore,
			f.Rule == ruleWorkflowsUnverified, f.Rule == ruleCheckFailed, f.Rule == ruleUnevaluated,
			f.Rule == env.RuleMustHappen, f.Rule == env.RuleInvariantHealed,
			// The raw inspection has no answer from the target branch.
			strings.HasPrefix(f.Rule, "ui.") && !f.Older:
			continue
		}
		out = append(out, f)
	}
	return out
}

// testPhases is the timeline of af test under the names it always had. The phases
// of the workflow run were its own, and they still are.
func testPhases(in []phasetime.Timing) []phasetime.Timing {
	out := make([]phasetime.Timing, 0, len(in))
	for _, t := range in {
		if t.Phase == "agents" {
			continue
		}
		t.Phase = strings.TrimPrefix(t.Phase, "agents/")
		out = append(out, t)
	}
	return out
}

// runTest is af test.
func runTest(ctx context.Context, e *Env, opts CheckOptions) error {
	out, m, err := testChange(ctx, e, opts)
	if err != nil {
		return err
	}
	return finishTest(e, m, out)
}

// finishTest prints a run and turns it into the exit status.
func finishTest(e *Env, m *schema.Manifest, out *checked) error {
	stopped := couldNotCheck(out)
	if m == nil {
		// It ended before the manifest could be used.
		m = &schema.Manifest{}
	}
	rep := out.Test
	if rep == nil {
		rep = &env.TestReport{}
	}
	rep.Checks = env.CheckResultsOf(out.Checks)
	now := e.Clock.Now()
	// A run with no workflow to drive has not failed to verify one.
	noWorkflows := !out.Plan.App || m.ChecksOnly() || out.failedMigration
	warning, failure := checksVerdict(m, out.Checks, now)
	unevalWarning, unevalFailure := unevaluatedVerdict(m, rep.Invariants, out.Checks, now)
	if warning == "" {
		warning = unevalWarning
	}
	if failure == nil {
		failure = unevalFailure
	}
	verdict := testVerdict(rep, failure, noWorkflows)
	open := rep.UIFailed()
	if verdict == nil || rep.Failed == 0 && open != nil && open.NotChecked {
		// What af test did not look at before: the migrations, the masking, the
		// security checks, load and faults. The exit is the one af ci gives. It also
		// decides over a problem that nobody compared, because one of those can have
		// failed.
		if other := ciExit(out.Run); other != nil {
			verdict = other
		}
	}

	// Decided above from what came back, and printed from here on without secrets.
	rep, out = redactedTest(e, rep, out)
	if sharedLog(e) {
		rep.Results = sharedPlatformResults(m, rep.Results)
	}
	if e.Out.Format == FormatJSON {
		if stopped != nil {
			older := slices.ContainsFunc(out.Run.Findings, func(f report.Finding) bool { return f.Older })
			if len(out.files) == 0 && !older && (out.Run.Stopped == "" || !answered(out)) {
				return stopped
			}
			// Keep the error fields and the answer in one document.
			doc := documentOf(rep, out, out.clean)
			if len(out.files) == 0 && !older {
				if err := e.Out.JSON(struct {
					*ErrorJSON
					Answer     string   `json:"answer"`
					NotChecked []string `json:"not_checked"`
				}{errorIn(e, stopped), doc.Answer, doc.NotChecked}); err != nil {
					return err
				}
				return silent(stopped)
			}
			exit := fileExit(out.files)
			if exit == nil {
				exit = silent(stopped)
			}
			doc.NotChecked = append(doc.NotChecked, stopped.Error())
			if err := e.Out.JSON(doc); err != nil {
				return err
			}
			return exit
		}
		if err := e.Out.JSON(documentOf(rep, out, cleanerFor(e))); err != nil {
			return err
		}
		return verdict
	}

	printTest(e, rep, out, warning, stopped != nil)
	if stopped != nil {
		return stoppedExit(e, stopped, out.files)
	}
	return verdict
}

// fileExit is the exit of a file finding that fails the run, and nil without one.
func fileExit(files []report.Finding) error {
	for _, f := range files {
		if f.Level == report.LevelFail {
			return silent(gateError(f))
		}
	}
	return nil
}

// printedAsWritten are the words that choose how a row is printed.
var printedAsWritten = map[redact.Field]bool{
	{Of: reflect.TypeOf(env.WorkflowResult{}.Outcome), Name: "Verdict"}: true,
	{Of: reflect.TypeOf(env.WorkflowResult{}.Outcome), Name: "Cause"}:   true,
	{Of: reflect.TypeFor[env.CheckResult](), Name: "Verdict"}:           true,
	{Of: reflect.TypeFor[check.Result](), Name: "Verdict"}:              true,
	{Of: reflect.TypeFor[report.Finding](), Name: "Level"}:              true,
	{Of: reflect.TypeFor[report.Finding](), Name: "Rule"}:               true,
}

func sharedLog(e *Env) bool {
	return e.Getenv != nil && env.InCI(e.Getenv)
}

// redactedTest is what af test prints beside the report. Both hold what the
// application, a command or a database said.
func redactedTest(e *Env, rep *env.TestReport, out *checked) (*env.TestReport, *checked) {
	clean := cleanerFor(e)
	printed := *out
	printed.Checks = redact.Copy(out.Checks, clean, printedAsWritten)
	rep = redact.Copy(rep, clean, printedAsWritten)
	if sharedLog(e) {
		// The answer reads the run. The table and JSON read the runner's
		// results separately, including on a run of just one workflow.
		printed.Run = out.Run.ForSharing()
		rep.Invariants, rep.MustHappen = env.SharedInvariants(rep.Invariants), env.SharedMustHappen(rep.MustHappen)
	}
	return rep, &printed
}

func documentOf(rep *env.TestReport, out *checked, clean func(string) string) testDocument {
	doc := testDocument{
		Scope: out.Run.Scope, Decisions: out.Run.Decisions, Load: out.Run.Load,
		TestJSON: TestJSON{
			Passed: rep.Passed, Failed: rep.Failed, Flaky: rep.Flaky,
			Blocked: rep.Blocked, Unverified: rep.Unverified,
			Duration:   rep.Duration.Round(time.Millisecond).String(),
			Results:    rep.Results,
			Invariants: rep.Invariants,
			MustHappen: rep.MustHappen,
			Checks:     rep.Checks,
			Phases:     testPhases(out.Run.Phases),
			Usage:      rep.Usage,
			Coverage:   out.Run.Coverage,
			UI:         rep.UI,
		},
		Findings: []findingJSON{}, Skipped: out.Plan.Skipped, NotChecked: []string{},
		URL: out.Run.URL, Started: out.Started, Restarted: out.Replaced, LeftOut: out.LeftOut,
		Degraded: out.Degraded,
	}
	if slices.Contains(out.Run.Notes, report.VisitorLimit) {
		doc.Degraded = append(slices.Clone(doc.Degraded), report.VisitorLimit)
	}
	if doc.Skipped == nil {
		doc.Skipped = []skippedPart{}
	}
	for _, f := range ownFindings(out.Run) {
		doc.Findings = append(doc.Findings, findingJSON{
			Rule: f.Rule, Level: string(f.Level), Older: f.Older, Title: f.Title, Where: f.Where, Detail: f.Says(), Fix: f.Fix,
			FixLine: f.FixLine,
		})
	}
	if answered(out) {
		a := out.Run.Answer()
		doc.Answer, doc.Because = a.Says, a.Because
		if heading := out.Run.Recommendation(); heading != doc.Answer {
			doc.Headline = heading
		}
		doc.NotChecked = append(doc.NotChecked, notChecked(a, clean)...)
	} else if out.Plan.featureMigration && migrationOutcome(out.Run) == "incomplete" {
		doc.NotChecked = append(doc.NotChecked, "The feature's migrations were not verified.")
	}
	return doc
}

// answered reports whether a run says anything about the whole change. A run of
// named workflows does not.
func answered(out *checked) bool { return len(out.Plan.Only) == 0 }

// printTest is the terminal form.
func printTest(e *Env, rep *env.TestReport, out *checked, warning string, stopped bool) {
	e.Out.Println("")
	for _, d := range out.Run.Decisions {
		e.Out.Printf("  %s because %s.\n", d.Action, d.Why)
	}
	for _, r := range rep.Results {
		printWorkflowResult(e, r)
	}

	printInvariants(e, rep)
	printMustHappen(e, rep)
	printInterface(e, rep)
	if out.Run.Load != nil {
		e.Out.Println(out.Run.LoadSection())
	}
	printFindings(e, ownFindings(out.Run))

	// What the run noticed that belongs to no single workflow. A note nobody prints
	// is a note nobody has.
	notes := rep.Notes
	if out.Test == nil {
		notes = out.Run.Notes
	} else if slices.Contains(out.Run.Notes, report.VisitorLimit) && !slices.Contains(notes, report.VisitorLimit) {
		notes = append(slices.Clone(notes), report.VisitorLimit)
	}
	for _, n := range notes {
		e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), e.Out.Wrap(n, 4))
	}

	if len(out.Checks) > 0 {
		e.Out.Section("Checks")
		printCheckRows(e, out.Checks, e.Clock.Now())
	}
	if warning != "" {
		e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), warning)
	}

	e.Out.Println("")
	if out.Test != nil {
		e.Out.Printf("  %d passed, %d failed, %d flaky, %d blocked, %d unverified, in %s\n",
			rep.Passed, rep.Failed, rep.Flaky, rep.Blocked,
			rep.Unverified, rep.Duration.Round(time.Second))
	}
	if rep.Usage != nil {
		e.Out.Printf("  %s\n", formatUsage(rep.Usage))
	}
	if len(out.Checks) > 0 {
		printChecksSummary(e, out.Checks)
	}
	if cov := out.Run.Coverage; cov != nil {
		if text := cov.Text(10); text != "" {
			e.Out.Println("")
			e.Out.Raw(text)
		}
	}
	if rep.Blocked > 0 || rep.Unverified > 0 {
		e.Out.Println(e.Out.Wrap(
			"  Blocked means the runner or the app copy could not finish a task. "+
				"Unverified means a task ran and proved nothing either "+
				"way. Neither counts against your app, and a run made only of "+
				"them has not tested it.", 2))
	}
	renderPhases(e, testPhases(out.Run.Phases))
	printAnswer(e, out, stopped)
}

// notChecked is each check with no answer, in one sentence. The name and the
// reason come from the change, the application or a database, so secrets are taken
// out of them.
func notChecked(a report.Answer, clean func(string) string) []string {
	var out []string
	for _, g := range a.Gaps {
		line := g.Says
		if g.Name != "" {
			line += " " + clean(g.Name) + "."
		}
		if g.Reason == report.NoUsersTable {
			line += " Needs a test user."
		} else if g.Reason != "" {
			line += " " + clean(g.Reason)
		}
		out = append(out, line)
	}
	return out
}

// printFindings writes the problems that have no row of their own, the ones that
// stop the merge first.
func printFindings(e *Env, findings []report.Finding) {
	if len(findings) == 0 {
		return
	}
	section := ""
	for _, group := range []struct {
		level   report.Level
		older   bool
		section string
		symbol  string
	}{
		{report.LevelFail, false, "Problems", e.Out.S(StyleBad, SymbolFail)},
		{report.LevelWarn, false, "Problems", e.Out.S(StyleWarn, SymbolWarn)},
		{report.LevelWarn, true, "Older problems", e.Out.S(StyleDim, "older")},
	} {
		for _, f := range findings {
			if f.Level != group.level || f.Older != group.older {
				continue
			}
			if section != group.section {
				section = group.section
				e.Out.Section(section)
			}
			e.Out.Printf("  %s %s\n", group.symbol, e.Out.Wrap(f.Title, 4))
			if f.Where != "" {
				e.Out.Printf("      %s\n", e.Out.S(StyleDim, f.Where))
			}
			if says := f.Says(); says != "" {
				e.Out.Printf("      %s\n", e.Out.Wrap(says, 6))
			}
			if f.Fix != "" {
				e.Out.Printf("      %s\n", e.Out.S(StyleDim, e.Out.Wrap(f.Fix, 6)))
			}
			if f.FixLine != "" {
				e.Out.Printf("      %s\n", f.FixLine)
			}
		}
	}
}

// printAnswer ends the output with the one answer, what has none, and what is
// still running.
func printAnswer(e *Env, out *checked, stopped bool) {
	if out.UpErr != nil {
		// Somebody who stops the run did not ask for an answer.
		if answered(out) && out.Run.Stopped != "" && !errors.Is(out.UpErr, context.Canceled) {
			e.Out.Printf("  %s\n", e.Out.S(StyleBold, out.Run.Answer().Says))
		}
		return
	}
	switch {
	case stopped:
		// The error that follows is the answer. A run cut short never has another.
	case answered(out):
		a := out.Run.Answer()
		e.Out.Println("")
		e.Out.Printf("  %s\n", e.Out.S(StyleBold, out.Run.Recommendation()))
		e.Out.Printf("  %s\n", e.Out.Wrap(a.Because, 2))
		if gaps := notChecked(a, cleanerFor(e)); len(gaps) > 0 {
			e.Out.Println("  Not checked:")
			for _, g := range gaps {
				e.Out.Printf("    %s\n", e.Out.Wrap(g, 4))
			}
		}
	}
	if line := skippedLine(out.Plan.Skipped); line != "" {
		e.Out.Printf("  %s\n", e.Out.Wrap(line, 2))
	}
	for _, l := range out.LeftOut {
		e.Out.Printf("  %s\n", e.Out.Wrap("Not judged: "+l.Check+", because "+l.Why+".", 2))
	}
	if out.Up {
		what := "The app copy is still up"
		if out.Run.URL != "" {
			what += " at " + out.Run.URL
		}
		e.Out.Printf("  %s. %s removes it.\n", what, e.Out.S(StyleBold, "af down"))
	}
}

// printWorkflowResult writes one workflow's verdict, its detail when it did not
// pass, and the steps that reproduce it, the way af test shows them.
func printWorkflowResult(e *Env, r env.WorkflowResult) {
	symbol, style := verdictStyle(e, r.Outcome.Verdict)
	// The personality that drove this run, when several agents with different
	// behavioral lenses drove one workflow, so a verdict reads against the
	// personality that produced it.
	label := r.Workflow
	if r.Personality != "" {
		label = fmt.Sprintf("%s [%s]", r.Workflow, r.Personality)
	}
	took := fmt.Sprintf("%s in %s", style, (time.Duration(r.DurationMs) * time.Millisecond).Round(time.Millisecond))
	if r.Usage != nil {
		took += ", " + groupDigits(r.Usage.InputTokens+r.Usage.OutputTokens) + " tokens"
	}
	e.Out.Status(symbol, label, took)
	if r.Outcome.Verdict == "blocked" && r.Outcome.Detail == report.NoUsersTable {
		e.Out.Println("      Needs a test user.")
	} else if r.Outcome.Verdict != "pass" || r.Outcome.Cause == "opens-as-before" {
		e.Out.Printf("      %s\n", e.Out.Wrap(r.Outcome.Detail, 6))
	}
	for _, line := range reproductionBelowDetail(r) {
		e.Out.Printf("      %s\n", e.Out.S(StyleDim, line))
	}
	if r.Evidence.Trace != "" {
		e.Out.Printf("      %s %s\n", e.Out.S(StyleDim, "trace"), e.Out.S(StyleDim, r.Evidence.Trace))
	}
	if len(r.Evidence.Failed) > 0 {
		// Usually the egress policy, and saying so beats leaving somebody to guess
		// why a page half loaded.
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
