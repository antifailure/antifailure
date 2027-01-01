package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// setupSourceManifest is startManifest with a production source named. It is
// the shape a repository gets when production can be copied into a golden.
const setupSourceManifest = startManifest + `database:
  provider: docker
  version: 17
  source_url_env: PRODUCTION_DATABASE_URL
`

// fakeSetup stands in for every outside call a run makes. Each call is recorded
// in order and advances the fake clock by three seconds, so the order, the
// printed seconds and the number of expensive calls can all be asserted.
type fakeSetup struct {
	// running is the services af status would list as running.
	running   []string
	statusErr error
	t         *testing.T
	dir       string
	env       *Env
	clk       *clock.Fake
	calls     []string

	stages []stage
	// unset is what the chain does not hold. A value written or given at a
	// prompt takes its name out of this list.
	unset map[string]env.MissingSecret
	stash map[string]string
	// realWrite sends generated values to the real generated file, so the file
	// mode can be checked.
	realWrite bool

	manifestBody string
	// draftNeeds is the answer key that the draft refuses until it is answered.
	draftNeeds   string
	draftAnswers map[string]string
	draftFlags   []bool

	randomValue string

	maskUndecided []maskingUndecided
	planProblems  []maskingUndecided
	decided       map[string]string
	decideReasons map[string]string

	goldenErr error
	// here is the copy af up would use, and hereErr is why nobody could look.
	here    *provider.GoldenVersion
	hereErr error
	// typed holds what the person answers to a visible question, by a part of it.
	typed map[string]string

	installErrs []error
	remedyRan   []string
	geteuid     int

	report *env.TestReport

	upSeenValue string
	prompts     []string
	hiddenIn    []string
	hiddenLabel []string
	downCalls   int
}

func newFakeSetup(t *testing.T, dir string, format Format) *fakeSetup {
	t.Helper()
	var out, errw bytes.Buffer
	o := NewOutput(&out, &errw)
	o.Format = format
	clk := clock.NewFake(time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC))
	e := &Env{Out: o, Clock: clk, WorkDir: dir, Getenv: func(string) string { return "" },
		Stdin: strings.NewReader("")}
	f := &fakeSetup{
		t: t, dir: dir, env: e, clk: clk,
		unset: map[string]env.MissingSecret{}, stash: map[string]string{},
		manifestBody: startManifest, randomValue: "gen-value-0123456789abcdef",
		decided: map[string]string{}, decideReasons: map[string]string{},
		draftAnswers: map[string]string{},
	}
	return f
}

// outText is everything the run printed to the output stream, with the line
// breaks collapsed so a phrase split by the wrapper still matches.
func (f *fakeSetup) outText() string {
	return strings.Join(strings.Fields(f.env.Out.Out.(*bytes.Buffer).String()), " ")
}

func (f *fakeSetup) call(name string) {
	f.calls = append(f.calls, name)
	f.clk.Advance(3 * time.Second)
}

