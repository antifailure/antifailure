package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/egress"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/lastrun"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runnerpath"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/samepage"
	"github.com/antifailure/antifailure/engine/internal/security/sideeffect"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// fakeCopy is a copy of an application that keeps no containers. It writes down
// what was asked of it, in order, and answers for one change.
type fakeCopy struct {
	extraServices []provider.RunningService
	m             *schema.Manifest
	files         []change.File
	// up is whether a copy is running, as Up and Down leave it.
	up    bool
	mu    sync.Mutex
	calls []string

	changeErr, statusErr, upErr, testErr, checksErr error
	// refused is an upErr from before anything was made.
	refused   bool
	oldRunner string
	noRunner  bool
	// during is called when the workflows run, for a test that interrupts them.
	during func()
	// stopping is called while the copy is removed.
	stopping func()
	// last is called in the last step that measures anything.
	last func()
	// starting is called while the copy is brought up to date.
	starting func()

	// records is whether the project counts records. lost is what starting the change
	// on the database of the version before it finds.
	records       bool
	counted       *insights.Records
	baseCounted   *insights.Records
	lost          env.StartRecords
	lostErr       error
	recordsAskFor []string
	// baseTried is a base twin that came with baseErr.
	baseTried        *env.BaselineTwin
	rehearsedRecords bool
	rehearsal        *insights.Full

	results   []env.WorkflowResult
	migration []report.Finding
	decisions []local.Decision
	// unchanged is the answer to Unchanged.
	unchanged bool
	messages  []local.Message
	copied    env.RunningCopy
	// copies, when set, are the answers to RunningCopy in turn.
	copies  []env.RunningCopy
	copyErr error
	// older and olderErr are the answer to OlderThanCode.
	older    []string
	olderErr error
	// seen is what each question was asked with.
	seenOnly                    []string
	seenGolden                  string
	seenChecks                  []string
	fresh, noCache, checksFresh bool
	// inUse is whether the run holds the copy for itself, and notNew is what the copy
	// says about a database that could not be replaced.
	inUse     bool
	notNew    string
	ephemeral time.Duration
	phases    []string
	// reads are the questions that change nothing, kept apart from calls because
	// they are asked more than once.
	reads []string
	// unread is what ReadChange could not read, and heads what every reader of the
	// change was handed.
	unread []env.UnreadFile
	heads  []string
	// leftOut are the lines on what no check read on purpose.
	leftOut []string
	// changeRead is how the change was read and how many steps came before.
	changeRead []string
	// containers names what each service runs as, before and after Up.
	before, after string
	// secret is in every error this copy can return, when it is set.
	secret string
	// checkSays, when set, is why every check fails.
	checkSays string
	// asked is what the rules of the data said, and chaos what the faults did.
	asked env.TestReport
	chaos *env.ChaosRun
	// before is what was handed out before the workflows, and seenTest what they
	// were started with.
	rowsBefore *env.InvariantsBefore
	seenTest   env.TestOptions
	// browserNotes and unwatched are what the test browser had to say.
	browserNotes, unwatched []string
	migrationBase           env.MigrationBase
	migrationSQL            insights.MigrationSet
	// maskedNote names the columns that were replaced only because no rule names them.
	maskedNote  string
	failedStart *env.Result
	// openDatabase is the warning about a database that others can open.
	openDatabase string
	// services and baseServices are what became of the services here and on the
	// base. looks are the parts they were looked at after, each with the last step
	// before it.
	services, baseServices servicehealth.Reading
	looks                  []string
	watching               bool
	// queries and baseQueries are what the two databases were asked, with why
	// nobody knows. baseErr is why there is no base, and baseResults the workflows
	// there when they went another way. countsLater is what readDatabase was told.
	queries, baseQueries       insights.Work
	queriesErr, baseQueriesErr error
	// idle is what this copy asks by itself, and waited that its records were waited for.
	idle        insights.Work
	idleErr     error
	waited      bool
	baseErr     error
	baseResults []env.WorkflowResult
	countsLater bool
	baseAsked   []string
	baseSchema  bool
	// baseDecisions is what the base tried to reach.
	baseDecisions []local.Decision
	// baseSettings is why the settings the base ran with were not its own.
	baseSettings string
	// pages is what the pages say here.
	pages *samepage.Side
	// basePages is what they say on the base, and pagesAfter the step before this copy
	// was read. inspected is what the inspection of the interface found.
	basePages *samepage.Side
	// pagesLater is what they say here when they are opened once more.
	pagesLater *samepage.Side
	// basePagesLater is the same for the base, and baseReads how often it was read.
	basePagesLater *samepage.Side
	baseReads      int
	baseRemoved    []string
	baseLeft       []env.Leftover
	reopened       []samepage.Visit
	pagesErr       error
	commit         string
	pagesAfter     string
	ui             *uiinspect.Report
	inspected      []report.Finding
	// others and baseOthers are what one user could open of another's.
	others, baseOthers *env.OthersReport
	// baseTried is what it had tried after the pass between users.
	baseOthersTried []local.Decision
	// basePublished ran one image on both sides, and baseSameCode is why all did.
	basePublished []string
	baseSameCode  string
	// sessions says what was emptied when the copy was made.
	sessions *env.SessionsReport
}

func (f *fakeCopy) OpenAsOthers(context.Context, string, []env.WorkflowResult, *env.OthersReport) *env.OthersReport {
	f.did("between users")
	return f.others
}

// fakeWatch is the services of a fakeCopy.
type fakeWatch struct{ f *fakeCopy }

func (f *fakeCopy) watchServices(context.Context) serviceWatch {
	f.watching = true
	f.looks = append(f.looks, "begin after "+f.lastStep())
	return fakeWatch{f}
}

func (w fakeWatch) Look(_ context.Context, part servicehealth.Part) {
	name := map[servicehealth.Part]string{
		servicehealth.Repeated: "as on the base", servicehealth.Loaded: "with load", servicehealth.Alone: "only here",
	}[part]
	w.f.looks = append(w.f.looks, name+" after "+w.f.lastStep())
}

func (w fakeWatch) Reading() servicehealth.Reading { return w.f.services }

func (w fakeWatch) Close() { w.f.watching = false }

// fails is an error that quotes a secret, or nil when the copy keeps none.
func (f *fakeCopy) fails(what string) error {
	if f.secret == "" {
		return nil
	}
	return errors.New(what + " " + f.secret)
}

func (f *fakeCopy) did(what string) {
	// Load runs beside the workflows.
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, what)
}

func (f *fakeCopy) lastStep() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

func (f *fakeCopy) EnvID() string                   { return "shop-1" }
func (f *fakeCopy) MarkEphemeral(ttl time.Duration) { f.ephemeral = ttl }
func (f *fakeCopy) MarkNoCache()                    { f.noCache = true }
func (f *fakeCopy) MarkFreshDatabase()              { f.fresh = true }

func (f *fakeCopy) RegisterSecrets(context.Context, *redact.Redactor) []string { return nil }

// CommitOf names the commit after the branch, so that a test can tell the two
// apart. commit is one that the project really has, for what asks git about it.
func (f *fakeCopy) CommitOf(_ context.Context, name string) string {
	return cmp.Or(f.commit, "the commit of "+name)
}

func (f *fakeCopy) took(head string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heads = append(f.heads, head)
}

