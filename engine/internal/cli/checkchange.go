package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/antifailure/antifailure/engine/internal/canaryleak"
	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/dbsecurity"
	"github.com/antifailure/antifailure/engine/internal/egress"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/lastrun"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/samepage"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/internal/security/authz"
	"github.com/antifailure/antifailure/engine/internal/security/injection"
	"github.com/antifailure/antifailure/engine/internal/security/sideeffect"
	"github.com/antifailure/antifailure/engine/internal/security/ssrf"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
	"github.com/antifailure/antifailure/engine/internal/supply"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// checkChange is the whole check of a change, and the only one.
//
// af ci, af test and the check an agent asks for over MCP all come through here,
// so that no two of them can give different answers about the same change. What
// differs is in checkOptions: af ci brings up a copy of its own, looks at
// everything and removes it. af test uses the copy that is up, or starts one and
// leaves it, and looks at what the change calls for.

// checkOptions are the choices a command makes.
type checkOptions struct {
	decisions *env.DecisionPath
	// command names the command on the event stream, as "af ci".
	command string
	// plan is what to look at. planned, when set, answers it once the change has
	// been read, and wins.
	plan    checkPlan
	planned func(context.Context) checkPlan

	branch, docsBase, runner string
	baseline, saveBaseline   string
	// timeout bounds a throwaway copy's lifetime. The caller's context is what
	// ends the run.
	timeout        time.Duration
	loadWithAgents bool
	noCache        bool
	fresh          bool

	attempts, concurrency int
	headed                bool

	drafted *draft

	// throwaway is a copy made for this run: its database is new and its lifetime
	// is short. keep leaves even that one up.
	throwaway bool
	keep      bool
	// oneAtATime never brings a second environment up beside the first. A person
	// is using this machine while it runs.
	oneAtATime bool
	// cpus is how many processors are free. Zero asks the machine.
	cpus int
	// quietRows leaves printing the checks and why the workflows did not run to
	// the caller.
	quietRows bool

	// history is told that the run began and what every check said. Nil for a
	// command that is not a whole run of its own, and then nothing is kept.
	history checkHistory

	// report is handed the finished run at the moment it is finished.
	report func(report.Run)
}

// checked is what a run found, with what the report has no field for.
type checked struct {
	pathHealth              *decisionHealth
	pathServices            []local.Decision
	platformCallsUnobserved bool
	pathStart               int
	Run                     report.Run
	Plan                    checkPlan
	Profile                 *change.Profile
	// Test and Checks are the results as they came back, for a caller that prints
	// more of them than the report holds.
	Test   *env.TestReport
	Checks []check.Result
	// TestErr is why the workflows did not run, and ChecksErr why the checks did
	// not.
	TestErr, ChecksErr error
	// UpErr is why the copy did not come up.
	UpErr           error
	failedMigration bool
	// Started says this run started the copy, and Up that it is still up.
	Started, Up bool
	// Replaced are the services of a copy that was up which this run restarted.
	Replaced []string
	// Degraded is what is wrong with the copy and changes no answer.
	Degraded []string
	// LeftOut names the calls in the copy's log that were not judged, and why.
	LeftOut []skippedPart
	Took    time.Duration
	// stopped is why the run ended early, read once when the last step was over. A
	// limit that passes while the copy is removed stops nothing.
	stopped error
	// files holds findings available even when the copy cannot start.
	files []report.Finding
	// clean takes the secrets this run knows out of a text.
	clean    func(string) string
	services []provider.RunningService
}

// checkTarget is everything the check asks for. It is an interface so that each
// order of events can be a test without a container.
type checkTarget interface {
	copyTarget
	checkSteps
}

// checkSteps are the steps this package builds from more than one question to the
// copy.
type checkSteps interface {
	readQueries(context.Context, *report.Run) error
	verifyMasking(context.Context, *Env, report.Policy, *report.Run) *report.Verification
	readDatabase(context.Context, *Env, report.Policy, insights.Config, *report.Run, string, string, bool) []report.Finding
	runLoad(ctx context.Context, p95Increase, errorRate float64) loadOutcome
	watchServices(context.Context) serviceWatch
}

// copyTarget is what is asked of the copy itself. The orchestrator answers all of
// it.
type copyTarget interface {
	changeReader
	reviewReader
	interfaceInspector
	explorer
	accessProber
	EnvID() string
	MarkEphemeral(time.Duration)
	MarkNoCache()
	MarkFreshDatabase()
	CommitOf(ctx context.Context, name string) string
	ReadChange(ctx context.Context, head string, onDisk bool) []env.UnreadFile
	LeftOutNotes() []string
	Status(context.Context) (*env.Result, error)
	Up(context.Context) (*env.Result, error)
	Down(context.Context) (*env.Teardown, error)
	Using(command string) (done func())
	NotNew() string
	RunningCopy(context.Context) (env.RunningCopy, error)
	OlderThanCode(context.Context) ([]string, error)
	AskBeforeWorkflows(context.Context) *env.InvariantsBefore
	Test(context.Context, env.TestOptions) (*env.TestReport, error)
	ReadPages(context.Context, env.PageReading) (*samepage.Side, error)
	OpenAsOthers(context.Context, string, []env.WorkflowResult, *env.OthersReport) *env.OthersReport
	CountQueries(context.Context, func()) (insights.Work, error)
	IdleQueries(context.Context) (insights.Work, error)
	CountsRecords() bool
	CountRecords(ctx context.Context, schema bool) *insights.Records
	CompareStartRecords(ctx context.Context, rev, golden string, ttl time.Duration) (env.StartRecords, error)
	RunPlannedChecks(context.Context, []string, check.Plan) ([]check.Result, error)
	RunChaos(context.Context, report.Policy) (*env.ChaosRun, error)
	Decisions(context.Context, int) ([]local.Decision, error)
	BrowserNotes() []string
	BrowserUnwatched() []string
	Unchanged(context.Context) bool
	MaskedByDefaultNote(context.Context) string
	StartMigrationBase(context.Context, env.BaselineTwinOptions, env.MigrationExit) env.MigrationBase
	OldRunnerNote(override string) string
	NoRunner(override string) bool
	Thresholds() (float64, float64)
	CheckPages(context.Context, env.PageCheck) (env.PageSample, error)
	ReportPhases(context.Context, string, []phasetime.Timing)
}

// liveTarget is the orchestrator as a checkTarget.
type liveTarget struct {
	*env.Orchestrator
	getenv func(string) string
	// workingTree measures the files as they are on disk.
	workingTree bool
	headed      bool
}

func (l liveTarget) options(opts env.ChangeOptions) env.ChangeOptions {
	opts.WorkingTree = l.workingTree
	return opts
}

func (l liveTarget) Change(ctx context.Context, opts env.ChangeOptions) (*change.Profile, error) {
	return l.Orchestrator.Change(ctx, l.options(opts))
}

func (l liveTarget) CodeFiles(ctx context.Context, opts env.ChangeOptions) ([]change.File, error) {
	return l.Orchestrator.CodeFiles(ctx, l.options(opts))
}

func (l liveTarget) ChangedFiles(ctx context.Context, opts env.ChangeOptions) ([]change.File, error) {
	return l.Orchestrator.ChangedFiles(ctx, l.options(opts))
}

