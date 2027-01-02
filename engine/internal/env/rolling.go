package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/change"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Running the PREVIOUS release against the migrated schema.
//
// The rehearsal proves what a migration costs. This proves the thing a deploy
// depends on and nothing else in the product proved: during a rolling deploy
// there are minutes when the migration has applied and the last old instance
// has not stopped, and in those minutes the previous release is talking to the
// new schema. `RuleRenameColumnInUse` says that sentence and cannot check it.
//
// The experiment is the whole design, and it is a controlled one on purpose:
//
//	branch A of the golden -> personas -> apply the pending migrations ->
//	  bring up the PREVIOUS commit's images -> run that release's workflows
//
// and, only if something failed,
//
//	branch B of the SAME golden -> personas -> no migrations ->
//	  bring up the same images -> re-run only the workflows that failed
//
// A and B differ in exactly one thing. A workflow that passes on B and fails
// on A fails because of the migration; there is nothing else it could be. A
// workflow that fails on both is a workflow the previous release does not pass
// anyway, and it is reported as unverified rather than counted, because a
// check whose first finding turns out to be a pre-existing failure is a check
// nobody reads a second time.
//
// The control is paid for only when something has already failed. Confirming a
// pass would double the cost of the common case to learn nothing.

// rollingSuffix names the environment the previous release runs in.
//
// A separate environment identifier rather than the caller's, because every
// resource is labelled with it and teardown of one environment must never
// touch another's. The environment under test is still running while this one
// is up.
const rollingSuffix = "-prev"

// rollingControlSuffix names the control environment.
const rollingControlSuffix = "-prevbase"

// rollingInputs is what the caller already knows and this check needs.
type rollingInputs struct {
	Feature string
	// Config is the resolved rolling_compatibility block.
	Config insights.RollingConfig
	// Golden is the version the environment's own database came from. The
	// same one, for the same reason the rehearsal insists on it: two branches
	// of different goldens are two databases that were never the same.
	Golden string
	// Statements are the pending migrations, as statements.
	Statements []insights.Statement
	// Set is this repository's migrations, for the applier.
	Set insights.MigrationSet
	// Rehearsal is the run that applied them to a copy of its own. What the
	// project's tool had recorded there is what it must record here.
	Rehearsal *insights.Rehearsal
	// RunnerPath overrides where the agent runner lives.
	RunnerPath string
	// Around, when set, is called instead of applying the migrations and has to call apply
	// once. af insights live uses the release while it runs.
	Around func(apply func() ([]insights.Migration, error)) ([]insights.Migration, error)
}

// An empty selection means all tasks to workflowDocs. Reject an unmatched
// feature before starting the previous release.
func rollingWorkflows(m *schema.Manifest, feature string) ([]string, bool) {
	if feature == "" {
		return nil, len(m.Workflows) > 0
	}
	var names []string
	for _, w := range m.Workflows {
		if InFeature(w.Name, feature) {
			names = append(names, w.Name)
		}
	}
	return names, len(names) > 0
}

