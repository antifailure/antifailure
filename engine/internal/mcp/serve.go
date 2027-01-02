package mcp

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/model"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/review"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/state"
)

// Config is what the command hands the server.
type Config struct {
	// SignedInControlPlane loads the current login only after the fork gate.
	SignedInControlPlane func() (string, string)
	// WorkDir is where to look for the manifest.
	WorkDir string
	// In and Out are the protocol streams.
	//
	// Out carries protocol frames and nothing else. Nothing in this package
	// writes anything else to it, and the command that fills this in must not
	// pass the same stream as Log.
	In  io.Reader
	Out io.Writer
	// Log is where every diagnostic goes, which in practice is standard
	// error.
	Log     io.Writer
	Clock   clock.Clock
	Getenv  func(string) string
	Version string
	// Diagnose runs the machine checks behind check_prerequisites, and
	// RunnerReady inspects the browser agent runner behind the same tool.
	//
	// They are function values filled in by the command rather than calls
	// this package makes, and that is not a style choice. Both checks live in
	// the package that builds the command, and that package imports this one,
	// so this one can never import it back. Reimplementing either here would
	// give two instruments that can disagree about the same machine, which is
	// the exact defect this repository keeps finding in its own gates.
	//
	// A nil value is reported by the tool as NOT CHECKED. It is never
	// reported as a pass, because a check that did not run is not a check
	// that succeeded.
	Diagnose    func(context.Context) (Diagnosis, error)
	RunnerReady func(context.Context) (RunnerReadiness, error)
	// Upgrade installs the latest verified release in place, or with check
	// true reports the latest without changing a file. It is handed in for the
	// same reason as the two above: the download, checksum verification and
	// atomic swap live in the package that builds the command, this package
	// cannot import that one back, and one instrument for applying an upgrade
	// is better than two that can disagree.
	//
	// A nil value is reported by the tool as a refusal that changed nothing,
	// never as "already up to date". A build with no upgrade path did not find
	// the installation current; it could not look.
	Upgrade func(ctx context.Context, check bool) (UpgradeOutcome, error)
	// CheckChange runs everything af test runs and returns its report. It is
	// handed in for the same reason. It must write nothing to standard output,
	// and it must stop when the context is cancelled.
	//
	// A nil value is reported as NOT AVAILABLE, and never as a pass.
	CheckChange func(ctx context.Context, opts CheckOptions) (report.Run, error)
	// JudgeLoad is what run_load_test's compare profile uses. Without it that
	// profile refuses, and never passes.
	JudgeLoad JudgeLoad
	// SetUp writes the first antifailure.yaml. Nil is reported as NOT AVAILABLE.
	SetUp func(ctx context.Context, answers map[string]string) (SetUpOutcome, error)
	// RefuseFork is the gate of github.fork_policy. It returns why nothing may run
	// for the pull request that this checkout is of, or nil. It is asked each time an
	// orchestrator is built and each time a model key is looked up, before either.
	// Without it every tool that needs one of them refuses, because nobody asked whose
	// code this is.
	RefuseFork func() error
	// AllTools puts every tool in the first tools/list, for a client that does
	// not read the list again.
	AllTools bool
}

// binder finds the project and opens its run store. It is used at startup, and
// again on each call that needs a project until there is one.
type binder struct {
	cfg     Config
	project *Project
	store   *Store
	db      *state.DB
}

// bind fills in the project and the store that the tools already hold.
//
// Nothing else reads either of them before bind succeeds: every tool that uses
// one is refused until then, and no experiment can have started.
func (b *binder) bind(ctx context.Context) (string, error) {
	found, err := BindProject(b.cfg.WorkDir)
	if err != nil {
		return "", err
	}
	stateDir := filepath.Join(found.Root, state.DirName)
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return "", fmt.Errorf("creating %s: %w", stateDir, err)
	}
	db, err := state.Open(ctx, stateDir)
	if err != nil {
		return "", err
	}
	b.db = db
	*b.store = *NewStore(db, b.cfg.Clock)
	found.Getenv = b.cfg.Getenv
	*b.project = *found

	settled, running, err := b.store.RecoverInterruptedReporting(ctx)
	if err != nil {
		// Not fatal. A store that could not be tidied still answers every
		// question correctly except the status of runs a dead process left,
		// and refusing to start would be a worse answer than that.
		_, _ = fmt.Fprintf(b.cfg.Log, "af mcp: settling interrupted runs: %v\n", err)
	}
	if settled > 0 {
		_, _ = fmt.Fprintf(b.cfg.Log,
			"af mcp: settled %d run(s) left in flight by a process that has exited, "+
				"each reported INCONCLUSIVE\n", settled)
	}
	if running > 0 {
		// Left alone, and said so. Another af mcp process on this checkout is
		// running them; this one answers get_rehearsal_run for them from the
		// shared store and cancel_rehearsal_run reaches them the same way.
		_, _ = fmt.Fprintf(b.cfg.Log,
			"af mcp: %d run(s) are in flight in another af mcp process on this "+
				"checkout and were left to it\n", running)
	}
	return b.project.ID, nil
}

