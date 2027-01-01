package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Somebody without the login for production can still test with rows in it, and
// af setup says how.

const seedCommand = `npm run migrate && psql "$DATABASE_URL" -c "insert into t values ('a: b') # one"`

// noProduction is a project that names production on a machine without its value.
func noProduction(t *testing.T) *fakeSetup {
	t.Helper()
	dir := setupTempDir(t)
	writeManifest(t, dir, setupSourceManifest)
	f := newFakeSetup(t, dir, FormatText)
	f.unset["PRODUCTION_DATABASE_URL"] = env.MissingSecret{Name: "PRODUCTION_DATABASE_URL", Kind: kindSource, Optional: true}
	f.stages = setupStages(map[string]StageState{"a manifest": StageDone, "a golden": StageUnchecked})
	return f
}

func (f *fakeSetup) saved() *schema.Manifest {
	f.t.Helper()
	m := (&setupRun{e: f.env}).loadManifest()
	require.NotNil(f.t, m, "antifailure.yaml must still load")
	return m
}

func TestSetup_ACopyThatIsHereReplacesTheMissingProductionLogin(t *testing.T) {
	t.Parallel()
	for _, interactive := range []bool{false, true} {
		f := noProduction(t)
		f.here = &provider.GoldenVersion{ID: "gv_shared", Verified: true, CreatedAt: time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)}
		deps := f.deps()
		deps.interactive = interactive

		require.NoError(t, runSetup(context.Background(), f.env, setupOptions{}, deps), f.outText())
		require.Equal(t, []string{"probe", "missing", "look", "missing", "up", "test"}, f.calls,
			"nothing may ask for production or read it, and the app copy must start")
		out := f.outText()
		require.Contains(t, out, "PRODUCTION_DATABASE_URL has no value here, so this run uses the masked copy gv_shared")
		require.Contains(t, out, "The database copy: gv_shared")
		require.Contains(t, out, "The next refresh needs it")
	}
}

// The other tests are told what is here. This one asks the code that looks, with a
// newer copy of another project beside this one's.
func TestSetup_OnlyACopyOfThisProjectIsUsed(t *testing.T) {
	d := &oldCopies{InMemoryDatabase: fakes.NewInMemoryDatabase()}
	shipped := extension.Default
	extension.Default = extension.NewRegistry()
	t.Cleanup(func() { extension.Default = shipped })
	extension.Default.AddDatabaseProvider(d)

	f := noProduction(t)
	writeManifest(t, f.dir, strings.Replace(setupSourceManifest, "provider: docker", "provider: test-old-copies", 1))
	deps, wired := f.deps(), realSetupDeps(f.env, "main")
	deps.usableCopy, deps.missing = wired.usableCopy, wired.missing

	err := runSetup(context.Background(), f.env, setupOptions{}, deps)
	require.Equal(t, int(aferrors.ExitConfiguration), setupCodeOf(err))
	require.Contains(t, f.outText(), "no masked copy for this project is here")

	d.mine = identityOf(t, f.dir)
	require.NoError(t, runSetup(context.Background(), f.env, setupOptions{}, deps), f.outText())
	require.Contains(t, f.outText(), "this run uses the masked copy gv_new")
}

// Answers for columns come from somebody who can read production. They are not lost
// without a word, and they are no reason to stop.
func TestSetup_ACopyThatIsHereSaysThatMaskAnswersWait(t *testing.T) {
	t.Parallel()
	f := noProduction(t)
	f.here = &provider.GoldenVersion{ID: "gv_shared", Verified: true}
	require.NoError(t, runSetup(context.Background(), f.env,
		setupOptions{answerFlags: []string{"mask.public.users.email=nullify"}}, f.deps()))
	require.Contains(t, f.outText(), "mask.public.users.email was not used")
	require.Empty(t, f.decided)
}

func TestSetup_NoValueAndNoCopyNamesTheThreeWays(t *testing.T) {
	t.Parallel()
	for name, lookErr := range map[string]error{"none": nil, "nobody could look": errors.New("the provider said no")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := noProduction(t)
			f.hereErr = lookErr
			err := runSetup(context.Background(), f.env, setupOptions{}, f.deps())
			require.Equal(t, int(aferrors.ExitConfiguration), setupCodeOf(err))
			require.Zero(t, f.count("up"))
			out := f.outText()
			for _, way := range []string{"read only connection string for production", "af golden pull", "database.seed"} {
				require.Contains(t, out, way)
			}
			if lookErr != nil {
				require.Contains(t, out, lookErr.Error(), "not found and not looked are two answers")
			}
		})
	}
}

func TestSetup_ASeedAnswerLandsInTheManifest(t *testing.T) {
	t.Parallel()
	for name, run := range map[string]func(*fakeSetup) error{
		"typed": func(f *fakeSetup) error {
			f.typed = map[string]string{"test data": seedCommand}
			deps := f.deps()
			deps.interactive = true
			return runSetup(context.Background(), f.env, setupOptions{}, deps)
		},
		"as an answer": func(f *fakeSetup) error {
			return runSetup(context.Background(), f.env,
				setupOptions{yes: true, answerFlags: []string{"database.seed=" + seedCommand}}, f.deps())
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFakeSetup(t, setupTempDir(t), FormatText)
			f.stages = setupStages(nil)
			require.NoError(t, run(f), f.outText())
			require.Equal(t, seedCommand, f.saved().Database.Seed)
			require.Contains(t, f.outText(), "database.seed")
			require.NotContains(t, f.outText(), "start from the schema alone", "the copies have rows now")
			require.Equal(t, 1, f.count("up"))
		})
	}
}