// rollingCheck answers whether the previous release survives this migration.
//
// It never returns an error for anything that is our own failure. A previous
// commit that cannot be resolved, an image that will not build, a runner that
// will not start: each of those comes back as a Rolling with verdict blocked
// and a sentence saying which. That distinction is the difference between a
// check people trust and a check people disable, and getting it wrong once is
// enough to lose the argument permanently.
func (o *Orchestrator) rollingCheck(
	ctx context.Context, s *session, in rollingInputs,
) *insights.Rolling {
	changes := insights.NarrowingChanges(in.Statements)
	if in.Set.Tool == insights.ToolCommand {
		for i, change := range changes {
			st := insights.StatementTiming{SQL: change.Statement}
			changes[i].Statement = o.opts.Redactor.String(st.AdviceSQL())
		}
	}
	blocked := func(kind insights.RollingGap, format string, args ...any) *insights.Rolling {
		return &insights.Rolling{
			Changes: changes,
			Verdict: insights.RollingBlocked,
			Gap:     kind,
			Reason:  fmt.Sprintf(format, args...),
		}
	}

	if in.Golden == "" {
		return blocked(insights.GapNoGolden, "%s", "the environment's golden is not known, and branching a different "+
			"one would run the previous release against a database it was never going to meet")
	}

	ref, how, err := o.previousCommit(in.Config.Against)
	if err != nil {
		return blocked(insights.GapNoCommit, "%s", err.Error())
	}

	tree, cleanup, err := o.exportCommit(ref)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return blocked(insights.GapNoCommit, "%s", err.Error())
	}

	prevManifest, err := manifest.Load(filepath.Join(tree, manifest.FileName))
	if err != nil {
		return blocked(insights.GapNothingToRun, "the manifest at %s could not be read, so there is nothing to say what "+
			"the previous release ran or what its workflows were: %s", shortSHA(ref), err.Error())
	}
	only, ok := rollingWorkflows(prevManifest, in.Feature)
	if !ok {
		if in.Feature != "" {
			return blocked(insights.GapNothingToRun, "%s declares no workflows for the selected feature", shortSHA(ref))
		}
		return blocked(insights.GapNothingToRun, "%s declares no workflows, so there is nothing to drive through the "+
			"previous release", shortSHA(ref))
	}
	if len(prevManifest.Services) == 0 {
		return blocked(insights.GapNothingToRun, "%s declares no services, so there is no previous release to run",
			shortSHA(ref))
	}

	runner, err := o.findRunner(in.RunnerPath)
	if err != nil {
		return blocked(insights.GapNoRunner, "%s", "the agent runner could not be found, and it is what drives the "+
			"workflows: "+err.Error())
	}

	oldRunner := o.OldRunnerNote(in.RunnerPath)

	// Built before anything is branched, so a build failure costs no database.
	// It is also the failure most likely to happen, because the previous
	// commit's build is one nothing in this run has exercised.
	specs, err := o.buildPreviousRelease(ctx, s, tree, prevManifest, nil)
	if err != nil {
		return blocked(insights.GapNotBuilt, "the previous release's image at %s would not build, which is a fact "+
			"about that commit rather than about this migration: %s",
			shortSHA(ref), o.hide(err.Error()))
	}

	measurement := previousRelease{
		envID: o.envID + rollingSuffix, tree: tree, manifest: prevManifest,
		golden: in.Golden, specs: specs, only: only,
	}
	if in.Set.Tool == insights.ToolCommand {
		measurement.command = &in
	} else {
		measurement.set = in.Rehearsal.Files(os.DirFS(tree), prevManifest)
	}
	migrated, release, err := o.bringUpPreviousRelease(ctx, s, measurement)
	if release == nil {
		release = func() {}
	}
	defer release()
	if errors.Is(err, errRollingCommand) {
		return blocked(insights.GapNotApplied, "%s", o.hide(err.Error()))
	}
	if err != nil {
		return blocked(insights.GapNotStarted, "the previous release could not be started on a copy of the database: %s",
			o.hide(err.Error()))
	}
	if measurement.command == nil {
		if stopped := o.migrateUnder(ctx, s, migrated, in); stopped != nil {
			return stopped
		}
	}

	o.progress("driving the previous release's tasks against the migrated database")
	report, err := o.driveRelease(ctx, runner, migrated)
	if err != nil {
		return blocked(insights.GapNoRunner, "the agent runner did not produce a result against the previous "+
			"release: %s", o.hide(err.Error()))
	}

	// Not having it costs one line of the report.
	if rt, rErr := o.sidecarRuntime(ctx); rErr == nil {
		if decisions, dErr := rt.Decisions(ctx, migrated.envID, -1); dErr == nil {
			o.namePreviousRelease(decisions)
		}
		rt.close()
	}

	outcomes := rollingOutcomes(report)
	if migrated.visitorOnly {
		countOpened(outcomes)
	}
	output, unreadable := o.serviceOutput(ctx, s, migrated.envID)

	// Torn down before the control starts rather than at the end of this
	// function. The control is a whole second environment, and holding two of
	// them plus the environment under test at once is three copies of the
	// application on one machine for no reason: everything this one had to say
	// has already been read. Idempotent, so the defer above is still correct.
	release()

	control := map[string]insights.RunnerOutcome{}
	controlFailed := ""
	if failed := insights.NeedsControl(outcomes); len(failed) > 0 {
		control, controlFailed = o.rollingControl(ctx, s, failed, controlInputs{
			tree: tree, manifest: prevManifest, golden: in.Golden, rehearsal: in.Rehearsal,
			specs: specs, runner: runner, visitorOnly: migrated.visitorOnly,
		})
	}

	graded := insights.GradeRolling(outcomes, control, changes, output, shortSHA(ref))
	graded.Against, graded.How = ref, how
	if migrated.visitorOnly {
		o.visitorCoverage(ctx, &graded)
	}
	graded.Missing = append(graded.Missing, notMeasured(oldRunner, migrated.cold, unreadable, controlFailed)...)
	return &graded
}

// controlInputs is what the control run needs that the measurement already
// worked out.
type controlInputs struct {
	tree        string
	manifest    *schema.Manifest
	golden      string
	rehearsal   *insights.Rehearsal
	specs       []provider.ServiceSpec
	runner      string
	visitorOnly bool
}

// previousOrchestrator is the same session seen through the previous commit's
// manifest and tree.
//
// Everything that reads the manifest, which is the personas, the workflows,
// the egress policy and the migration applier, then reads the previous
// release's own. Reading this branch's manifest instead would drive workflows
// the previous release never had and apply migrations it never shipped.
func (o *Orchestrator) previousOrchestrator(envID, tree string, m *schema.Manifest) *Orchestrator {
	prev := &Orchestrator{opts: o.opts, envID: envID, progress: o.progress, sinks: o.sinks, onStep: o.onStep}
	prev.opts.Root = tree
	prev.opts.BuildRoot = ""
	prev.opts.Manifest = m
	// What this run may not repeat, the previous release may not repeat either.
	o.learning.Lock()
	defer o.learning.Unlock()
	prev.short, prev.unhidden = slices.Clone(o.short), slices.Clone(o.unhidden)
	prev.unreadSecrets = slices.Clone(o.unreadSecrets)
	return prev
}