func (b *binder) close() {
	if b.db != nil {
		_ = b.db.Close()
	}
}

// manifestProblem reports an error that is about antifailure.yaml: there is
// none, or it cannot be used. Anything else stops the server at startup.
func manifestProblem(err error) bool {
	var coded *aferrors.Error
	return aferrors.As(err, &coded) && strings.HasPrefix(string(coded.Code()), "AF-MAN-")
}

// Serve finds the project, restores its runs and serves until the input ends.
//
// A checkout with no usable antifailure.yaml is served too. An agent can set it
// up, search the documentation and explain an error, and every other tool says
// what is missing.
//
// Interrupted runs are settled before a call can read one, so that a caller
// polling a run from a previous process is told the truth on its first request
// and does not wait for a timeout.
func Serve(ctx context.Context, cfg Config) error {
	if cfg.Clock == nil {
		cfg.Clock = clock.New()
	}
	if cfg.Getenv == nil {
		cfg.Getenv = os.Getenv
	}
	if cfg.Log == nil {
		cfg.Log = io.Discard
	}
	SetBuildVersion(cfg.Version)

	root, err := filepath.Abs(cfg.WorkDir)
	if err != nil {
		return err
	}
	project, store := &Project{Root: root}, &Store{}
	bound := &binder{cfg: cfg, project: project, store: store}
	defer bound.close()
	_, missing := bound.bind(ctx)
	if missing != nil && !manifestProblem(missing) {
		return missing
	}

	// The experiments run under a context that outlives any one call, so a
	// submitted rehearsal is not cancelled by the tool call returning.
	runCtx, stopRuns := context.WithCancel(context.WithoutCancel(ctx))
	defer stopRuns()

	engine := NewEngine(runCtx, project, store, cfg.Log)
	orch := &orchestratorFactory{project: project, cfg: cfg}

	server := NewServer(project.ID, store, cfg.Log)
	server.Register(newGetRunTool(project, store, orch.lastCheck))
	server.Register(newCancelRunTool(project, store))
	server.Register(newReadSecurityFindingsTool(project, store))
	server.Register(newInspectEgressTool(project, orch.observe))
	server.Register(newRehearseMigrationTool(project, engine, orch.rehearse))
	server.Register(newRunLoadTestTool(project, engine, orch.sendLoad))
	server.Register(newRunSQLWorkloadTool(project, engine, orch.sendSQLWorkload))
	server.Register(newInjectFaultsTool(project, engine, orch.runChaos))
	server.Register(newRunWorkflowsTool(project, engine, orch.driveWorkflows))
	server.Register(newExploreTool(project, engine, orch.driveExploration))
	server.Register(newStartEnvironmentTool(project, engine, orch.bringUp))
	server.Register(newTeardownTool(project, engine, orch.tearDown))
	server.Register(newDescribeEnvironmentTool(project, orch.readStatus))
	server.Register(newReadLogsTool(project, orch.readLogs))
	server.Register(newFidelityTool(project, orch.fidelity))
	server.Register(newExplainErrorTool(project))
	server.Register(newSearchDocsTool(project))
	server.Register(newListDocsTool(project))
	server.Register(newReadDocsPageTool(project))
	server.Register(newExplainConfigTool(project))
	server.Register(newPlanChecksTool(project, orch.analyseChange))
	server.Register(newInvariantsTool(project, orch.invariants))
	server.Register(newCompareReleasesTool(project, engine, orch.compareReleases))
	server.Register(newInspectMaskingTool(project, orch.maskingReaders()))
	server.Register(newApplyMaskingTool(project, engine, orch.maskApply))
	server.Register(newCheckPrerequisitesTool(project, cfg.Diagnose, cfg.RunnerReady))
	server.Register(newDescribeAccountTool(project, orch.account))
	server.Register(newInspectEnvironmentsTool(
		project, orch.status, orch.inventory, orch.pullEnvironment))
	server.Register(newRemoveExpiredEnvironmentsTool(project, orch.sweep))
	server.Register(newExtendEnvironmentTool(project, orch.extend))
	server.Register(newReadMessagesTool(project, orch.messages, orch.waitForMessage))
	server.Register(newListWebhookEventsTool(project))
	server.Register(newSendWebhookEventTool(project, orch.deliver))
	server.Register(newListScheduledRoutesTool(project, orch.crons))
	server.Register(newFireScheduledRouteTool(project, orch.fireCron))
	server.Register(newInspectGoldensTool(
		project, orch.goldens, orch.publishedGoldens, orch.goldenPolicy))
	server.Register(newPrepareGoldenTool(project, engine, orch.prepare))
	server.Register(newRemoveOldGoldensTool(
		project, orch.goldensToSweep, orch.goldenPolicy, orch.destroyGolden))
	server.Register(newDescribeModelKeyTool(project, orch.modelKey))
	server.Register(newVerifyModelKeyTool(project, orch.probeModel))
	server.Register(newReviewChangeTool(project, orch.reviewChange))
	server.Register(newUpgradeTool(project, cfg.Upgrade))
	server.Register(newInspectAgentIncidentTool(project, orch.incident))
	server.Register(newReplayAgentIncidentTool(project, engine, orch.replayAgent))
	server.Register(newRecoverAgentReplayTool(project, orch.recoverReplay))
	server.Register(newCheckChangeTool(project, engine, cfg.CheckChange))
	server.Register(newSetUpTool(project, cfg.SetUp))
	server.Register(newFindToolsTool(project, server))

	server.bind, server.missing = bound.bind, missing
	if !cfg.AllTools {
		server.ShowOnly(defaultTools)
	}

	if missing != nil {
		_, _ = fmt.Fprintf(cfg.Log, "af mcp: no project in %s: %v\n", project.Root, missing)
	} else {
		_, _ = fmt.Fprintf(cfg.Log, "af mcp: serving project %q from %s\n", project.ID, project.Root)
	}

	serveErr := server.Serve(ctx, cfg.In, cfg.Out)

	// The client has gone. Experiments already started are given the chance to
	// finish and tear their environments down, because an environment
	// abandoned mid run is the leak this product exists to prevent, and a
	// process that exits out from under its own work is how one is abandoned.
	_, _ = fmt.Fprintln(cfg.Log, "af mcp: the client disconnected, waiting for running experiments")
	engine.Wait()
	return serveErr
}