func (f *fakeCopy) ReadChange(_ context.Context, head string, onDisk bool) []env.UnreadFile {
	f.took(head)
	what := "committed"
	if onDisk {
		what = "on disk"
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changeRead = append(f.changeRead, fmt.Sprintf("%s, after %d steps", what, len(f.calls)))
	return f.unread
}

func (f *fakeCopy) CheckPages(context.Context, env.PageCheck) (env.PageSample, error) {
	return env.PageSample{Skipped: "no safe read-only page was available"}, nil
}

func (f *fakeCopy) Using(string) func() {
	f.inUse = true
	return func() { f.inUse = false }
}
func (f *fakeCopy) NotNew() string { return f.notNew }

func (f *fakeCopy) LeftOutNotes() []string                     { return f.leftOut }
func (f *fakeCopy) Thresholds() (float64, float64)             { return 0, 0 }
func (f *fakeCopy) MaskedByDefaultNote(context.Context) string { return f.maskedNote }
func (f *fakeCopy) StartMigrationBase(_ context.Context, opts env.BaselineTwinOptions, failure env.MigrationExit) env.MigrationBase {
	f.did("migration-base")
	f.seenGolden = opts.Golden
	base := f.migrationBase
	base.CodeSource = f.migrationSQL.FailureCodeSource(failure.Where, nil)
	return base
}
func (f *fakeCopy) OldRunnerNote(override string) string {
	if override != "" {
		return ""
	}
	return f.oldRunner
}
func (f *fakeCopy) NoRunner(override string) bool  { return f.noRunner && override == "" }
func (f *fakeCopy) BrowserNotes() []string         { return f.browserNotes }
func (f *fakeCopy) BrowserUnwatched() []string     { return f.unwatched }
func (f *fakeCopy) Unchanged(context.Context) bool { return f.unchanged }

func (f *fakeCopy) result() *env.Result {
	if !f.up {
		return &env.Result{EnvID: "shop-1"}
	}
	return &env.Result{EnvID: "shop-1", URL: "http://127.0.0.1:1", Golden: "gv_newest", Sessions: f.sessions,
		Services: append([]provider.RunningService{{Name: "web", Ready: true, ContainerID: f.before}}, f.extraServices...)}
}

func (f *fakeCopy) Status(context.Context) (*env.Result, error) {
	f.did("status")
	return f.result(), f.statusErr
}

func (f *fakeCopy) Up(ctx context.Context) (*env.Result, error) {
	f.did("up")
	if f.upErr != nil {
		if f.failedStart != nil {
			return f.failedStart, f.upErr
		}
		return &env.Result{Made: !f.refused}, f.upErr
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	f.up = true
	if f.starting != nil {
		f.starting()
	}
	res := f.result()
	if !f.m.HasPostgres() {
		res.Golden = ""
	}
	res.Services[0].ContainerID = f.after
	if f.openDatabase != "" {
		res.OpenDatabases = []string{f.openDatabase}
		res.Degraded = []string{f.openDatabase, "the personas could not be created"}
	}
	return res, nil
}

func (f *fakeCopy) Down(ctx context.Context) (*env.Teardown, error) {
	f.did("down")
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	f.up = false
	if f.stopping != nil {
		f.stopping()
	}
	return &env.Teardown{Removed: 3}, nil
}

func (f *fakeCopy) RunningCopy(context.Context) (env.RunningCopy, error) {
	f.did("running copy")
	if f.copyErr != nil {
		return env.RunningCopy{}, f.copyErr
	}
	if len(f.copies) > 0 {
		c := f.copies[0]
		f.copies = f.copies[1:]
		return c, nil
	}
	return f.copied, f.fails("running copy")
}

func (f *fakeCopy) OlderThanCode(context.Context) ([]string, error) { return f.older, f.olderErr }

func (f *fakeCopy) AskBeforeWorkflows(context.Context) *env.InvariantsBefore {
	f.did("rows before")
	f.rowsBefore = &env.InvariantsBefore{}
	return f.rowsBefore
}

func (f *fakeCopy) Test(ctx context.Context, opts env.TestOptions) (*env.TestReport, error) {
	f.did("workflows")
	f.seenTest = opts
	f.seenOnly = opts.Only
	if f.during != nil {
		f.during()
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if f.testErr != nil {
		return nil, f.testErr
	}
	rep := &env.TestReport{Journeys: f.asked.Journeys, Results: f.results, Phases: []phasetime.Timing{{Phase: "status"}, {Phase: "agents"}},
		Notes:      slices.Concat(f.browserNotes, f.unwatched),
		Invariants: f.asked.Invariants, MustHappen: f.asked.MustHappen, InvariantFindings: f.asked.InvariantFindings}
	for _, r := range f.results {
		switch r.Outcome.Verdict {
		case report.VerdictPass:
			rep.Passed++
		case report.VerdictFail:
			rep.Failed++
		case report.VerdictBlocked:
			rep.Blocked++
		case report.VerdictUnverified:
			rep.Unverified++
		}
	}
	return rep, nil
}

func (f *fakeCopy) CountQueries(_ context.Context, drive func()) (insights.Work, error) {
	f.reads = append(f.reads, "query counts")
	drive()
	return f.queries, f.queriesErr
}

func (f *fakeCopy) IdleQueries(context.Context) (insights.Work, error) {
	f.reads = append(f.reads, "idle")
	return f.idle, f.idleErr
}

func (f *fakeCopy) CountsRecords() bool { return f.records }

func (f *fakeCopy) CountRecords(_ context.Context, schema bool) *insights.Records {
	last := f.lastStep()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads, f.waited = append(f.reads, "records after "+last), schema
	return f.counted
}

func (f *fakeCopy) CompareStartRecords(_ context.Context, rev, golden string, _ time.Duration) (env.StartRecords, error) {
	f.recordsAskFor = append(f.recordsAskFor, rev+" "+golden)
	return f.lost, f.lostErr
}

func (f *fakeCopy) RunPlannedChecks(_ context.Context, only []string, plan check.Plan) ([]check.Result, error) {
	f.seenChecks = only
	f.checksFresh = f.noCache
	if f.checksErr != nil {
		return nil, f.checksErr
	}
	if err := f.fails("checks"); err != nil {
		return nil, err
	}
	var specs []check.Spec
	for _, c := range f.m.Checks {
		specs = append(specs, check.FromSchema(c))
	}
	var out []check.Result
	for _, c := range plan.Order(specs) {
		if only == nil || slices.Contains(only, c.Name) {
			f.did("check " + c.Name)
			one := check.Result{Name: c.Name, Verdict: check.VerdictPass}
			if f.checkSays != "" {
				one.Verdict, one.Detail = check.VerdictFail, f.checkSays
			}
			out = append(out, one)
			if plan.Observe != nil && plan.Observe(one) {
				f.checksFresh = true
			}
		}
	}
	return out, nil
}

func (f *fakeCopy) RunChaos(context.Context, report.Policy) (*env.ChaosRun, error) {
	f.did("faults")
	return f.chaos, f.fails("faults")
}

func (f *fakeCopy) Decisions(context.Context, int) ([]local.Decision, error) {
	f.reads = append(f.reads, "network log")
	return append([]local.Decision{}, f.decisions...), f.fails("decisions")
}

func (f *fakeCopy) Messages(context.Context, int) ([]local.Message, error) { return f.messages, nil }

func (f *fakeCopy) ReportPhases(_ context.Context, _ string, ts []phasetime.Timing) {
	for _, t := range ts {
		f.phases = append(f.phases, t.Phase)
	}
}

func (f *fakeCopy) Change(_ context.Context, opts env.ChangeOptions) (*change.Profile, error) {
	f.took(opts.Head)
	if f.changeErr != nil {
		return nil, f.changeErr
	}
	return change.Analyze(change.Options{Manifest: f.m, Base: "main", Files: f.files}), nil
}

func (f *fakeCopy) CodeFiles(_ context.Context, opts env.ChangeOptions) ([]change.File, error) {
	f.took(opts.Head)
	return nil, nil
}

func (f *fakeCopy) ChangedFiles(_ context.Context, opts env.ChangeOptions) ([]change.File, error) {
	f.took(opts.Head)
	return nil, nil
}

func (f *fakeCopy) DependencyFiles(_ context.Context, opts env.ChangeOptions) ([]change.File, error) {
	f.took(opts.Head)
	return nil, nil
}

func (f *fakeCopy) FileContent(context.Context, string, string) (string, bool, error) {
	return "", false, nil
}

// baseReader is the base of a fakeCopy, as the engine drives it.
type baseReader struct{ f *fakeCopy }

func (b baseReader) ReadPages(context.Context, env.PageReading) (*samepage.Side, error) {
	if b.f.baseReads++; b.f.baseReads > 1 && b.f.basePagesLater != nil {
		return b.f.basePagesLater, nil
	}
	return b.f.basePages, nil
}

func (f *fakeCopy) BaselineTwin(ctx context.Context, opts env.BaselineTwinOptions) (*env.BaselineTwin, error) {
	f.mu.Lock()
	f.seenGolden = opts.Golden
	f.baseAsked, f.baseSchema = append(f.baseAsked, "after "+f.calls[len(f.calls)-1]), opts.Schema
	f.mu.Unlock()
	if f.baseErr != nil {
		return f.baseTried, f.baseErr
	}
	f.baseReads, f.baseRemoved = 0, nil
	if err := env.ReadPagesOfBase(ctx, baseReader{f}, ""); err != nil {
		return nil, err
	}
	held := env.HoldForPages(ctx, baseReader{f}, func() []env.Leftover {
		f.baseRemoved = append(f.baseRemoved, "after "+strconv.Itoa(f.baseReads)+" readings, before "+strconv.FormatBool(slices.Contains(f.calls, "interface")))
		return f.baseLeft
	})
	results := f.results
	if f.baseResults != nil {
		results = f.baseResults
	}
	return &env.BaselineTwin{TornDown: !held, HeldForPages: held, Workflows: results, Services: f.baseServices,
		Settings: f.baseSettings, Published: f.basePublished, SameCode: f.baseSameCode, Others: f.baseOthers, OthersDecisions: f.baseOthersTried, Queries: f.baseQueries, QueriesErr: f.baseQueriesErr,
		Rev: "base", Records: f.baseCounted, RecordSettings: cmp.Or(f.baseSettings, f.baseSameCode),
		Decisions: append([]local.Decision{}, f.baseDecisions...), Messages: []local.Message{}}, nil
}

func (f *fakeCopy) InterfaceTwin(context.Context, env.InterfaceTwinOptions) (*env.InterfaceTwin, error) {
	return nil, errors.New("one copy at a time")
}

func (f *fakeCopy) InspectInterface(context.Context, env.TestOptions) (*uiinspect.Report, []report.Finding, error) {
	f.did("interface")
	if f.last != nil {
		f.last()
	}
	return f.ui, f.inspected, nil
}

func (f *fakeCopy) Explore(context.Context, env.ExploreOptions) (*explore.Report, error) {
	return nil, f.fails("explore")
}

func (f *fakeCopy) AccessProbe(context.Context, env.AccessProbeOptions) (*explore.Report, error) {
	f.reads = append(f.reads, "access")
	return nil, f.fails("access")
}

func (f *fakeCopy) ReadPages(_ context.Context, opts env.PageReading) (*samepage.Side, error) {
	if len(opts.Visits) > 0 {
		f.reopened = opts.Visits
		if f.pagesLater != nil {
			return f.pagesLater, nil
		}
		return f.pages, nil
	}
	f.reads = append(f.reads, "pages")
	f.pagesAfter = f.lastStep()
	if f.pagesErr != nil {
		return nil, f.pagesErr
	}
	return f.pages, f.fails("pages")
}

func (f *fakeCopy) verifyMasking(context.Context, *Env, report.Policy, *report.Run) *report.Verification {
	f.did("masking")
	if err := f.fails("masking"); err != nil {
		return &report.Verification{Unavailable: err.Error()}
	}
	return &report.Verification{Clean: true}
}

func (f *fakeCopy) readQueries(_ context.Context, _ *report.Run) error {
	f.did("queries")
	return f.fails("queries")
}

func (f *fakeCopy) readDatabase(
	_ context.Context, _ *Env, _ report.Policy, _ insights.Config, run *report.Run, _, _ string, beside bool,
) []report.Finding {
	f.countsLater = beside
	f.did("migrations")
	if err := f.fails("migrations"); err != nil {
		run.Notes = append(run.Notes, "the database checks did not run: "+err.Error())
	}
	if f.rehearsal != nil {
		findings, m := migrationFindings(*f.rehearsal, report.Configure(f.m.Policy))
		run.Migration = m
		return findings
	}
	if f.rehearsedRecords {
		run.Migration = &report.Migration{RecordsCompared: true}
	}
	return f.migration
}

func (f *fakeCopy) runLoad(context.Context, float64, float64) loadOutcome {
	f.did("load")
	if err := f.fails("load"); err != nil {
		return loadOutcome{report: incompleteLoadReport(nil, nil, err), notes: []string{err.Error()}, warn: err.Error()}
	}
	return loadOutcome{report: &report.Load{Sent: 1}}
}

func (f *fakeCopy) didIt(what string) bool { return slices.Contains(f.calls, what) }

// count is how often something was asked.
func (f *fakeCopy) count(what string) int {
	n := 0
	for _, c := range f.calls {
		if c == what {
			n++
		}
	}
	return n
}

func newFakeCopy(paths ...string) *fakeCopy {
	m := &schema.Manifest{
		Services:   []schema.Service{{Name: "web", Kind: schema.ServiceWeb, Path: "app"}},
		Workflows:  []schema.Workflow{{Name: "sign-in"}, {Name: "pay"}},
		Invariants: []schema.Invariant{{Name: "paid"}},
		Database:   &schema.Database{MaskingRules: "masking.yaml"},
	}
	f := &fakeCopy{m: m, results: []env.WorkflowResult{passing("sign-in"), passing("pay")}}
	for _, p := range paths {
		f.files = append(f.files, change.File{Path: p, Status: change.StatusModified})
	}
	return f
}

func passing(name string) env.WorkflowResult {
	r := env.WorkflowResult{Workflow: name}
	r.Outcome.Verdict = report.VerdictPass
	return r
}

// checkEnv is an Env that prints into out and reaches nothing of this machine.
func checkEnv(t *testing.T, out *bytes.Buffer) *Env {
	t.Helper()
	o := NewOutput(out, out)
	o.Width = 400
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "one.txt"), []byte("one\n"), 0o600))
	gitOut(t, dir, "init", "-q", "-b", "main")
	gitOut(t, dir, "add", "-A")
	gitOut(t, dir, "commit", "-qm", "one")
	return &Env{Out: o, Clock: clock.New(), Redactor: redact.New(), WorkDir: dir,
		Getenv: func(string) string { return "" }, Ring: noRing{}}
}

// afTest is af test against the fake: what it printed, what it asked and how it
// ended.
func afTest(t *testing.T, ctx context.Context, f *fakeCopy, opts CheckOptions) (string, *checked, error) {
	t.Helper()
	var printed bytes.Buffer
	e := checkEnv(t, &printed)
	out, err := testCopy(ctx, e, f, f.m, e.WorkDir, opts)
	if err != nil {
		return printed.String(), nil, err
	}
	err = finishTest(e, f.m, out)
	return unwrapped(printed.String()), out, err
}

// unwrapped is the output with the line breaks a narrow terminal adds taken out.
func unwrapped(s string) string { return strings.Join(strings.Fields(s), " ") }

// afCI is af ci against the same fake.
func afCI(t *testing.T, ctx context.Context, f *fakeCopy) (*checked, error) {
	t.Helper()
	return afCIIn(checkEnv(t, &bytes.Buffer{}), ctx, f)
}

func afCIIn(e *Env, ctx context.Context, f *fakeCopy) (*checked, error) {
	out := runChangeCheck(ctx, e, f, f.m, checkOptions{
		command: "af ci", plan: everything(f.m, false), throwaway: true, fresh: true, oneAtATime: true,
		attempts: defaultAttempts,
	})
	return out, ciEnd(e, out)
}

// ciReport is af ci with the files it writes, read back: the comment, the JSON
// that the control plane gets, the job summary, and the history of the checks that
// it is asked about and keeps. These leave the machine, and nothing here cleans them.
// main has the break that healed already, which every copy of the report has to say.
func ciReport(t *testing.T, e *Env, f *fakeCopy) (*checked, map[string]string, error) {
	t.Helper()
	dir, getenv := t.TempDir(), e.Getenv
	comment, asJSON, summary := filepath.Join(dir, "c.md"), filepath.Join(dir, "r.json"), filepath.Join(dir, "s.md")
	e.Getenv = func(k string) string {
		if k == "GITHUB_STEP_SUMMARY" {
			return summary
		}
		return getenv(k)
	}
	history := &fakeHistory{answer: &report.Comparison{Base: &report.ComparisonBase{Branch: "main"}, Relations: map[string]string{
		report.HistoryKey("finding", env.RuleInvariantHealed, "paid"): "known",
	}}}
	out := runChangeCheck(context.Background(), e, f, f.m, checkOptions{
		command: "af ci", plan: everything(f.m, false), throwaway: true, fresh: true, oneAtATime: true,
		attempts: defaultAttempts, report: func(run report.Run) { writeReport(e, run, comment, asJSON) },
		history: history,
	})
	require.Len(t, history.asked, 1)
	require.Len(t, history.record, 1)
	sent, err := json.Marshal([][]report.History{history.asked, history.record})
	require.NoError(t, err)
	left := map[string]string{"history of the checks": string(sent)}
	for name, path := range map[string]string{"comment": comment, "report.json": asJSON, "job summary": summary} {
		raw, err := os.ReadFile(path)
		require.NoError(t, err, name)
		left[name] = string(raw)
	}
	return out, left, ciEnd(e, out)
}

// kept is the result that a run left on the disk for af status.
func kept(t *testing.T, e *Env) string {
	t.Helper()
	rec, err := lastrun.Load(e.WorkDir, "shop-1")
	require.NoError(t, err)
	raw, err := json.Marshal(rec)
	require.NoError(t, err)
	return string(raw)
}

// exitOf is the exit status a command that returned err ends with.
func exitOf(err error) aferrors.ExitCode {
	var quiet *silentError
	if errors.As(err, &quiet) {
		return quiet.ExitCode()
	}
	return aferrors.ExitCodeOf(err)
}

