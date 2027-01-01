package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// af setup takes a repository from nothing to a passing af test in one run.
//
// It composes the commands that already exist rather than copying their logic:
// the state of every step comes from the same functions af start reads, the
// draft is af init, the golden is af golden refresh, and the environment and
// the workflows are af up and af test. What it adds is the order, the questions
// asked once with a safe default, the values that must never be printed, and one
// screen at the end that says what works, what was assumed and what is not
// covered.
//
// It is resumable because nothing is recorded. Every step looks at the machine
// first and skips what is already true, so a run that stopped at the golden
// starts at the golden the next time, and a run that finished does not redo the
// draft, the secrets or the golden. The workflows run every time, because they
// are cheap and they are the proof.

// Step names, in the order a run takes them. The plan and the tests refer to
// them by these names.
const (
	stepNameMachine     = "this machine"
	stepNameRunner      = "the agent runner"
	stepNameManifest    = "the manifest"
	stepNameDatabase    = "the database"
	stepNameValues      = "values the application needs"
	stepNameMasking     = "masking rules"
	stepNameGolden      = "a masked copy"
	stepNameEnvironment = "the environment"
	stepNameWorkflows   = "workflows"
)

// Step states as they are printed and as JSON reports them.
const (
	stepOK      = "ok"
	stepDone    = "already done"
	stepSkipped = "skipped"
	stepNeeds   = "needs you"
	stepFailed  = "failed"
)

// setupOptions are the flags of af setup.
type setupOptions struct {
	yes         bool
	answersFile string
	answerFlags []string
	plan        bool
	skipTest    bool
	down        bool
	branch      string
}

func newSetupCommand(e *Env) *cobra.Command {
	var opts setupOptions
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Go from a new project to your first test run, step by step",
		Long: strings.TrimSpace(`
Does the whole first run. It checks this machine, installs the test runner,
writes antifailure.yaml and asks about your database. It then chooses rules to
replace personal details, makes the safe database copy, starts an app copy and
runs your tests.

You can stop and run it again. It skips the steps that are already done. Secrets
it makes for you are random and never printed. Secrets only you have, such as a
provider key, are asked for without being shown.

Without access to production, answer no and give a command that creates your
tables and fills them with test data. It is saved as database.seed. Without a
terminal, pass it with --answer. If production is named but has no value here,
setup uses a masked copy that is already on this machine.

--yes accepts the default for every question that has one. If a question has no
default, or a column needs a decision about personal details, it stops and prints
the --answer line to use. You can also put answers in a file with --answers.
Secrets are refused in answers, so set those as environment variables.

Exits 0 when every step is done and no task (workflows in antifailure.yaml)
failed. Exits 3 when it needs something from you, and lists what. Exits 8 when
a task failed.
`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSetup(cmd.Context(), e, opts, realSetupDeps(e, opts.branch))
		},
	}
	cmd.Flags().BoolVar(&opts.yes, "yes", false,
		"Accept the default for every question that has one. A question with no default stops the run")
	cmd.Flags().StringVar(&opts.answersFile, "answers", "",
		"Read answers from a YAML or JSON file")
	cmd.Flags().StringArrayVar(&opts.answerFlags, "answer", nil,
		"Answer one question as key=value. Repeatable. Wins over --answers")
	cmd.Flags().BoolVar(&opts.plan, "plan", false,
		"Print the steps and what was found. Runs nothing and writes nothing")
	cmd.Flags().BoolVar(&opts.skipTest, "skip-test", false,
		"Stop once the app copy is running, without running the tests")
	cmd.Flags().BoolVar(&opts.down, "down", false,
		"Delete the app copy at the end (default: leave it running)")
	cmd.Flags().StringVar(&opts.branch, "branch", "",
		"Git branch to set up (default: the current branch)")
	return cmd
}

// runSetup is the command's body, separated from the cobra wiring so the tests
// can run it with fakes in place of every step that touches the outside world.
func runSetup(ctx context.Context, e *Env, opts setupOptions, deps setupDeps) error {
	answers, err := collectSetupAnswers(opts)
	if err != nil {
		return &usageError{err: err}
	}
	// A plan writes nothing, so it is allowed on a pull request fork; a run is
	// the same gate af up and af test apply.
	if fork := forkGate(e); fork.Refused && !opts.plan {
		return refuseFork(fork)
	}
	stages := deps.probe(ctx)
	if opts.plan {
		return renderSetupPlan(e, stages, opts)
	}
	r := newSetupRun(e, opts, answers, deps, stages)
	return r.execute(ctx)
}