// mcpLockWait is how long a tool waits for another process to release the
// branch before refusing with BRANCH_LOCKED.
//
// Long enough to sit out af down or a masking apply on a small database,
// which is the case worth queueing for, and short enough that a caller
// polling a run behind a ten minute exploration in another window is told
// who holds the branch instead of being kept waiting for it.
const mcpLockWait = 15 * time.Second

// orchestratorFactory builds an orchestrator per call.
//
// Per call rather than once, because an orchestrator holds no connections
// until something asks it to and because the branch can change under a long
// lived server when somebody checks out something else.
type orchestratorFactory struct {
	project *Project
	cfg     Config
}

// open is the only place in this package that makes an orchestrator, so no tool can
// go around the fork gate. The gate comes first, because making one already reaches
// for providers and for Docker.
func (f *orchestratorFactory) open(opts env.Options) (*env.Orchestrator, error) {
	if err := f.refused(); err != nil {
		return nil, err
	}
	if f.cfg.SignedInControlPlane != nil {
		opts.ControlPlaneURL, opts.ControlPlaneToken = f.cfg.SignedInControlPlane()
	}
	return env.New(opts)
}

// refused asks the fork gate. A server without one refuses.
func (f *orchestratorFactory) refused() error {
	if f.cfg.RefuseFork == nil {
		return errNoForkGate
	}
	return f.cfg.RefuseFork()
}

// build constructs the orchestrator for the bound project.
//
// Every field here is decided by this server, not by a caller. There is no
// argument in any tool schema that reaches this function, which is what makes
// it impossible for a call to point an experiment at a different repository,
// a different database or a weaker policy.
func (f *orchestratorFactory) build() (*env.Orchestrator, error) {
	branch, err := f.project.Branch()
	if err != nil {
		return nil, err
	}
	r := redact.New()
	return f.open(env.Options{
		Root:       f.project.Root,
		Manifest:   f.project.Manifest,
		Branch:     branch,
		Repository: strings.TrimSpace(f.cfg.Getenv("GITHUB_REPOSITORY")),
		Clock:      f.cfg.Clock,
		Getenv:     f.cfg.Getenv,
		Redactor:   r,
		Version:    f.cfg.Version,
		// A second server on this checkout queues behind a short operation
		// the first is in the middle of, and is refused, naming the holder,
		// when it is a long one. A command line caller gets no wait, because
		// a person at a terminal is told at once and decides for themselves.
		LockWait: mcpLockWait,
		Progress: func(line string) {
			// To the log, never to the protocol stream. This is the single
			// most dangerous line in the package: the engine emits progress
			// prose freely, and one line of it on standard output would
			// corrupt the session in a way that surfaces as an unrelated
			// parse error in the client.
			_, _ = fmt.Fprintf(f.cfg.Log, "af mcp: %s\n", r.String(line))
		},
	})
}