// callsWithout returns the recorded calls minus the named ones.
func (f *fakeSetup) callsWithout(names ...string) []string {
	drop := map[string]bool{}
	for _, n := range names {
		drop[n] = true
	}
	var out []string
	for _, c := range f.calls {
		if !drop[c] {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeSetup) count(name string) int {
	n := 0
	for _, c := range f.calls {
		if c == name {
			n++
		}
	}
	return n
}

func (f *fakeSetup) deps() setupDeps {
	return setupDeps{
		interactive: f.env.Interactive(),
		probe: func(context.Context) []stage {
			f.call("probe")
			return f.stages
		},
		installRunner: func(context.Context) error {
			f.call("runner")
			if len(f.installErrs) == 0 {
				return nil
			}
			err := f.installErrs[0]
			f.installErrs = f.installErrs[1:]
			return err
		},
		runRemedy: func(_ context.Context, command string) error {
			f.call("remedy")
			f.remedyRan = append(f.remedyRan, command)
			return nil
		},
		geteuid: func() int { return f.geteuid },
		draft: func(_ context.Context, d setupDraft) (*initOutcome, error) {
			f.call("draft")
			f.draftFlags = append(f.draftFlags, d.nonInteractive)
			f.draftAnswers = d.answers
			if f.draftNeeds != "" && d.answers[f.draftNeeds] == "" {
				return nil, aferrors.Coded(aferrors.AFDET004, "id", f.draftNeeds,
					"question", "Which port does the web service listen on? (one of: 3000, 8080)")
			}
			writeManifest(f.t, f.dir, f.manifestBody)
			return &initOutcome{
				Report: InitReport{
					Services:    []string{"web"},
					EgressRules: 2,
					Env:         []detect.EnvDecision{{Name: "STRIPE_SECRET_KEY", Class: detect.EnvClassUnset}},
					Assumed:     nil,
				},
				Assumed: map[string]string{"personas": "2 accounts written for every project"},
			}, nil
		},
		missing: func(context.Context) ([]env.MissingSecret, error) {
			f.call("missing")
			var out []env.MissingSecret
			for _, name := range SortedKeys(f.unset) {
				if _, ok := f.stash[name]; ok {
					continue
				}
				if f.env.Getenv(name) != "" {
					continue
				}
				out = append(out, f.unset[name])
			}
			return out, nil
		},
		usableCopy: func(context.Context) (*provider.GoldenVersion, error) {
			f.call("look")
			return f.here, f.hereErr
		},
		randomSecret: func() (string, error) {
			f.call("random")
			return f.randomValue, nil
		},
		writeGenerated: func(root, name, value string) error {
			f.call("write:" + name)
			f.stash[name] = value
			if f.realWrite {
				return secrets.WriteGenerated(root, name, value)
			}
			return nil
		},
		maskInit: func(context.Context) (*maskingWritten, error) {
			f.call("maskInit")
			return &maskingWritten{Path: "masking.yaml", Tables: 2, Columns: 6,
				Undecided: f.maskUndecided,
				Automatic: []maskingAutomatic{{Table: "public.users", Column: "email", Transform: "nullify", Why: "an email address"}},
			}, nil
		},
		maskDecide: func(column, transform, why string) error {
			f.call("decide:" + column)
			f.decided[column] = transform
			f.decideReasons[column] = why
			var left []maskingUndecided
			for _, p := range f.planProblems {
				if p.Table+"."+p.Column != column {
					left = append(left, p)
				}
			}
			f.planProblems = left
			return nil
		},
		maskPlan: func(context.Context) ([]maskingUndecided, error) {
			f.call("plan")
			return append([]maskingUndecided{}, f.planProblems...), nil
		},
		golden: func(context.Context) (*goldenSummary, error) {
			f.call("golden")
			if f.goldenErr != nil {
				return nil, f.goldenErr
			}
			return &goldenSummary{Version: "v1", Rows: 10, Tables: 3, Duration: 2 * time.Second}, nil
		},
		up: func(context.Context) (*upSummary, error) {
			f.call("up")
			f.upSeenValue = f.env.Getenv("NEON_API_KEY")
			return &upSummary{EnvID: "env-1", URL: "http://localhost:3000", Services: 1, Personas: 2}, nil
		},
		status: func(context.Context) (*env.Result, error) {
			// Not in calls: it only looks, like the probe's own reads.
			if f.statusErr != nil {
				return nil, f.statusErr
			}
			res := &env.Result{EnvID: "env-1"}
			for _, name := range f.running {
				res.Services = append(res.Services, provider.RunningService{Name: name, State: "running"})
			}
			return res, nil
		},
		test: func(context.Context) (*env.TestReport, error) {
			f.call("test")
			if f.report != nil {
				return f.report, nil
			}
			return passingReport("sign-in"), nil
		},
		down: func(context.Context) error {
			f.call("down")
			f.downCalls++
			return nil
		},
		prompt: func(label string) (string, error) {
			f.call("prompt")
			f.prompts = append(f.prompts, label)
			for part, answer := range f.typed {
				if strings.Contains(label, part) {
					return answer, nil
				}
			}
			return "", nil
		},
		promptHidden: func(label string) (string, error) {
			f.call("hidden")
			f.hiddenLabel = append(f.hiddenLabel, label)
			if len(f.hiddenIn) == 0 {
				return "", nil
			}
			v := f.hiddenIn[0]
			f.hiddenIn = f.hiddenIn[1:]
			return v, nil
		},
	}
}

func passingReport(names ...string) *env.TestReport {
	r := &env.TestReport{}
	for _, n := range names {
		var res env.WorkflowResult
		res.Workflow = n
		res.Outcome.Verdict = "pass"
		r.Results = append(r.Results, res)
		r.Passed++
	}
	return r
}

// setupStages is the probe's answer for every rung a run reads. The defaults are
// a fresh repository with nothing done; each test overrides what it needs.
func setupStages(over map[string]StageState) []stage {
	states := map[string]StageState{
		"Docker":              StageDone,
		"the agent runner":    StageDone,
		"a manifest":          StagePending,
		"the database source": StageUnchecked,
		"masking rules":       StagePending,
		"a golden":            StagePending,
		"an environment":      StagePending,
		"workflows to run":    StagePending,
	}
	for k, v := range over {
		states[k] = v
	}
	var out []stage
	for _, name := range []string{"Docker", "the agent runner", "a manifest", "the database source",
		"masking rules", "a golden", "an environment", "workflows to run"} {
		out = append(out, stage{name: name, state: states[name], detail: name + " detail"})
	}
	return out
}

func setupTempDir(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

// setupCodeOf returns the exit code a run's error carries, or -1 when there is
// none, as Execute would read it.
func setupCodeOf(err error) int {
	var quiet *silentError
	if errors.As(err, &quiet) {
		return int(quiet.ExitCode())
	}
	if err == nil {
		return 0
	}
	return int(aferrors.ExitCodeOf(err))
}

// The order a fresh repository with no source takes, asserted call by call.
func TestSetup_FreshProjectRunsTheStepsInOrderAndEndsOnTheScreen(t *testing.T) {
	t.Parallel()
	dir := setupTempDir(t)
	f := newFakeSetup(t, dir, FormatText)
	f.unset["TOKEN_SEAL_KEY"] = env.MissingSecret{Name: "TOKEN_SEAL_KEY", Kind: kindService, Service: "web"}
	f.stages = setupStages(nil)

	err := runSetup(context.Background(), f.env, setupOptions{yes: true}, f.deps())
	require.NoError(t, err)

	require.Equal(t, []string{"probe", "draft", "missing", "random", "write:TOKEN_SEAL_KEY",
		"missing", "up", "test"}, f.calls, "the steps ran in the wrong order or the wrong number of times")
	require.Zero(t, f.count("golden"), "a run with no source must not refresh a golden")
	require.Zero(t, f.count("maskInit"), "a run with no source has no schema to write masking rules from")

	out := f.outText()
	require.Contains(t, out, "antifailure.yaml written")
	require.Contains(t, out, "(3s)", "each step line must carry its seconds from the clock")
	require.Contains(t, out, "TOKEN_SEAL_KEY made for you")
	require.NotContains(t, out, f.randomValue, "a generated value must never be printed")
	require.Contains(t, out, "What works")
	require.Contains(t, out, "What was assumed")
	require.Contains(t, out, "What is not covered")
	require.Contains(t, out, "af down", "the screen must end on the one command that stops the environment")
	require.Equal(t, 0, setupCodeOf(err))
}

// A rerun with everything done skips every step it can see is done, and runs the
// workflows again on purpose: they are cheap, and they are the proof.
func TestSetup_RerunWithEverythingDoneRerunsOnlyTheWorkflows(t *testing.T) {
	t.Parallel()
	dir := setupTempDir(t)
	writeManifest(t, dir, startManifest)
	f := newFakeSetup(t, dir, FormatText)
	f.stages = setupStages(map[string]StageState{
		"a manifest": StageDone, "masking rules": StageDone, "a golden": StageDone,
		"an environment": StageDone, "workflows to run": StageDone,
	})
	f.running = []string{"web"}

	err := runSetup(context.Background(), f.env, setupOptions{yes: true}, f.deps())
	require.NoError(t, err)
	require.Equal(t, []string{"probe", "missing", "test"}, f.calls)
	require.Zero(t, f.count("draft"))
	require.Zero(t, f.count("runner"))
	require.Zero(t, f.count("golden"))
	require.Zero(t, f.count("up"))
	require.Contains(t, f.outText(), "already done")
	require.Contains(t, f.outText(), "What works")
}

// A run that failed in the golden starts at the golden the next time, and does
// not draft, mask or generate again.
func TestSetup_ResumeStartsAtTheStepThatFailed(t *testing.T) {
	t.Parallel()
	dir := setupTempDir(t)
	f := newFakeSetup(t, dir, FormatText)
	f.manifestBody = setupSourceManifest
	f.unset["TOKEN_SEAL_KEY"] = env.MissingSecret{Name: "TOKEN_SEAL_KEY", Kind: kindService, Service: "web"}
	f.stages = setupStages(nil)
	f.goldenErr = aferrors.Coded(aferrors.AFDB016)

	err := runSetup(context.Background(), f.env, setupOptions{yes: true}, f.deps())
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded), "the golden failure must come back as its coded error, got %v", err)
	require.Equal(t, aferrors.AFDB016, coded.Code())
	require.Equal(t, 1, f.count("draft"))
	require.Equal(t, 1, f.count("maskInit"))
	require.Equal(t, 1, f.count("random"))

	// The second run: the manifest, the masking file and the generated value are
	// all there now, and the golden no longer fails.
	f.goldenErr = nil
	f.calls = nil
	f.stages = setupStages(map[string]StageState{"a manifest": StageDone, "masking rules": StageDone})
	err = runSetup(context.Background(), f.env, setupOptions{yes: true}, f.deps())
	require.NoError(t, err)

	require.Equal(t, []string{"probe", "golden", "up", "test"}, f.callsWithout("missing", "plan"),
		"a resumed run must start at the golden and skip what is already true")
	require.Equal(t, 0, f.count("draft"))
	require.Equal(t, 0, f.count("maskInit"))
	require.Equal(t, 0, f.count("random"))
	require.Equal(t, 0, f.count("write:TOKEN_SEAL_KEY"))
}

// A question with no default stops a run with no terminal, and names the answer
// that settles it. With the answer given, the run goes on.
func TestSetup_AQuestionWithNoDefaultStopsAndNamesTheAnswer(t *testing.T) {
	t.Parallel()
	dir := setupTempDir(t)
	f := newFakeSetup(t, dir, FormatText)
	f.draftNeeds = "service.web.port"
	f.stages = setupStages(nil)

	err := runSetup(context.Background(), f.env, setupOptions{}, f.deps())
	require.Equal(t, int(aferrors.ExitConfiguration), setupCodeOf(err))
	require.Contains(t, f.outText(), "--answer service.web.port=<3000|8080>")
	require.Equal(t, []string{"probe", "draft"}, f.calls, "nothing after the question may run")

	f.calls = nil
	f.stages = setupStages(nil)
	err = runSetup(context.Background(), f.env,
		setupOptions{answerFlags: []string{"service.web.port=3000"}}, f.deps())
	require.NoError(t, err)
	require.True(t, f.draftFlags[len(f.draftFlags)-1], "an answer makes the draft run without asking")
	require.Equal(t, "3000", f.draftAnswers["service.web.port"])
}

// --down after a run that stopped for an answer must not try to take down an
// environment that was never made: af down would fail on the missing manifest
// and print that instead of the question.
func TestSetup_DownIsNotRunAfterAStopThatNeedsAnAnswer(t *testing.T) {
	t.Parallel()
	dir := setupTempDir(t)
	f := newFakeSetup(t, dir, FormatText)
	f.draftNeeds = "service.web.port"
	f.stages = setupStages(nil)

	err := runSetup(context.Background(), f.env, setupOptions{down: true}, f.deps())
	require.Equal(t, int(aferrors.ExitConfiguration), setupCodeOf(err))
	require.Zero(t, f.downCalls, "nothing was brought up, so nothing is taken down")
}

// The sandbox key is never generated; a generated name is; and a name that is
// not synthesizable is never generated, whatever its shape.
func TestSetup_SecretsAreGeneratedOnlyWhereAfMayMakeThem(t *testing.T) {
	t.Parallel()

	t.Run("a missing sandbox key stops a run with no terminal", func(t *testing.T) {
		t.Parallel()
		dir := setupTempDir(t)
		writeManifest(t, dir, startManifest)
		f := newFakeSetup(t, dir, FormatText)
		f.unset["STRIPE_SECRET_KEY"] = env.MissingSecret{Name: "STRIPE_SECRET_KEY", Kind: kindSandbox}
		f.stages = setupStages(map[string]StageState{"a manifest": StageDone})

		err := runSetup(context.Background(), f.env, setupOptions{yes: true}, f.deps())
		require.Equal(t, int(aferrors.ExitConfiguration), setupCodeOf(err))
		require.Zero(t, f.count("random"))
		require.Zero(t, f.count("write:STRIPE_SECRET_KEY"))
		require.Contains(t, f.outText(), "STRIPE_SECRET_KEY")
	})

	t.Run("two application secrets are generated into a private file", func(t *testing.T) {
		t.Parallel()
		dir := setupTempDir(t)
		writeManifest(t, dir, startManifest)
		f := newFakeSetup(t, dir, FormatText)
		f.realWrite = true
		f.unset["TOKEN_SEAL_KEY"] = env.MissingSecret{Name: "TOKEN_SEAL_KEY", Kind: kindService, Service: "web"}
		f.unset["WORKER_TOKEN"] = env.MissingSecret{Name: "WORKER_TOKEN", Kind: kindService, Service: "web"}
		f.stages = setupStages(map[string]StageState{"a manifest": StageDone})

		err := runSetup(context.Background(), f.env, setupOptions{yes: true}, f.deps())
		require.NoError(t, err)
		require.Equal(t, 2, f.count("random"))
		require.Equal(t, 1, f.count("write:TOKEN_SEAL_KEY"))
		require.Equal(t, 1, f.count("write:WORKER_TOKEN"))

		info, err := os.Stat(secrets.GeneratedEnvPath(dir))
		require.NoError(t, err)
		if runtime.GOOS != "windows" {
			// Windows has no POSIX permission bits: Go reports 0666 for any file
			// that is not read only, so the mode says nothing there.
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the generated file must be private")
		}
		require.NotContains(t, f.outText(), f.randomValue, "no generated value may reach the output")
	})

	names := []string{"STRIPE_SECRET_KEY", "RESEND_API_KEY", "GITHUB_TOKEN", "DATABASE_URL", "SUPABASE_SERVICE_ROLE_KEY"}
	for _, name := range names {
		name := name
		t.Run("never generates "+name, func(t *testing.T) {
			t.Parallel()
			require.False(t, secrets.Synthesizable(name), "the precondition: %s must not be synthesizable", name)
			dir := setupTempDir(t)
			writeManifest(t, dir, startManifest)
			f := newFakeSetup(t, dir, FormatText)
			f.unset[name] = env.MissingSecret{Name: name, Kind: kindService, Service: "web"}
			f.stages = setupStages(map[string]StageState{"a manifest": StageDone})

			err := runSetup(context.Background(), f.env, setupOptions{yes: true}, f.deps())
			require.Equal(t, int(aferrors.ExitConfiguration), setupCodeOf(err))
			require.Zero(t, f.count("random"))
			require.Zero(t, f.count("write:"+name))
			require.Contains(t, f.outText(), name)
		})
	}
}

// Masking decisions: nothing is decided by default, a column the plan does not
// ask about is refused, and a decision with no reason gets the default one.
func TestSetup_MaskingDecisionsAreAskedNeverDefaulted(t *testing.T) {
	t.Parallel()
	undecided := []maskingUndecided{
		{Table: "public.maker_accounts", Column: "id", Reason: "an account identifier"},
		{Table: "public.mcp_oauth_codes", Column: "hash", Reason: "a stored hash"},
	}
	setup := func(t *testing.T) *fakeSetup {
		t.Helper()
		dir := setupTempDir(t)
		writeManifest(t, dir, setupSourceManifest)
		f := newFakeSetup(t, dir, FormatText)
		f.manifestBody = setupSourceManifest
		f.maskUndecided = undecided
		f.planProblems = append([]maskingUndecided{}, undecided...)
		f.stages = setupStages(map[string]StageState{"a manifest": StageDone, "a golden": StageDone})
		return f
	}

	t.Run("with --yes an undecided column stops the run and names the answers", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		err := runSetup(context.Background(), f.env, setupOptions{yes: true}, f.deps())
		require.Equal(t, int(aferrors.ExitConfiguration), setupCodeOf(err))
		require.Zero(t, f.count("decide:public.maker_accounts.id"))
		require.Zero(t, f.count("decide:public.mcp_oauth_codes.hash"))
		out := f.outText()
		require.Contains(t, out, "--answer 'mask.public.maker_accounts.id=preserve: <why>'")
		require.Contains(t, out, "--answer 'mask.public.mcp_oauth_codes.hash=preserve: <why>'")
		require.Contains(t, out, "an account identifier")
		require.Zero(t, f.count("golden"), "a run stopped on masking must not refresh the golden")
	})

	t.Run("an answers file settles both columns with their reasons", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		answers := filepath.Join(t.TempDir(), "answers.yaml")
		require.NoError(t, os.WriteFile(answers, []byte(
			"mask.public.maker_accounts.id: 'preserve: operator tool account id, names no customer'\n"+
				"mask.public.mcp_oauth_codes.hash: 'nullify: hash of a one time code'\n"), 0o600))
		err := runSetup(context.Background(), f.env, setupOptions{answersFile: answers}, f.deps())
		require.NoError(t, err)
		require.Equal(t, "preserve", f.decided["public.maker_accounts.id"])
		require.Equal(t, "operator tool account id, names no customer", f.decideReasons["public.maker_accounts.id"])
		require.Equal(t, "nullify", f.decided["public.mcp_oauth_codes.hash"])
		require.Equal(t, "hash of a one time code", f.decideReasons["public.mcp_oauth_codes.hash"])
		require.Contains(t, f.outText(), "the plan runs clean")
		require.Contains(t, f.outText(), "kept as they are by a decision of yours: public.maker_accounts.id")
	})

	t.Run("a preserve with no reason records the default reason", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		err := runSetup(context.Background(), f.env, setupOptions{answerFlags: []string{
			"mask.public.maker_accounts.id=preserve",
			"mask.public.mcp_oauth_codes.hash=nullify",
		}}, f.deps())
		require.NoError(t, err)
		require.Equal(t, defaultMaskReason, f.decideReasons["public.maker_accounts.id"])
	})

	t.Run("a decision for a column nobody is asked about is refused", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		err := runSetup(context.Background(), f.env, setupOptions{answerFlags: []string{
			"mask.public.users.email=nullify: not asked",
		}}, f.deps())
		require.Error(t, err)
		require.Contains(t, err.Error(), "mask.public.users.email")
		require.Zero(t, f.count("decide:public.users.email"))
		require.Zero(t, len(f.decided))
	})
}

