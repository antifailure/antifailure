package env

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/antifailure/antifailure/engine/internal/egress"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The side_effect security family compares what a change made against what the
// base branch made: three PaymentIntents where the base made one is the signal.
// That comparison needs a SECOND environment brought up from the base revision
// and driven with the same workflows, so both counts are of the same golden and
// the same drive. This file is that second environment.
//
// It is the oracle's baseline mechanism reused rather than reinvented. The
// oracle already brings a commit up beside the candidate, pinned to the
// candidate's golden, from a build context checked out with git archive; the
// only new work here is running the workflows against it, reading its captured
// effects, and refusing to report a comparison whose base was not faithfully
// measured. A base whose drive failed or whose effect logs could not be read is
// NOT a base of zero: reporting every candidate effect as new against it would be
// the exact "zero means did not measure" defect the family exists to avoid, so
// this fails closed to no baseline instead.

// ErrBaselineSameCommit is returned when the base resolves to the candidate's
// own HEAD, so there is no change between them and no base twin is worth
// building. The collector reads it as "nothing to compare" rather than as a
// failure, because a branch that is level with its base is a legitimate state,
// not a broken run.
var ErrBaselineSameCommit = errors.New(
	"the base and this change are the same commit, so there is no side effect to compare")

// BaselineTwinOptions are the choices af ci's security collector makes when it
// asks for a base twin.
type BaselineTwinOptions struct {
	// Golden pins the base twin's database branch to the candidate's golden, so
	// both sides hold the same rows and a side-effect difference is the code's
	// and not two different databases'. Required: an empty golden would let the
	// scheduled refresh separate the two sides, and then every row-driven effect
	// would differ for a reason that is not the change.
	Golden string
	// RunnerPath is the runner entry point the workflows and exploration drive
	// through, the same one the candidate used.
	RunnerPath string
	// TTL bounds the base environment's lifetime for the reaper, exactly as af
	// ci's MarkEphemeral bounds the candidate's, so a base env orphaned by a
	// crashed run is collected within the hour rather than living the manifest's
	// day. Non-positive leaves the manifest's ttl in force.
	TTL time.Duration
	// BaseRef overrides the ref the base is resolved from. Empty resolves
	// origin/HEAD, origin/main and the rest, in the order resolveBaseline uses.
	BaseRef string
	// Uncommitted says that the candidate runs files no commit holds, so the commit
	// it stands on is a base to compare it with, and not the same code.
	Uncommitted bool
	// Schema is that the change touches the schema of the database.
	Schema bool
	// Limit is how many messages to read back. Zero reads the default window.
	// Decisions are always read whole.
	Limit int
}

// BaselineTwin is what a base environment emitted, for the side_effect family to
// diff a candidate run against. Present only when the base was faithfully
// measured; BaselineTwin returns an error otherwise, which the collector reads
// as "no baseline" and turns into a note rather than a comparison.
type BaselineTwin struct {
	// Decisions is the base twin's egress decision log, and Messages its
	// captured message log, the two sources side_effect classifies.
	Decisions []local.Decision
	Messages  []local.Message
	// RefusedBefore are the hosts it asked for that no rule mentions, when it can
	// speak for the time before this change. Empty when it cannot.
	RefusedBefore []string
	// Workflows are the results of the workflows, so that a retry on one side
	// only is seen before the two are compared.
	Workflows   []WorkflowResult
	VisitorOnly bool
	// Services is what became of the base's own services under the same drive,
	// so a crash that was there before is not blamed on the change.
	Services servicehealth.Reading
	// Queries is what the base asked its database while the workflows ran, and
	// QueriesErr why that is not known. It fails nothing else: the rest of what is
	// here was measured.
	Queries    insights.Work
	QueriesErr error
	// Settings is why the base would have run with other settings than it did, or
	// nothing. It gets those of the change, so what a new setting causes is seen on
	// both sides and is not older than the change.
	Settings string
	// Others is what one user could open of another's. See others.go.
	Others *OthersReport
	// OthersDecisions are all decisions once more, after that pass. Decisions
	// stays what the workflows caused, because that is counted.
	OthersDecisions []local.Decision
	// Records is what the database held when the base had started, before anything
	// used it. Nil when nobody could count.
	Records *insights.Records
	// RecordSettings is why the records cannot be compared: Settings for a base that
	// filled its database itself, or SameCode.
	RecordSettings string
	// Published are the services that ran one image on both sides, and SameCode why no
	// code of this project differed at all, or nothing.
	Published []string
	SameCode  string
	// Rev is the base revision the twin was built from, and How is how that ref
	// was resolved, for the note the collector writes.
	Rev string
	How string
	// Branch is the base environment's branch name, which `af down --branch`
	// takes if a teardown was interrupted.
	Branch string
	// Finish is the command that removes it by hand.
	Finish string
	// TornDown reports the base environment was removed. False with no error is a
	// leak the collector names, with the exact command to finish it by hand.
	TornDown     bool
	HeldForPages bool
}