// setupRun is one pass through the steps and everything it learned on the way.
type setupRun struct {
	e       *Env
	opts    setupOptions
	answers map[string]string
	deps    setupDeps
	stages  []stage

	steps []setupStepRecord
	// needs is what the person has to do before the run can continue, one line
	// each. A run with any stops with exit 3.
	needs []string
	// overlay holds the values typed at a hidden prompt. It is read through
	// e.Getenv, so every orchestrator built after the prompt sees the value, and
	// it is never written to disk or printed.
	overlay map[string]string

	generated   []string
	kept        []string
	initOut     *initOutcome
	maskWritten *maskingWritten
	goldenInfo  *goldenSummary
	upInfo      *upSummary
	// alreadyUp describes an environment this run found whole and left alone.
	alreadyUp string
	// copyHere is the masked copy this run goes on with, because the login for
	// production has no value here.
	copyHere *provider.GoldenVersion
	// seedSaved is that this run wrote database.seed.
	seedSaved bool
	report    *env.TestReport
	downed    bool
	exit      aferrors.ExitCode
}

// setupStepRecord is one finished step, for the summary and the JSON document.
type setupStepRecord struct {
	name    string
	state   string
	seconds int
	detail  string
}

// setupOutcome is what one step returns. notes are printed under its line.
type setupOutcome struct {
	state  string
	detail string
	notes  []string
	needs  []string
}

func newSetupRun(e *Env, opts setupOptions, answers map[string]string, deps setupDeps, stages []stage) *setupRun {
	r := &setupRun{
		e: e, opts: opts, answers: answers, deps: deps, stages: stages,
		overlay: map[string]string{},
	}
	base := e.Getenv
	if base == nil {
		base = func(string) string { return "" }
	}
	e.Getenv = func(name string) string {
		if v, ok := r.overlay[name]; ok {
			return v
		}
		return base(name)
	}
	return r
}

// stage returns what the probe observed for the named rung. A rung the probe did
// not report is unchecked, never done.
func (r *setupRun) stage(name string) stage {
	for _, s := range r.stages {
		if s.name == name {
			return s
		}
	}
	return stage{name: name, state: StageUnchecked, detail: "not checked"}
}

func (r *setupRun) execute(ctx context.Context) error {
	err := r.runSteps(ctx)
	// Not after a stop that needs the person: nothing was brought up, so there is
	// nothing to remove, and af down would fail on the manifest that is not
	// there yet and bury the real reason the run stopped.
	if err == nil && r.opts.down && len(r.needs) == 0 {
		err = r.tearDown(ctx)
	}
	return r.finish(err)
}

// stepDef is one named step and the function that does it.
type stepDef struct {
	name string
	run  func(context.Context) (setupOutcome, error)
}

func (r *setupRun) stepList() []stepDef {
	return []stepDef{
		{stepNameMachine, r.machine},
		{stepNameRunner, r.runner},
		{stepNameManifest, r.manifest},
		{stepNameDatabase, r.database},
		{stepNameValues, r.values},
		{stepNameMasking, r.masking},
		{stepNameGolden, r.golden},
		{stepNameEnvironment, r.environment},
		{stepNameWorkflows, r.workflows},
	}
}

// runSteps stops at the first step that needs the person or fails.
func (r *setupRun) runSteps(ctx context.Context) error {
	for _, s := range r.stepList() {
		stop, err := r.step(ctx, s.name, s.run)
		if err != nil || stop {
			return err
		}
	}
	return nil
}

// step times one step, records it, prints its line, and reports whether the run
// must stop. The clock is the Env's so a test can fake the seconds.
func (r *setupRun) step(ctx context.Context, name string, run func(context.Context) (setupOutcome, error)) (bool, error) {
	start := r.e.Clock.Now()
	out, err := run(ctx)
	secs := int(r.e.Clock.Since(start) / time.Second)
	if err != nil {
		r.steps = append(r.steps, setupStepRecord{name: name, state: stepFailed, seconds: secs, detail: err.Error()})
		return true, err
	}
	r.steps = append(r.steps, setupStepRecord{name: name, state: out.state, seconds: secs, detail: out.detail})
	r.printStep(name, out, secs)
	if len(out.needs) > 0 {
		r.needs = append(r.needs, out.needs...)
		return true, nil
	}
	return false, nil
}

func (r *setupRun) printStep(name string, out setupOutcome, secs int) {
	symbol := SymbolOK
	detail := out.detail
	switch out.state {
	case stepDone:
		detail = "already done: " + out.detail
	case stepSkipped:
		symbol = SymbolSkip
	case stepNeeds:
		symbol = SymbolPending
	case stepFailed:
		symbol = SymbolFail
	}
	r.e.Out.Status(symbol, name, fmt.Sprintf("%s   (%ds)", detail, secs))
	for _, n := range out.notes {
		r.e.Out.Printf("      %s\n", r.e.Out.Wrap(n, 6))
	}
}