func lock() []report.Finding {
	return []report.Finding{{Rule: ruleMigrationLock, Level: report.LevelFail, Where: "orders",
		Title: "orders is locked for 2.0s", Detail: "nobody can read it", Fix: "add it in two steps"}}
}

// The orders a copy and a run can come in. Each one says what was asked and what
// is up afterwards.

func TestAfTest_WithNoCopyUpStartsOneAndLeavesIt(t *testing.T) {
	f := newFakeCopy("app/main.go")
	printed, out, err := afTest(t, context.Background(), f, CheckOptions{})
	require.NoError(t, err)
	require.Equal(t, 1, f.count("up"))
	require.False(t, f.didIt("down"))
	require.True(t, f.up)
	require.True(t, out.Started)
	require.False(t, f.fresh)
	require.Zero(t, f.ephemeral, "a copy somebody keeps has the lifetime the manifest gives it")
	require.Contains(t, printed, "No app copy is up, so starting one")
}

func TestAfTest_UsesTheCopyThatIsUpWithTheCodeAsItIs(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.up = true
	f.copied = env.RunningCopy{Golden: "gv_branched_from"}
	_, out, err := afTest(t, context.Background(), f, CheckOptions{})
	require.NoError(t, err)
	require.Equal(t, []string{"status", "running copy", "up", "running copy"}, f.calls[:4])
	require.False(t, f.didIt("down"))
	require.False(t, out.Started)
	require.Equal(t, "gv_branched_from", f.seenGolden,
		"the base version gets the masked copy this database came from, and not the newest one")
}

func TestAfTest_ASecondRunIsTheSameAsTheFirst(t *testing.T) {
	f := newFakeCopy("app/main.go", "migrations/0002.sql")
	f.migration = lock()
	_, first, err1 := afTest(t, context.Background(), f, CheckOptions{})
	_, second, err2 := afTest(t, context.Background(), f, CheckOptions{})
	require.Error(t, err1)
	require.Equal(t, exitOf(err1), exitOf(err2))
	require.Equal(t, first.Run.Findings, second.Run.Findings)
	require.True(t, first.Started)
	require.False(t, second.Started)
	require.Equal(t, 2, f.count("migrations"))
	require.False(t, f.didIt("down"))
}

func TestAfTest_ACopyThatDoesNotStartIsTheError(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.upErr = aferrors.Coded(aferrors.AFRUN040, "detail", "no image")
	printed, out, err := afTest(t, context.Background(), f, CheckOptions{})
	require.ErrorIs(t, err, f.upErr)
	require.False(t, f.didIt("workflows"))
	require.False(t, f.didIt("down"), "it stays for somebody to look at, as it does after af up")
	require.NotEmpty(t, out.Run.Stopped)
	require.Contains(t, printed, "Could not tell if this is ready to merge")
}

func TestAfTest_InterruptedWhileTheCopyStarts(t *testing.T) {
	f := newFakeCopy("app/main.go")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, out, err := afTest(t, ctx, f, CheckOptions{})
	require.ErrorIs(t, err, context.Canceled)
	require.NotEmpty(t, out.Run.Stopped)
	require.False(t, f.didIt("workflows"))
	require.False(t, f.didIt("down"), "what was made is in the journal, and af down finds it")
}

func TestAfTest_InterruptedDuringTheWorkflows(t *testing.T) {
	f := newFakeCopy("app/main.go")
	ctx, cancel := context.WithCancel(context.Background())
	f.during = cancel
	var printed bytes.Buffer
	e := checkEnv(t, &printed)
	out, err := testCopy(ctx, e, f, f.m, e.WorkDir, CheckOptions{})
	require.NoError(t, err)
	require.ErrorIs(t, finishTest(e, f.m, out), context.Canceled)
	require.NotContains(t, printed.String(), "eady to merge", "a run cut short has no answer")
	require.Contains(t, unwrapped(printed.String()), "The app copy is still up at http://127.0.0.1:1. af down removes it.")
}

// An interrupt that lands after every workflow passed is still an interrupt, and
// the report says so as well as the exit.
func TestInterruptedInTheLastStepIsNotAPassInEitherCommand(t *testing.T) {
	for name, run := range map[string]func(*testing.T, context.Context, *fakeCopy) (*checked, error){
		"af ci": afCI,
		"af test": func(t *testing.T, ctx context.Context, f *fakeCopy) (*checked, error) {
			printed, out, err := afTest(t, ctx, f, CheckOptions{})
			require.NotContains(t, printed, "eady to merge")
			return out, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			f := newFakeCopy("app/main.go")
			f.last = cancel
			out, err := run(t, ctx, f)
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, "could_not_tell", out.Run.Conclusion.Answer)
			require.Contains(t, out.Run.Comment(), "The run was stopped before it finished")
		})
	}
}

// A limit that passes while the copy is removed cut nothing short.
func TestAfCI_ALimitThatPassesInTheTeardownChangesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := newFakeCopy("app/main.go")
	f.stopping = cancel
	out, err := afCI(t, ctx, f)
	require.NoError(t, err)
	require.Error(t, ctx.Err())
	still, err := afCI(t, context.Background(), newFakeCopy("app/main.go"))
	require.NoError(t, err)
	require.Equal(t, still.Run.Conclusion, out.Run.Conclusion)
	require.NotContains(t, out.Run.Comment(), "was stopped")
}

func TestAfCI_RemovesItsCopyWhateverHappened(t *testing.T) {
	for name, arrange := range map[string]func(*fakeCopy, context.CancelFunc){
		"a pass":             func(*fakeCopy, context.CancelFunc) {},
		"a copy that was up": func(f *fakeCopy, _ context.CancelFunc) { f.up = true },
		"a failed start":     func(f *fakeCopy, _ context.CancelFunc) { f.upErr = errors.New("no image") },
		"a broken runner":    func(f *fakeCopy, _ context.CancelFunc) { f.testErr = errors.New("no runner") },
		"an interrupt":       func(f *fakeCopy, stop context.CancelFunc) { f.during = stop },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeCopy("app/main.go")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			arrange(f, cancel)
			out, _ := afCI(t, ctx, f)
			require.Equal(t, 1, f.count("down"))
			require.False(t, f.up)
			require.True(t, f.fresh)
			require.NotZero(t, f.ephemeral)
			require.NotNil(t, out.Run.Cleanup)
			require.False(t, out.Up)
		})
	}
}

// Another check of the same branch has the environment, so there is one under this
// name and this run did not make it.
func TestAfCI_RemovesNothingWhenItsStartWasRefused(t *testing.T) {
	for name, err := range map[string]error{
		"by the database": aferrors.Coded(aferrors.AFDB051, "checkout", "another"),
		"by the lock":     aferrors.Coded(aferrors.AFRUN003, "pid", "1"),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeCopy("app/main.go")
			f.upErr, f.refused = err, true
			out, _ := afCI(t, context.Background(), f)
			require.False(t, f.didIt("down"))
			require.False(t, out.Up)
			require.Nil(t, out.Run.Cleanup)
			require.NotEmpty(t, out.Run.Stopped)
		})
	}
}

// A caller that asks what is left running must hear of a copy that was up before.
func TestAfTest_ARefusedStartLeavesTheCopyThatWasUp(t *testing.T) {
	for name, up := range map[string]bool{"one was up": true, "none was up": false} {
		t.Run(name, func(t *testing.T) {
			f := newFakeCopy("app/main.go")
			f.up, f.refused = up, true
			f.upErr = aferrors.Coded(aferrors.AFRUN003, "pid", "1")
			var printed bytes.Buffer
			e := checkEnv(t, &printed)
			out, err := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{})
			require.NoError(t, err)
			require.ErrorIs(t, out.UpErr, f.upErr)
			require.Equal(t, up, out.Up)
			require.Equal(t, up, reportFor(out).Environment == "shop-1")
			require.False(t, f.didIt("down"))
		})
	}
}

func TestAfCI_RemovesItsCopyWhenAPhasePanics(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.during = func() { panic("the runner went away") }
	require.Panics(t, func() { _, _ = afCI(t, context.Background(), f) })
	require.Equal(t, 1, f.count("down"))
}

// One path, one answer.

func TestALockingMigrationFailsBothCommandsWithTheSameFinding(t *testing.T) {
	forTest, forCI := newFakeCopy("migrations/0002.sql"), newFakeCopy("migrations/0002.sql")
	forTest.migration, forCI.migration = lock(), lock()
	var printed bytes.Buffer
	e := checkEnv(t, &printed)
	out, err := testCopy(context.Background(), e, forTest, forTest.m, e.WorkDir, CheckOptions{})
	require.NoError(t, err)
	testExit := finishTest(e, forTest.m, out)
	ci, ciErr := afCI(t, context.Background(), forCI)

	require.Error(t, testExit)
	require.Equal(t, exitOf(ciErr), exitOf(testExit))
	require.Contains(t, out.Run.Findings, lock()[0])
	require.Contains(t, ci.Run.Findings, lock()[0])
	require.Contains(t, printed.String(), "orders is locked for 2.0s")
	require.Contains(t, printed.String(), "Not ready to merge")
}

// The outbound counts are not the whole account when a browser went around the
// rules, and a reader of either command has to be told.
func TestBothCommandsSayWhatTheBrowserHadToSay(t *testing.T) {
	forTest, forCI := newFakeCopy("app.js"), newFakeCopy("app.js")
	for _, f := range []*fakeCopy{forTest, forCI} {
		f.browserNotes, f.unwatched = []string{"a page was refused a host"}, []string{"the runner is older"}
	}
	e := checkEnv(t, &bytes.Buffer{})
	out, err := testCopy(context.Background(), e, forTest, forTest.m, e.WorkDir, CheckOptions{})
	require.NoError(t, err)
	ci, err := afCI(t, context.Background(), forCI)
	require.NoError(t, err)

	for name, run := range map[string]report.Run{"af test": out.Run, "af ci": ci.Run} {
		require.Contains(t, run.Notes, "a page was refused a host", name)
		require.NotNil(t, run.Egress, name)
		require.Equal(t, []string{"the runner is older"}, run.Egress.BrowserUnwatched, name)
		require.NotContains(t, run.Notes, "the runner is older", name+" says it with the counts")
	}

	quick := newFakeCopy("app.js")
	quick.up, quick.browserNotes, quick.unwatched = true, []string{"a page was refused a host"}, []string{"the runner is older"}
	out, err = testCopy(context.Background(), e, quick, quick.m, e.WorkDir, CheckOptions{Only: []string{"pay"}})
	require.NoError(t, err)
	require.Nil(t, out.Run.Egress)
	require.Subset(t, out.Run.Notes, []string{"a page was refused a host", "the runner is older"}, "no counts to say it with")
}

// Both commands bring the copy up themselves, so nobody sees af up say it. It is
// no check that did not run, so it leaves the answer as it is.
func TestBothCommandsSayThatTheDatabaseIsOpen(t *testing.T) {
	const open = "the database af-db-shop was started by an older af, with a password that is public. Other containers can open it."
	forTest, forCI, sound := newFakeCopy("app.js"), newFakeCopy("app.js"), newFakeCopy("app.js")
	forTest.up, forTest.openDatabase, forCI.openDatabase = true, open, open
	e := checkEnv(t, &bytes.Buffer{})
	out, err := testCopy(context.Background(), e, forTest, forTest.m, e.WorkDir, CheckOptions{})
	require.NoError(t, err)
	doc, err := json.Marshal(documentOf(&env.TestReport{}, out, cleanerFor(e)))
	require.NoError(t, err)
	require.Contains(t, string(doc), `"degraded":["`+open+`"]`)

	ci, err := afCI(t, context.Background(), forCI)
	require.NoError(t, err)
	require.Contains(t, ci.Run.Markdown(), open)
	require.NotContains(t, ci.Run.Markdown(), "test user")
	without, err := afCI(t, context.Background(), sound)
	require.NoError(t, err)
	require.Equal(t, without.Run.Answer(), ci.Run.Answer())
}

// An application that does not start may miss what the masked copy replaced, so both
// commands name the columns nobody chose a replacement for.
func TestBothCommandsNameTheColumnsReplacedByDefaultWhenTheApplicationDoesNotStart(t *testing.T) {
	const note = "users.bio was replaced, because no rule names it"
	forTest, forCI := newFakeCopy("app.js"), newFakeCopy("app.js")
	for _, f := range []*fakeCopy{forTest, forCI} {
		f.maskedNote, f.upErr = note, errors.New("the application stopped")
	}
	e := checkEnv(t, &bytes.Buffer{})
	out, _ := testCopy(context.Background(), e, forTest, forTest.m, e.WorkDir, CheckOptions{})
	require.Contains(t, out.Run.Notes, note)
	ci, _ := afCI(t, context.Background(), forCI)
	require.Contains(t, ci.Run.Notes, note)
}