// rollingControl re-runs the failing workflows against a branch of the same
// golden carrying the schema the previous release was deployed against.
//
// A failure here leaves the map empty, which grades every failure as
// unverified rather than as a finding. That is the right direction to fail in:
// without the control there is no evidence that the migration is what changed,
// and saying so costs a reader one line while claiming it costs the check its
// credibility.
func (o *Orchestrator) rollingControl(
	ctx context.Context, s *session, only []string, in controlInputs,
) (map[string]insights.RunnerOutcome, string) {
	out := map[string]insights.RunnerOutcome{}

	o.progress(fmt.Sprintf(
		"%d task(s) failed, so the same release is being run against the same database copy "+
			"with the schema it was deployed against, to see whether this branch's "+
			"migrations are the difference",
		len(only)))

	base, release, err := o.bringUpPreviousRelease(ctx, s, previousRelease{
		envID: o.envID + rollingControlSuffix, tree: in.tree, manifest: in.manifest,
		golden: in.golden, specs: in.specs, only: only,
		set: in.rehearsal.Files(os.DirFS(in.tree), in.manifest),
	})
	if release != nil {
		defer release()
	}
	if err != nil {
		return out, "the control run could not be brought up, so the failures above stay " +
			"unverified: " + o.hide(err.Error())
	}
	if base.visitorOnly != in.visitorOnly {
		return out, "only one copy could create test users, so the same tasks could not be compared"
	}

	report, err := o.driveRelease(ctx, in.runner, base)
	if err != nil {
		return out, "the control run produced no result, so the failures above stay " +
			"unverified: " + o.hide(err.Error())
	}
	for _, r := range rollingOutcomes(report) {
		out[r.Name] = r
	}
	return out, ""
}

// previousRelease describes one environment running the previous commit.
type previousRelease struct {
	envID    string
	tree     string
	manifest *schema.Manifest
	golden   string
	specs    []provider.ServiceSpec
	// The control always uses the previous release's migrations.
	set insights.MigrationSet
	// A command without a history table runs on a fresh copy before startup.
	command *rollingInputs
	// applyFn, when set, replaces applying the migrations. Only tests set it: a
	// fake repository has no migration tool, which applyPending refuses before
	// the order of the mail clear can be seen past the migrations.
	applyFn func(ctx context.Context, branch provider.Branch) error
	// only limits the workflows to these names. Empty runs all of them.
	only []string
	// visitors says that nobody signs in, so no test users are made.
	visitors bool
}

// stagedRelease is a running previous release and what the runner needs to
// drive it.
type stagedRelease struct {
	envID       string
	url         string
	workflows   []workflowDoc
	blocked     []WorkflowResult
	personas    []personaDoc
	visitorOnly bool
	// branch, direct and applied are what the pull request's migrations need
	// once the release is running: see migrateUnder.
	branch  provider.Branch
	direct  secrets.Value
	applied []insights.Migration
	// rules are those of both releases, and emptied is what they emptied before the
	// personas were made.
	rules   personas.SessionRules
	emptied personas.EmptiedSessions
	// cold says that nobody could use the release before those migrations ran.
	cold string
}