// Answers from a file and from flags: secret-looking keys and unknown keys are
// refused, both formats parse, and a flag beats the file.
func TestSetup_AnswersFileRefusesSecretsAndUnknownKeys(t *testing.T) {
	t.Parallel()
	refused := map[string]string{
		"STRIPE_SECRET_KEY": "STRIPE_SECRET_KEY=sk_" + "live_not_a_real_value",
		"secret.X":          "secret.X=not-a-real-value",
		"DATABASE_URL":      "DATABASE_URL=postgres://user:not-a-real-password@example.invalid/db",
		"FOO":               "FOO=bar",
	}
	for key, flag := range refused {
		key, flag := key, flag
		t.Run("refuses "+key, func(t *testing.T) {
			t.Parallel()
			_, err := collectSetupAnswers(setupOptions{answerFlags: []string{flag}})
			require.Error(t, err)
			require.Contains(t, err.Error(), key)
			require.NotContains(t, err.Error(), "not-a-real", "a refusal must never echo the value")
			require.NotContains(t, err.Error(), "sk_live", "a refusal must never echo the value")
		})
	}

	t.Run("a secret key in the file is refused the same way", func(t *testing.T) {
		t.Parallel()
		file := filepath.Join(t.TempDir(), "answers.json")
		require.NoError(t, os.WriteFile(file, []byte(`{"STRIPE_SECRET_KEY": "not-a-real-value"}`), 0o600))
		_, err := collectSetupAnswers(setupOptions{answersFile: file})
		require.Error(t, err)
		require.Contains(t, err.Error(), "STRIPE_SECRET_KEY")
		require.NotContains(t, err.Error(), "not-a-real-value")
	})

	t.Run("JSON and YAML both parse", func(t *testing.T) {
		t.Parallel()
		j, err := parseAnswersFile([]byte(`{"database.source": "no", "service.web.port": 3000}`))
		require.NoError(t, err)
		require.Equal(t, "no", j["database.source"])
		require.Equal(t, "3000", j["service.web.port"])
		y, err := parseAnswersFile([]byte("database.source: 'yes'\ndatabase.source_url_env: PRODUCTION_DATABASE_URL\n"))
		require.NoError(t, err)
		require.Equal(t, "yes", y["database.source"])
		require.Equal(t, "PRODUCTION_DATABASE_URL", y["database.source_url_env"])
	})

	t.Run("a flag beats the file", func(t *testing.T) {
		t.Parallel()
		file := filepath.Join(t.TempDir(), "answers.yaml")
		require.NoError(t, os.WriteFile(file, []byte("database.source: 'yes'\n"), 0o600))
		got, err := collectSetupAnswers(setupOptions{answersFile: file, answerFlags: []string{"database.source=no"}})
		require.NoError(t, err)
		require.Equal(t, "no", got["database.source"])
	})

	t.Run("an unknown key names the keys that would have worked", func(t *testing.T) {
		t.Parallel()
		_, err := collectSetupAnswers(setupOptions{answerFlags: []string{"nonsense.key=1"}})
		require.Error(t, err)
		require.Contains(t, err.Error(), "database.source_url_env")
		require.Contains(t, err.Error(), "mask.<schema.table.column>")
	})
}