func TestAWorkerThatDiedFailsBothCommandsWithTheSameFinding(t *testing.T) {
	died := servicehealth.Reading{Watched: time.Minute, Events: []servicehealth.Event{{
		Service: "worker", Kind: "worker", Rule: servicehealth.RuleCrashed, ExitCode: 1, Count: 1, Signature: "crash",
	}}}
	quiet := servicehealth.Reading{Watched: time.Minute}
	for name, c := range map[string]struct {
		base  servicehealth.Reading
		level report.Level
		exit  aferrors.ExitCode
	}{
		"the change brings it": {quiet, report.LevelFail, aferrors.ExitCodeOf(aferrors.Coded(aferrors.AFAGT026))},
		"the base does it too": {died, report.LevelWarn, 0},
	} {
		t.Run(name, func(t *testing.T) {
			find := func(out *checked) report.Finding {
				for _, f := range out.Run.Findings {
					if f.Rule == servicehealth.RuleCrashed {
						return f
					}
				}
				return report.Finding{}
			}
			f := newFakeCopy("app/main.go")
			f.services, f.baseServices = died, c.base
			printed, tested, testErr := afTest(t, context.Background(), f, CheckOptions{})
			require.False(t, f.watching, "the runtime it is read through is released")
			require.Contains(t, printed, "The worker service crashed with exit code 1")
			ci := newFakeCopy("app/main.go")
			ci.services, ci.baseServices = died, c.base
			checked, ciErr := afCI(t, context.Background(), ci)
			require.Equal(t, c.level, find(tested).Level)
			require.Equal(t, find(checked), find(tested))
			require.Equal(t, c.exit, exitOf(testErr))
			require.Equal(t, c.exit, exitOf(ciErr))
		})
	}
}

// What a look is told decides whether a crash is blamed on the change, so each
// has to come right after the part of the run that it names.
func TestTheServicesAreLookedAtAfterEachPartOfTheRun(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.m.Checks = []schema.Check{{Name: "lint"}}
	_, err := afCI(t, context.Background(), f)
	require.NoError(t, err)
	require.Equal(t, []string{
		"begin after up", "as on the base after masking", "as on the base after workflows", "only here after migrations",
	}, f.looks, "and never after the interface or a fault, which stop services on purpose")

	named := newFakeCopy("app/main.go")
	_, _, err = afTest(t, context.Background(), named, CheckOptions{Only: []string{"pay"}})
	require.NoError(t, err)
	require.Empty(t, named.looks, "a run of named workflows does not answer for the change")
}

// Both commands go through one path, so both say what the watching found, and
// neither puts a row or what the database said into the run it sends.
func TestBothCommandsSayWhatTheRulesDidWhileTheWorkflowsRan(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, c := range []struct {
		level report.Level
		exit  aferrors.ExitCode
	}{{report.LevelWarn, 0}, {report.LevelFail, 8}} {
		plant := func() *fakeCopy {
			f := newFakeCopy("app.js")
			f.asked.Invariants = []env.InvariantResult{{Name: "paid", Held: true, Healed: &env.HealedBreak{
				From: at, Until: at.Add(3 * time.Second), Rows: 1, Columns: []string{"id"}, Evidence: [][]string{{"row-4711"}}}}}
			f.asked.MustHappen = []env.MustHappenResult{{Name: "refunded"}}
			f.asked.InvariantFindings = env.InvariantFindings(&f.asked,
				report.Policy{InvariantHealed: c.level, MustHappen: report.LevelWarn})
			f.m.Chaos = &schema.Chaos{Enabled: true}
			f.chaos = &env.ChaosRun{Report: report.Chaos{Faults: []report.ChaosFault{{Name: "crash", Injected: true, Undone: true,
				Invariants: []report.ChaosInvariant{{Name: "ids", BeforeHeld: true, AfterError: "row-0815"}}}}}}
			return f
		}
		printed, forTest, err := afTest(t, context.Background(), plant(), CheckOptions{})
		require.Equal(t, c.exit, exitOf(err), "af test: %v", err)
		require.Contains(t, printed, "broken from 03:04:05 to 03:04:08 UTC")
		require.Contains(t, printed, "row-4711", "the rows are for this terminal")
		require.Contains(t, printed, "refunded this run never did it")
		require.NotContains(t, printed, "Invariant paid was broken for a while", "its row says it already")

		forCI, left, err := ciReport(t, checkEnv(t, &bytes.Buffer{}), plant())
		require.Equal(t, c.exit, exitOf(err), "af ci: %v", err)
		for name, run := range map[string]report.Run{"af test": forTest.Run, "af ci": forCI.Run} {
			var rules []string
			for _, f := range run.Findings {
				rules = append(rules, f.Rule)
			}
			require.Subset(t, rules, []string{env.RuleInvariantHealed, env.RuleMustHappen}, name)
			require.NotNil(t, run.Chaos, name)
		}

		// The same two commands in a CI job, whose log is read by more people.
		inCI := func(log *bytes.Buffer) *Env {
			e := checkEnv(t, log)
			e.Getenv = func(k string) string { return map[string]string{"CI": "1"}[k] }
			return e
		}
		var ciLog, testLog bytes.Buffer
		e := inCI(&ciLog)
		_, leftInCI, err := ciReport(t, e, plant())
		require.Equal(t, c.exit, exitOf(err), "af ci in CI: %v", err)
		for name, text := range leftInCI {
			left[name+", in CI"] = text
		}
		left["log of af ci"], left["result kept by af ci"] = ciLog.String(), kept(t, e)
		e = inCI(&testLog)
		f := plant()
		tested, err := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{})
		require.NoError(t, err)
		require.Equal(t, c.exit, exitOf(finishTest(e, f.m, tested)), "af test in CI")
		left["log of af test"], left["result kept by af test"] = testLog.String(), kept(t, e)
		require.Len(t, left, 12)
		for _, name := range []string{"comment", "comment, in CI", "job summary", "job summary, in CI", "log of af ci"} {
			require.Contains(t, left[name], "Already on `main`.", name)
		}
		for name, text := range left {
			require.Contains(t, text, "paid", "%s: it says nothing, so this proves nothing", name)
			for _, row := range []string{"row-4711", "row-0815"} {
				require.NotContains(t, text, row, name)
			}
		}
	}
}

// The report that is shared has a count and sends its reader to a run on their own
// machine, and the environment is gone when the command ends. So the rows and the
// reasons are in the output there, each in one stream. As JSON the output is the
// report itself, which on this machine has the rows of a broken rule. What the
// report has no place for goes to the error stream beside it.
func TestAfCI_PrintsTheRowsAndTheReasonsThatTheReportLeavesOut(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	all := []string{"row-4711", "reason-0815", "reason-0816", "reason-0817", "row-4712"}
	for _, c := range []struct {
		format         Format
		ci             string
		output, errors []string
	}{
		{FormatText, "", all, nil},
		{FormatJSON, "", []string{"row-4711", "reason-0815", "reason-0817"}, []string{"reason-0816", "row-4712"}},
		{FormatText, "1", nil, nil},
		{FormatJSON, "1", nil, nil},
	} {
		t.Run(string(c.format)+" CI="+c.ci, func(t *testing.T) {
			f := newFakeCopy("app.js")
			f.asked.Invariants = []env.InvariantResult{
				{Name: "paid", Columns: []string{"id"}, Rows: [][]string{{"row-4711"}, {plantedShown}}, WatchError: "reason-0817"},
				{Name: "ids", Error: "relation reason-0815 is missing"},
				{Name: "dip", Held: true, Healed: &env.HealedBreak{
					From: at, Until: at.Add(3 * time.Second), Rows: 2, Columns: []string{"id"}, Evidence: [][]string{{"row-4712"}, {plantedShown}}}},
			}
			f.asked.MustHappen = []env.MustHappenResult{{Name: "refunded", Error: "column reason-0816 is missing: " + plantedShown}}
			var output, errors bytes.Buffer
			e := checkEnv(t, &output)
			e.Out.Err, e.Out.Format = &errors, c.format
			e.Getenv = func(k string) string { return map[string]string{"CI": c.ci}[k] }
			e.Redactor.Register(plantedShown)
			_, left, err := ciReport(t, e, f)
			require.Error(t, err)
			for _, text := range all {
				for stream, in := range map[string]struct {
					text string
					has  []string
				}{"the output": {output.String(), c.output}, "the error stream": {errors.String(), c.errors}} {
					n := strings.Count(in.text, text)
					require.Equal(t, slices.Contains(in.has, text), n > 0, "%s in %s", text, stream)
					if strings.HasPrefix(text, "row-") {
						require.LessOrEqual(t, n, 1, "%s twice in %s", text, stream)
					}
				}
				for name, file := range left {
					require.NotContains(t, file, text, name)
				}
			}
			require.NotContains(t, output.String()+errors.String(), plantedShown, "cleaned as in af test")
			require.Contains(t, left["comment"], "The query returned 2 rows. Run `af ci` locally on this commit to see the rows.")
		})
	}
}

const plantedShown = "sk-planted-value-in-a-row"

func TestAfTest_JSONHasWhatHadToHappen(t *testing.T) {
	f := newFakeCopy("app.js")
	f.asked.MustHappen = []env.MustHappenResult{{Name: "refunded", Happened: true}}
	var printed bytes.Buffer
	e := checkEnv(t, &printed)
	e.Out.Format = FormatJSON
	out, err := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{})
	require.NoError(t, err)
	require.NoError(t, finishTest(e, f.m, out))
	var got testDocument
	require.NoError(t, json.Unmarshal(printed.Bytes(), &got), printed.String())
	require.Equal(t, f.asked.MustHappen, got.MustHappen)
}

// What is there already is asked before the load starts, and only then: without
// load the workflows ask it themselves.
func TestRunChangeCheck_TheRowsBeforeAreAskedBeforeTheLoad(t *testing.T) {
	f := newFakeCopy("app.js")
	f.m.Load = &schema.Load{Enabled: true, DuringAgents: true}
	_, err := afCI(t, context.Background(), f)
	require.NoError(t, err)
	require.Less(t, slices.Index(f.calls, "rows before"), slices.Index(f.calls, "load"), "%v", f.calls)
	require.Less(t, slices.Index(f.calls, "rows before"), slices.Index(f.calls, "workflows"), "%v", f.calls)
	require.True(t, f.didIt("rows before") && f.seenTest.LoadOverlap)
	require.Same(t, f.rowsBefore, f.seenTest.Before)
	require.NotNil(t, f.seenTest.LoadRunning)
	require.False(t, f.seenTest.LoadRunning(), "the load is over")

	f.m.Load, f.calls = nil, nil
	_, err = afCI(t, context.Background(), f)
	require.NoError(t, err)
	require.False(t, f.didIt("rows before"))
	require.Nil(t, f.seenTest.Before)
}

// What was emptied is no reason to hold a change. A table nobody could read is.
func TestBothCommandsSayWhichSessionTablesWereEmptied(t *testing.T) {
	for _, unread := range []string{"", "public.app_tokens"} {
		forTest, forCI := newFakeCopy("app.js"), newFakeCopy("app.js")
		done := personas.EmptiedSessions{Tables: []personas.TableRows{{Table: "public.sessions", Rows: 3}}}
		if unread != "" {
			done.Unread = []string{unread}
		}
		forTest.sessions, forCI.sessions = &env.SessionsReport{Branch: done}, &env.SessionsReport{Branch: done}
		e := checkEnv(t, &bytes.Buffer{})
		out, err := testCopy(context.Background(), e, forTest, forTest.m, e.WorkDir, CheckOptions{})
		require.NoError(t, err)
		ci, err := afCI(t, context.Background(), forCI)
		require.NoError(t, err)
		for name, run := range map[string]report.Run{"af test": out.Run, "af ci": ci.Run} {
			above, under, _ := strings.Cut(run.Markdown(), "<details>")
			require.NotContains(t, above, "emptied: public.sessions, 3 rows", name)
			require.Contains(t, under, "emptied: public.sessions, 3 rows", name)
			require.Equal(t, unread != "", strings.Contains(above, "not read: public.app"), name)
		}
	}
}

func TestAfCI_LooksAtEverythingWhateverTheChangeIs(t *testing.T) {
	f := newFakeCopy("README.md")
	f.m.Load = &schema.Load{Enabled: true}
	_, err := afCI(t, context.Background(), f)
	require.NoError(t, err)
	for _, part := range []string{"masking", "workflows", "migrations", "load", "interface", "faults"} {
		require.True(t, f.didIt(part), part)
	}
}

// The order the phases were in, which each comment in runChangeCheck explains.
func TestRunChangeCheck_KeepsTheOrderThePhasesWereIn(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.m.Load = &schema.Load{Enabled: true}
	f.m.Checks = []schema.Check{{Name: "lint"}}
	_, err := afCI(t, context.Background(), f)
	require.NoError(t, err)
	require.Equal(t, []string{"up", "masking", "workflows", "check lint", "migrations", "load", "interface", "faults", "down"}, f.calls)
}

// What a change does not call for.

