package env

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// InsightsOptions are the parts of an insights run the caller decides.
type InsightsOptions struct {
	// RollingFeature restricts the previous release's workflows during a feature run.
	RollingFeature string
	// Limit is how many statements to report.
	Limit int
	// Baseline is a report saved on another branch, or nil.
	Baseline *insights.Baseline
	// SkipRehearsal runs everything except the migration rehearsal. It exists
	// for the case where a second branch cannot be made, not as a way to
	// disable the check: that is what the manifest is for.
	SkipRehearsal bool
	// Against overrides which commit the rolling deploy check treats as the
	// previous release, for the run where somebody is checking a specific one.
	// Empty uses the manifest.
	Against string
	// RunnerPath overrides where the agent runner lives. The rolling deploy
	// check drives workflows, so it needs the runner the same way af test
	// does.
	RunnerPath string
}

// RunInsights performs every check the manifest leaves on.
//
// The rehearsal branch is the important part of this function. Migrations are
// rehearsed against a branch made for the rehearsal and destroyed after it,
// never against the environment's own database, for two reasons. Migrations
// are not required to be idempotent, so a rehearsal against a database they
// have already touched measures nothing. And the environment's database is
// the one somebody is using, so applying a pull request's migrations to it
// twice, once by af up and once by af insights, is a change to a running
// thing rather than a rehearsal of one.
//
// It is also what makes the plan diff mean something. The rehearsal branch
// holds the same rows as the environment, so the plans captured on it before
// the migrations and after them differ only because of the migrations. There
// is nothing else to hold equal, which is the one thing a plan comparison is
// usually missing.
func (o *Orchestrator) RunInsights(
	ctx context.Context, opts InsightsOptions,
) (insights.Full, error) {
	s, err := o.open(ctx, "af insights")
	if err != nil {
		return insights.Full{}, err
	}
	defer s.close()

	conn, err := connectSession(ctx, o, s)
	if err != nil {
		return insights.Full{}, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	profile, why := o.volumeProfile()
	runOpts := insights.Options{
		Config:       insights.Configure(o.opts.Manifest.Insights),
		Branch:       conn,
		Limit:        opts.Limit,
		Baseline:     opts.Baseline,
		Progress:     o.progress,
		Volume:       profile,
		VolumeReason: why,
	}

	if !opts.SkipRehearsal && runOpts.Config.Enabled &&
		(runOpts.Config.MigrationRehearsal || runOpts.Config.PlanDiff) {
		target, release, why, err := o.rehearsalBranch(ctx, s)
		if err != nil {
			return insights.Full{}, err
		}
		if release != nil {
			defer release()
		}
		if _, configured := o.VolumeProfilePath(); configured && profile == nil && target != nil {
			// A missing or stale file could have contradicted the copy.
			target.FullSource = false
		}
		runOpts.Rehearsal = target
		runOpts.NoRehearsalReason = why
	} else if opts.SkipRehearsal {
		runOpts.NoRehearsalReason = "the migrations were not rehearsed, because --no-rehearsal was given"
		runOpts.RehearsalDeclined = true
	}

	full, err := insights.Run(ctx, runOpts)
	if err != nil {
		return full, err
	}
	if full.Rehearsal != nil {
		files, why := o.changedFiles(ctx)
		if why != "" {
			files = nil
		}
		insights.Place(os.DirFS(o.opts.Root), full.Rehearsal.Waits, files)
	}
	if full.Rehearsal != nil && full.Rehearsal.Interrupted != "" {
		return full, nil
	}
	o.markReplayed(full.Rehearsal, runOpts.Config.Rolling, opts)
	full.Rolling, full.Off = o.rolling(ctx, s, runOpts.Config, full, opts)
	if !opts.SkipRehearsal && runOpts.Config.Enabled && runOpts.Config.MigrationRehearsal {
		o.noteMissed(ctx, &full, runOpts.Rehearsal)
	}
	return full, nil
}

// idleWindow is how long nobody uses the application, to see what it asks by itself. A
// timer that is slower than this is not seen.
const idleWindow = 10 * time.Second

// CountQueries runs drive once, whatever happens, and says what the application
// asked its database while it ran. af ci puts both copies through it, so the two
// counts are of the same part of the run.
func (o *Orchestrator) CountQueries(ctx context.Context, drive func()) (insights.Work, error) {
	cfg := insights.Configure(o.opts.Manifest.Insights)
	if !o.opts.Manifest.HasPostgres() || !cfg.Enabled || !cfg.QueryRegression {
		drive()
		return insights.Work{}, errors.New("this project does not compare queries")
	}
	return countQueries(func() (insights.Counts, error) { return o.queryCounts(ctx) }, drive)
}

// IdleQueries is what the application asks its database while nobody uses it.
func (o *Orchestrator) IdleQueries(ctx context.Context) (insights.Work, error) {
	return countQueries(func() (insights.Counts, error) { return o.queryCounts(ctx) }, func() {
		select {
		case <-ctx.Done():
		case <-o.opts.Clock.After(idleWindow):
		}
	})
}

func countQueries(read func() (insights.Counts, error), drive func()) (insights.Work, error) {
	before, err := read()
	drive()
	if err != nil {
		return insights.Work{}, err
	}
	after, err := read()
	if err != nil {
		return insights.Work{}, err
	}
	return after.Since(before)
}

func (o *Orchestrator) queryCounts(ctx context.Context) (insights.Counts, error) {
	s, err := o.openReading(ctx)
	if err != nil {
		return insights.Counts{}, err
	}
	defer s.close()
	conn, err := connectSession(ctx, o, s)
	if err != nil {
		return insights.Counts{}, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return insights.ReadCounts(ctx, conn, o.opts.Clock.Now())
}

// noteMissed does not select a different tool or change what runs.
func (o *Orchestrator) noteMissed(ctx context.Context, full *insights.Full, target *insights.Target) {
	files, why := o.changedFiles(ctx)
	if why != "" {
		full.Missing = append(full.Missing, why)
		return
	}
	var set insights.MigrationSet
	if target != nil {
		set = target.Set
	} else {
		set = insights.Locate(os.DirFS(o.opts.Root), o.opts.Manifest)
	}
	full.Skipped = set.Missed(files, full.Rehearsal)
}

// changedFiles are the files of this change, or why nobody can list them.
func (o *Orchestrator) changedFiles(ctx context.Context) (files []string, why string) {
	ref := o.previousRef(insights.DefaultRollingAgainst)
	if ref == "" {
		return nil, "No base branch was found, so the list of changed migrations was not checked."
	}
	diff, err := o.askGit(ctx, "diff", "--relative", "--name-only", "--no-renames", "--diff-filter=AMT", "-z", ref, "--", ".")
	extra, otherErr := o.askGit(ctx, "ls-files", "--others", "--exclude-standard", "-z", "--", ".")
	if err != nil || otherErr != nil {
		return nil, "Git could not list changed migrations, so their coverage was not checked."
	}
	return strings.Split(diff+extra, "\x00"), ""
}

// rollingDecision is what the check settles before it spends anything.
//
// It is separated from the run because the two failures it can have are
// invisible in the output and expensive in opposite directions. Deciding to
// run when nothing narrowed doubles every pipeline that ships an additive
// migration; deciding not to run when something did silently skips the check
// on the migration it exists for. Both produce a report that looks fine, so
// both need a test that does not need a daemon.
type rollingDecision struct {
	// run says the check is worth paying for.
	run bool
	// verdict and reason are what to report when it is not.
	verdict insights.RollingVerdict
	gap     insights.RollingGap
	reason  string
	// manifestOff says the reason belongs in the report's "turned off in the
	// manifest" list. Only a manifest that turned the check off does: a
	// migration that takes nothing away is not the manifest's doing, and
	// putting it under that heading printed a sentence that was both
	// duplicated and untrue.
	manifestOff bool
	// statements are the pending migrations, for the run that follows.
	statements []insights.Statement
	trigger    string
}

// decideRolling answers whether to run the check, from the manifest and from
// what the rehearsal found.
func decideRolling(rc insights.RollingConfig, r *insights.Rehearsal, stmts []insights.Statement) rollingDecision {
	off := func(reason string) rollingDecision {
		return rollingDecision{verdict: insights.RollingOff, reason: reason}
	}
	blocked := func(kind insights.RollingGap, reason string) rollingDecision {
		return rollingDecision{verdict: insights.RollingBlocked, gap: kind, reason: reason}
	}

	if rc.When == insights.RollingNever {
		d := off("insights.rolling_compatibility.when is never")
		d.manifestOff = true
		return d
	}
	// Blocked rather than off, and the difference matters: off says there was
	// nothing to check, blocked says the check could not be made. Reporting
	// the second as the first would hide a migration that did not apply behind
	// a line that reads like a clean bill of health.
	if r == nil {
		return blocked(insights.GapNotRehearsed, "the migrations were not rehearsed, so there is no migrated schema to "+
			"run the previous release against")
	}
	if r.Failed {
		return blocked(insights.GapNotApplied, "the migrations did not apply, so there is no migrated schema to run "+
			"the previous release against")
	}

	if r.Tool == insights.ToolCommand {
		if r.Unseen {
			return blocked(insights.GapUnseen, "The previous release was not checked because we cannot tell which migrations the command applied to its database.")
		}
		changes := insights.NarrowingChanges(stmts)
		if !rc.On(len(changes) > 0) {
			return off("this change adds nothing that could break the previous release")
		}
		var first insights.StatementTiming
		if len(changes) > 0 {
			first.SQL = changes[0].Statement
		} else if len(stmts) > 0 {
			first.SQL = stmts[0].SQL
		}
		return rollingDecision{run: true, statements: stmts, trigger: first.AdviceSQL()}
	}
	if len(stmts) == 0 && r.Unseen {
		// The tool applied something and this database would not show what, so
		// nobody can say that it only adds things. The previous release can.
		return rollingDecision{run: true}
	}
	if len(stmts) == 0 {
		return off("this branch has no migration pending against the golden the environment " +
			"came from, so there is nothing for the previous release to meet")
	}
	if !rc.On(insights.Narrowing(stmts)) {
		// The expensive branch not taken, and said out loud. Every statement
		// in these migrations only adds something, and code that never heard
		// of it cannot notice it, so running a second build and a second
		// environment would cost a doubled pipeline for a result that is
		// already known.
		return off("these migrations only add things the previous release cannot notice. " +
			"Set insights.rolling_compatibility.when to always to run it regardless")
	}
	return rollingDecision{run: true, statements: stmts}
}

// asksOnlyAboutNew reports that the previous release may already have every change
// that removes something, which newStatements then settles. A tool whose changes
// nobody could see gives no statements, and an empty list settles nothing.
func (d rollingDecision) asksOnlyAboutNew(rc insights.RollingConfig) bool {
	return rc.When != insights.RollingAlways && len(d.statements) > 0
}

// rolling decides whether the rolling deploy check runs, and runs it.
//
// It is here rather than inside insights.Run because proving the previous
// release still works needs a second image, a second environment and a
// browser, and the insights package deliberately holds only the questions a
// database can answer on its own.
//
// A check that does not run is named rather than left out, which is the rule
// every other check in this report follows: a report that silently omits a
// check reads exactly like a check that found nothing.
func (o *Orchestrator) rolling(
	ctx context.Context, s *session, cfg insights.Config, full insights.Full,
	opts InsightsOptions,
) (*insights.Rolling, []string) {
	rc := cfg.Rolling
	if opts.Against != "" {
		rc.Against = opts.Against
	}

	r := full.Rehearsal
	stmts := rollingStatements(r)
	complete := true
	if r != nil && r.Tool == insights.ToolCommand && !r.Failed && !r.Unseen && rc.When != insights.RollingNever {
		stmts, complete = o.commandChanges(o.previousRef(rc.Against), stmts)
	}
	d := decideRolling(rc, r, stmts)
	if d.run && !complete {
		d.run, d.verdict, d.gap = false, insights.RollingBlocked, insights.GapUnseen
		d.reason = "The previous release was not checked because we could not read all of its migration source."
		if insights.Narrowing(stmts) {
			d.reason += " The previous release may break on " + d.trigger + "."
		}
	}
	if !d.run {
		if o.opts.Redactor != nil && d.gap == insights.GapUnseen {
			d.reason = o.opts.Redactor.String(d.reason)
		}
		off := full.Off
		if d.manifestOff {
			off = append(off, insights.RollingOffEntry+d.reason)
		}
		return &insights.Rolling{Verdict: d.verdict, Gap: d.gap, Reason: d.reason}, off
	}

	if r.Tool != insights.ToolCommand && d.asksOnlyAboutNew(rc) && !insights.Narrowing(o.newStatements(rc.Against, r)) {
		return &insights.Rolling{Verdict: insights.RollingOff, Reason: "the previous release " +
			"already has every migration here that removes or narrows something"}, full.Off
	}

	golden, why, err := o.environmentGolden(ctx, s)
	var result *insights.Rolling
	if err != nil || golden == "" {
		if err != nil {
			why = err.Error()
		}
		result = &insights.Rolling{Verdict: insights.RollingBlocked, Gap: insights.GapNoGolden, Reason: why}
	} else {
		set := insights.MigrationSet{Tool: r.Tool}
		if r.Tool != insights.ToolCommand {
			set = r.Files(os.DirFS(o.opts.Root), o.opts.Manifest)
		}
		result = o.rollingCheck(ctx, s, rollingInputs{
			Config: rc, Golden: golden, Statements: d.statements, Feature: opts.RollingFeature,
			Rehearsal: r, Set: set, RunnerPath: opts.RunnerPath,
		})
	}
	result.Trigger = d.trigger
	return scrubRolling(result, o.opts.Redactor), full.Off
}

// scrubRolling removes secrets before the report leaves this machine.
func scrubRolling(r *insights.Rolling, red *redact.Redactor) *insights.Rolling {
	r.Trigger = red.String(r.Trigger)
	r.Reason = red.String(r.Reason)
	for i, m := range r.Missing {
		r.Missing[i] = red.String(m)
	}
	return r
}

// newStatements is what the pending migrations hold that the previous release
// did not ship.
//
// A database that starts empty has every migration pending, so a column dropped
// a year ago would send each pull request through this check. The previous
// release already runs without that column. A file that is missing there or
// reads differently is new, and so is everything when the previous release
// cannot be found: the check then says why it could not run.
func (o *Orchestrator) newStatements(against string, r *insights.Rehearsal) []insights.Statement {
	ref := o.previousRef(against)
	fresh := *r
	fresh.Pending = nil
	for _, m := range r.Pending {
		if ref != "" && m.SQL != "" && m.Path != "" {
			before, err := o.git("show", ref+":./"+m.Path)
			if err == nil && before == strings.TrimSpace(m.SQL) {
				continue
			}
		}
		fresh.Pending = append(fresh.Pending, m)
	}
	if len(r.Pending) > 0 && len(fresh.Pending) == 0 {
		return nil
	}
	return rollingStatements(&fresh)
}

// previousRef is the commit previousCommit settles on, also when that is this
// commit. Empty means that it could not be found.
func (o *Orchestrator) previousRef(against string) string {
	if against != "" && against != insights.DefaultRollingAgainst {
		ref, _, err := o.previousCommit(against)
		if err != nil {
			return ""
		}
		return ref
	}
	base := o.baseBranch()
	if base == "" {
		return ""
	}
	ref, err := o.git("merge-base", "HEAD", base)
	if err != nil {
		return ""
	}
	return ref
}

// rehearsalBranch makes a throwaway branch of the golden and everything the
// rehearsal needs to run against it.
//
// A nil target with a nil error means there was nothing to rehearse against,
// and the returned reason says which of the several reasons it was. Run puts
// that in the report rather than passing over it, because a report with no
// rehearsal section reads exactly like a rehearsal that found nothing.
func (o *Orchestrator) rehearsalBranch(
	ctx context.Context, s *session,
) (*insights.Target, func(), string, error) {
	set := insights.Locate(os.DirFS(o.opts.Root), o.opts.Manifest)

	golden, why, err := o.verifiedGolden(ctx, s)
	version := golden.ID
	if err != nil {
		return nil, nil, "", err
	}
	if version == "" {
		// The reason arrives neutral, because two callers want it: the
		// rehearsal, which has to explain what it did not do, and the fidelity
		// inventory, which has to explain what it could not measure. It read
		// "the migrations were not rehearsed" for both until the inventory
		// printed that under a database heading and said nothing about the
		// database.
		return nil, nil, "the migrations were not rehearsed: " + why +
			", and rehearsing against a different golden would compare two databases " +
			"that were never the same", nil
	}

	o.progress("branching " + version + " to test the migrations against")
	rehearsalEnv := o.envID + "-rehearsal"
	branch, err := o.scratchBranch(ctx, s, version, rehearsalEnv, nil)
	if err != nil {
		return nil, nil, "", err
	}
	destroy := func() {
		// Removed whether or not the rehearsal passed, for the same reason a
		// verification branch is: a copy of the data that outlives the check
		// is a copy of the data nobody is watching.
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		o.dropAndSay(c, s, branch)
	}

	// The rehearsal runs the migrations against this branch, so its mail
	// provider comes off first. A refusal removes the branch, as the rehearsal
	// does for every other failure.
	if merr := o.clearMailOnBranch(ctx, s, branch); merr != nil {
		destroy()
		return nil, nil, "", merr
	}
	// The migrations run the change's own code on this branch.
	if _, serr := o.emptySessions(ctx, s, branch, nil); serr != nil {
		destroy()
		return nil, nil, "", serr
	}

	url, err := s.dbProv.ConnString(ctx, branch, provider.ConnDirect)
	if err != nil {
		destroy()
		return nil, nil, "", err
	}
	o.opts.Redactor.Register(url.Reveal())

	applier, why, err := o.applierFor(ctx, s, set, branch)
	if err != nil {
		destroy()
		return nil, nil, "", err
	}
	if applier == nil {
		destroy()
		return nil, nil, why, nil
	}

	conn, err := connectCopy(ctx, url.Reveal(), "the database copy used to test migrations")
	if err != nil {
		destroy()
		return nil, nil, "", err
	}
	// A second connection, because the lock sampler has to ask what is locked
	// while a statement is still running, and the session running it cannot
	// answer until it finishes.
	watch, err := connectCopy(ctx, url.Reveal(), "the database copy used to test migrations")
	if err != nil {
		_ = conn.Close(context.WithoutCancel(ctx))
		destroy()
		return nil, nil, "", err
	}

	release := func() {
		_ = watch.Close(context.WithoutCancel(ctx))
		_ = conn.Close(context.WithoutCancel(ctx))
		destroy()
	}
	prov, provErr := o.provenanceOf()
	recorded, _ := s.recorded(ctx, golden)
	return &insights.Target{
		Limits:     recorded.Limits,
		FullSource: provErr == nil && prov.fullSource(golden),
		Conn:       conn, Watch: watch, URL: url, Set: set, Applier: applier,
		Base: o.baseMigrations(ctx, set), Files: os.DirFS(o.opts.Root),
	}, release, "", nil
}

// baseMigrations is what the base branch has in the migration directory.
//
// A setting that could not be read counts as a production database, because then
// nothing is left out.
func (o *Orchestrator) baseMigrations(ctx context.Context, set insights.MigrationSet) *insights.Base {
	return o.migrationsAt(ctx, set, o.previousRef(insights.DefaultRollingAgainst))
}

// migrationsAt is the same for any commit.
func (o *Orchestrator) migrationsAt(ctx context.Context, set insights.MigrationSet, ref string) *insights.Base {
	if !set.SQLAvailable() {
		return nil
	}
	source, err := o.sourceURL(ctx)
	production := err != nil || !source.IsZero()
	unreadable := func(why string) *insights.Base {
		return &insights.Base{Production: production, Unreadable: o.opts.Redactor.String(why)}
	}
	if ref == "" {
		return unreadable("no commit is shared with a base branch here. In GitHub Actions, " +
			"set fetch-depth: 0 on actions/checkout")
	}
	listed, err := o.git("ls-tree", "-r", "-z", "--name-only", ref, "--", "./"+set.Dir)
	if err != nil {
		return unreadable(err.Error())
	}
	base := &insights.Base{SQL: map[string]string{}, Production: production}
	for _, name := range strings.Split(listed, "\x00") {
		if !strings.HasSuffix(name, ".sql") {
			continue
		}
		body, err := o.git("show", ref+":./"+name)
		if err != nil {
			return unreadable(err.Error())
		}
		base.SQL[name] = body
	}
	return base
}

// applierFor decides how the pending migrations get applied.
//
// A project whose migrations are SQL files has them replayed from here, one
// statement at a time, which is the only way to time each one exactly. A
// project whose migrations are Ruby, Python or JavaScript has to be applied by
// its own tool inside its own image, because only that tool knows what they
// become and the answer depends on the gems and packages in the image rather
// than on whatever is installed on this machine. Running the tool on the
// workstation would rehearse something the deploy does not do, which is worse
// than not rehearsing, because it produces a result somebody would believe.
func (o *Orchestrator) applierFor(
	ctx context.Context, s *session, set insights.MigrationSet, branch provider.Branch,
) (insights.Applier, string, error) {
	if set.SQLAvailable() {
		return &insights.SQLApplier{Progress: o.progress}, "", nil
	}
	if (set.Tool == insights.ToolSQLDir || set.Tool == insights.ToolDrizzle) && set.Reason != "" {
		// A declared directory that is empty or absent, or a Drizzle journal
		// that does not fit its files. Nothing to replay, and the reason names
		// what to fix.
		return nil, "the migrations were not rehearsed: " + set.Reason, nil
	}

	svc, ok := migratingService(o.opts.Manifest)
	if !ok && set.Tool == insights.ToolNone {
		// Without a base nobody can list the change. noteMissed says that.
		if files, _ := o.changedFiles(ctx); !insights.TouchesMigrationCode(files) {
			return nil, insights.NoMigrations, nil
		}
		return nil, "The migration checks did not run because this change touches migration code and no service declares a migrate command.", nil
	}
	if !ok {
		return nil, "the migrations were not rehearsed: " + string(set.Tool) + " migrations have " +
			"to be run by their own tool inside the service's image, and no service in the " +
			"manifest declares a migrate command", nil
	}

	ig, err := readIgnore(o.opts.Root)
	if err != nil {
		return nil, "", err
	}
	// The environment is already up, so this is a cache lookup rather than a
	// build: the image reference is derived from the build context's digest,
	// so the same tree produces the same tag.
	//
	// Built with no platform environment, on purpose. This image exists to run
	// the migrate command, and a browser bundle inside it is never served, so
	// there is nothing in it for a branch's public address to be right about.
	// For a service whose build reads none of those variables this is the very
	// image af up made. For one that does it is one image shared by every
	// rehearsal, where passing the rehearsal branch's values would compile the
	// whole application again for a branch that lives a few minutes. What the
	// migration tool is GIVEN when it runs is another matter and is the
	// branch's own, below.
	image, _, err := o.buildOne(ctx, s, svc, ig, nil)
	if err != nil {
		return nil, "", err
	}

	// The service's own tool runs the migrations, so it needs what the service
	// is given. serviceEnv alone holds only the manifest's literals, which left
	// every secret the service declared as an empty string: a Rails app with no
	// SECRET_KEY_BASE refuses to boot, so the rehearsal failed on configuration
	// before it reached a single migration. Resolved per service, so a value
	// scoped to another service is not handed to this one.
	resolved, err := o.resolveSecrets(ctx)
	if err != nil {
		return nil, "", err
	}
	platform, err := platformEnvFor(ctx, s.dbProv, branch)
	if err != nil {
		return nil, "", err
	}
	env := serviceEnv(svc)
	resolveInto(svc.Name, env, resolved)
	// The migration tool boots the application, and an application that boots
	// with production's keys can write to production while it migrates a
	// rehearsal branch. The same override af up applies, for the same branch.
	env = applyPlatformEnv(env, platform)
	if platform != nil {
		for _, value := range platform.Vars {
			o.opts.Redactor.Register(value.Reveal())
		}
	}

	applier := &insights.ContainerApplier{
		Image:    image,
		Command:  svc.Migrate,
		URLVar:   databaseURLVar(o.opts.Manifest),
		Env:      env,
		EnvID:    o.envID,
		Owner:    o.Owner(),
		Progress: o.progress,
		Share:    o.shareLog,
	}
	applier.Alone = o.alone(s, applier.Owner)
	// A provider whose branches are local containers has to put this one on a
	// network with the migration, because its connection string points at the
	// host's loopback and that is the container itself from inside.
	if attachable, isLocal := s.dbProv.(insights.Attachable); isLocal {
		applier.Database = attachable
		applier.DatabaseRef = branch.ProviderRef
	}
	return applier, "", nil
}

// alone reports whether no other run can use what belongs to this owner and environment:
// the owner is one folder, and this session holds its lock. In CI the owner is the
// repository. The previous release is in a temporary folder that has no lock of its own.
func (o *Orchestrator) alone(s *session, owner *dockerutil.Owner) bool {
	return owner.Folder != nil && ciRepository(o.getenv) == "" && s.lock != nil &&
		s.lock.Path() == filepath.Join(o.opts.Root, StateDir, o.envID+".lock")
}

// migratingService is the service whose migrate command builds the schema.
//
// The first one, because a manifest with two migrating services is a project
// with two databases and this rehearsal is about one branch. Reporting which
// was chosen matters more than choosing cleverly, and the applier's name and
// image are both in the report.
func migratingService(m *schema.Manifest) (schema.Service, bool) {
	if m == nil {
		return schema.Service{}, false
	}
	for _, svc := range m.Services {
		if strings.TrimSpace(svc.Migrate) != "" {
			return svc, true
		}
	}
	return schema.Service{}, false
}

// databaseURLVar is the variable the application reads its connection string
// from, which the manifest names because not every framework reads
// DATABASE_URL.
func databaseURLVar(m *schema.Manifest) string {
	if m.Database != nil && m.Database.URLEnv != "" {
		return m.Database.URLEnv
	}
	return ""
}

// environmentGolden is the golden version the environment's own database came
// from, which is the only one worth rehearsing against.
//
// The newest verified golden is NOT an acceptable substitute, and reaching for
// it was a real bug here rather than a hypothetical one: the rehearsal branched
// from a golden the environment had never seen and the first migration failed
// with `relation "orders" does not exist`. A failure is the lucky version of
// that. The unlucky version is a golden that has the tables and different rows,
// where every statement applies, every plan is captured, and the whole plan
// diff is a comparison between two databases that were never the same. The
// entire point of comparing plans on a branch is that the data on both sides is
// identical.
//
// A provider that does not record where a branch came from gets a reason rather
// than a guess. The reason is a fact about the branch and carries no mention of
// what the caller wanted it for, because two callers want it for different
// things and one of them is not a rehearsal.
func (o *Orchestrator) environmentGolden(
	ctx context.Context, s *session,
) (version, why string, err error) {
	g, why, err := o.verifiedGolden(ctx, s)
	return g.ID, why, err
}

// A verified seed can be branched too. Only matching provenance identifies a
// copy of the entire source, including on a runner without the source login.
func (p provenance) fullSource(g provider.GoldenVersion) bool {
	return g.Verified && p.Source != "" && p.Seed == "" && p.Subset == "" && g.Provenance == p.digest()
}

func (o *Orchestrator) verifiedGolden(ctx context.Context, s *session) (provider.GoldenVersion, string, error) {
	version, why, err := o.branchGolden(ctx, s)
	if err != nil || version == "" {
		return provider.GoldenVersion{}, why, err
	}

	goldens, err := s.dbProv.ListGoldens(ctx)
	if err != nil {
		return provider.GoldenVersion{}, "", err
	}
	for _, g := range goldens {
		if g.ID == version && g.Verified {
			return g, "", nil
		}
	}
	return provider.GoldenVersion{}, "the golden this environment came from, " + version +
		", is no longer present or no longer verified", nil
}

// branchGolden is the golden the branch was made from, as the provider records
// it, with no judgement about whether that golden is still good.
//
// Split out because the fidelity inventory has to tell "the provider cannot
// say" apart from "it says, and that golden is no longer verified", and the
// answer above folds the two into one reason. For the rehearsal they are the
// same outcome; for a report on whether the data can be shown to have been
// masked they are not, and reporting an unverified golden as an unknown would
// hide the one case somebody has to act on.
func (o *Orchestrator) branchGolden(
	ctx context.Context, s *session,
) (version, why string, err error) {
	inventory, err := s.dbProv.Inventory(ctx)
	if err != nil {
		return "", "", err
	}
	found := false
	for _, r := range inventory {
		if r.EnvID != o.envID {
			continue
		}
		if v := r.Labels["golden"]; v != "" {
			return v, "", nil
		}
		found = true
	}
	if !found {
		return "", "no app copy of this branch has a database here", nil
	}
	return "", "this provider does not record which golden the environment's database " +
		"came from", nil
}