// --plan calls nothing but the probe, writes nothing and lists the steps in order.
func TestSetup_PlanCallsOnlyTheProbeAndListsTheSteps(t *testing.T) {
	t.Parallel()
	dir := setupTempDir(t)
	f := newFakeSetup(t, dir, FormatText)
	f.stages = setupStages(nil)

	require.NoError(t, runSetup(context.Background(), f.env, setupOptions{plan: true}, f.deps()))
	require.Equal(t, []string{"probe"}, f.calls)
	_, statErr := os.Stat(filepath.Join(dir, "antifailure.yaml"))
	require.True(t, os.IsNotExist(statErr), "a plan must write nothing")

	out := f.outText()
	last := -1
	for _, name := range []string{stepNameMachine, stepNameRunner, stepNameManifest, stepNameDatabase,
		stepNameValues, stepNameMasking, stepNameGolden, stepNameEnvironment, stepNameWorkflows} {
		i := strings.Index(out, name)
		require.Greater(t, i, last, "step %q is missing or out of order", name)
		last = i
	}
}

// A browser that cannot start is fixed only by root, and only with the command
// the probe names; anyone else is told the remedy and stops.
func TestSetup_BrowserThatCannotStartIsRemediedOnlyAsRoot(t *testing.T) {
	t.Parallel()
	remedy := "Install them with: cd /r && sudo npx playwright install-deps chromium"
	startErr := &setupBrowserError{reason: "a library is missing", remedy: remedy}

	t.Run("root runs the remedy and tries again", func(t *testing.T) {
		t.Parallel()
		dir := setupTempDir(t)
		writeManifest(t, dir, startManifest)
		f := newFakeSetup(t, dir, FormatText)
		f.geteuid = 0
		f.installErrs = []error{startErr}
		f.stages = setupStages(map[string]StageState{"a manifest": StageDone, "the agent runner": StagePending})

		err := runSetup(context.Background(), f.env, setupOptions{yes: true}, f.deps())
		require.NoError(t, err)
		require.Equal(t, 2, f.count("runner"))
		require.Len(t, f.remedyRan, 1)
		require.Contains(t, f.remedyRan[0], "npx playwright install-deps chromium")
		require.NotContains(t, f.remedyRan[0], "sudo", "the remedy runs without sudo as root")
	})

	t.Run("anyone else is told the remedy and stops with exit 3", func(t *testing.T) {
		t.Parallel()
		dir := setupTempDir(t)
		writeManifest(t, dir, startManifest)
		f := newFakeSetup(t, dir, FormatText)
		f.geteuid = 501
		f.installErrs = []error{startErr}
		f.stages = setupStages(map[string]StageState{"a manifest": StageDone, "the agent runner": StagePending})

		err := runSetup(context.Background(), f.env, setupOptions{yes: true}, f.deps())
		require.Equal(t, int(aferrors.ExitConfiguration), setupCodeOf(err))
		require.Zero(t, f.count("remedy"))
		require.Contains(t, f.outText(), remedy)
		require.Contains(t, f.outText(), "run that, then af setup again, it continues here")
	})
}