// bringUpPreviousRelease branches the golden, puts the branch in the state the
// experiment needs, and starts the previous commit's services against it.
//
// The personas come after the migrations, which is the order af up uses. It is
// not the order production is in, where the users predate the migration, and
// the reason it is not is that a golden with no production behind it has no
// users table until the migrations create one. Provisioning first would fail
// outright there. The cost is that a migration which makes a users column NOT
// NULL is reported as personas that could not be created rather than as a
// finding, which is a refusal to guess rather than a wrong answer.
//
// The returned function tears down everything this made, and is never nil once
// anything has been created.
func (o *Orchestrator) bringUpPreviousRelease(
	ctx context.Context, s *session, in previousRelease,
) (*stagedRelease, func(), error) {
	o.learnSecrets(ctx, nil)
	prev := o.previousOrchestrator(in.envID, in.tree, in.manifest)

	o.progress("branching " + in.golden + " for " + in.envID)
	// Recorded like the environment's own branch, so that a check interrupted here
	// leaves a record af down can remove the branch by (rollingDown).
	var rec journal.Record
	begunHere := false // the record is this call's own, and not one an earlier run left open
	before := func(c context.Context) error {
		if s.journal == nil || rec.ID != 0 {
			return nil
		}
		earlier, e := o.mayHaveMadeBranch(c, s, in.envID)
		begunHere = e == nil && !earlier
		rec, e = s.journal.Intent(c, in.envID, s.dbProv.Name(), journal.KindDatabaseBranch, in.envID, nil)
		return e
	}
	branch, err := o.scratchBranch(ctx, s, in.golden, in.envID, before)
	if rec.ID != 0 && branch.ProviderRef != "" {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if cerr := s.journal.Commit(c, rec.ID, branch.ProviderRef); cerr != nil {
			o.progress("the previous release's branch could not be recorded: " + o.opts.Redactor.String(cerr.Error()))
		}
		cancel()
	}
	if err != nil {
		if rec.ID != 0 && begunHere && branch.ProviderRef == "" && refusedBeforeMaking(err) {
			// Refused before anything was made, so no later teardown may look for it.
			_ = s.journal.Compensated(context.WithoutCancel(ctx), rec.ID)
		}
		return nil, nil, err
	}
	torn := false
	release := func() {
		if torn {
			return
		}
		torn = true
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		if _, derr := s.runtime.Down(c, in.envID); derr != nil {
			o.progress("the previous release's app copy could not be fully removed: " +
				o.opts.Redactor.String(derr.Error()))
		}
		// Destroyed whether or not the check passed, for the reason the
		// rehearsal branch is: a copy of the data that outlives the check is a
		// copy of the data nobody is watching.
		if derr := o.dropCopy(c, s, branch); derr != nil {
			o.progress("the previous release's branch could not be removed: " +
				o.opts.Redactor.String(derr.Error()))
		} else if rec.ID != 0 {
			_ = s.journal.Compensated(c, rec.ID)
		}
	}

	// Before the migrations, the personas, the platform rebuild in previousSpec
	// and the runtime, and after the release is defined so that a refusal
	// destroys the branch this made. The caller defers release when it is
	// non-nil, which is why a refusal returns it rather than nil. Nothing has
	// started against the branch yet, and the one build here that takes the
	// branch's platform values is in previousSpec, which is called below.
	if merr := o.clearMailOnBranch(ctx, s, branch); merr != nil {
		return nil, release, merr
	}
	// By the names of both releases. The golden can be one that this change's manifest
	// describes, and a table can have the name that only one of them knows.
	rules := bothRules(o.sessionRules(), prev.sessionRules())
	first, err := o.emptySessionsBy(ctx, s, branch, rules, false)
	if err != nil {
		return nil, release, err
	}

	direct, err := s.dbProv.ConnString(ctx, branch, provider.ConnDirect)
	if err != nil {
		return nil, release, err
	}
	o.opts.Redactor.Register(direct.Reveal())

	var migrateErr error
	var applied []insights.Migration
	if in.applyFn != nil {
		migrateErr = in.applyFn(ctx, branch)
	} else if in.command != nil {
		migrateErr = o.applyRollingCommand(ctx, s, branch, direct, in.command)
	} else {
		applied, migrateErr = prev.applyPending(ctx, s, in.set, branch, direct, nil)
	}
	if migrateErr != nil {
		return nil, release, migrateErr
	}
	// Again after the migrations, so under the names they left, and before anything starts on it and the personas are made.
	emptied, err := o.emptySessionsBy(ctx, s, branch, rules, false)
	if err != nil {
		return nil, release, err
	}
	if views := append(first.Views, emptied.Views...); len(views) > 0 {
		return nil, release, errors.New("a stored view was " + viewsNotCleaned(views))
	}

	// After the migrations rather than before, which is the order af up uses:
	// a persona is a row in a table the migrations create, and on a golden
	// with no production behind it there is no table to write into until they
	// have run.
	//
	// Never ask the app to sign in a user we could not create.
	prev.rollingBranch = &branch
	var provisioned *personas.Result
	if !in.visitors {
		if provisioned, err = prev.provisionPersonas(ctx, s); err != nil {
			return nil, release, fmt.Errorf("the previous release's personas could not be "+
				"created, so no workflow could sign in: %w", err)
		}
	}

	spec, err := o.previousSpec(ctx, s, prev, in, branch, direct)
	if err != nil {
		return nil, release, err
	}
	// Its test users have passwords of their own, and a program can print one as it starts.
	prev.learnSecrets(ctx, prev.personaDocs(provisioned))
	env, err := prev.shareStart(s.runtime.Up(ctx, spec))
	for _, svc := range env.Services {
		if !svc.Ready && svc.Detail != "" && svc.Name == in.manifest.OpenedService() {
			if err == nil {
				return nil, release, fmt.Errorf("%s did not start: %s", svc.Name, svc.Detail)
			}
			if !strings.Contains(err.Error(), svc.Detail) {
				err = fmt.Errorf("%w: %s", err, svc.Detail)
			}
		}
	}
	if err != nil {
		return nil, release, err
	}
	url := prev.openedURL(env)
	if url == "" {
		return nil, release, fmt.Errorf(
			"no web service in the previous release answered, so there is nothing to drive")
	}

	workflows, blocked := availableWorkflows(prev.workflowDocs(in.only), provisioned)
	return &stagedRelease{
		envID:       in.envID,
		url:         url,
		workflows:   workflows,
		blocked:     blocked,
		personas:    prev.personaDocs(provisioned),
		visitorOnly: provisioned.VisitorOnly(),
		branch:      branch, direct: direct, applied: applied,
		rules: rules, emptied: emptied,
	}, release, nil
}