func TestAfTest_AChangeItCannotReadRunsEverything(t *testing.T) {
	f := newFakeCopy()
	f.changeErr = errors.New("no base ref")
	printed, _, err := afTest(t, context.Background(), f, CheckOptions{})
	require.NoError(t, err)
	for _, part := range []string{"up", "masking", "workflows", "migrations", "interface"} {
		require.True(t, f.didIt(part), part)
	}
	require.Contains(t, printed, "no base ref")
}

func TestAfTest_CodeWithNoMigrationSkipsTheRehearsalAndSaysSo(t *testing.T) {
	f := newFakeCopy("app/main.go")
	printed, _, err := afTest(t, context.Background(), f, CheckOptions{})
	require.NoError(t, err)
	require.True(t, f.didIt("workflows"))
	require.False(t, f.didIt("migrations"))
	require.Contains(t, printed, "the migration test, because this change has no migration")
}

// The quick path.

func TestAfTest_OnlyIsTheQuickPath(t *testing.T) {
	f := newFakeCopy("migrations/0002.sql")
	f.up = true
	f.results = []env.WorkflowResult{passing("pay")}
	printed, out, err := afTest(t, context.Background(), f, CheckOptions{Only: []string{"pay"}})
	require.NoError(t, err)
	require.Equal(t, []string{"status", "workflows"}, f.calls, "the copy is driven as it is")
	require.Equal(t, []string{"pay"}, f.seenOnly)
	require.Equal(t, 1, out.Run.Declared)
	require.NotContains(t, printed, "eady to merge", "one workflow does not answer for the change")
}

func TestAfTest_OnlyStartsACopyWhenNoneIsUp(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.results = []env.WorkflowResult{passing("pay")}
	_, _, err := afTest(t, context.Background(), f, CheckOptions{Only: []string{"pay"}})
	require.NoError(t, err)
	require.Equal(t, []string{"status", "up", "workflows"}, f.calls)
}

func TestAfTest_AMisspelledNameStartsNothing(t *testing.T) {
	f := newFakeCopy("app/main.go")
	_, _, err := afTest(t, context.Background(), f, CheckOptions{Only: []string{"pya"}})
	require.ErrorContains(t, err, "pya")
	require.Empty(t, f.calls)
}

func TestAfTest_AProjectWithOnlyChecksNeedsNoCopy(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.m = &schema.Manifest{Checks: []schema.Check{{Name: "lint"}, {Name: "unit"}}}
	require.True(t, f.m.ChecksOnly())
	_, _, err := afTest(t, context.Background(), f, CheckOptions{})
	require.NoError(t, err)
	require.Equal(t, []string{"check lint", "check unit"}, f.calls)

	f.calls = nil
	_, _, err = afTest(t, context.Background(), f, CheckOptions{Only: []string{"unit"}})
	require.NoError(t, err)
	require.Equal(t, []string{"check unit"}, f.calls)
}

func TestAfTest_FreshResetsTheDatabaseOfACopyThatIsUp(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.up = true
	_, _, err := afTest(t, context.Background(), f, CheckOptions{Fresh: true, Only: []string{"pay"}})
	require.NoError(t, err)
	require.True(t, f.fresh)
	require.True(t, f.didIt("up"))
}

// How it ends.

func TestAfTest_KeepsTheErrorOfARunnerThatDidNotStart(t *testing.T) {
	f := newFakeCopy("migrations/0002.sql")
	f.migration = lock()
	f.testErr = aferrors.Coded(aferrors.AFAGT004, "detail", "gone")
	var printed bytes.Buffer
	e := checkEnv(t, &printed)
	out, err := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{})
	require.NoError(t, err)
	require.ErrorIs(t, finishTest(e, f.m, out), f.testErr)
	require.Contains(t, printed.String(), "orders is locked", "what was found is not lost with it")
}

func TestAfTest_AFailingWorkflowExitsAsItAlwaysDid(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.results[1].Outcome.Verdict = report.VerdictFail
	_, _, err := afTest(t, context.Background(), f, CheckOptions{})
	require.Equal(t, aferrors.ExitCodeOf(aferrors.Coded(aferrors.AFAGT002)), exitOf(err))
}

// A desktop or mobile task may name one control and no expectation. The press is
// then all that happened, nobody could say whether the app was right, and neither
// command may end as if it had passed.
func TestAControlWithoutAnExpectationIsNotAPass(t *testing.T) {
	plant := func() *fakeCopy {
		f := newFakeCopy("app.js")
		f.m.Workflows = []schema.Workflow{{Name: "contents", Surface: schema.SurfaceDesktop, Control: "Contents"}}
		f.results = []env.WorkflowResult{{Workflow: "contents"}}
		f.results[0].Outcome.Verdict = report.VerdictUnverified
		f.results[0].Outcome.Cause = "page-unreadable"
		return f
	}
	_, _, err := afTest(t, context.Background(), plant(), CheckOptions{})
	require.Equal(t, aferrors.ExitCodeOf(aferrors.Coded(aferrors.AFAGT007)), exitOf(err), "af test")
	// The policy that lets af ci through has never let af test through.
	warned := plant()
	warned.m.Policy = &schema.Policy{WorkflowsUnverified: schema.PolicyWarn}
	_, _, err = afTest(t, context.Background(), warned, CheckOptions{})
	require.Equal(t, aferrors.ExitCodeOf(aferrors.Coded(aferrors.AFAGT007)), exitOf(err), "af test with the policy at warn")
	out, err := afCI(t, context.Background(), plant())
	require.NotZero(t, exitOf(err), "af ci")
	require.True(t, slices.ContainsFunc(out.Run.Findings, func(f report.Finding) bool {
		return f.Rule == ruleWorkflowsUnverified && f.Level == report.LevelFail
	}), "af ci says why")
}

// policy.workflows_unverified lets af ci through. af test never read it.
func TestAfTest_NothingVerifiedStillFails(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.m.Policy = &schema.Policy{WorkflowsUnverified: schema.PolicyWarn}
	for i := range f.results {
		f.results[i].Outcome.Verdict = report.VerdictBlocked
	}
	_, _, err := afTest(t, context.Background(), f, CheckOptions{})
	require.Equal(t, aferrors.ExitCodeOf(aferrors.Coded(aferrors.AFAGT007)), exitOf(err))
}

func TestAfTest_JSONKeepsEveryFieldItHadAndAddsTheRest(t *testing.T) {
	f := newFakeCopy("migrations/0002.sql")
	f.migration = lock()
	var printed bytes.Buffer
	e := checkEnv(t, &printed)
	e.Out.Format = FormatJSON
	out, err := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{})
	require.NoError(t, err)
	require.Error(t, finishTest(e, f.m, out))

	var got map[string]any
	require.NoError(t, json.Unmarshal(printed.Bytes(), &got), printed.String())
	for _, field := range []string{"passed", "failed", "flaky", "blocked", "unverified", "duration", "results", "phases"} {
		require.Contains(t, got, field)
	}
	require.Equal(t, float64(2), got["passed"])
	require.Equal(t, "Not ready to merge", got["answer"])
	require.Equal(t, true, got["started"])
	finding := got["findings"].([]any)[0].(map[string]any)
	require.Equal(t, ruleMigrationLock, finding["rule"])
	require.Equal(t, "orders", finding["where"])
	require.NotEmpty(t, got["skipped"])
	phases := map[string]int{}
	for _, p := range got["phases"].([]any) {
		phases[p.(map[string]any)["phase"].(string)]++
	}
	require.Equal(t, 1, phases["agents"], "%v", phases)
	require.Equal(t, 1, phases["status"], "%v", phases)
	require.Equal(t, 1, phases["db-insights"], "%v", phases)
}

// What a copy did before this run.

func TestCopyLog(t *testing.T) {
	at := func(min int) time.Time { return time.Date(2026, 1, 1, 0, min, 0, 0, time.UTC) }
	f := &fakeCopy{
		decisions: []local.Decision{{Host: "gone", At: at(1)}, {Host: "earlier-run", At: at(11)}, {Host: "no-time"}, {Host: "this-run", At: at(21)}},
		messages: []local.Message{{Subject: "earlier", AtRaw: at(11).Format(time.RFC3339Nano)},
			{Subject: "no time"}, {Subject: "now", AtRaw: at(21).Format(time.RFC3339Nano)}},
	}
	hosts := func(ds []local.Decision) []string {
		var out []string
		for _, d := range ds {
			out = append(out, d.Host)
		}
		return out
	}
	l := copyLog{changeReader: f, o: f, current: at(10), began: at(20)}
	ds, left, err := l.decisions(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{"earlier-run", "no-time", "this-run"}, hosts(ds))
	require.Equal(t, 1, left)
	require.Equal(t, []string{"no-time", "this-run"}, hosts(l.thisRun(ds)),
		"what the change adds is counted in one run, as it is for the base version")
	ms, err := l.Messages(context.Background(), 10)
	require.NoError(t, err)
	require.Len(t, ms, 2)

	whole := copyLog{changeReader: f, o: f}
	ds, left, _ = whole.decisions(context.Background())
	require.Zero(t, left)
	require.Len(t, whole.thisRun(ds), 4, "with nothing known, nothing is left out")
	require.Nil(t, env.DecisionsSince(nil, at(1)), "a log nobody could read stays unread")
	require.NotNil(t, env.DecisionsSince([]local.Decision{{At: at(1)}}, at(5)), "a log that was read and holds nothing is not an unread one")
}

// Every call in the log is judged, or counted as left out with its reason, and
// one is left out only when every container that could have made it is gone.
func TestAfTest_NoCallInTheLogVanishes(t *testing.T) {
	ids := []string{"web-1", "worker-1"}
	for name, c := range map[string]struct {
		after   []string
		unknown bool
		leftOut bool
	}{
		"nothing replaced":           {after: ids},
		"one of two replaced":        {after: []string{"web-2", "worker-1"}},
		"every one replaced":         {after: []string{"web-2", "worker-2"}, leftOut: true},
		"containers nobody can name": {after: nil},
		"the copy cannot be read":    {after: []string{"web-2", "worker-2"}, unknown: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeCopy("app/main.go")
			f.up = true
			f.copies = []env.RunningCopy{{Database: env.Same, Containers: ids}, {Database: env.Same, Containers: c.after}}
			if c.unknown {
				f.copyErr = errors.New("no answer")
			}
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			f.copies[0].Now, f.copies[1].Now = now, now.Add(time.Minute)
			f.decisions = []local.Decision{{Host: "old.corp", At: now.Add(-time.Second), Mode: "block"}}
			f.starting = func() {
				f.decisions = append(f.decisions, local.Decision{Host: "startup.corp", At: now.Add(time.Second), Mode: "block"})
			}
			printed, out, err := afTest(t, context.Background(), f, CheckOptions{})
			require.Error(t, err, "both are hosts that antifailure.yaml does not name")
			body, _ := json.Marshal(out.Run.Egress)
			require.Contains(t, string(body), "startup.corp")
			if c.leftOut {
				require.NotContains(t, string(body), "old.corp")
				require.Contains(t, printed, "Not judged: 1 earlier outside call, because every service was restarted with new code since.")
			} else {
				require.Contains(t, string(body), "old.corp")
				require.Empty(t, out.LeftOut)
			}
			if c.unknown {
				require.Contains(t, strings.Join(out.Run.Notes, " "), "including what earlier runs did")
			}
		})
	}
}

// New code can call out while it starts, before anything drives it. A call of an
// earlier run is not this change's. The containers can run on a machine whose clock is
// not the one of this process.
func TestAfTest_ACallMadeWhileNewCodeStartsReachesTheSecurityChecks(t *testing.T) {
	for name, ahead := range map[string]time.Duration{
		"one clock":                     0,
		"the containers' clock is late": -time.Hour,
		"the containers' clock is fast": time.Hour,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeCopy("app/main.go")
			f.up = true
			at := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
			there := func() time.Time { return at.Now().Add(ahead) }
			// One of the two services is replaced, so the whole log is read and only the
			// moment of this run tells its calls from the earlier ones.
			f.copies = []env.RunningCopy{
				{Database: env.Same, Golden: "gv", Containers: []string{"web-1", "worker-1"}, Now: there()},
				{Database: env.Same, Golden: "gv", Containers: []string{"web-2", "worker-1"}, Now: there().Add(2 * time.Minute)},
			}
			charge := local.Decision{Host: "api.stripe.com", Method: "POST", Path: "/v1/charges", Allowed: true, Mode: "mock", Rule: "api.stripe.com"}
			charge.At = there().Add(-time.Minute)
			f.decisions = []local.Decision{charge}
			f.starting = func() {
				at.Advance(time.Minute)
				charge.At = there()
				f.decisions = append(f.decisions, charge)
				at.Advance(time.Minute)
			}
			e := checkEnv(t, &bytes.Buffer{})
			e.Clock = at
			out, err := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{})
			require.NoError(t, err)
			var added []report.Finding
			for _, one := range out.Run.Findings {
				if one.Rule == string(sideeffect.RuleExternalCall) {
					added = append(added, one)
				}
			}
			require.Len(t, added, 1, "%+v", out.Run.Findings)
			require.Equal(t, 1, added[0].Count, "the one from a minute before belongs to another run")
		})
	}
}