// baselineDefaultLimit is the decision and message window read back from the
// base twin when the caller names none. It matches securityLogLimit on the CLI
// side and the egress summary's own limit, so the base sees the same window of
// its run the candidate's report summarises.
const baselineDefaultLimit = 500

// BaselineTwin brings a second environment up from the base revision, pinned to
// the candidate's golden, drives it with the same exploration and workflows the
// candidate ran, and returns its captured effects for the side_effect family to
// diff. The candidate environment must already be up: its golden is passed in,
// and this only builds and tears down the base beside it.
//
// Teardown is reliable on every path. The base environment is removed by a
// deferred Down registered BEFORE the first error is checked, because a failed
// Up leaves resources behind and those are exactly the ones to remove, and it is
// stamped ephemeral before Up so that even a process killed before the defer
// runs leaves a husk the reaper collects within the run's budget rather than the
// manifest's day.
//
// It fails closed. A base that is the same commit, a base ref that does not
// resolve, a base that would not come up, a base whose workflows did not run, or
// a base whose effect logs could not be read all return an error and no bundle,
// so the collector leaves Input.Baseline ok=false and the increase comparison is
// simply not made. The one thing this must never do is return a bundle that
// undercounts the base, because that reads as effects the change added when it
// did not.
func (o *Orchestrator) BaselineTwin(ctx context.Context, opts BaselineTwinOptions) (result *BaselineTwin, rerr error) {
	if opts.Golden == "" && o.opts.Manifest.HasPostgres() {
		// Without the candidate's golden the two sides would branch different
		// databases, so refuse rather than build a comparison of two unrelated
		// row sets. A programming error in the caller, not a state a run reaches.
		return nil, errors.New(
			"a base twin needs the candidate's golden to pin its database branch, and none was given")
	}

	rev, how, err := resolveBaseline(o.opts.Root, schema.BaselineMergeBase, opts.BaseRef)
	if err != nil {
		return nil, err
	}
	head := gitOutput(o.opts.Root, "rev-parse", "HEAD")
	if head != "" && head == rev && !opts.Uncommitted {
		return nil, ErrBaselineSameCommit
	}

	tree, cleanTree, err := o.baselineTree(ctx, rev)
	if err != nil {
		return nil, err
	}
	defer func() {
		if result == nil || !result.HeldForPages {
			cleanTree()
		}
	}()

	baseline, err := o.baselineOrchestrator(tree, opts.Golden, securityBaselineSuffix)
	if err != nil {
		return nil, err
	}
	// Before Up, because Up is what stamps the lifetime. This is the same
	// backstop af ci puts on the candidate: the normal path tears the base down
	// at the end of this call, and this only changes when the process dies first.
	baseline.MarkEphemeral(opts.TTL)

	published, sameCode := o.published()
	result = &BaselineTwin{Rev: rev, How: how, Branch: baseline.opts.Branch,
		Finish: baseline.finishTeardown(securityBaselineSuffix), Settings: o.otherSettings(ctx, rev), Published: published, SameCode: sameCode,
		RecordSettings: cmp.Or(o.settingsUnlike(ctx, rev, true), sameCode)}
	baseEnv, upErr := baseline.Up(ctx)
	// Deferred rather than a later statement, for the reason af ci and the oracle
	// both give: a statement after a failing one does not run, and a base
	// environment that outlives its comparison is the leak this product exists to
	// prevent. Registered before upErr is checked, because a failed Up leaves
	// resources behind and those are the ones to remove.
	remove := func() []Leftover {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		td, err := baseline.Down(c)
		left := leftBehind(td, err)
		if len(left) == 0 {
			result.TornDown = true
			o.progress("the side-effect app copy of the old version is torn down, " +
				plural(td.Removed, "resource", "resources") + " removed")
		}
		return left
	}
	defer func() {
		if !result.HeldForPages {
			remove()
		}
	}()
	if upErr != nil {
		return result, fmt.Errorf("the base twin did not come up: %w", upErr)
	}
	if baseEnv.URL == "" {
		return result, errors.New("the base twin came up with no URL, so nothing could be driven against it")
	}

	services := baseline.WatchServices(ctx)
	defer services.Close()
	result.Records = baseline.CountRecords(ctx, opts.Schema)

	var queries insights.Work
	var queriesErr error
	baseIs(ctx, rev)
	workflows, driveErr := driveBaseline(ctx, baseline, o.opts.Manifest, opts.RunnerPath, func(drive func()) {
		queries, queriesErr = baseline.CountQueries(ctx, drive)
	})

	services.Look(ctx, servicehealth.Repeated)

	limit := opts.Limit
	if limit <= 0 {
		limit = baselineDefaultLimit
	}
	// Every decision, because the candidate's are all read too. Cutting only
	// this side short would count the rest as calls the change added.
	decisions, dReadErr := baseline.Decisions(ctx, -1)
	messages, mReadErr := baseline.Messages(ctx, limit)
	if measureErr := baselineMeasured(driveErr, dReadErr, mReadErr); measureErr != nil {
		return result, measureErr
	}
	result.Decisions, result.Messages, result.Workflows = decisions, messages, workflows
	result.VisitorOnly = baseline.people.VisitorOnly()
	result.Services = services.Reading()
	result.Queries, result.QueriesErr = queries, queriesErr
	// It ran with this change's manifest and data. Where the change touches those,
	// what it asked for says nothing about the time before.
	if refused := egress.Summarise(decisions).Surprises; len(refused) > 0 {
		if from, why := o.sameSetup(ctx); why == "" && from == rev {
			result.RefusedBefore = refused
		}
	}
	result.betweenUsers(ctx, baseline, opts.RunnerPath)
	// The short comparison can borrow this copy only after the side-effect
	// counts are final. The check that supplied the visits owns cleanup.
	release := func() []Leftover { defer cleanTree(); return remove() }
	if v, ok := ctx.Value(visitsKey{}).(*PageVisits); ok && len(workflows) > 0 && baseEnv.Golden == opts.Golden {
		v.base, v.workflows = baseEnv.URL, workflows
		v.release, release = release, nil
		result.HeldForPages = true
	}
	if HoldForPages(ctx, baseline, release) {
		result.HeldForPages = true
	}
	return result, nil
}