func (l liveTarget) DependencyFiles(ctx context.Context, opts env.ChangeOptions) ([]change.File, error) {
	return l.Orchestrator.DependencyFiles(ctx, l.options(opts))
}

func (l liveTarget) RepoReader(ctx context.Context, opts env.ChangeOptions) (func(string, bool) (string, bool, error), error) {
	return l.Orchestrator.RepoReader(ctx, l.options(opts))
}

func (l liveTarget) FileContent(ctx context.Context, head, path string) (string, bool, error) {
	if l.workingTree && head == "" {
		head = change.WorkingTree
	}
	return l.Orchestrator.FileContent(ctx, head, path)
}

// A change on disk can be compared with the commit it stands on.
func (l liveTarget) baseOptions(ctx context.Context, opts env.BaselineTwinOptions) env.BaselineTwinOptions {
	if l.workingTree {
		p, err := l.Change(ctx, env.ChangeOptions{Getenv: l.getenv})
		opts.Uncommitted = err == nil && p.Files > 0
	}
	return opts
}

func (l liveTarget) BaselineTwin(ctx context.Context, opts env.BaselineTwinOptions) (*env.BaselineTwin, error) {
	return l.Orchestrator.BaselineTwin(ctx, l.baseOptions(ctx, opts))
}

func (l liveTarget) StartMigrationBase(ctx context.Context, opts env.BaselineTwinOptions, f env.MigrationExit) env.MigrationBase {
	return l.Orchestrator.StartMigrationBase(ctx, l.baseOptions(ctx, opts), f)
}

func (l liveTarget) InspectInterface(
	ctx context.Context, opts env.TestOptions,
) (*uiinspect.Report, []report.Finding, error) {
	opts.Headed = l.headed
	return l.Orchestrator.InspectInterface(ctx, opts)
}

func (l liveTarget) verifyMasking(ctx context.Context, e *Env, gate report.Policy, run *report.Run) *report.Verification {
	return verifyMasking(ctx, e, l.Orchestrator, gate, run)
}

func (l liveTarget) readQueries(ctx context.Context, run *report.Run) error {
	full, err := l.RunInsights(ctx, env.InsightsOptions{Limit: 20, SkipRehearsal: true})
	if err == nil {
		run.Insights = summariseInsights(full.Stats)
	}
	return err
}

func (l liveTarget) readDatabase(
	ctx context.Context, e *Env, gate report.Policy, cfg insights.Config, run *report.Run, baseline, save string, beside bool,
) []report.Finding {
	return readDatabase(ctx, e, l.Orchestrator, gate, cfg, run, baseline, save, beside)
}

func (l liveTarget) runLoad(ctx context.Context, p95Increase, errorRate float64) loadOutcome {
	return runLoad(ctx, l.Orchestrator, p95Increase, errorRate)
}

func (l liveTarget) watchServices(ctx context.Context) serviceWatch {
	return l.WatchServices(ctx)
}

// securityFamilies are the families every check runs.
//
// They register here, in the cli layer, and not in security.Default. A family
// imports the security package for its contract, so a Default that imported the
// families back would be a cycle. db_security's findings ride the migration path
// and its Probe does nothing, but the registry is where its policy keys live.
// supply_chain reads the dependency diff the collector attaches to each run.
func securityFamilies() *security.Registry {
	reg := security.Default()
	reg.Register(authz.New())
	reg.Register(injection.New())
	reg.Register(ssrf.New())
	reg.Register(sideeffect.New())
	reg.Register(dbsecurity.New())
	reg.Register(canaryleak.New())
	reg.Register(supply.New())
	return reg
}

// copyLog reads the network log and the captured mail of a copy that may have
// been up before this run began.
//
// The log covers the copy's whole life and does not say which service made a
// call. So a call is left out only when no code that runs now can have made it.
type copyLog struct {
	changeReader
	o copyTarget
	// current is a moment at which every service of the copy was replaced at once.
	// What was called before that was called by code that is gone. Zero when no such
	// moment is known, and then nothing is left out.
	current time.Time
	// began is when this run started to touch the copy, on the clock that writes the log
	// and before it brought the code up to date, because new code can call out while it
	// starts. The base version is driven once and this copy may have been driven ten
	// times, so what the change adds is counted from here. Zero for a copy that this
	// run made.
	began time.Time
}

// decisions are the calls the code that runs now is judged by, and how many were
// left out.
func (l copyLog) decisions(ctx context.Context) ([]local.Decision, int, error) {
	all, err := l.o.Decisions(ctx, -1)
	kept := env.DecisionsSince(all, l.current)
	return kept, len(all) - len(kept), err
}

// thisRun is the part of decisions made after the run began.
func (l copyLog) thisRun(ds []local.Decision) []local.Decision {
	return env.DecisionsSince(ds, l.began)
}

func (l copyLog) Messages(ctx context.Context, limit int) ([]local.Message, error) {
	all, err := l.changeReader.Messages(ctx, limit)
	if err != nil || l.began.IsZero() || all == nil {
		return all, err
	}
	out := []local.Message{}
	for _, m := range all {
		if at := m.At(); at.IsZero() || !at.Before(l.began) {
			out = append(out, m)
		}
	}
	return out, nil
}

// runChangeCheck makes the check and keeps what came out of it.
func runChangeCheck(ctx context.Context, e *Env, o checkTarget, m *schema.Manifest, opts checkOptions) *checked {
	root := projectRoot(e)
	// Read before anything else. An edit made while the check runs was not checked.
	// A branch somebody named is not what is on disk.
	code := ""
	if opts.branch == "" {
		code, _ = change.Fingerprint(ctx, root)
	}
	out := runPhases(ctx, e, root, o, o, m, opts)
	// From here on they are printed, or handed to an agent.
	reason := reasonCleaner(e)
	out.UpErr = cleanError(out.UpErr, reason)
	out.TestErr = cleanError(out.TestErr, reason)
	out.ChecksErr = cleanError(out.ChecksErr, reason)
	keepResult(e, root, code, opts, out)
	return out
}

// keepResult writes the record that af status and an agent read. A run that was
// stopped, and one of named workflows, says nothing about the change, so the
// record of the last one that did stays.
func keepResult(e *Env, root, code string, opts checkOptions, out *checked) {
	if len(out.Plan.Only) > 0 || couldNotCheck(out) != nil {
		return
	}
	rec := lastrun.Record{
		Command: opts.command, Finished: e.Clock.Now().UTC(), Code: code, Up: out.Up,
		NotNeeded: out.Plan.Skipped, Run: out.Run,
	}
	// The environment name is the storage key even after teardown.
	if sharedLog(e) {
		rec.Run = rec.Run.ForSharing()
	}
	var err error
	if opts.decisions != nil && !opts.noCache && opts.plan.decisionRun != "" && len(out.Checks) > 0 &&
		!slices.ContainsFunc(out.Checks, func(c check.Result) bool { return !c.Journey.RestoredLimit() }) {
		err = lastrun.SaveRestored(root, opts.plan.decisionRun, rec)
	} else {
		err = lastrun.Save(root, rec)
	}
	if err != nil {
		e.Out.Printf("  %s af status cannot show this result later: %s\n",
			e.Out.S(StyleWarn, SymbolWarn), cleanerFor(e)(err.Error()))
	}
}