func (o *Orchestrator) driveRelease(ctx context.Context, runner string, up *stagedRelease) (*TestReport, error) {
	rep := &TestReport{}
	if len(up.workflows) > 0 {
		var err error
		rep, err = o.driveRunner(ctx, runnerJob{
			Runner: runner, EnvID: up.envID, BaseURL: up.url, Artifacts: o.artifactsDir(up.envID),
			Workflows: up.workflows, Personas: up.personas,
			WorkDir: o.opts.Root, Attempts: 1, Headless: true,
		})
		if err != nil {
			return nil, err
		}
	}
	rep.addBlocked(up.blocked)
	return rep, nil
}

// previousSpec builds the environment specification for the previous release.
//
// It deliberately drops each service's migrate command. The previous release's
// migrations are on the branch already, and running its command a second time
// would be a no-op or, for a tool that reads its history table differently,
// would change the one thing the experiment is holding fixed.
func (o *Orchestrator) previousSpec(
	ctx context.Context, s *session, prev *Orchestrator,
	in previousRelease, branch provider.Branch, direct secrets.Value,
) (provider.EnvSpec, error) {
	// This branch is its own project, with its own address and keys, exactly
	// as the environment's branch is. The previous release is the same
	// application reading the same variable names, so without this it reads
	// production's and the check compares two releases that are both writing
	// to the production project.
	//
	// Asked for here, inside the one function that assembles the previous
	// release's specification, rather than by its caller: a value the caller
	// has to remember to fetch and pass is a value one edit away from nil,
	// and nil is the secret chain's.
	platform, err := platformEnvFor(ctx, s.dbProv, branch)
	if err != nil {
		return provider.EnvSpec{}, err
	}
	specs := in.specs
	if platform != nil {
		// The images were built before this branch existed, so a service whose
		// browser bundle carries the platform's address has to be built for
		// this branch. For every other service the reference comes out the
		// same and this is a lookup. It also gives this start services of its
		// own: the ones built first are started for both of the check's
		// branches, and writing one branch's values into them would hand
		// those values to the other.
		specs, err = o.buildPreviousRelease(ctx, s, in.tree, in.manifest, platform)
		if err != nil {
			return provider.EnvSpec{}, err
		}
	}

	services := make([]provider.ServiceSpec, 0, len(specs))
	for _, svc := range specs {
		svc.Migrate = ""
		services = append(services, svc)
	}

	// The previous release's OWN stances, from the previous release's own
	// manifest. Its migrate command is dropped above because the branch is the
	// one thing this experiment holds fixed; a broker and a search index are
	// not the branch. They are this environment's own, they come up with
	// nothing in them, and a comparison in which both releases processed no
	// messages because neither broker had a topic would report the two as
	// agreeing.
	stanceJobs, err := prev.stanceJobsFor(in.manifest)
	if err != nil {
		return provider.EnvSpec{}, err
	}

	spec := provider.EnvSpec{
		EnvID: in.envID, Branch: o.opts.Branch, Services: services,
		Egress:      in.manifest.Egress,
		DatabaseURL: direct.ServiceDatabaseURL(),
		StanceJobs:  stanceJobs,
		Journal: func(kind, id string) error {
			_, jerr := s.journal.Intent(ctx, in.envID, s.runtime.Name(),
				journal.Kind(kind), id, nil)
			return jerr
		},
		Progress: o.progress,
	}

	resolved, err := prev.resolveSecrets(ctx)
	if err != nil {
		return spec, err
	}
	applyResolved(spec.Services, resolved)
	spec.SandboxCredentials = resolved.Sidecar
	spec.ModelEnv = o.modelEnv(ctx)

	packs, err := prev.mockPacks()
	if err != nil {
		return spec, err
	}
	spec.MockPacks = packs
	words := prev.codeWords(resolved)
	spec.CodeNames, spec.CodeValues = words.Names, words.Values

	// After the secret chain, which is the order af up applies them in and the
	// only order that works: the chain's values for these names are
	// production's, and this replaces them with this branch's own. The host
	// scopes go with them, so the previous release is confined to this
	// branch's project and not merely pointed at it.
	for _, note := range confineToBranch(&spec, platform, o.opts.Redactor.Register) {
		o.progress(in.envID + ": " + note)
	}

	// The same attachment the environment itself gets. A branch that is a
	// container on this machine is reachable from inside another container
	// only by its address on a shared network, and the connection string the
	// provider hands out names the host's loopback, which from inside a
	// container is the container.
	attachable, isLocalBranch := s.dbProv.(local.Attachable)
	if !isLocalBranch {
		return spec, nil
	}
	if !s.runtime.Capabilities().AttachesLocalDatabase {
		return spec, aferrors.Coded(aferrors.AFRUN044, "detail", fmt.Sprintf(
			"the database provider makes branches as containers on this machine and the "+
				"%s runtime cannot reach them", s.runtime.Name()))
	}
	networked, ok := s.runtime.(interface {
		EnsureNetworks(context.Context, string, func(string, string) error) (string, error)
		AttachDatabase(context.Context, local.Attachable, string, string, secrets.Value) (secrets.Value, error)
	})
	if !ok {
		return spec, aferrors.Coded(aferrors.AFRUN044, "detail", fmt.Sprintf(
			"the %s runtime declares that it attaches a local database and does not "+
				"implement it", s.runtime.Name()))
	}
	networkID, err := networked.EnsureNetworks(ctx, in.envID, spec.Journal)
	if err != nil {
		return spec, err
	}
	inside, err := networked.AttachDatabase(ctx, attachable, branch.ProviderRef, networkID, direct)
	if err != nil {
		return spec, err
	}
	o.opts.Redactor.Register(inside.Reveal())
	spec.DatabaseURL = inside
	spec.MigrationDatabaseURL = inside
	return spec, nil
}