// tearDown removes the environment when --down was asked for.
func (r *setupRun) tearDown(ctx context.Context) error {
	if err := r.deps.down(ctx); err != nil {
		return err
	}
	r.downed = true
	r.e.Out.Status(SymbolOK, "the app copy", "removed (af down)")
	return nil
}

// finish decides the exit code, prints the screen that always ends a run, and
// returns the error the way Execute renders it. In JSON mode it prints the one
// document and returns a silent exit, so no second document follows it.
func (r *setupRun) finish(err error) error {
	code := r.exitCode(err)
	s := r.summary()
	if r.e.Out.Format == FormatJSON {
		doc := r.document(s, code)
		if err != nil {
			doc.Error = err.Error()
		}
		if jerr := r.e.Out.JSON(doc); jerr != nil {
			return jerr
		}
		if code != aferrors.ExitSuccess {
			return &silentError{code: code}
		}
		return nil
	}
	r.renderNeeds()
	r.renderScreen(s, code, err)
	if err != nil {
		return err
	}
	if code != aferrors.ExitSuccess {
		return &silentError{code: code}
	}
	return nil
}

func (r *setupRun) exitCode(err error) aferrors.ExitCode {
	switch {
	case err != nil:
		return aferrors.ExitCodeOf(err)
	case len(r.needs) > 0:
		return aferrors.ExitConfiguration
	}
	return r.exit
}

// renderNeeds prints what the person has to give, one line each, above the
// screen. The lines are --answer settings and variable names, so they can be
// pasted.
func (r *setupRun) renderNeeds() {
	if len(r.needs) == 0 {
		return
	}
	r.e.Out.Section("Needs you")
	for _, n := range r.needs {
		r.e.Out.Printf("  %s\n", r.e.Out.Wrap(n, 4))
	}
}

// renderScreen is the one screen every run ends on: what works, what was
// assumed, what is not covered, and the one command to run next.
func (r *setupRun) renderScreen(s setupSummary, code aferrors.ExitCode, err error) {
	block := func(title string, lines []string) {
		r.e.Out.Section(title)
		if len(lines) == 0 {
			r.e.Out.Printf("  %s\n", r.e.Out.S(StyleDim, "nothing to report"))
			return
		}
		for _, l := range lines {
			r.e.Out.Printf("  %s\n", r.e.Out.Wrap(l, 4))
		}
	}
	block("What works", s.Works)
	block("What was assumed", s.Assumed)
	block("What is not covered", s.NotCovered)

	r.e.Out.Section("Next")
	text, command := r.nextCommand(code, err)
	r.e.Out.Hint(text, command)
}

// nextCommand picks the one command the screen ends on.
func (r *setupRun) nextCommand(code aferrors.ExitCode, err error) (string, string) {
	switch {
	case r.downed:
		return "The app copy is removed. Start it again with", "af up"
	case err != nil && len(r.needs) == 0:
		// The error is printed under this screen, with what to do about it.
		return "Fix the error below, then run this again. It continues where it stopped", "af setup"
	case len(r.needs) > 0:
		return "Fix the item above, then run this again. It continues where it stopped", "af setup"
	case code == aferrors.ExitTestFailure:
		return "To see the failed task's trace and the steps to repeat it, run", "af test"
	case code != aferrors.ExitSuccess:
		return "Read why the run stopped with", "af test"
	case r.opts.down:
		return "", ""
	}
	return "When you are finished with it, remove the app copy with", "af down"
}

// document is the JSON form of the run: the steps, what is needed, the three
// blocks of the screen and the exit code, and nothing else.
func (r *setupRun) document(s setupSummary, code aferrors.ExitCode) setupDoc {
	doc := setupDoc{
		Steps:   []setupStepJSON{},
		Needs:   append([]string{}, r.needs...),
		Summary: setupSummaryJSON(s),
		Exit:    int(code),
	}
	for _, st := range r.steps {
		doc.Steps = append(doc.Steps, setupStepJSON{Name: st.name, State: st.state, Seconds: st.seconds, Detail: st.detail})
	}
	if doc.Needs == nil {
		doc.Needs = []string{}
	}
	return doc
}

// setupDoc is the single JSON document af setup prints.
type setupDoc struct {
	Steps   []setupStepJSON  `json:"steps"`
	Needs   []string         `json:"needs"`
	Summary setupSummaryJSON `json:"summary"`
	Exit    int              `json:"exit"`
	Error   string           `json:"error,omitempty"`
}

type setupStepJSON struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Seconds int    `json:"seconds"`
	Detail  string `json:"detail"`
}

type setupSummaryJSON struct {
	Works      []string `json:"works"`
	Assumed    []string `json:"assumed"`
	NotCovered []string `json:"notCovered"`
}