func runPhases(
	ctx context.Context, e *Env, root string, o copyTarget, steps checkSteps, m *schema.Manifest, opts checkOptions,
) *checked {
	clean := cleanerFor(e)
	out := &checked{clean: clean, Plan: opts.plan, Run: report.Run{
		Environment: o.EnvID(), Branch: branchName(e, opts.branch),
		Commit: commitSHA(e), DocsBase: opts.docsBase,
		// Read from the manifest here, before anything can fail, so that a run
		// which dies before the workflows still knows how many it was supposed to
		// run. Reading it later would put it behind exactly the failures it exists
		// to describe.
		Declared:        declaredWorkflows(m),
		AccessNotTested: accessNotTested(m),
		Drafted:         opts.drafted != nil,
	}}
	run := &out.Run
	gate := report.Configure(m.Policy)

	// A crashed af ci is where the money leaks. The teardown below runs on a
	// return, a panic and an interrupt, but not on a SIGKILL, an OOM kill or the
	// runner being torn out from under the process, and on those paths the
	// environment is left up carrying the manifest's day-long default lifetime.
	// Bounding it to this run's budget means the reaper collects it within the
	// hour instead. The normal path still tears it down at once; this only changes
	// when the BACKSTOP fires. Set before Up, because Up is what stamps the
	// lifetime.
	ttl := ciRunTTL(opts.timeout, m)
	if opts.throwaway {
		o.MarkEphemeral(ttl)
	}
	if opts.noCache {
		o.MarkNoCache()
	}
	if opts.drafted != nil {
		e.Out.Section("No antifailure.yaml here, so one was drafted")
		for _, n := range opts.drafted.notes() {
			e.Out.Printf("  %s\n", n)
		}
		run.Notes = append(run.Notes, opts.drafted.notes()...)
	}
	started := e.Clock.Now()
	var began env.CheckRun
	if opts.history != nil {
		began = opts.history.ReportChecksStarted(ctx, run.Commit, baseBranch(e))
	}
	// rec times each phase in the order they run. The phases of the commands this
	// calls keep their own events and join this timeline under an "up/" or
	// "agents/" prefix.
	rec := phasetime.New(e.Clock, nil)

	if opts.planned != nil {
		out.Plan = opts.planned(ctx)
	}
	// head is the commit that everything below reads, and empty when that is the
	// files on disk. The copy of af ci is made from what is checked out, and there
	// the branch is only a name.
	head := ""
	switch onDisk := opts.command == "af test" && opts.branch == ""; {
	case onDisk:
	case opts.command == "af ci":
		head = o.CommitOf(ctx, "")
		if slices.ContainsFunc(m.Workflows, func(w schema.Workflow) bool { return w.Independent && w.StartPath != "" }) {
			if profile, err := o.Change(ctx, env.ChangeOptions{Head: head, Getenv: e.Getenv}); err == nil {
				_, _, out.Plan.Priority = changeFocus(m, profile)
			}
		}
	default:
		head = o.CommitOf(ctx, opts.branch)
	}
	out.Plan = out.Plan.withFeatureMigrations(m, os.DirFS(root))
	plan := out.Plan
	isolated, adapter := deliveryPlan(m, plan, opts)
	if adapter != "" {
		plan.pathSelection = &check.PathSelection{Collect: true}
		opts.decisions = &env.DecisionPath{}
	}
	tree := runTree{plan, run, m}
	tree.start()
	// Decision runs name their tasks to avoid unrelated probes. They still
	// need the service watch, but not a second copy for base comparison.
	watchPath := opts.decisions != nil && len(plan.Only) > 0 && len(m.Services) > 0
	if watchPath {
		tree.choose("Watch services during the run", "a successful client response can hide a service restart")
	}
	out.pathStart = len(run.Decisions)
	// whole is a run that answers for the change. A run of named workflows does
	// not, so nothing that judges the whole of it is asked.
	whole := len(plan.Only) == 0
	if plan.App && (whole || opts.decisions != nil && len(m.Workflows)+len(m.TerminalWorkflows) == 0) {
		run.Exploration = declaredExploration(m)
	}
	switch {
	case !plan.App:
		run.Declared = 0
	case !whole:
		run.Declared = countNamed(m, plan.Only)
	}
	if opts.fresh {
		o.MarkFreshDatabase()
	}
	if whole {
		run.Unfinished = append(run.Unfinished, env.Unfinished(e.Redactor.String, o.ReadChange(ctx, head, head == ""))...)
		run.Notes = append(run.Notes, o.LeftOutNotes()...)
	}

	var migration []report.Finding
	var migrationLeft []env.Leftover
	// The fault injection findings. The faults run last of all, after everything
	// else has measured an environment nothing broke on purpose, and are appended
	// in finish in one line like the rest.
	var chaosResults []report.Finding
	// What the inspection of the interface found, with its levels.
	var uiResults []report.Finding
	var egressResults []report.Finding
	// outside is what the base twin tried to reach, once there is one.
	var outside *egress.Beside
	// The services that crashed, or logged a crash, while in use.
	var serviceResults []report.Finding
	// The security families' findings, run against the twin while it is up and
	// appended in finish in one line, exactly as migration is.
	var securityResults []report.Finding
	// The static code reviewer's findings. It reads the diff and not the twin, so
	// it is computed below before the environment is brought up and appended in
	// finish in one line, beside the security results.
	var reviewResults []report.Finding
	reg := securityFamilies()

	// Teardown runs at most once and it runs BEFORE the report is written, which
	// is the change that makes a failed cleanup mean anything. It used to be a
	// deferred call after the report, so a run that could not remove its database
	// reported pass and exited zero while the branch stayed up.
	tornDown := true
	tearDown := func() {
		if opts.keep || tornDown {
			return
		}
		tornDown = true
		out.Up = false
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		td, downErr := o.Down(c)
		run.Cleanup = cleanupOf(clean, td, downErr)
		reportTeardown(e, td, downErr)
	}
	// The safety net, for a panic or an interrupt that never reaches finish below.
	// Idempotent, so the two together tear down once.
	defer tearDown()

	// Idempotent, so a path that reaches it twice writes the report and the phase
	// events once.
	finished := false
	// The concurrent load, once started. It is joined from finish, and from this
	// defer on any path that returns or panics before finish runs, so a started
	// load is never abandoned and its outcome never lost. Zero until startLoad, so
	// a run that never starts it joins nothing. Registered after tearDown's defer,
	// so it runs first.
	var pending pendingLoad
	defer pending.join(e, run)
	// The base twin, once started. Stopped and torn down on any path that leaves
	// before the security phase reads it.
	var visits env.PageVisits
	defer visits.Release()
	var pages pageCheck
	defer func() { pages.both.Release() }()
	var early *earlyBaseline
	defer func() { early.stop() }()
	// The inspection of the interface, once started, on the same terms.
	var earlyUI *earlyInterface
	var inspected interfaceResult
	records := &recordCheck{}
	defer func() { earlyUI.stop() }()
	noRunner := false
	finish := func() {
		if finished {
			return
		}
		finished = true
		// Read here and nowhere else, before anything below takes time. A limit that
		// passes while the copy is removed did not cut the check short, and one that
		// passed before is in the report and in the exit status alike.
		if ctx.Err() != nil {
			out.stopped = cleanError(fmt.Errorf("stopped before the check finished: %w", context.Cause(ctx)), clean)
			run.Unfinished = append(run.Unfinished, report.Unfinished{
				Check: "The run was stopped before it finished", Reason: clean(context.Cause(ctx).Error())})
		}
		if plan.App && run.Declared > 0 && len(m.Invariants) > 0 {
			out.explainMissingData(ctx, m, noRunner)
		}
		// The load is joined before the report is assembled, so its figures and its
		// verdict are in the run that gets written.
		pending.join(e, run)
		tearDown()
		if adapter != "" && len(plan.pathSelection.Endings) > 1 && !blockedDelivery(out.Checks) {
			// One worker can choose a healthy sibling from a shared queue.
			// Confirm each ending before computing findings or writing the report.
			paths := plan.pathSelection.Endings
			settings := CheckOptions{Scope: isolated.Scope, Attempts: opts.attempts, Runner: opts.runner}
			discovery := *out
			discovery.Plan = isolated
			var progress copyProgress
			progress.run(paths, nil, "", adapter, settings, m, func(record *journeyFile) error {
				return record.confirmCopy(ctx, e, root, m, isolated, settings, &discovery)
			})
			results := progress.checks()
			out.Checks = append(out.Checks, results...)
			run.Checks = append(run.Checks, reportChecks(results, e.Clock.Now())...)
			if progress.Pending > 0 {
				run.RequiredBlocked++
			}
		}
		addLeftover(e, run, inspected.leftover)
		addLeftoverOf(e, run, "records environment", records.leftover)
		addLeftoverOf(e, run, "migration base", migrationLeft)
		addLeftover(e, run, visits.Release())
		addLeftoverOf(e, run, "base environment", append(pages.leftover, pages.both.Release()...))
		switch {
		case opts.throwaway:
			attachCoverage(e, m, run, started, gate)
		case plan.App && whole && !m.ChecksOnly():
			run.Coverage = buildCoverage(e, m, run, started, "test")
			run.Findings = append(run.Findings, report.CoverageFindings(run.Coverage, gate)...)
		case plan.App && out.Test != nil && !m.ChecksOnly():
			run.Coverage = testCoverage(e, m, out.Test.Results, started)
		}
		// Assembled in one place and in a deliberate order, because findings at the
		// same level are shown in the order they were added: what the change does to
		// the database, what it reached for, what its data looked like, what it cost
		// under load, and what we failed to clean up.
		// A leaked key comes before all of them: it works today, whether or not this
		// change is merged.
		run.Findings = append(run.Findings, out.files...)
		run.Findings = append(run.Findings, migration...)
		if plan.featureMigration && migrationOutcome(*run) == "incomplete" {
			run.RequiredBlocked++
			tree.choose("Report incomplete coverage", "the selected feature uses the app copy but its migrations were not verified")
		}
		run.Findings = append(run.Findings, egressResults...)
		// A run that was asked for no workflow has not failed to run one.
		var unverified *report.Finding
		if opts.throwaway || (plan.App && !m.ChecksOnly()) {
			unverified = workflowsUnverifiedFinding(*run, gate)
			if out.failedMigration && unverified != nil {
				unverified.Title = "The migration stopped the app before any task ran."
				unverified.Detail = "Checks that need a running app have no result."
				unverified.Fix = "Rerun the check after fixing the migration."
			} else if noRunner && unverified != nil && len(run.Workflows) == 0 {
				unverified.Title = noRunnerTitle
				unverified.Detail = noRunnerDetail
				unverified.Fix = noRunnerFix
			}
		}
		add := func(findings ...*report.Finding) {
			for _, f := range findings {
				if f != nil {
					run.Findings = append(run.Findings, *f)
				}
			}
		}
		add(unverified, run.DialogFinding(gate), unevaluatedFinding(*run, gate))
		run.Findings = append(run.Findings, egressFindings(run.Egress, gate, outside)...)
		add(maskingFinding(run.Verification, gate), loadFinding(run.Load, gate), cleanupFinding(run.Cleanup, gate))
		// The security families' findings, computed above while the environment was
		// up. One append line, the whole of the spine's wiring into the verdict: from
		// here they ride Verdict, the exit code, the pull request comment and
		// read_security_findings like every other finding.
		run.Findings = append(run.Findings, securityResults...)
		// The static code reviewer's findings, computed above from the diff before
		// the environment came up. One append line, the whole of the reviewer's
		// wiring into the verdict: from here they ride Verdict, the exit code and the
		// pull request comment like every other finding, at the advisory level the
		// policy resolved.
		run.Findings = append(run.Findings, reviewResults...)
		// The fault injection findings, computed above while the twin was still up.
		// One append line, the same wiring as every other family: from here a lost
		// commit rides Verdict, the exit code and the pull request comment.
		run.Findings = append(run.Findings, chaosResults...)
		run.Findings = append(run.Findings, uiResults...)
		run.Findings = append(run.Findings, serviceResults...)
		run.Findings = append(run.Findings, checkFindings(*run, gate)...)
		// Here, because the copy of the base branch is made later and can be the one.
		run.OldDatabase = o.NotNew()
		// Before anybody reads it: the report, the terminal, the record and an agent.
		*run = redactedReport(e, *run)
		out.Took = e.Clock.Since(started)
		run.Duration = out.Took.Round(time.Second).String()
		phases := rec.Timings()
		run.Phases = phases
		// Read from the finished run, after its last finding.
		run.Conclusion = run.Conclude(gate)
		if opts.history != nil {
			recordHistory(ctx, e, opts.history, began, out.stopped, run, inspected.report, m, gate)
		}
		if opts.report != nil {
			opts.report(*run)
		}
		// The top level phases go out on the event stream here, batched. The sub
		// phases already went out during their own commands.
		o.ReportPhases(ctx, opts.command, topLevelPhases(phases))
		if e.Out.Format != FormatJSON && !opts.quietRows {
			renderPhases(e, phases)
		}
	}

	runChecks := func() {
		if plan.Checks != nil && len(plan.Checks) == 0 {
			return
		}
		out.Checks, out.ChecksErr = tree.executeChecks(ctx, o, root, env.ChangeOptions{Head: head, Getenv: e.Getenv}, opts.command == "af ci" || plan.Scope == "" || plan.Scope == "change", out.Test)
		if out.ChecksErr != nil {
			run.Unfinished = append(run.Unfinished, report.Unfinished{
				Check: "The checks did not run", Reason: redact.Log(clean(out.ChecksErr.Error()))})
			e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), reasonCleaner(e)(out.ChecksErr.Error()))
			return
		}
		if len(out.Checks) == 0 {
			return
		}
		now := e.Clock.Now()
		if !opts.quietRows {
			e.Out.Section("Running checks")
			printCheckRows(e, redact.Copy(out.Checks, clean, printedAsWritten), now)
		}
		run.Checks = append(run.Checks, reportChecks(out.Checks, now)...)
	}

	var loop phaseLoop
	var log copyLog
	var services serviceWatch
	var queries queryCheck
	var asked *env.InvariantsBefore
	var browserCtx, baseCtx context.Context
	for phase := range tree.phases(out, &loop, opts.throwaway) {
		switch phase {

		case inspectFiles:
			// Leaked keys are looked for first, in the files alone, so a run whose
			// environment never starts still reports them. Only here: the family is not in
			// the registry above, which would report each key twice.
			_ = rec.Run("leaked-keys", func() error {
				out.files = leakedKeyFindings(ctx, e, gate, run)
				return nil
			})
			_ = rec.Run("vulnerable-packages", func() error {
				out.files = append(out.files, vulnerablePackageFindings(ctx, e, gate, run)...)
				return nil
			})
			_ = rec.Run("cloud-setup", func() error {
				out.files = append(out.files, cloudSetupFindings(ctx, e, gate, run, head)...)
				return nil
			})

			// The static code reviewer runs here, before the environment is brought up,
			// because it reads the diff and not the twin: an off-by-one, a nil dereference
			// or a new code path with no caller is in the change whether or not the
			// environment starts, so the review is worth having even on a run whose
			// environment never comes up. Its findings are advisory by default and folded
			// into the verdict by the same one append line in finish that carries the
			// security results. A nil client means no model key resolved, which the
			// collector records as an honest skip note when there is code to review.
			reviewResults = reviewFindings(ctx, e, o, reviewClient(ctx, e), gate, run, head)

		case hostChecks:
			// A checks-only project has no environment to bring up, so none is: the checks
			// run on the host and the report is written with nothing to tear down. Set
			// before finish, so the teardown it would otherwise run is a no op. A change
			// that calls for nothing in the application is the same.
			runChecks()

		case prepareCopy:
			tornDown = !opts.throwaway
			// A pgurl service check inherits the running container's login. Even a
			// single named check must go through Up so an older copy is refused
			// before any project command runs with its old credentials.
			pgurl := m.Database != nil && m.Database.Provider == schema.DBPgURL
			// Said before the copy is made. The rest of the run still finds what a migration
			// does wrong, so it goes on, but a person who waits for the pages waits for nothing.
			if noRunner = plan.App && len(m.Workflows) > 0 && o.NoRunner(opts.runner); noRunner {
				e.Out.Printf("  %s %s %s\n", e.Out.S(StyleWarn, SymbolWarn), noRunnerDetail, noRunnerFix)
			}

			wasUp := false
			var was env.RunningCopy
			var wasErr error
			var before []provider.RunningService
			if !opts.throwaway {
				status, err := o.Status(ctx)
				if err != nil {
					run.Stopped = redact.Log(clean(err.Error()))
					out.UpErr = err
					continue
				}
				wasUp = env.CopyIsUp(status)
				run.URL, before = status.URL, status.Services
				out.services = status.Services
			}
			out.Started, out.Up = !wasUp, true
			refresh := whole || plan.Feature != ""
			if wasUp && refresh {
				// Read before anything of the copy is replaced: it carries the moment from which
				// the calls of this run are counted. Keeping the database takes proof that it was
				// made the way the project says now, or a change that cannot have altered that.
				was, wasErr = o.RunningCopy(ctx)
				if !opts.fresh && (was.Database == env.Different || was.Database == env.Unknown && plan.NewDatabase) {
					o.MarkFreshDatabase()
				}
			}

			// The quick path drives the copy as it is. Everything else goes through Up,
			// which keeps the database and every service whose code is the same, and
			// replaces the ones that changed. Without it the answer would be about the
			// code as it was when somebody last ran af up.
			if !wasUp || refresh || opts.fresh || pgurl {
				switch {
				case opts.throwaway:
					e.Out.Section("Starting " + o.EnvID())
				case wasUp:
					e.Out.Section("Using the app copy that is up, with the code as it is now")
				default:
					e.Out.Section("No app copy is up, so starting one")
				}
				var up *env.Result
				upErr := rec.Run("up", func() error {
					offset := rec.Elapsed()
					var err error
					up, err = o.Up(ctx)
					if up != nil {
						mergePhases(rec, offset, "up/", up.Phases)
					}
					return err
				})
				if up != nil {
					run.URL, run.Golden, run.EmptySource = up.URL, up.Golden, up.EmptySource
					out.services = up.Services
					// Only these: a check that failed for another entry of Degraded
					// says so itself, and a note would count as a check that did not run.
					out.Degraded = up.OpenDatabases
					run.Notes = append(run.Notes, up.OpenDatabases...)
					if up.Sessions != nil {
						run.Notes = append(run.Notes, up.Sessions.Lines()...)
					}
				}
				if upErr != nil {
					if up == nil || !up.Made {
						// Refused, or stopped before it made anything. What is there under this
						// name was there before, and stays.
						tornDown = true
					}
					upErr = env.SafeMigrationStart(upErr)
					out.UpErr = upErr
					out.Up = wasUp
					run.Stopped = redact.Log(clean(upErr.Error()))
					if whole {
						base := env.BaselineTwinOptions{Golden: run.Golden, BaseRef: baseBranch(e), TTL: ttl}
						migration, migrationLeft = out.checkFailedStart(ctx, o, m, up, base, gate, rec)
					}
					// Masking is not the reason when the version before the change
					// started on the same masked copy.
					if ctx.Err() == nil && !out.failedMigration {
						if note := o.MaskedByDefaultNote(ctx); note != "" {
							run.Notes = append(run.Notes, note)
						}
					}
					continue
				}
			}
			if wasUp && !refresh && !opts.fresh && opts.branch == "" {
				if line := olderCopy(ctx, o); line != "" {
					run.Notes = append(run.Notes, line)
					e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), line)
				}
			}
			if wasUp && refresh {
				if out.Replaced = env.ReplacedServices(before, out.services); len(out.Replaced) > 0 {
					e.Out.Printf("  Restarted %s, because the code or its settings changed.\n", englishAnd(out.Replaced))
				}
			}
			// From here on nobody may replace the database under this run.
			defer o.Using(opts.command)()
			log = copyLog{changeReader: o, o: o}
			if wasUp && (refresh || pgurl) {
				// Up names the masked copy it would branch today. This database can have been
				// branched earlier, and the base version has to be given the same one.
				is, err := o.RunningCopy(ctx)
				if err = errors.Join(wasErr, err); err != nil {
					run.Golden = ""
					run.Notes = append(run.Notes, "could not read what the running app copy was made from, so its whole log is read, "+
						"including what earlier runs did: "+clean(err.Error()))
				} else {
					run.Golden, run.EmptySource = is.Golden, is.EmptySource
					log.began = was.Now
					log.current = env.CurrentSince(root, o.EnvID(), was, is)
				}
			}

		case prepareObservations:
			// Whole runs can compare against a base. Decision runs observe
			// just this copy through the last service check.
			if loop.work.monitor || watchPath {
				services = steps.watchServices(ctx)
				defer services.Close()
			}

			// Decided once, here, so the paths below cannot disagree about whether load
			// runs and where it runs.
			browserCtx = ctx
			if loop.work.recordVisits {
				browserCtx = visits.Record(ctx)
			}
			baseCtx = browserCtx
			if cfg := loadComparisonConfig(m); cfg != nil && ((cfg.Enabled != nil && !*cfg.Enabled) || cfg.BaseRef != "" || cfg.Baseline == schema.BaselineRef) {
				baseCtx = ctx
			}
			loop.concurrentLoad = loop.work.load && loadDuringAgents(m, opts.loadWithAgents)

			// The environment the security phase compares this one with, brought up and
			// driven while this one is.
			// Read once, before either is started, so the first does not count against the
			// second.
			free := opts.cpus
			if free == 0 {
				free = availableCPUs()
			}
			// af ci measures the version before the change for every change that can alter
			// the application. af test does it only when a security family asks, because a
			// person is waiting for it.
			changed := env.ChangeOptions{Head: head, Getenv: e.Getenv}
			if plan.App && whole && opts.throwaway {
				queries = newQueryCheck(ctx, o, changed, m, gate, opts.baseline)
				records = newRecordCheck(ctx, o, changed, queries.wantsBase, m, gate)
			}
			pages, baseCtx = newPageCheck(baseCtx, queries.wantsBase)
			if plan.App && whole && !opts.oneAtATime && canOverlapBaseline(free, loop.concurrentLoad) {
				record := func(fn func() error) error { return rec.Run("base-twin", fn) }
				if queries.wantsBase {
					twin := baselineOptions(run, opts.runner, ttl)
					twin.Schema = records.schema
					early = beginBaseline(baseCtx, o, twin, record)
				} else {
					early = startBaseline(baseCtx, o, reg, changed, baselineOptions(run, opts.runner, ttl), record)
				}
			}

			// The interface, in an environment of its own, on a machine that can hold a
			// third one without slowing the pages it is judging.
			if plan.App && whole && !opts.oneAtATime && free >= interfaceCPUs && !loop.concurrentLoad {
				earlyUI = startInterface(ctx, o, env.InterfaceTwinOptions{
					Golden: run.Golden, RunnerPath: opts.runner, TTL: ttl,
				}, func(fn func() error) error { return rec.Run("interface-twin", fn) })
			}

		case verifyInitialData:
			// Before the workflows, not after. The scan is about what came out of the
			// golden, and an agent that types a plausible email address into a signup form
			// would otherwise be indistinguishable from a masking rule that missed.
			_ = rec.Run("verify-masking", func() error {
				run.Verification = steps.verifyMasking(ctx, e, gate, run)
				return nil
			})

		case readInitialPages:
			records.counted()

			// Before anything writes, while both copies still hold the same data.
			if pages.both != nil {
				_ = rec.Run("pages", func() error { pages.read(ctx, o, opts.runner); return pages.both.Err })
				if pages.both.Change != nil && pages.both.Change.VisitorOnly {
					run.VisitorsOnly()
				}
			}

		case exploreGoals:
			// Exploration can submit forms. Run it before Test so the final invariants
			// observe those writes instead of blessing earlier data.
			if opts.decisions != nil && len(m.Workflows)+len(m.TerminalWorkflows) == 0 && len(m.Invariants) > 0 {
				asked = o.AskBeforeWorkflows(ctx)
			}
			_ = rec.Run("explore", func() error {
				e.Out.Section("Exploring your goals")
				exploreConfigured(ctx, o, env.ExploreOptions{RunnerPath: opts.runner, Decisions: opts.decisions}, run.Exploration)
				if run.Exploration.VisitorOnly {
					run.VisitorsOnly()
				}
				return nil
			})

		case probeAccess:
			// The access-probe pass, when the manifest declares access fixtures. It reaches
			// each declared object as every persona so the authenticated authorization
			// differential has observations to assess, and it is what turns that
			// differential from a reader with no producer into a live check. Off entirely
			// when no fixtures are declared, which is every manifest that has not opted in.
			_ = rec.Run("access-probes", func() error {
				e.Out.Section("Checking who can open which records")
				accessProbeConfigured(ctx, o, env.AccessProbeOptions{RunnerPath: opts.runner}, clean, run)
				return nil
			})

		case driveWorkflows:
			if services != nil {
				// The base is explored and probed as well, but gets no load.
				services.Look(ctx, servicehealth.Repeated)
			}

			driveTasks := loop.work.drive
			if driveTasks {
				e.Out.Section("Running tasks")
			}
			// The concurrent load starts before the agents and is joined after them. Its
			// thresholds are read here and handed over by value, so the goroutine reads
			// nothing af ci writes. Its phase is recorded from inside the goroutine, which
			// is what lets the phase table show the two overlapping.
			if loop.concurrentLoad {
				// Asked before the load starts, so that it is not measured.
				if asked == nil {
					asked = o.AskBeforeWorkflows(ctx)
				}
				e.Out.Section("Generating load")
				p95, errorRate := o.Thresholds()
				pending.start(func() loadOutcome {
					var out loadOutcome
					_ = rec.Run("load", func() error {
						out = steps.runLoad(ctx, p95, errorRate).redacted(clean)
						return nil
					})
					return out
				})
			}
			if driveTasks {
				_ = rec.Run("agents", func() error {
					offset := rec.Elapsed()
					queries.count(ctx, o, func() {
						out.Test, out.TestErr = o.Test(browserCtx, env.TestOptions{
							Alternatives: out.Started && !opts.keep && !loop.concurrentLoad,
							Decisions:    opts.decisions, Only: plan.Only, Feature: plan.Feature, Priority: plan.Priority, Attempts: opts.attempts, Concurrency: opts.concurrency,
							Headed: opts.headed, RunnerPath: opts.runner, LoadOverlap: loop.concurrentLoad,
							InterfaceLater: true, Before: asked, LoadRunning: pending.sending.Load,
						})
					})
					if out.Test != nil {
						mergePhases(rec, offset, "agents/", out.Test.Phases)
					}
					return out.TestErr
				})
			} else if plan.App {
				out.Test = &env.TestReport{}
			}
			if plan.App && out.Test == nil {
				// Test gives the note with its results. Without them an exploration and the
				// pages were still looked at with this runner.
				if note := o.OldRunnerNote(opts.runner); note != "" {
					run.Notes = append(run.Notes, note)
				}
			}
			if out.TestErr != nil && !opts.quietRows {
				e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), reasonCleaner(e)(out.TestErr.Error()))
			}
			for _, svc := range out.services {
				if svc.State == provider.NotStarted {
					note := fmt.Sprintf("%s did not start: %s", svc.Name, clean(svc.Detail))
					if out.Test != nil {
						out.Test.Notes = append(out.Test.Notes, note)
					} else {
						run.Notes = append(run.Notes, note)
					}
				}
			}
			if out.Test != nil {
				run.Workflows = append(run.Workflows, appResults(m, out.Test)...)
				// What the run noticed that belongs to no single workflow. A synthesized
				// response nobody's window claimed is the case this exists for, and dropping
				// it here would put the run back where it started: the fact reaching the
				// engine and stopping there.
				for _, note := range out.Test.Notes {
					if note == report.VisitorLimit {
						run.VisitorsOnly()
					} else {
						run.Notes = append(run.Notes, note)
					}
				}
				run.Invariants = append(run.Invariants, reportInvariants(out.Test.Invariants)...)
				for _, write := range out.Test.MustHappen {
					run.MustHappen = append(run.MustHappen, report.WriteResult{Name: write.Name, Happened: write.Happened, Unavailable: write.Error != "" || write.NotJudged != ""})
				}
				run.Findings = append(run.Findings, out.Test.InvariantFindings...)
				run.Findings = append(run.Findings, env.ServerErrorFindings(out.Test.Results)...)
				if !opts.quietRows {
					showData(e, out.Test, clean)
				}
			}
			if services != nil {
				services.Look(ctx, partOfAgents(loop.concurrentLoad))
			}

		case discardCachedChecks:
			o.MarkNoCache()

		case runCommands:
			runChecks()
			if watchPath {
				services.Look(ctx, servicehealth.Repeated)
				reading := services.Reading()
				out.pathHealth = observedHealth(m, reading)
				serviceResults, _ = servicehealth.Findings(reading, nil, gate)
				if out.pathHealth.Incomplete {
					run.RequiredBlocked++
				}
			}

		case collectQueries:
			// One snapshot after both sources includes queries from a failed
			// command even when a workflow already required the read.
			out.Plan.Skipped = slices.DeleteFunc(out.Plan.Skipped, func(part skippedPart) bool { return part.Check == queryStatistics })
			_ = rec.Run("query-statistics", func() error {
				err := steps.readQueries(ctx, run)
				if err != nil {
					run.Unfinished = append(run.Unfinished, report.Unfinished{Check: "Query statistics", Reason: clean(err.Error())})
				}
				return err
			})

		case joinMeasurements:
			// Joined here, after the agents have returned and before anything else reads or
			// writes the run. Waiting is unconditional: the load is not cancelled when the
			// agents fail, so it has to be collected even when they did.
			pending.join(e, run)

			// Everything from here on is timed against a threshold, so the other
			// environments are finished and gone before any of it is measured. A base whose pages
			// differ stays for one more look, and nobody uses it meanwhile.
			if earlyUI != nil {
				_ = rec.Run("interface-wait", func() error { earlyUI.wait(); return nil })
			}
			if early != nil {
				_ = rec.Run("base-twin-wait", func() error { early.wait(); return nil })
			}

		case inspectDatabase:
			// After the workflows, because the query regression and the plan statements come
			// from what this environment actually ran.
			_ = rec.Run("db-insights", func() error {
				migration = steps.readDatabase(ctx, e, gate,
					insights.Configure(m.Insights), run, opts.baseline, opts.saveBaseline, queries.compares)
				return nil
			})

		case measureLoad:
			_ = rec.Run("load", func() error {
				e.Out.Section("Generating load")
				p95, errorRate := o.Thresholds()
				applyLoad(e, run, steps.runLoad(ctx, p95, errorRate).redacted(clean))
				return nil
			})

		case compareCopies:
			// Read the complete decision stream after load, while the sidecar is still
			// running. A bounded or early snapshot can report a clean run despite outbound
			// behavior that occurred under load.
			held := &heldBaseline{changeReader: log, schema: records.schema}
			if early != nil {
				held.changeReader = early
			}
			_ = rec.Run("security", func() error {
				var decisions []local.Decision
				if ds, left, dErr := log.decisions(ctx); dErr != nil {
					egressResults = append(egressResults, unreadEgress(clean(dErr.Error()), gate))
				} else {
					decisions = log.thisRun(ds)
					if left > 0 {
						out.LeftOut = append(out.LeftOut, skippedPart{
							Check: plural(left, "earlier outside call", "earlier outside calls"),
							Why:   "every service was restarted with new code since",
						})
					}
					if len(ds) > 0 {
						run.Egress = summariseEgress(ds)
						run.Egress.BrowserUnwatched = o.BrowserUnwatched()
					}
				}

				// Security families run here, last of the run and while the twin is still up:
				// the active families drive it and the readers read what the run captured
				// above. Their findings are folded into the verdict by the one append line in
				// finish. Empty registry, empty result.
				securityResults = securityFindings(baseCtx, e, held, reg, gate, run, m, decisions, head,
					opts.runner, ttl)
				records.took = rec.Elapsed()
				if queries.wantsBase && early == nil && !timeFor(baseCtx, records.took) {
					held.skip("less time was left than this version took")
				} else if queries.wantsBase {
					held.ask(baseCtx, e, run, baselineOptions(run, opts.runner, ttl))
				}
				return nil
			})

			// The last look, before anything stops a service on purpose. Nothing watches
			// the services after it.
			services.Look(ctx, servicehealth.Alone)
			serviceResults = held.serviceFindings(e, run, services.Reading(), gate)
			// Here and not with the rest of the database checks, because on a small
			// machine the base twin only came up in the phase above. What this side asked
			// was counted while the workflows ran, so it does not matter how long ago.
			if held.twin != nil && !env.PagesOnOneSide(baseCtx) {
				outside = &egress.Beside{Base: held.twin.Tried(),
					Settings: cmp.Or(held.twin.Settings, held.twin.SameCode, sameImage(held.twin.Published))}
			}
			migration = append(migration, queries.findings(ctx, o, run, m, gate, held, out.Test, loop.concurrentLoad, reasonCleaner(e))...)
			if records.wanted && (run.Migration == nil || !run.Migration.Interrupted) {
				_ = rec.Run("records", func() error {
					migration = append(migration, records.findings(ctx, o, run, gate, held, ttl, migration, clean)...)
					return nil
				})
			}
			_ = rec.Run("between-users", func() error {
				securityResults = append(securityResults,
					betweenUsers(ctx, o, m, run, held, out.Test, opts.runner, resolveSecurityPolicy(gate, reg))...)
				return nil
			})

			// Both copies were read, and nothing was broken on purpose yet.
			if pages.both != nil {
				_ = rec.Run("pages-again", func() error { pages.compare(ctx, e, o, opts.runner, held); return nil })
				pages.leftover = pages.both.Release()
			}

			// The interface, unless it was inspected in an environment of its own. Here it
			// comes after everything that measures an environment nothing broke and before
			// the declared faults. It submits every form and stops the database, and starts
			// it again.
			_ = rec.Run("interface", func() error {
				inspected = earlyUI.result(ctx, o, opts.runner)
				uiResults = inspected.apply(e, run, m.UI)
				if out.Test != nil {
					out.Test.UI, out.Test.UIFindings = inspected.report, inspected.findings
				}
				return inspected.err
			})
			uiResults = append(uiResults, pages.findings(ctx, e, run, m, gate, uiResults)...)
			if out.Test != nil && held.twin != nil && pages.got != nil && inspected.err == nil {
				out.Test.CountOpenings(m, pages.got, held.twin.Workflows)
				run.Workflows = appResults(m, out.Test)
			}
			loop.interfaceFailed = inspected.err != nil

		case injectFaults:
			// Run faults only after the checks that need an undisturbed copy.
			_ = rec.Run("chaos", func() error {
				chaos, cErr := o.RunChaos(ctx, gate)
				loop.faults = cErr != nil || chaos != nil && chaos.Report.Skipped == ""
				if cErr != nil {
					cErr = errors.New(clean(cErr.Error()))
					e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), cErr.Error())
					run.Notes = append(run.Notes, "the faults were not injected: "+cErr.Error())
					chaosResults = append(chaosResults, recordChaosFailure(run, chaos, cErr, gate)...)
				} else if chaos != nil {
					run.Chaos = &chaos.Report
					chaosResults = chaos.Findings
				}
				return nil
			})

		case compareTraffic:
			// Use only time left after all configured checks. Faults hit this copy
			// and not the one it is compared with, so after them its times say nothing.
			if why := loop.skipTraffic; why != "" {
				skipPages(out, why)
			} else {
				_ = rec.Run("load", func() error {
					in := env.PageCheck{URL: run.URL, Visits: &visits}
					if out.Test != nil {
						in.Workflows = out.Test.Results
					}
					checkPages(ctx, o, m, out, in)
					return nil
				})
			}

		case collectEvidence:
			if opts.decisions != nil {
				ds, _, err := log.decisions(ctx)
				unwatched := len(o.BrowserUnwatched()) > 0
				out.platformCallsUnobserved = unwatched && platformObservation(m, out.Test)
				if err != nil || (unwatched && !out.platformCallsUnobserved) {
					out.TestErr = errors.New("could not verify service calls")
				} else {
					out.pathServices = ds
				}
			}
			// Include outbound calls from the last checks and the interface copy.
			if loop.work.compare {
				ds, _, dErr := log.decisions(ctx)
				ds = append(ds, inspected.decisions...)
				if outside != nil {
					outside.All = ds
				}
				if dErr = errors.Join(dErr, inspected.unread); dErr != nil {
					if len(egressResults) == 0 {
						egressResults = append(egressResults, unreadEgress(clean(dErr.Error()), gate))
					}
				} else if unwatched := o.BrowserUnwatched(); len(ds) > 0 || len(unwatched) > 0 {
					run.Egress = summariseEgress(ds)
					run.Egress.BrowserUnwatched = unwatched
					// The base twin is finished by now: its end was waited for above.
					run.Egress.Unchanged = o.Unchanged(ctx)
					egress.SeenBefore(run.Egress, append(early.refused(), inspected.report.AskedBefore()...))
				}
			}
			// Without counts, as in a quick run or beside a log nobody could read, the notes
			// are the only place left that says what was not watched.
			var withCounts []string
			if run.Egress != nil {
				withCounts = run.Egress.BrowserUnwatched
			}
			run.Notes = browserNotes(run.Notes, o.BrowserNotes(), withCounts)
			if note := desktopBuildNote(m, out.Test); note != "" {
				run.Notes = append(run.Notes, note)
			}

		case finishRun:
			finish()
		}
	}
	return out
}