// buildPreviousRelease builds an image for every service the previous commit
// declared.
//
// platform is nil for the first build, which happens before either of the
// check's branches exists, and each branch's own once it does.
func (o *Orchestrator) buildPreviousRelease(
	ctx context.Context, s *session, tree string, m *schema.Manifest,
	platform *provider.ServiceEnv,
) ([]provider.ServiceSpec, error) {
	ig, err := readIgnore(tree)
	if err != nil {
		return nil, err
	}
	var specs []provider.ServiceSpec
	for _, svc := range m.Services {
		if svc.IsHTTPCron() {
			continue
		}
		image, _, err := o.buildOneFrom(ctx, s, tree, svc, ig, platform)
		if err != nil && svc.Optional && ctx.Err() == nil {
			spec := serviceSpec(svc, "")
			spec.SkipReason = buildReason(err)
			specs = append(specs, spec)
			continue
		}
		if err != nil {
			return nil, err
		}
		// No Migrate. This runs the previous commit's services against a
		// database the current commit has already migrated, so running the
		// old migration again is the one thing it must not do.
		specs = append(specs, serviceSpec(svc, image))
	}
	return specs, nil
}

// serviceOutput is what the previous release printed.
//
// It is the evidence half of every sentence this check prints. A driver puts
// the server's own message into the application's output, and those messages
// are composed by Postgres rather than by the application, so `column "email"
// does not exist` is the server's wording wherever it appears. An application
// that swallows the error produces nothing here, which is reported as a
// failure with no identified cause rather than as a cause nobody can see.
//
// A runtime that cannot read logs is not an error. The check still works; it
// just cannot name the column, and the report says which of the two happened.
func (o *Orchestrator) serviceOutput(
	ctx context.Context, s *session, envID string,
) (lines []string, missing string) {
	reader, ok := s.runtime.(provider.LogReader)
	if !ok {
		return nil, "the " + s.runtime.Name() + " runtime cannot read a service's output, so a " +
			"failure here cannot be traced to the statement that caused it"
	}
	read, err := reader.Logs(ctx, envID, "", 400)
	if err != nil {
		return nil, "the previous release's output could not be read, so a failure here " +
			"cannot be traced to the statement that caused it: " +
			o.hide(err.Error())
	}
	out := make([]string, 0, len(read))
	for _, l := range read {
		out = append(out, redact.Log(l.Text))
	}
	return out, ""
}

// openedOnly begins what the runner says of a start page that opened without an error, for a
// task that asks for nothing more.
const openedOnly = "The page opened. "

// countOpened passes the start page of the previous release when it opens on the migrated
// database. visitorCoverage then still looks for what no visitor can see.
func countOpened(outcomes []insights.RunnerOutcome) {
	for i := range outcomes {
		if out := &outcomes[i]; out.Verdict == "unverified" && strings.HasPrefix(out.Detail, openedOnly) {
			out.Verdict, out.Detail = "pass", "The start page opened."
		}
	}
}

// rollingOutcomes reduces the runner's report to what grading needs.
func rollingOutcomes(r *TestReport) []insights.RunnerOutcome {
	if r == nil {
		return nil
	}
	out := make([]insights.RunnerOutcome, 0, len(r.Results))
	for _, w := range r.Results {
		out = append(out, insights.RunnerOutcome{
			Name: w.Workflow, Verdict: w.Outcome.Verdict, Detail: w.Outcome.Detail,
		})
	}
	return out
}