// observe reads the decision log, saying whether it could be read at all.
func (f *orchestratorFactory) observe(
	ctx context.Context, limit int,
) ([]local.Decision, bool, error) {
	get, use := f.current, copyUseOf(ctx)
	if use.asIs {
		get = func(context.Context, ...refusal) (*env.Orchestrator, error) { return f.build() }
	}
	o, err := get(ctx)
	if err != nil {
		return nil, false, err
	}
	decisions, err := o.Decisions(ctx, limit)
	if err != nil {
		// Unavailable, not empty. The difference is the whole point: an empty
		// log means nothing was reached, and an unreadable one means nobody
		// knows, and reporting the second as the first would be a monitoring
		// failure presented as a clean bill of health.
		return nil, false, err
	}
	if decisions == nil {
		// The runtime returns nil with no error when no environment is
		// running, which is a real state and not a failure. It is still not
		// an observation, so it is reported as unavailable with no error.
		return nil, false, nil
	}
	if use.asIs {
		f.compare(ctx, o)
	}
	return use.driven(decisions), true, nil
}

// rehearse runs the migration rehearsal through the orchestrator.
//
// SkipRehearsal is deliberately not set and there is no argument that could
// set it. Its own comment in engine/internal/env says it exists for the case
// where a second branch cannot be made and is not a way to disable the check,
// so exposing it here would be exactly the safety control a model must not be
// able to reach.
func (f *orchestratorFactory) rehearse(ctx context.Context, _ string) (insights.Full, error) {
	o, err := f.build()
	if err != nil {
		return insights.Full{}, err
	}
	return o.RunInsights(ctx, env.InsightsOptions{Limit: 20})
}

// reviewChange runs the static, model-backed code reviewer against the change
// and returns its findings beside the meta the projection needs.
//
// It replicates internal/cli's reviewFindings orchestration rather than calling
// it, because that lives in the cli package and this package must never import
// cli: cli imports this one, and importing back would be a cycle. So the small
// orchestration is copied and the safety it depends on is the same. Every input
// is decided by this server: the orchestrator is built from the server's own
// root, manifest and branch and no argument reaches build(), the model key
// resolves through the one chain the whole product uses, and the review level
// is the project's own resolved policy, not a value a call could carry. The
// only caller-supplied input is the head branch, which reaches ChangeOptions.Head
// and nothing else, exactly as plan_checks_for_change already allows.
//
// It reads the diff, not the twin, so it opens no session and touches no
// database. A gap in the reviewer itself, a missing key or a model that would
// not answer, is folded into the result's notes and produces no finding, the
// same way the cli collector treats it, because a gap in our tooling is a fact
// about us and must never read as a defect in the change. Only a diff that could
// not be read at all comes back as an error, which the tool reports as a refusal.
func (f *orchestratorFactory) reviewChange(
	ctx context.Context, branch string,
) (review.Result, reviewMeta, error) {
	o, err := f.build()
	if err != nil {
		return review.Result{}, reviewMeta{}, err
	}
	// One commit for every reading below.
	head := o.CommitOf(ctx, branch)
	opts := env.ChangeOptions{Head: head, Getenv: f.cfg.Getenv}

	profile, err := o.Change(ctx, opts)
	if err != nil {
		return review.Result{}, reviewMeta{}, err
	}
	// What the report of af ci says was not read is said here too, whatever comes
	// of the review.
	meta := reviewMeta{TouchedCode: profileTouchesCode(profile)}
	if meta.Unread, err = o.NotReadNotes(ctx, head); err != nil {
		return review.Result{}, reviewMeta{}, err
	}
	meta.Held = slices.ContainsFunc(meta.Unread, report.HoldsBack)
	if !meta.TouchedCode {
		// A docs-only or configuration-only change routes no reviewer and pays
		// nothing: no code files read, no model call. Reported as touched-no-code,
		// not as a clean review.
		return review.Result{}, meta, nil
	}

	// The model client, resolved through the one chain the CLI and af up use. A
	// resolution error is treated as no key, since the outcome for the reviewer
	// is the same: it cannot call a model, and it says so rather than pretending
	// it ran.
	var client review.Client
	known := redact.New()
	chain, err := f.modelChain()
	if err != nil {
		return review.Result{}, reviewMeta{}, err
	}
	if cfg, rerr := model.Resolve(ctx, chain); rerr == nil && cfg != nil {
		client = review.NewProviderClient(*cfg)
		known.Register(cfg.Key.Reveal())
		meta.HadKey = true
	}
	if !meta.HadKey {
		return review.Result{}, meta, nil
	}

	files, err := o.CodeFiles(ctx, opts)
	if err != nil {
		return review.Result{}, reviewMeta{}, err
	}

	changed, err := o.ChangedFiles(ctx, opts)
	if err != nil {
		return review.Result{}, reviewMeta{}, err
	}

	unknown := o.RegisterSecrets(ctx, known)
	res, err := review.Review(ctx, client, newMCPReviewReader(ctx, o, opts), known,
		files, changed, f.project.Gate.Review, review.DefaultCaps)
	res.Notes = append(res.Notes, unknown...)
	meta.FilesReviewed = len(files)
	meta.Held = meta.Held || slices.ContainsFunc(res.Notes, report.HoldsBack)
	for _, failed := range res.Failed {
		logReviewFailure(f.cfg.Log, failed)
	}
	if err != nil {
		return foldReviewFailure(res, err, f.cfg.Log), meta, nil
	}
	return res, meta, nil
}