// The runner supplies reproduction steps only on failure. A passing
// task can still leave bad data, so keep its scrubbed actions then too. What a
// platform driver read off a private screen is left out first, actions included.
func appResults(m *schema.Manifest, test *env.TestReport) []report.Workflow {
	results := sharedPlatformResults(m, test.Results)
	workflows := reportWorkflows(results)
	if test.InvariantsViolated() == 0 && !slices.ContainsFunc(test.MustHappen, env.MustHappenResult.Never) {
		return workflows
	}
	for n, w := range workflows {
		if w.Verdict != report.VerdictPass || len(w.Steps) > 0 {
			continue
		}
		for i, step := range results[n].Steps {
			workflows[n].Steps = append(workflows[n].Steps, fmt.Sprintf("%d. %s", i+1, step))
		}
	}
	return workflows
}

// A stopped run has no database result to carry the reason. Keep these
// gaps separate from SQL errors so they do not change the project's policy.
func (out *checked) explainMissingData(ctx context.Context, m *schema.Manifest, noRunner bool) {
	if out.Test != nil {
		for _, effect := range out.Test.MustHappen {
			switch {
			case effect.Never():
				out.Run.EffectsFailed++
			case effect.Happened:
				out.Run.EffectsPassed++
			default:
				out.Run.EffectsUnknown++
				if effect.NotJudged != "" {
					out.Run.Notes = append(out.Run.Notes, "Database check "+effect.Name+" did not run: "+effect.NotJudged+".")
				}
			}
		}
	}
	var why string
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		why = "The run ran out of time."
	case ctx.Err() != nil:
		why = "The run was cancelled."
	case out.failedMigration:
		why = "The database change stopped the app from starting."
	case env.StoppedInMigration(out.UpErr):
		why = "Startup stopped while the database change was running."
	case out.UpErr != nil:
		why = "The app copy did not start."
	case noRunner:
		why = "The task runner was not installed."
	case out.TestErr != nil:
		why = "The app test stopped before the database check."
	default:
		return
	}
	seen := make(map[string]bool)
	for _, i := range out.Run.Invariants {
		seen[i.Name] = true
	}
	if out.Test != nil {
		for _, i := range out.Test.MustHappen {
			seen[i.Name] = true
		}
	}
	for _, i := range m.Invariants {
		out.Run.DeclaredRules++
		if !seen[i.Name] {
			out.Run.Unfinished = append(out.Run.Unfinished, report.Unfinished{Check: "Database check " + i.Name + " did not run", Reason: why})
		}
	}
}