// A failed workflow exits 8 and the screen still prints. Unverified workflows
// exit 0 and are named under what is not covered, with the sentence about
// expectations.
func TestSetup_WorkflowVerdictsSetTheExitCodeAndTheScreen(t *testing.T) {
	t.Parallel()

	t.Run("a failed workflow exits 8 and the summary still prints", func(t *testing.T) {
		t.Parallel()
		dir := setupTempDir(t)
		writeManifest(t, dir, startManifest)
		f := newFakeSetup(t, dir, FormatText)
		failed := &env.TestReport{Failed: 1}
		var res env.WorkflowResult
		res.Workflow = "checkout"
		res.Outcome.Verdict = "fail"
		failed.Results = []env.WorkflowResult{res}
		f.report = failed
		f.stages = setupStages(map[string]StageState{"a manifest": StageDone})

		err := runSetup(context.Background(), f.env, setupOptions{yes: true}, f.deps())
		require.Equal(t, int(aferrors.ExitTestFailure), setupCodeOf(err))
		require.Contains(t, f.outText(), "What works")
		require.Contains(t, f.outText(), "What is not covered")
	})

	t.Run("unverified workflows exit 0 and are named under what is not covered", func(t *testing.T) {
		t.Parallel()
		dir := setupTempDir(t)
		writeManifest(t, dir, startManifest)
		f := newFakeSetup(t, dir, FormatText)
		mixed := passingReport("sign-in")
		var res env.WorkflowResult
		res.Workflow = "checkout"
		res.Outcome.Verdict = "unverified"
		mixed.Results = append(mixed.Results, res)
		mixed.Unverified = 1
		f.report = mixed
		f.stages = setupStages(map[string]StageState{"a manifest": StageDone})

		err := runSetup(context.Background(), f.env, setupOptions{yes: true}, f.deps())
		require.NoError(t, err)
		out := f.outText()
		require.Contains(t, out, "checkout")
		require.Contains(t, out, "cannot be checked without a model key")
	})
}