// The next run finds the same containers and still knows that the old calls were
// made by code that is gone.
func TestAfTest_ACallOfCodeThatIsGoneStaysLeftOut(t *testing.T) {
	var quiet bytes.Buffer
	e := checkEnv(t, &quiet)
	f := newFakeCopy("app/main.go")
	f.up = true
	// Each run is an hour after the one before. The first replaces everything in the same
	// second in which it began, the third one of the two.
	hour := func(n int) time.Time { return time.Date(2026, 1, 1, n, 0, 0, 0, time.UTC) }
	f.decisions = []local.Decision{{Host: "old.corp", At: hour(0), Mode: "block"}}
	copyAt := func(now, oldest time.Time, ids ...string) env.RunningCopy {
		return env.RunningCopy{Database: env.Same, Containers: ids, Oldest: oldest, Now: now}
	}
	for i, seen := range [][]env.RunningCopy{
		{copyAt(hour(1), hour(0), "web-1", "worker-1"), copyAt(hour(1), hour(1), "web-2", "worker-2")},
		{copyAt(hour(2), hour(1), "web-2", "worker-2"), copyAt(hour(2), hour(1), "web-2", "worker-2")},
		{copyAt(hour(3), hour(1), "web-2", "worker-2"), copyAt(hour(3), hour(1), "web-3", "worker-2")},
		{copyAt(hour(4), hour(1), "web-3", "worker-2"), copyAt(hour(4), hour(1), "web-3", "worker-2")},
	} {
		f.copies = seen
		out, err := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{})
		require.NoError(t, err)
		require.NoError(t, finishTest(e, f.m, out), "run %d", i+1)
		require.Len(t, out.LeftOut, 1)
	}
}

// A pull request can commit files where af keeps its state in a checkout. None of
// them is a result, and none of them hides a call.
func TestAfTest_BelievesNoRecordThatTheAuthorCommitted(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var quiet bytes.Buffer
	e := checkEnv(t, &quiet)
	git := func(args ...string) {
		out, err := exec.Command("git", append([]string{"-C", e.WorkDir, "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	state := filepath.Join(e.WorkDir, ".antifailure")
	require.NoError(t, os.Mkdir(state, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(state, "log-start-shop-1.json"),
		[]byte(`{"from":"2099-01-01T00:00:00Z","containers":["web-1"]}`), 0o600))
	git("init", "-q")
	git("add", "-Af")
	git("commit", "-qm", "one")
	code, err := change.Fingerprint(context.Background(), e.WorkDir)
	require.NoError(t, err)
	forged, err := json.Marshal(lastrun.Record{Format: 1, Command: "af test", Finished: time.Now(), Code: code, Up: true,
		Run: report.Run{Environment: "shop-1", Workflows: []report.Workflow{{Name: "pay", Verdict: report.VerdictPass}}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(state, "last-run-shop-1.json"), forged, 0o600))
	git("add", "-Af")
	git("commit", "-qm", "two")

	_, err = lastrun.Load(e.WorkDir, "shop-1")
	require.ErrorIs(t, err, fs.ErrNotExist, "nothing was checked on this machine")

	f := newFakeCopy("app/main.go")
	f.up = true
	f.copied = env.RunningCopy{Database: env.Same, Containers: []string{"web-1"}, Oldest: time.Now().Add(-2 * time.Hour), Now: time.Now()}
	f.decisions = []local.Decision{{Host: "old.corp", At: time.Now().Add(-time.Hour), Mode: "block"}}
	out, err := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{})
	require.NoError(t, err)
	require.Error(t, finishTest(e, f.m, out))
	require.Empty(t, out.LeftOut)
	body, _ := json.Marshal(out.Run.Egress)
	require.Contains(t, string(body), "old.corp")
}

// A moment later than the run itself is wrong, whoever wrote it.
func TestAfTest_AMomentAfterThisRunLeavesNothingOut(t *testing.T) {
	e := checkEnv(t, &bytes.Buffer{})
	later := time.Now().Add(time.Hour)
	require.NoError(t, lastrun.SaveLogStart(e.WorkDir, "shop-1", later, []string{"web-1"}))
	f := newFakeCopy("app/main.go")
	f.up = true
	f.copied = env.RunningCopy{Database: env.Same, Containers: []string{"web-1"}, Oldest: later.Add(time.Hour), Now: time.Now()}
	f.decisions = []local.Decision{{Host: "old.corp", At: time.Now().Add(-time.Hour), Mode: "block"}}
	out, err := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{})
	require.NoError(t, err)
	require.Empty(t, out.LeftOut)
}

// Without a place for the result there is still an answer.
func TestAfTest_AnswersWhenNoResultCanBeKept(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	require.NoError(t, os.WriteFile(filepath.Join(home, ".antifailure"), nil, 0o600))
	printed, out, err := afTest(t, context.Background(), newFakeCopy("app/main.go"), CheckOptions{})
	require.NoError(t, err)
	require.Equal(t, report.VerdictPass, out.Run.Verdict())
	require.Contains(t, printed, "af status cannot show this result later: no result was kept:")
	require.Contains(t, printed, out.Run.Answer().Says)
}

// The database of a copy that is up is kept only on proof.
func TestAfTest_KeepsADatabaseOnlyWhenItIsKnownToBeTheRightOne(t *testing.T) {
	for _, c := range []struct {
		name, path string
		database   env.Sameness
		fresh      bool
	}{
		{"code, made the same way", "app/main.go", env.Same, false},
		{"code, nobody knows", "app/main.go", env.Unknown, false},
		{"code, made another way", "app/main.go", env.Different, true},
		{"masking rules, already used", "masking.yaml", env.Same, false},
		{"masking rules, nobody knows", "masking.yaml", env.Unknown, true},
		{"a file no rule knows, nobody knows", "x.zzz", env.Unknown, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeCopy(c.path)
			f.up, f.copied = true, env.RunningCopy{Database: c.database}
			_, _, err := afTest(t, context.Background(), f, CheckOptions{})
			require.NoError(t, err)
			require.Equal(t, c.fresh, f.fresh)
		})
	}
}

func TestCheckChange_ReturnsTheReportOfAFailedChangeWithoutAnError(t *testing.T) {
	f := newFakeCopy("migrations/0002.sql")
	f.migration = lock()
	e := checkEnv(t, &bytes.Buffer{})
	out, err := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{})
	require.NoError(t, err)
	require.NoError(t, couldNotCheck(out))
	require.Equal(t, report.VerdictFail, out.Run.Verdict())
}

// The note comes with the results of the tasks. When there are none, the old copy is
// a likely reason, so the run still says it, and once.
func TestCheckChange_SaysThatTheRunnerIsOldWhenTheTasksDidNotRun(t *testing.T) {
	for _, c := range []struct {
		name, named string
		broken      bool
		want        int
	}{
		{"the runner broke", "", true, 1},
		{"the runner broke, and was named", "mine", true, 0},
		{"the tasks ran, and their report has it", "", false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeCopy("web/page.tsx")
			f.oldRunner = runnerpath.OldNote + ". It is old."
			if c.broken {
				f.testErr = errors.New("no answer")
			}
			e := checkEnv(t, &bytes.Buffer{})
			out, _ := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{Runner: c.named})
			got := 0
			for _, n := range out.Run.Notes {
				if n == f.oldRunner {
					got++
				}
			}
			require.Equal(t, c.want, got, out.Run.Notes)
		})
	}
}

// The copy and the checks around it take minutes, and none of them can open a page
// without the runner. So it is said before the copy is made, and the report says it too.
func TestCheckChange_SaysFirstThatThereIsNoRunner(t *testing.T) {
	for _, c := range []struct {
		name, named    string
		missing, tasks bool
		want           bool
	}{
		{"no runner", "", true, true, true},
		{"a runner", "", false, true, false},
		{"a runner that was named", "mine", true, true, false},
		{"nothing to open", "", true, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeCopy("web/page.tsx")
			f.noRunner, f.testErr = c.missing, errors.New("no answer")
			if !c.tasks {
				f.m.Workflows = nil
			}
			var printed bytes.Buffer
			before := ""
			f.starting = func() { before = printed.String() }
			e := checkEnv(t, &printed)
			out, _ := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{Runner: c.named})
			require.True(t, f.up)
			require.Equal(t, c.want, strings.Contains(before, "af runner install"), before)
			said := false
			for _, finding := range out.Run.Findings {
				if finding.Rule == ruleWorkflowsUnverified {
					said = said || strings.Contains(finding.Fix, "af runner install")
				}
			}
			require.Equal(t, c.want, said, out.Run.Findings)
		})
	}
}

// What stopped a run is printed and handed to an agent, and a database, a build
// or a container chose part of the words.
func TestNoErrorOfEitherCommandCarriesASecret(t *testing.T) {
	const secret = "hunter2-hunter2-hunter2"
	coded := func() error {
		return aferrors.Wrap(fmt.Errorf("dial with %s: %w", secret, os.ErrPermission), aferrors.AFRUN040, "detail", "the build said "+secret)
	}
	for name, arrange := range map[string]func(*fakeCopy, context.CancelCauseFunc){
		"the copy does not start": func(f *fakeCopy, _ context.CancelCauseFunc) { f.upErr = coded() },
		"the runner breaks":       func(f *fakeCopy, _ context.CancelCauseFunc) { f.testErr = coded() },
		"the checks do not run":   func(f *fakeCopy, _ context.CancelCauseFunc) { f.checksErr = coded() },
		"it is stopped": func(f *fakeCopy, stop context.CancelCauseFunc) {
			f.during = func() { stop(coded()) }
		},
	} {
		for _, command := range []string{"af test", "af ci"} {
			for _, format := range []Format{FormatText, FormatJSON} {
				t.Run(name+", "+command+", "+string(format), func(t *testing.T) {
					ctx, stop := context.WithCancelCause(context.Background())
					defer stop(nil)
					f := newFakeCopy("app/main.go")
					f.m.Checks = []schema.Check{{Name: "lint"}}
					arrange(f, stop)
					var printed bytes.Buffer
					e := checkEnv(t, &printed)
					e.Out.Format, e.Out.Verbose = format, true
					e.Redactor.Register(secret)
					var err error
					if command == "af ci" {
						out := runChangeCheck(ctx, e, f, f.m, checkOptions{command: command, plan: everything(f.m, false),
							throwaway: true, fresh: true, oneAtATime: true, report: func(r report.Run) { writeReport(e, r, "", "") }})
						err = ciEnd(e, out)
					} else {
						out, tErr := testCopy(ctx, e, f, f.m, e.WorkDir, CheckOptions{})
						require.NoError(t, tErr)
						err = finishTest(e, f.m, out)
						// What CheckChange hands to an agent.
						body, jErr := json.Marshal(reportFor(out))
						require.NoError(t, jErr)
						require.NotContains(t, string(body), secret)
						stopped := couldNotCheck(out)
						require.Error(t, stopped)
						require.NotContains(t, stopped.Error(), secret)
						require.ErrorIs(t, stopped, os.ErrPermission, "what kind it is can still be asked")
						require.Equal(t, aferrors.ExitCodeOf(coded()), aferrors.ExitCodeOf(stopped))
					}
					// What the command line prints for it.
					if err != nil {
						e.Out.Error(err)
						require.NoError(t, e.Out.JSON(ErrorDocument(err)))
					}
					require.NotContains(t, printed.String(), secret)
				})
			}
		}
	}
}

// What is said, kept and never shown.

func TestAfTest_SaysWhichServicesGotNewCode(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.up, f.before, f.after = true, "old", "new"
	printed, out, err := afTest(t, context.Background(), f, CheckOptions{})
	require.NoError(t, err)
	require.Equal(t, []string{"web"}, out.Replaced)
	require.Contains(t, printed, "Restarted web, because the code or its settings changed.")

	f.after = "old"
	printed, out, err = afTest(t, context.Background(), f, CheckOptions{})
	require.NoError(t, err)
	require.Empty(t, out.Replaced)
	require.NotContains(t, printed, "Restarted")

	f.up, f.after = false, "new"
	printed, _, err = afTest(t, context.Background(), f, CheckOptions{})
	require.NoError(t, err)
	require.NotContains(t, printed, "Restarted", "a copy that was not up has nothing to restart")
}

func TestReportFor_NamesTheCopyThatIsStillUp(t *testing.T) {
	f := newFakeCopy("app/main.go")
	_, out, err := afTest(t, context.Background(), f, CheckOptions{})
	require.NoError(t, err)
	run := reportFor(out)
	require.Equal(t, "shop-1", run.Environment)
	require.Nil(t, run.Cleanup)
	require.Empty(t, run.Skipped)
}