func (o *Orchestrator) artifactsDir(envID string) string {
	dir := filepath.Join(o.opts.Root, StateDir, "artifacts", envID)
	// A failure here is not worth refusing the run over: the runner creates
	// what it needs and falls back to writing nothing.
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

// previousCommit resolves which commit the previous release is.
//
// The three answers are different questions. `merge-base` is the commit this
// branch was cut from, which under continuous deployment is a commit that was
// deployed. `previous-commit` is HEAD's first parent, which is what a
// repository that deploys every commit on a trunk means by the previous
// release. Anything else is handed to git, so a team that deploys from tags
// writes the tag.
//
// It never guesses. A revision that will not resolve comes back as an error
// with the git message in it, and the caller reports that as blocked, because
// a check that silently compared against the wrong commit would be worse than
// one that did not run.
func (o *Orchestrator) previousCommit(against string) (ref, how string, err error) {
	head, err := o.git("rev-parse", "HEAD")
	if err != nil {
		return "", "", fmt.Errorf("this is not a git checkout, so there is no previous "+
			"release to compare against: %w", err)
	}

	switch against {
	case "", insights.DefaultRollingAgainst:
		base := o.baseBranch()
		if base == "" {
			return "", "", fmt.Errorf("no base branch could be found, so the merge base " +
				"cannot be taken. Set insights.rolling_compatibility.against to a revision, " +
				"or fetch the default branch")
		}
		ref, err = o.git("merge-base", "HEAD", base)
		if err != nil {
			return "", "", fmt.Errorf("the merge base of HEAD and %s could not be taken. A "+
				"shallow checkout is the usual reason; actions/checkout needs fetch-depth: 0 "+
				"for this check: %w", change.ShortBranch(base), err)
		}
		how = "the merge base with " + change.ShortBranch(base)
	case "previous-commit":
		ref, err = o.git("rev-parse", "HEAD^")
		if err != nil {
			return "", "", fmt.Errorf("HEAD has no parent in this checkout, which a shallow "+
				"clone also produces: %w", err)
		}
		how = "the commit before HEAD"
	default:
		ref, err = o.git("rev-parse", against+"^{commit}")
		if err != nil {
			return "", "", fmt.Errorf("the revision %q named by "+
				"insights.rolling_compatibility.against does not resolve here: %w", against, err)
		}
		// Not "named in the manifest": --against lands here too, and a report
		// that names the wrong source is a report somebody edits the wrong
		// file to change.
		how = "the revision this run was pointed at, " + against
	}

	if ref == head {
		return "", "", fmt.Errorf("the previous release resolves to this commit, so there "+
			"is no previous release to run. %s", howToFix(against))
	}
	return ref, how, nil
}

func howToFix(against string) string {
	if against == "" || against == insights.DefaultRollingAgainst {
		return "This branch has no commits of its own yet, or it is the base branch."
	}
	return "Point insights.rolling_compatibility.against at an earlier revision."
}

// baseBranch is the branch a pull request is against, by its full name, or a
// pushed tag called origin/main would be the release. Empty means there is none.
func (o *Orchestrator) baseBranch() string {
	base, err := change.ResolveBase(context.Background(), o.opts.Root, o.getenv)
	if err != nil {
		return ""
	}
	return base
}

// exportCommit checks a commit out somewhere the build can read it.
//
// A linked worktree rather than `git archive`, because a worktree is what the
// commit actually looked like. `git archive` applies export-ignore, so a
// repository that keeps a file out of its release tarballs would have that
// file missing from a build that never misses it in reality, and the check
// would report a build failure that only this check can produce.
//
// Outside the repository, and that is not a detail. Nothing here excludes the
// state directory from a build context, so a second checkout under it would be
// tarred up and sent to the daemon by the next build of the repository itself,
// which for a project whose migrations run in its own image happens a few
// lines below this one.
//
// The registration a killed process leaves behind is cleared by pruneWorktree,
// which both the cleanup here and af down call.
func (o *Orchestrator) exportCommit(ref string) (string, func(), error) {
	top, err := o.git("rev-parse", "--show-toplevel")
	if err != nil {
		return "", nil, fmt.Errorf("the repository root could not be found: %w", err)
	}
	// Through the symlinks on both sides before they are compared. git reports
	// the resolved path and the manifest's root is whatever the caller typed,
	// and on macOS /tmp resolves to /private/tmp, so comparing the two
	// unresolved produces a relative path that climbs out of the repository.
	root := o.opts.Root
	if resolved, rerr := filepath.EvalSymlinks(root); rerr == nil {
		root = resolved
	}
	if resolved, rerr := filepath.EvalSymlinks(top); rerr == nil {
		top = resolved
	}
	inner, err := filepath.Rel(top, root)
	if err != nil {
		return "", nil, fmt.Errorf("the manifest is not inside the repository: %w", err)
	}

	// Deterministic rather than random, so a second run cleans up after a
	// first one that was killed instead of leaving a new directory each time.
	dir := previousDir(o.envID)
	// A directory left by an interrupted run holds the path, and git refuses
	// to add a worktree over one.
	o.pruneWorktree(o.envID)

	if _, err := o.git("worktree", "add", "--detach", dir, ref); err != nil {
		return "", nil, fmt.Errorf("%s could not be checked out. A shallow checkout is the "+
			"usual reason; actions/checkout needs fetch-depth: 0 for this check: %w",
			shortSHA(ref), err)
	}
	// Bound to this orchestrator's own environment: exportCommit checks out
	// into af-previous-<envID> above, and the cleanup has to remove the same
	// directory it made.
	return filepath.Join(dir, inner), func() { o.pruneWorktree(o.envID) }, nil
}

// git runs one git command in the repository and returns its trimmed output.
func (o *Orchestrator) git(args ...string) (string, error) {
	cmd, err := projectgit.Command(context.Background(), o.opts.Root, args...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), detail)
	}
	return strings.TrimSpace(string(out)), nil
}