// checkFailedStart leaves the start error in place unless all three checks agree.
func (out *checked) checkFailedStart(ctx context.Context, o copyTarget, m *schema.Manifest, up *env.Result,
	base env.BaselineTwinOptions, policy report.Policy, rec *phasetime.Recorder,
) ([]report.Finding, []env.Leftover) {
	run := &out.Run
	var tried env.MigrationBase
	unknown := func(reason string) ([]report.Finding, []env.Leftover) {
		run.Notes = append(run.Notes, reason)
		return nil, tried.Leftover
	}
	// A start that was stopped, or that failed elsewhere, says nothing about a migration.
	if ctx.Err() != nil || !env.StoppedInMigration(out.UpErr) {
		return nil, nil
	}
	failure, why := env.ReadMigrationExit(m, out.UpErr)
	if why != "" {
		return unknown(why)
	}
	if up == nil || !up.Made || !up.NewDatabase || base.Golden == "" || o.NotNew() != "" {
		return unknown("Could not compare both versions on fresh branches of the same masked copy. Run 'af ci' on a fresh copy.")
	}
	defer o.Using("migration comparison")()
	const unavailable = "Could not start the version before this change on the same masked copy."
	err := rec.Run("migration-base", func() error {
		tried = o.StartMigrationBase(ctx, base, failure)
		if ctx.Err() != nil || tried.Reason != "" || tried.Golden != base.Golden {
			return errors.New(cmp.Or(tried.Reason, unavailable))
		}
		return nil
	})
	if err != nil {
		return unknown(err.Error())
	}
	if why := tried.MaskingReason(failure); why != "" {
		return unknown(why)
	}
	out.UpErr, run.Stopped = nil, ""
	out.failedMigration = true
	out.Up, out.Started = false, false
	run.Unfinished = append(run.Unfinished, report.Unfinished{Check: "The migration failed before the app could start"})
	return []report.Finding{{
		Rule: ruleMigrationFailed, Level: policy.MigrationFailed,
		Title: "The migration failed on the same masked copy where the previous version started.",
		Where: cmp.Or(tried.Where, failure.Where, failure.Service), Detail: failure.Detail(tried.Columns),
		Fix: failure.Fix,
	}}, tried.Leftover
}

// redacted is the outcome with secrets taken out of what the load generator said.
func (l loadOutcome) redacted(clean func(string) string) loadOutcome {
	l.warn = clean(l.warn)
	for i := range l.notes {
		l.notes[i] = clean(l.notes[i])
	}
	if l.report != nil {
		l.report.Unavailable = clean(l.report.Unavailable)
	}
	return l
}

// unreadEgress is the finding for a network log nobody could read.
func unreadEgress(why string, gate report.Policy) report.Finding {
	return report.Finding{
		Rule: "egress_evidence_unverified", Level: gate.EgressSurprise,
		Title:  "Could not read the record of outside calls",
		Detail: why,
		Fix:    "Restore the gateway's log of outside calls and run the check again.",
	}
}

// countNamed is how many of the manifest's workflows were asked for by name.
func countNamed(m *schema.Manifest, names []string) int {
	n := 0
	for _, w := range m.Workflows {
		if slices.Contains(names, w.Name) {
			n++
		}
	}
	for _, w := range m.TerminalWorkflows {
		if slices.Contains(names, w.Name) {
			n++
		}
	}
	return n
}