// Every step fails, and every error quotes a password the run knows.
func TestRunChangeCheck_NoErrorCarriesASecretIntoTheReport(t *testing.T) {
	const secret = "hunter2-hunter2-hunter2"
	for name, during := range map[string]bool{"load after the workflows": false, "load with them": true} {
		t.Run(name, func(t *testing.T) {
			f := newFakeCopy("antifailure.yaml")
			f.up, f.secret, f.testErr = true, secret, errors.New("runner "+secret)
			f.m.Checks = []schema.Check{{Name: "lint"}}
			f.m.Load = &schema.Load{Enabled: true, DuringAgents: during}
			f.m.Chaos = &schema.Chaos{Enabled: true}
			f.m.Explore = &schema.Explore{Enabled: true, Goals: []schema.Goal{{Name: "look"}}}
			f.m.Security = &schema.Security{Access: &schema.SecurityAccess{Objects: []schema.AccessObject{{}}}}
			var printed bytes.Buffer
			e := checkEnv(t, &printed)
			e.Redactor.Register(secret)
			out, err := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{})
			require.NoError(t, err)
			for _, asked := range []string{"running copy", "masking", "workflows", "migrations", "load", "faults"} {
				require.True(t, f.didIt(asked), asked)
			}
			body, err := json.Marshal(out.Run)
			require.NoError(t, err)
			require.NotContains(t, string(body), secret)
			require.NotContains(t, printed.String(), secret)
			// Each of them is still said, without the secret.
			for _, said := range []string{"running copy", "checks", "masking", "migrations", "load", "faults", "decisions", "access", "explore"} {
				require.Contains(t, string(body), said+" [", said)
			}
		})
	}
}

// What a page, a command and a database said is printed too.
func TestAfTest_PrintsNoSecret(t *testing.T) {
	const secret = "hunter2-hunter2-hunter2"
	for _, format := range []Format{FormatText, FormatJSON} {
		f := newFakeCopy("app/main.go")
		f.results[1].Outcome.Verdict = report.VerdictFail
		f.results[1].Outcome.Detail = "the page said " + secret
		f.m.Checks = []schema.Check{{Name: "lint"}}
		f.checkSays = "exited 1: " + secret
		var printed bytes.Buffer
		e := checkEnv(t, &printed)
		e.Out.Format = format
		e.Redactor.Register(secret)
		out, err := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{})
		require.NoError(t, err)
		require.Error(t, finishTest(e, f.m, out))
		require.NotContains(t, printed.String(), secret)
		require.Contains(t, printed.String(), "the page said [")
		require.Contains(t, printed.String(), "exited 1: [")
		require.Contains(t, printed.String(), "pay", "the row is still there")
		kept, err := lastrun.Load(e.WorkDir, "shop-1")
		require.NoError(t, err)
		require.Equal(t, out.Run.Workflows, kept.Run.Workflows)
		require.NotContains(t, fmt.Sprintf("%+v", kept), secret)
	}
}

func TestTheLastFinishedCheckIsKept(t *testing.T) {
	kept := func(t *testing.T, e *Env) (lastrun.Record, error) {
		t.Helper()
		return lastrun.Load(projectRoot(e), "shop-1")
	}
	var quiet bytes.Buffer
	e := checkEnv(t, &quiet)
	ctx := context.Background()
	run := func(ctx context.Context, f *fakeCopy, opts CheckOptions) {
		t.Helper()
		out, err := testCopy(ctx, e, f, f.m, e.WorkDir, opts)
		require.NoError(t, err)
		_ = finishTest(e, f.m, out)
	}
	f := newFakeCopy("migrations/0002.sql")
	f.migration = lock()
	run(ctx, f, CheckOptions{})
	first, err := kept(t, e)
	require.NoError(t, err)
	require.Equal(t, "af test", first.Command)
	require.True(t, first.Up)
	require.Equal(t, lock()[0].Rule, first.Run.Findings[0].Rule)
	require.NotEmpty(t, first.NotNeeded)

	unchanged := func(why string) {
		t.Helper()
		now, err := kept(t, e)
		require.NoError(t, err)
		require.Equal(t, first, now, why)
	}
	run(ctx, newFakeCopy("app/main.go"), CheckOptions{Only: []string{"pay"}})
	unchanged("one workflow does not answer for the change")
	broken := newFakeCopy("app/main.go")
	broken.upErr = errors.New("no image")
	run(ctx, broken, CheckOptions{})
	unchanged("a copy that did not start answers nothing")
	stopped, cancel := context.WithCancel(ctx)
	cut := newFakeCopy("app/main.go")
	cut.during = cancel
	run(stopped, cut, CheckOptions{})
	unchanged("a run cut short answers nothing")

	ci := newFakeCopy("app/main.go")
	runChangeCheck(ctx, e, ci, ci.m, checkOptions{command: "af ci", plan: everything(ci.m, false), throwaway: true, oneAtATime: true})
	now, err := kept(t, e)
	require.NoError(t, err)
	require.Equal(t, "af ci", now.Command)
	require.False(t, now.Up, "af ci removed it")
}

// The help says what the check looks at. Each line is asked for the step behind
// it, in a run of everything.
func TestCheckedParts_EveryLineOfTheHelpIsAStepThatRuns(t *testing.T) {
	f := newFakeCopy("antifailure.yaml")
	f.m.Security = &schema.Security{Access: &schema.SecurityAccess{Objects: []schema.AccessObject{{}}}}
	_, _, err := afTest(t, context.Background(), f, CheckOptions{})
	require.NoError(t, err)
	var families []string
	for _, one := range securityFamilies().Families() {
		families = append(families, one.Name())
	}
	steps := append(slices.Clone(f.calls), f.reads...)
	require.NotEmpty(t, checkedParts)
	for _, p := range checkedParts {
		require.True(t, p.ran(steps, families), "the help promises %q and no step does it", p.says)
		require.Contains(t, checkedList(), "- "+p.says)
		require.False(t, p.ran(nil, nil), "%q has to be able to say no", p.says)
	}
	// The other direction. Six of the seven security checks once ran without a line,
	// so a reader who asked about injection was told that nothing checks it.
	for _, name := range families {
		others := slices.DeleteFunc(slices.Clone(families), func(f string) bool { return f == name })
		require.True(t, slices.ContainsFunc(checkedParts, func(p checkedPart) bool {
			return p.ran(steps, families) && !p.ran(steps, others)
		}), "the check runs %s and no line of the help says so", name)
	}
}

func TestSavedInvariantEvidence(t *testing.T) {
	e := checkEnv(t, &bytes.Buffer{})
	out := &checked{Run: report.Run{Environment: "shop-1", Invariants: []report.Invariant{{Name: "unowned", Description: "privatewords", Rows: [][]string{{"privatecell"}}}}}}
	for _, ci := range []string{"0", "1"} {
		e.Getenv = func(k string) string {
			if k == "CI" {
				return ci
			}
			return ""
		}
		keepResult(e, e.WorkDir, "", checkOptions{command: "af ci"}, out)
		saved, err := lastrun.Load(e.WorkDir, "shop-1")
		require.NoError(t, err)
		require.Equal(t, "shop-1", saved.Run.Environment)
		if ci == "1" {
			require.NotContains(t, fmt.Sprintf("%+v", saved.Run), "private")
			require.Equal(t, 1, saved.Run.Invariants[0].WithheldRows)
		} else {
			require.Equal(t, out.Run.Invariants, saved.Run.Invariants)
		}
	}
}

// af test --only uses the copy as it is, so a pass can be about older code.
func TestAfTest_OnlySaysWhenTheCopyIsOlderThanTheCode(t *testing.T) {
	run := func(older []string, err error) (string, *checked, []string) {
		f := newFakeCopy("app/main.go")
		f.up, f.older, f.olderErr = true, older, err
		f.results = []env.WorkflowResult{passing("pay")}
		printed, out, runErr := afTest(t, context.Background(), f, CheckOptions{Only: []string{"pay"}})
		require.NoError(t, runErr)
		return printed, out, f.calls
	}
	printed, out, calls := run([]string{"web"}, nil)
	require.Contains(t, printed, "older than the code on disk (web changed since)")
	require.Contains(t, strings.Join(out.Run.Notes, "\n"), "af up")
	require.Equal(t, []string{"status", "workflows"}, calls, "nothing is rebuilt")

	printed, _, _ = run(nil, errors.New("no label"))
	require.Contains(t, printed, "Cannot tell")
	printed, out, _ = run(nil, nil)
	require.NotContains(t, printed, "on disk")
	require.Empty(t, out.Run.Notes)
}

func TestOptionalPartInBothChecks(t *testing.T) {
	const note = "library did not start: missing file"
	first, second := newFakeCopy("app.js"), newFakeCopy("app.js")
	for _, f := range []*fakeCopy{first, second} {
		f.extraServices = []provider.RunningService{{Name: "library", State: provider.NotStarted, Detail: "missing file"}}
	}
	printed, out, err := afTest(t, t.Context(), first, CheckOptions{})
	require.NoError(t, err)
	require.Contains(t, printed, note)
	ci, err := afCI(t, t.Context(), second)
	require.NoError(t, err)
	for _, run := range []report.Run{out.Run, ci.Run} {
		require.Contains(t, run.Notes, note)
		_, gaps, ok := strings.Cut(run.Markdown(), "Could not be checked")
		require.True(t, ok)
		require.Contains(t, gaps, note)
	}
}

func TestCI_HoldsTheCopyAndSaysThatItsDatabaseIsNotNew(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.notNew = "This run did not start with a new database."
	held := false
	f.during = func() { held = f.inUse }
	out, _ := afCI(t, t.Context(), f)
	require.True(t, held)
	require.False(t, f.inUse)
	require.Contains(t, out.Run.Markdown(), "**The database was not new.** This run did not start with a new database.")

	f = newFakeCopy("app/main.go")
	out, _ = afCI(t, t.Context(), f)
	require.NotContains(t, out.Run.Markdown(), "was not new")
}

// A host refused in an application nobody changed was refused before, too.
func TestAfTest_ARefusedHostWithNothingChangedStopsNobody(t *testing.T) {
	for _, unchanged := range []bool{true, false} {
		e := checkEnv(t, &bytes.Buffer{})
		f := newFakeCopy("app/main.go")
		f.unchanged = unchanged
		f.decisions = []local.Decision{{Host: "feeds.corp", At: time.Now().Add(time.Minute), Mode: "block"}}
		out, err := testCopy(context.Background(), e, f, f.m, e.WorkDir, CheckOptions{})
		require.NoError(t, err)
		var levels []report.Level
		for _, found := range out.Run.Findings {
			if found.Rule == egress.RuleSurprise {
				levels = append(levels, found.Level)
			}
		}
		want := report.LevelFail
		if unchanged {
			want = report.LevelWarn
		}
		require.Equal(t, []report.Level{want}, levels, "unchanged: %v", unchanged)
	}
}

func TestAfCI_ServiceWithoutDatabase(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.m.Database, f.m.Invariants = &schema.Database{Provider: schema.DBNone}, nil
	f.m.Load = &schema.Load{Enabled: true}
	f.m.Checks = []schema.Check{{Name: "lint"}}
	out, err := afCI(t, t.Context(), f)
	require.NoError(t, err)
	require.Equal(t, []string{"up", "workflows", "check lint", "load", "interface", "faults", "down"}, f.calls)
	require.NotContains(t, f.reads, "query counts")
	require.Nil(t, out.Run.Verification)
	require.Nil(t, out.Run.Migration)
	require.Empty(t, out.Run.Golden)
	require.NotContains(t, out.Run.Markdown(), "passed the scan")
	p := planForChange(f.m, nil, nil)
	require.True(t, p.App)
	require.False(t, p.Masking || p.Migration || p.NewDatabase)
	profile := change.Analyze(change.Options{Manifest: f.m})
	require.NotContains(t, profile.Runnable(), change.CheckMasking)
	require.NotContains(t, profile.Runnable(), change.CheckMigration)
}

func TestLastDialogBlocksBothCommandsBesideAPass(t *testing.T) {
	for _, tc := range []struct {
		cause string
		level schema.PolicyLevel
		fail  bool
	}{
		{"dialog-blocked", "", true},
		{"dialog-blocked", schema.PolicyWarn, false},
		{"dialog-blocked", schema.PolicyIgnore, false},
		{"runner-failure", "", false},
	} {
		t.Run(tc.cause+"/"+string(tc.level), func(t *testing.T) {
			forTest, forCI := newFakeCopy("app.js"), newFakeCopy("app.js")
			for _, f := range []*fakeCopy{forTest, forCI} {
				f.m.Policy = &schema.Policy{Unevaluated: tc.level}
				f.results[1].Outcome.Verdict = report.VerdictBlocked
				f.results[1].Outcome.Cause = tc.cause
			}
			_, _, testErr := afTest(t, context.Background(), forTest, CheckOptions{})
			ci, ciErr := afCI(t, context.Background(), forCI)
			require.Equal(t, report.VerdictBlocked, ci.Run.Workflows[1].Verdict)
			for _, err := range []error{testErr, ciErr} {
				if tc.fail {
					require.Equal(t, aferrors.ExitInterruptedClean, exitOf(err))
				} else {
					require.NoError(t, err)
				}
			}
		})
	}
}