// The hidden value reaches the orchestrator through the overlay, and reaches
// neither the output nor the disk.
func TestSetup_HiddenValueIsKeptInMemoryOnly(t *testing.T) {
	t.Parallel()
	dir := setupTempDir(t)
	writeManifest(t, dir, startManifest)
	f := newFakeSetup(t, dir, FormatText)
	const secret = "neon-test-value-7731"
	f.unset["NEON_API_KEY"] = env.MissingSecret{Name: "NEON_API_KEY", Kind: kindDatabase}
	f.hiddenIn = []string{secret}
	f.stages = setupStages(map[string]StageState{"a manifest": StageDone})
	deps := f.deps()
	deps.interactive = true

	require.NoError(t, runSetup(context.Background(), f.env, setupOptions{yes: true}, deps))
	require.Equal(t, secret, f.upSeenValue, "the orchestrator must read the value through the overlay")
	require.NotContains(t, f.outText(), secret)

	walkErr := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		body, readErr := os.ReadFile(path)
		require.NoError(t, readErr)
		require.NotContains(t, string(body), secret, "the prompted value reached %s", filepath.Base(path))
		return nil
	})
	require.NoError(t, walkErr)
}

// setManifestScalar keeps comments and key order, refuses a file that does not
// parse and leaves it alone, writes atomically, and validates the result.
func TestSetManifestScalar(t *testing.T) {
	t.Parallel()

	t.Run("sets a nested key and keeps comments and order", func(t *testing.T) {
		t.Parallel()
		dir := setupTempDir(t)
		body := "# keep the top comment\n" + startManifest +
			"database:\n  provider: docker   # the local daemon\n  version: 17\n"
		writeManifest(t, dir, body)
		path := filepath.Join(dir, "antifailure.yaml")

		require.NoError(t, setManifestScalar(path, []string{"database", "source_url_env"}, "PRODUCTION_DATABASE_URL"))
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		text := string(got)
		require.Contains(t, text, "# keep the top comment")
		require.Contains(t, text, "# the local daemon")
		require.Contains(t, text, "source_url_env: PRODUCTION_DATABASE_URL")
		require.Less(t, strings.Index(text, "name: fixture"), strings.Index(text, "services:"), "key order must hold")
		require.Less(t, strings.Index(text, "provider: docker"), strings.Index(text, "source_url_env"))
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		for _, e := range entries {
			require.False(t, strings.HasPrefix(e.Name(), ".af-"), "a temporary file was left behind: %s", e.Name())
		}
	})

	t.Run("refuses a file that does not parse, and leaves it untouched", func(t *testing.T) {
		t.Parallel()
		dir := setupTempDir(t)
		broken := "version: 1\nname: fixture\nservices:\n  - name: web\n    port: not-a-number\n"
		writeManifest(t, dir, broken)
		path := filepath.Join(dir, "antifailure.yaml")

		err := setManifestScalar(path, []string{"database", "source_url_env"}, "PRODUCTION_DATABASE_URL")
		require.Error(t, err)
		got, readErr := os.ReadFile(path)
		require.NoError(t, readErr)
		require.Equal(t, broken, string(got))
	})

	t.Run("refuses an edit that makes the manifest invalid", func(t *testing.T) {
		t.Parallel()
		dir := setupTempDir(t)
		writeManifest(t, dir, startManifest)
		path := filepath.Join(dir, "antifailure.yaml")
		before, err := os.ReadFile(path)
		require.NoError(t, err)

		require.Error(t, setManifestScalar(path, []string{"services"}, "not a list"))
		after, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, string(before), string(after), "an edit that does not validate must not be written")
	})
}