// foldReviewFailure turns a failed model call into a no-verdict result.
//
// The call failing is a fact about the call, not a verdict about the change, so
// it is a note and no finding, the same as the cli collector. The error's own
// text is built from the transport's and the provider's words, which are not
// ours to render into a result, so it goes, redacted, to the log on standard
// error and the note carries a fixed sentence instead.
func foldReviewFailure(res review.Result, err error, log io.Writer) review.Result {
	logReviewFailure(log, err)
	res.Incomplete = true
	res.Answered = false
	res.Notes = append(res.Notes, reviewFailureNote(err))
	return res
}

func logReviewFailure(log io.Writer, err error) {
	if log != nil {
		_, _ = fmt.Fprintf(log, "af mcp: review_change: %s\n", redact.New().String(err.Error()))
	}
}

// reviewFailureNote is the note a failed model call leaves on the result. It is
// a fixed sentence plus, when the provider answered at all, the HTTP status,
// which is the one part of the failure a caller can act on without the
// provider's own text: a 401 is the key, a 429 or 529 is load.
func reviewFailureNote(err error) string { return review.FailureNote(err) }

// profileTouchesCode reports whether the classified change touched a code,
// authorization-code or schema surface, so the reviewer runs only when there is
// code to read. It mirrors internal/cli's function of the same name and the
// surfaces CodeFiles selects, so the routing decision and the file selection
// cannot disagree. It is copied rather than imported because the cli package
// cannot be imported from here.
func profileTouchesCode(profile *change.Profile) bool {
	if profile == nil {
		return false
	}
	if profile.Reads(change.CodeReview) {
		return true
	}
	for _, fact := range profile.Facts {
		switch fact.Surface {
		case change.SurfaceCode, change.SurfaceAuth, change.SurfaceSchema:
			return true
		}
	}
	return false
}

// mcpReviewReader adapts the orchestrator's FileContent, which needs the head
// ref, to the review package's FileReader, which asks by path alone. It carries
// the head the change is read at, so the file content the model sees is the same
// side of the comparison the added lines came from. It mirrors internal/cli's
// reviewContext, copied for the same no-import-cycle reason.
type mcpReviewReader struct {
	o    *env.Orchestrator
	opts env.ChangeOptions
	// old reads a file on both sides of the change.
	old func() (func(path string, base bool) (string, bool, error), error)
}

func newMCPReviewReader(ctx context.Context, o *env.Orchestrator, opts env.ChangeOptions) mcpReviewReader {
	return mcpReviewReader{o: o, opts: opts, old: sync.OnceValues(func() (func(string, bool) (string, bool, error), error) {
		return o.RepoReader(ctx, opts)
	})}
}

func (r mcpReviewReader) FullFile(ctx context.Context, path string) (string, bool, error) {
	return r.o.FileContent(ctx, r.opts.Head, path)
}

// OldFile reads a file at the commit that the change starts from.
func (r mcpReviewReader) OldFile(_ context.Context, path string) (string, bool, error) {
	read, err := r.old()
	if err != nil {
		return "", false, err
	}
	return read(path, true)
}

// currentBranch asks git what is checked out.
//
// A fixed executable and an argument array, never a shell. The only variable
// is the repository root, which this server was started against and which no
// tool argument can influence, so there is nothing here a caller can steer.
func currentBranch(root string) (string, error) {
	return projectgit.Branch(root)
}