func shortSHA(ref string) string {
	if len(ref) > 12 {
		return ref[:12]
	}
	return ref
}

// rollingStatements is the statement list the check reads to decide what a
// migration does.
//
// The migration files come first, because their SQL is complete: a statement
// timing is normalised for display and cut at 160 characters, and an ALTER
// TABLE with several actions can lose one to the cut. The recorded statements
// are the fallback and are the only source for a repository whose migrations
// are Ruby or Python, where there is no SQL on disk to read and the server's
// own record of what ran is all there is.
func rollingStatements(r *insights.Rehearsal) []insights.Statement {
	if r == nil {
		return nil
	}
	var out []insights.Statement
	for _, m := range r.Pending {
		out = append(out, m.Statements()...)
	}
	if len(out) > 0 {
		return out
	}
	for i, st := range r.Statements {
		if r.Tool == insights.ToolCommand {
			out = append(out, st.CommandStatements()...)
			continue
		}
		out = append(out, insights.Statement{
			Migration: st.Migration, Index: i + 1, SQL: st.SQL,
		})
	}
	return out
}

// rollingDown removes anything a previous rolling check left behind.
//
// Called from Down, because the environments this check makes carry their own
// identifiers and a teardown of the environment under test would not touch
// them. An interrupted run is exactly when they exist, and an environment that
// outlives its pull request is the leak this product exists to prevent.
//
// If runRuntimeDown is false, the runtime sweep is skipped (the main runtime
// was unreachable, so these child environments' runtime resources are covered
// by the main runtime's pending sentence).
func (o *Orchestrator) rollingDown(ctx context.Context, s *session, parent string, td *Teardown, runRuntimeDown bool) {
	for _, suffix := range []string{rollingSuffix, rollingControlSuffix} {
		envID := parent + suffix
		if runRuntimeDown {
			if rt, err := s.runtime.Down(ctx, envID); err == nil {
				td.Removed += rt.Removed
				td.Pending = append(td.Pending, rt.Pending...)
			}
		}
		if err := o.destroyDatabase(ctx, s, envID); err == nil {
			o.closeBranchRecords(ctx, s, envID)
		} else if !errors.Is(err, errNoBranchMadeHere) {
			o.keptDatabase(ctx, s, envID, td, err)
		}
	}
	o.pruneWorktree(parent)
}

// closeBranchRecords marks the branches this checkout recorded for envID as gone.
// The journal replay does it for the environment under test and does not read
// these children, and a record left open would let a later af down look through
// the account for a branch that by then is another run's.
func (o *Orchestrator) closeBranchRecords(ctx context.Context, s *session, envID string) {
	if s.journal == nil {
		return
	}
	records, err := s.journal.All(ctx, envID)
	if err != nil {
		return
	}
	for _, rec := range records {
		if rec.Kind == journal.KindDatabaseBranch && rec.Provider == s.dbProv.Name() &&
			rec.State != journal.StateCompensated {
			_ = s.journal.Compensated(ctx, rec.ID)
		}
	}
}

// pruneWorktree removes the linked worktree the check checks the previous
// commit out into, and the registration git keeps for it.
//
// Both halves are needed and neither is enough. The directory can outlive the
// run that made it, and the registration can outlive the directory, because a
// temporary directory sweeper takes files away without telling git.
//
// Only ours, and only when git still believes in it. `git worktree prune` would
// forget every worktree whose disk is not there now, also somebody else's, so
// it is only for a git that cannot remove one whose directory is gone.
func (o *Orchestrator) pruneWorktree(envID string) {
	dir := previousDir(envID)
	list, err := o.git("worktree", "list", "--porcelain")
	if err == nil && slices.Contains(strings.Split(list, "\n"), "worktree "+filepath.ToSlash(dir)) {
		// Twice, because git locks one while it is being made.
		if _, err := o.git("worktree", "remove", "--force", "--force", dir); err != nil {
			_ = os.RemoveAll(dir)
			_, _ = o.git("worktree", "prune")
		}
	}
	_ = os.RemoveAll(dir)
}

// previousDir is where the previous release is checked out, without a link in it. git
// writes down where a link leads, and on a Mac the temporary directory is behind one.
func previousDir(envID string) string {
	temp := os.TempDir()
	if real, err := filepath.EvalSymlinks(temp); err == nil {
		temp = real
	}
	return filepath.Join(temp, "af-previous-"+envID)
}