// A run in JSON mode prints exactly one document and nothing else.
func TestSetup_JSONModePrintsOneDocument(t *testing.T) {
	t.Parallel()
	dir := setupTempDir(t)
	f := newFakeSetup(t, dir, FormatJSON)
	f.unset["TOKEN_SEAL_KEY"] = env.MissingSecret{Name: "TOKEN_SEAL_KEY", Kind: kindService, Service: "web"}
	f.stages = setupStages(nil)

	err := runSetup(context.Background(), f.env, setupOptions{yes: true}, f.deps())
	require.NoError(t, err)

	raw := f.env.Out.Out.(*bytes.Buffer).Bytes()
	dec := json.NewDecoder(bytes.NewReader(raw))
	var doc setupDoc
	require.NoError(t, dec.Decode(&doc))
	_, extra := dec.Token()
	require.ErrorIs(t, extra, io.EOF, "JSON mode printed more than one document")
	require.Equal(t, 0, doc.Exit)
	require.NotEmpty(t, doc.Steps)
	require.Equal(t, stepNameManifest, doc.Steps[2].Name, "the steps are in order in the document")
	require.NotEmpty(t, doc.Summary.Works)
	require.NotEmpty(t, doc.Summary.NotCovered)
	require.NotContains(t, string(raw), f.randomValue)
}