func TestSetup_NoSeedAnswerMeansNone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		interactive bool
		opts        setupOptions
		asked       int
		typed       string
	}{
		"an empty line":       {true, setupOptions{}, 1, ""},
		"the word none":       {true, setupOptions{}, 1, "None"},
		"the word no":         {true, setupOptions{}, 1, " no "},
		"the letter n":        {true, setupOptions{}, 1, "n"},
		"an empty answer":     {true, setupOptions{answerFlags: []string{"database.seed="}}, 0, ""},
		"none as an answer":   {true, setupOptions{answerFlags: []string{"database.seed=none"}}, 0, ""},
		"--yes on a terminal": {true, setupOptions{yes: true}, 0, ""},
		"no terminal":         {false, setupOptions{}, 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFakeSetup(t, setupTempDir(t), FormatText)
			f.stages = setupStages(nil)
			f.typed = map[string]string{"test data": tc.typed}
			deps := f.deps()
			deps.interactive = tc.interactive
			require.NoError(t, runSetup(context.Background(), f.env, tc.opts, deps))
			require.Equal(t, tc.asked, strings.Count(strings.Join(f.prompts, "\n"), "test data"), f.prompts)
			require.Empty(t, f.saved().Database.Seed)
			require.Contains(t, f.outText(), "database.seed", "the way to get rows is said")
		})
	}
}

func TestSetup_ASeedCommandWithAPasswordIsNeitherSavedNorPrinted(t *testing.T) {
	t.Parallel()
	const password = "hunter2-of-ada"
	command := `psql "postgres://admin:` + password + `@db.example.com/app" -f seed.sql`
	for _, typed := range []bool{true, false} {
		f := newFakeSetup(t, setupTempDir(t), FormatText)
		f.stages = setupStages(nil)
		opts, deps := setupOptions{yes: true, answerFlags: []string{"database.seed=" + command}}, f.deps()
		if typed {
			f.typed = map[string]string{"test data": command}
			opts, deps = setupOptions{}, f.deps()
			deps.interactive = true
		}
		err := runSetup(context.Background(), f.env, opts, deps)
		said := f.outText()
		if err != nil {
			said += err.Error()
		}
		require.Contains(t, said, "holds a password or a key")
		require.NotContains(t, said, password)
		require.Empty(t, f.saved().Database.Seed)
		require.Zero(t, f.count("up"))
	}
}

func TestSetup_AnExistingSeedIsNeverOverwritten(t *testing.T) {
	t.Parallel()
	const have = startManifest + "database:\n  provider: docker\n  seed: make fill # ours\n"
	start := func(t *testing.T) *fakeSetup {
		t.Helper()
		dir := setupTempDir(t)
		writeManifest(t, dir, have)
		f := newFakeSetup(t, dir, FormatText)
		f.stages = setupStages(map[string]StageState{"a manifest": StageDone})
		return f
	}
	same := func(t *testing.T, f *fakeSetup) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(f.dir, "antifailure.yaml"))
		require.NoError(t, err)
		require.Equal(t, have, string(got))
	}
	t.Run("nothing is asked", func(t *testing.T) {
		t.Parallel()
		f := start(t)
		f.typed = map[string]string{"test data": "other"}
		deps := f.deps()
		deps.interactive = true
		require.NoError(t, runSetup(context.Background(), f.env, setupOptions{}, deps))
		require.Empty(t, f.prompts)
		same(t, f)
	})
	t.Run("another answer is not used, and that is said", func(t *testing.T) {
		t.Parallel()
		f := start(t)
		require.NoError(t, runSetup(context.Background(), f.env, setupOptions{answerFlags: []string{"database.seed=other"}}, f.deps()))
		require.Contains(t, f.outText(), "the answer for database.seed was not used")
		same(t, f)
	})
	t.Run("a yes to production does not replace it either", func(t *testing.T) {
		t.Parallel()
		f := start(t)
		err := runSetup(context.Background(), f.env, setupOptions{answerFlags: []string{"database.source=yes"}}, f.deps())
		require.ErrorContains(t, err, "remove database.seed")
		same(t, f)
	})
}

// A copy is made from production or by a seed, never both.
func TestSetup_ASeedBesideProductionIsRefused(t *testing.T) {
	t.Parallel()
	for _, other := range []string{"database.source=yes", "database.source_url_env=PROD_URL"} {
		f := newFakeSetup(t, setupTempDir(t), FormatText)
		f.stages = setupStages(nil)
		err := runSetup(context.Background(), f.env, setupOptions{answerFlags: []string{"database.seed=make fill", other}}, f.deps())
		require.ErrorContains(t, err, "never both", other)
	}
	f := noProduction(t)
	err := runSetup(context.Background(), f.env, setupOptions{answerFlags: []string{"database.seed=make fill"}}, f.deps())
	require.ErrorContains(t, err, "remove database.source_url_env")
	require.Empty(t, f.saved().Database.Seed)
}

// An app copy keeps its database, so rows do not appear in one that already runs.
func TestSetup_ANewSeedSaysThatARunningCopyKeepsItsDatabase(t *testing.T) {
	t.Parallel()
	dir := setupTempDir(t)
	writeManifest(t, dir, startManifest)
	f := newFakeSetup(t, dir, FormatText)
	f.stages = setupStages(map[string]StageState{"a manifest": StageDone})
	f.running = []string{"web"}
	require.NoError(t, runSetup(context.Background(), f.env, setupOptions{answerFlags: []string{"database.seed=make fill"}}, f.deps()))
	require.Contains(t, f.outText(), "keeps the database it has. For the test data, run af down, then af setup again")
}

// af up prints one and the report shows the other.
func TestEmptySourceSentence_TheReportSaysTheSameWords(t *testing.T) {
	require.Equal(t, env.EmptySourceSentence, strings.NewReplacer("`", "", "**", "").Replace(report.EmptySourceSentence))
}