// baselineDriver is the part of an environment that provokes its effects.
type baselineDriver interface {
	Explore(context.Context, ExploreOptions) (*explore.Report, error)
	AccessProbe(context.Context, AccessProbeOptions) (*explore.Report, error)
	pageReader
	Test(context.Context, TestOptions) (*TestReport, error)
}

// driveBaseline does to the base what af ci does to the change, in the same
// order, because the two are compared by how much each of them sent.
//
// The access probe was missing here. It signs in as every persona, so a change
// that sent nothing new was reported for the sign in mails of the probe: 26
// against 24. A pass that did not run is an error for the same reason. The
// change ran it, so a base without it sent less for a reason that is not the
// change.
//
// count runs the workflows it is given, and counts what the application asks its
// database meanwhile. It gets no other pass.
func driveBaseline(
	ctx context.Context, d baselineDriver, m *schema.Manifest, runner string, count func(drive func()),
) ([]WorkflowResult, error) {
	if err := ReadPagesOfBase(ctx, d, runner); err != nil {
		return nil, err
	}
	if m.Explore != nil && m.Explore.Enabled && len(m.Explore.Goals) > 0 {
		got, err := d.Explore(ctx, ExploreOptions{RunnerPath: runner})
		if err == nil {
			err = PassRan(explorationsOf(got))
		}
		if err != nil {
			return nil, fmt.Errorf("exploring the configured goals: %w", err)
		}
	}
	if HasAccessProbes(m) {
		got, err := d.AccessProbe(ctx, AccessProbeOptions{RunnerPath: runner})
		if err == nil {
			err = PassRan(explorationsOf(got))
		}
		if err != nil && !errors.Is(err, personas.ErrNoUsersTable) {
			return nil, fmt.Errorf("the access probe: %w", err)
		}
	}
	// The pages and probes above can still have made calls.
	if len(m.Workflows)+len(m.TerminalWorkflows)+len(m.Invariants) == 0 {
		return nil, nil
	}
	var rep *TestReport
	var err error
	count(func() {
		rep, err = d.Test(ctx, TestOptions{Attempts: 2, RunnerPath: runner, InterfaceLater: true})
	})
	if err != nil {
		return nil, fmt.Errorf("the workflows: %w", err)
	}
	if rep == nil {
		return nil, nil
	}
	return rep.Results, nil
}

func explorationsOf(r *explore.Report) []explore.Exploration {
	if r == nil {
		return nil
	}
	return r.Explorations
}

// PassRan is an error when a pass came back without having done its work. The
// runner answers without an error when it could not sign in, and then it sent
// less mail than the other side of a comparison did.
func PassRan(results []explore.Exploration) error {
	if len(results) == 0 {
		return errors.New("it returned nothing")
	}
	for _, r := range results {
		if r.Outcome.Verdict == "blocked" {
			return fmt.Errorf("%s was blocked", r.Name)
		}
	}
	return nil
}

// baselineMeasured reports whether a base run's raw reads are a faithful
// measurement, returning the reason to skip the comparison when they are not.
//
// It is a pure function, split out of the lifecycle above, so the fail-closed
// rule that keeps a spuriously low base from reading as effects the change added
// can be tested without bringing two environments up. All three inputs must be
// nil for the base to count: the workflows must have run (testErr), and BOTH the
// decision and the message logs must have been read (dReadErr, mReadErr),
// because side_effect counts one class of effect from each log and a missing log
// undercounts exactly the classes it carries. A successful read that is empty is
// a measured base of nothing and is not a failure here; only an error is.
func baselineMeasured(testErr, dReadErr, mReadErr error) error {
	if testErr != nil {
		return fmt.Errorf("one of the base twin's steps or workflows did not run, so its effect count is not comparable: %w", testErr)
	}
	if dReadErr != nil {
		return fmt.Errorf("the base twin's egress log could not be read, so its effect count is incomplete: %w", dReadErr)
	}
	if mReadErr != nil {
		return fmt.Errorf("the base twin's captured messages could not be read, so its effect count is incomplete: %w", mReadErr)
	}
	return nil
}