func TestSetupHelperCount(t *testing.T) {
	for _, tc := range []struct {
		state string
		count int
	}{
		{"running", 2},
		{provider.NotStarted, 1},
	} {
		t.Run(tc.state, func(t *testing.T) {
			s := summarizeUp(&env.Result{Services: []provider.RunningService{
				{Name: "web", State: "running"},
				{Name: "jobs", State: tc.state, Detail: "raw log"},
			}}, nil)
			require.Equal(t, tc.count, s.Services)
			if tc.state == provider.NotStarted {
				require.Len(t, s.Untested, 1)
				require.Contains(t, s.Untested[0], "jobs did not start")
				require.NotContains(t, s.Untested[0], "raw log")
			} else {
				require.Empty(t, s.Untested)
			}
		})
	}
}

func TestSetup_SQLite(t *testing.T) {
	dir := setupTempDir(t)
	f := newFakeSetup(t, dir, FormatText)
	f.stages = setupStages(nil)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.py"), []byte("import sqlite3\nfrom flask import Flask\napp = Flask(__name__)\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "requirements.txt"), []byte("Flask\ngunicorn\n"), 0o600))
	deps := f.deps()
	deps.draft = realSetupDeps(f.env, "").draft
	require.NoError(t, runSetup(t.Context(), f.env, setupOptions{yes: true}, deps))
	require.Contains(t, f.outText(), "This app uses SQLite.")
	require.NotContains(t, f.outText(), "from the schema")
	require.NotContains(t, f.outText(), "to sign in as")
	require.Zero(t, f.count("maskInit"))
	require.Zero(t, f.count("golden"))
	require.Equal(t, 1, f.count("up"))
	require.Equal(t, 1, f.count("test"))
}