func TestDecisionsUseTheCopyNotJustTheDiff(t *testing.T) {
	for _, tc := range []struct {
		method        string
		status        int
		broken, query bool
	}{
		{"GET", 200, false, false}, {"POST", 200, false, true}, {"GET", 503, false, true}, {"GET", 200, true, true},
	} {
		f := newFakeCopy("app/main.go")
		f.results[0].Requests = []env.ObservedRequest{{Method: tc.method, Path: "/private-value"}}
		if tc.status >= 500 {
			f.results[0].ServerErrors = []env.ServerError{{Page: "/private-value", Status: tc.status}}
		}
		f.asked.Invariants = []env.InvariantResult{{Name: "saved", Held: !tc.broken}}
		_, out, err := afTest(t, t.Context(), f, CheckOptions{})
		if tc.broken {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
		require.Equal(t, tc.query, f.didIt("queries"))
		require.False(t, f.didIt("migrations"))
		require.Equal(t, "change", out.Run.Scope)
		require.NotContains(t, fmt.Sprint(out.Run.Decisions), "private-value")
	}
}

func TestFeatureSelectsTasksAndChecksButDoesNotAnswerForTheChange(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.m.Workflows = []schema.Workflow{{Name: "profile-save"}, {Name: "profiles"}}
	f.m.TerminalWorkflows = []schema.TerminalWorkflow{{Name: "profile-read"}}
	f.m.Checks = []schema.Check{{Name: "profile-format"}, {Name: "calendar"}}
	f.results = []env.WorkflowResult{passing("profile-save"), passing("profile-read")}
	printed, out, err := afTest(t, t.Context(), f, CheckOptions{Scope: "feature:profile"})
	require.NoError(t, err)
	require.Equal(t, []string{"profile-save", "profile-read", "profile-format"}, f.seenOnly)
	require.Equal(t, "profile", f.seenTest.Feature)
	require.True(t, f.didIt("check profile-format"))
	require.False(t, f.didIt("check calendar"))
	require.False(t, answered(out))
	require.NotContains(t, printed, "eady to merge")
	for _, opts := range []CheckOptions{{Scope: "feature:"}, {Scope: "feature:none"}, {Scope: "other"}, {Scope: "app", Only: []string{"profiles"}}} {
		f.calls = nil
		_, _, err = afTest(t, t.Context(), f, opts)
		require.Error(t, err)
		require.Empty(t, f.calls)
	}
}

func TestFeatureRequiresEvidenceForSharedMigrations(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		f := newFakeCopy("app/main.go")
		f.m.Database.Migrations = &schema.Migrations{Dir: "db/revisions"}
		f.m.Insights = &schema.Insights{MigrationRehearsal: &enabled}
		f.results = []env.WorkflowResult{passing("pay")}
		// The fake database returns no rehearsal evidence even when asked.
		printed, out, err := afTest(t, t.Context(), f, CheckOptions{Scope: "feature:pay"})
		require.Error(t, err)
		require.Equal(t, report.VerdictBlocked, out.Run.Verdict())
		require.Contains(t, printed, "migrations were not verified")
		require.Equal(t, enabled, f.didIt("migrations"))
		require.False(t, f.didIt("masking") || f.didIt("load"))
	}
}

func TestWholeApplicationKeepsEveryCheck(t *testing.T) {
	f := newFakeCopy("app/style.css")
	f.m.Load = &schema.Load{}
	_, out, err := afTest(t, t.Context(), f, CheckOptions{Scope: "app"})
	require.NoError(t, err)
	require.Equal(t, "app", out.Run.Scope)
	require.True(t, f.didIt("migrations"))
	require.True(t, f.didIt("masking"))
	require.True(t, f.didIt("workflows"))
	require.False(t, f.didIt("load"))
}

func TestChecksOnlyRejectsAnEmptySelection(t *testing.T) {
	m := &schema.Manifest{Checks: []schema.Check{{Name: "profile-save", Command: "echo"}}}
	require.True(t, m.ChecksOnly())
	for _, opts := range []CheckOptions{{Only: []string{"profile"}}, {Scope: "feature:profiles"}} {
		_, err := scopePlan(m, opts)
		require.Error(t, err)
	}
	p, err := scopePlan(m, CheckOptions{Scope: "feature:profile"})
	require.NoError(t, err)
	require.Equal(t, []string{"profile-save"}, p.Checks)
}

func TestCopyDecidesWhetherToMeasureTraffic(t *testing.T) {
	m := &schema.Manifest{Checks: []schema.Check{{Name: "format", Inputs: []string{"src/**"}}}}
	tree := runTree{checkPlan{AutomaticLoad: true}, &report.Run{}, m}
	next := tree.afterTasks(&env.TestReport{Invariants: []env.InvariantResult{{Error: "connection closed"}}}, false)
	require.NotEmpty(t, next.skipTraffic)
	require.True(t, next.fresh)
	require.Empty(t, tree.afterTasks(&env.TestReport{}, false).skipTraffic)
	require.Empty(t, tree.afterTasks(&env.TestReport{Results: []env.WorkflowResult{{Requests: []env.ObservedRequest{{Method: "POST"}}}}}, false).skipTraffic)
}

// A goal whose words no page showed leads to more evidence. It is no doubt about the
// app, so the traffic comparison stays, with or without written tasks beside it.
func TestAGoalNobodySawLeavesTheTrafficComparison(t *testing.T) {
	x := explore.Exploration{Name: "shop", Goal: "see the receipt", Visited: []string{"/"}}
	x.Outcome.Verdict = report.VerdictPass
	x.Evidence.Trace = "trace"
	for _, r := range []*env.TestReport{nil, {}} {
		run := &report.Run{Exploration: &report.Exploration{Declared: []string{"shop"}, Results: []explore.Exploration{x}}}
		m := &schema.Manifest{Checks: []schema.Check{{Name: "format", Inputs: []string{"src/**"}}}}
		tree := runTree{checkPlan{AutomaticLoad: true}, run, m}
		next := tree.afterTasks(r, false)
		require.Empty(t, next.skipTraffic)
		require.True(t, next.fresh)
		run.Exploration.Results[0].Evidence.Trace = ""
		require.Equal(t, "an exploration did not finish", tree.afterTasks(r, false).skipTraffic)
		run.Exploration.Results[0].Evidence.Trace = "trace"
	}
}

func TestFeatureRefreshesChangedServices(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.up = true
	f.older = []string{"web"}
	f.results = []env.WorkflowResult{passing("pay")}
	_, _, err := afTest(t, t.Context(), f, CheckOptions{Scope: "feature:pay"})
	require.NoError(t, err)
	require.True(t, f.didIt("up"))
}

func TestOrderReasonsUseOnlyPositionsAndKnownRanks(t *testing.T) {
	results := []env.WorkflowResult{passing("private-name"), passing("private-confirm"), passing("private-recover")}
	results[0].ServerErrors = []env.ServerError{{Page: "/private-path", Status: 503}}
	results[1].Scheduling = &env.TaskSchedule{Start: 3, Rank: 4}
	results[2].Scheduling = &env.TaskSchedule{Start: 2, Rank: 0}
	tree := runTree{run: &report.Run{}}
	tree.explainOrder(results)
	require.Len(t, tree.run.Decisions, 2)
	require.Equal(t, "Start task 3 in position 2", tree.run.Decisions[0].Action)
	require.Contains(t, tree.run.Decisions[0].Why, "server error")
	require.NotContains(t, tree.run.Comment(), "private")
	require.NotContains(t, fmt.Sprint(tree.run.Decisions), "private")
	results[2].Scheduling.Rank = 100
	results[1].Scheduling = &env.TaskSchedule{Start: 2, Rank: 2}
	tree.run.Decisions = nil
	tree.explainOrder(results)
	require.Len(t, tree.run.Decisions, 1)
	require.Contains(t, tree.run.Decisions[0].Why, "visited")
	require.Contains(t, tree.run.Decisions[0].Why, "before this group")
}

func TestCIUsesChangePriorityWithoutDroppingChecks(t *testing.T) {
	copyForProfile := func() *fakeCopy {
		f := newFakeCopy("app/profile.go")
		f.m.Workflows = []schema.Workflow{
			{Name: "calendar", Independent: true, StartPath: "/calendar"},
			{Name: "profile", Independent: true, StartPath: "/profile?tab=settings"},
			{Name: "dependent", StartPath: "/profile"},
		}
		f.results = []env.WorkflowResult{passing("calendar"), passing("profile"), passing("dependent")}
		return f
	}
	local := copyForProfile()
	_, _, err := afTest(t, t.Context(), local, CheckOptions{})
	require.NoError(t, err)
	require.Equal(t, []string{"profile"}, local.seenTest.Priority)

	for _, missingBase := range []bool{false, true} {
		f := copyForProfile()
		if missingBase {
			f.changeErr = errors.New("no base ref")
		}
		out, err := afCI(t, t.Context(), f)
		require.NoError(t, err)
		if missingBase {
			require.Empty(t, f.seenTest.Priority)
		} else {
			require.Equal(t, local.seenTest.Priority, f.seenTest.Priority)
		}
		require.Empty(t, f.seenTest.Only)
		require.Equal(t, "app", out.Run.Scope)
		require.True(t, f.didIt("masking"))
		require.True(t, f.didIt("migrations"))
	}
}

func TestCIUsesTaskResultsBeforeChecksAndTraffic(t *testing.T) {
	for _, failure := range []bool{false, true} {
		f := newFakeCopy("app/profile.go")
		f.m.Checks = []schema.Check{{Name: "format", Inputs: []string{"app/**"}}}
		if failure {
			f.results[0].ServerErrors = []env.ServerError{{Page: "/private-value", Status: 503}}
		}
		out, files, err := ciReport(t, checkEnv(t, &bytes.Buffer{}), f)
		if !failure {
			require.NoError(t, err)
		}
		require.True(t, f.didIt("check format"))
		require.Equal(t, failure, f.checksFresh)
		for _, name := range []string{"comment", "report.json"} {
			require.Equal(t, failure, strings.Contains(files[name], "Run checks without using saved passes"), name)
		}
		require.Equal(t, failure, slices.ContainsFunc(out.Plan.Skipped, func(s skippedPart) bool {
			return s.Check == "traffic" && s.Why == "the app returned a server error"
		}))
		require.NotContains(t, fmt.Sprint(out.Run.Decisions), "private-value")
	}
}

func TestJourneyScopeAndDatabaseDecisions(t *testing.T) {
	for _, up := range []bool{false, true} {
		f := newFakeCopy("app/main.go")
		f.up = up
		_, _, err := afTest(t, t.Context(), f, CheckOptions{Scope: "app"})
		require.NoError(t, err)
		require.Equal(t, !up, f.seenTest.Alternatives)
	}
	for _, status := range []int{200, 503, 0} {
		f := newFakeCopy("app/main.go")
		run := &report.Run{}
		tree := runTree{manifest: f.m, run: run, plan: checkPlan{AutomaticLoad: true}}
		next := tree.afterTasks(&env.TestReport{Journeys: []env.Journey{{Task: 1, Status: 200}, {Task: 1, Parent: 1, Status: status}}}, false)
		require.Equal(t, status != 200, next.queries)
		require.Equal(t, status != 200, next.skipTraffic != "")
		require.Contains(t, run.Decisions[1].Why, "alternative 1")
	}
}

func TestRecordNamedRecovery(t *testing.T) {
	tree := runTree{checkPlan{}, &report.Run{}, &schema.Manifest{}}
	tree.afterTasks(&env.TestReport{Results: []env.WorkflowResult{{Steps: []string{"private", "A named recovery action followed a new application error."}}}}, false)
	require.Contains(t, tree.run.Decisions, report.Decision{Action: "Task 1 attempted recovery", Why: "a new application error appeared before the named recovery action"})
	require.NotContains(t, fmt.Sprint(tree.run.Decisions), "private")
}

func TestAlternativeReasonIdentifiesViewWithoutAddress(t *testing.T) {
	reason := func(path string) string {
		f := newFakeCopy("app/main.go")
		run := &report.Run{}
		tree := runTree{manifest: f.m, run: run}
		id := fmt.Sprintf("%x", sha256.Sum256([]byte(path)))
		tree.afterTasks(&env.TestReport{Journeys: []env.Journey{{Task: 1, Status: 200, Destination: id}}}, false)
		require.Equal(t, "the task offered another named view, destination "+id, run.Decisions[0].Why)
		return run.Decisions[0].Why
	}
	require.NotEqual(t, reason("/maps"), reason("/places"))
}
