package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/hostshell"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestSeedRoot_TheSeedRunsThereAndNobodyElseTakesTheGolden(t *testing.T) {
	root, old := t.TempDir(), t.TempDir()
	for dir, says := range map[string]string{root: "the change", old: "the version before"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "says"), []byte(says), 0o600))
	}
	const seed = "cp says $DATABASE_URL"
	of := func(seedRoot, seed string) *Orchestrator {
		o, err := New(Options{Root: root, SeedRoot: seedRoot, Branch: "feature",
			Manifest: &schema.Manifest{Name: "shop", Database: &schema.Database{Seed: seed}}})
		require.NoError(t, err)
		return o
	}
	id := func(o *Orchestrator) string {
		p, err := o.provenanceOf()
		require.NoError(t, err)
		return p.digest()
	}
	require.NotEqual(t, id(of("", seed)), id(of(old, seed)))
	policy, err := of("", seed).GoldenPolicy()
	require.NoError(t, err)
	gone := policy.OldSeed
	require.Equal(t, gone, id(of(old, seed)), "af golden gc finds it, whatever folder it ran in")
	mine, err := of("", seed).GoldenIdentity()
	require.NoError(t, err)
	require.NotEqual(t, mine, gone)
	require.Equal(t, id(of("", "")), id(of(old, "")), "without a seed both are the same empty database")
	for _, c := range [][2]string{{"", "the change"}, {old, "the version before"}} {
		out := filepath.Join(t.TempDir(), "out")
		require.NoError(t, of(c[0], seed).runSeed(context.Background(), nil, seed, secrets.New(out)))
		body, err := os.ReadFile(out)
		require.NoError(t, err)
		require.Equal(t, c[1], string(body))
	}
}

func TestCopyDependencies(t *testing.T) {
	root := t.TempDir()
	put := func(name, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(body), 0o600))
	}
	put(".gitignore", "node_modules/\n.env\ndist/\nvendor/\nmyenv/\n"+StateDir+"/\n")
	put("node_modules/pg/index.js", "pg")
	put("web/node_modules/a.js", "a")
	put("vendor/b.php", "b")
	put("myenv/pyvenv.cfg", "home = x")
	put("web/page.js", "tracked")
	put("dist/seed.js", "built from the change")
	put(".env", "A=1")
	put(StateDir+"/state.db", "state")
	require.NoError(t, os.Symlink("pg/index.js", filepath.Join(root, "node_modules/link")))
	o := &Orchestrator{opts: Options{Root: root}}
	ctx := context.Background()
	require.NoError(t, exec.Command("git", "init", "-q", root).Run())
	for _, args := range [][]string{{"add", ".gitignore", "web/page.js"}} {
		_, err := o.askGit(ctx, args...)
		require.NoError(t, err)
	}
	to := t.TempDir()
	require.NoError(t, o.copyDependencies(ctx, "node_modules/.bin/tsx db/distance.ts", to))
	for _, name := range []string{"node_modules/pg/index.js", "node_modules/link", "web/node_modules/a.js", "vendor/b.php", "myenv/pyvenv.cfg"} {
		require.FileExists(t, filepath.Join(to, name))
	}
	for _, name := range []string{"dist", ".env", StateDir, "web/page.js"} {
		require.NoFileExists(t, filepath.Join(to, name))
		require.NoDirExists(t, filepath.Join(to, name))
	}
	for seed, names := range map[string]string{"node dist/seed.js": "dist", "node ./dist/seed.js": "dist", ". ./.env && node a.js": ".env"} {
		require.ErrorContains(t, o.copyDependencies(ctx, seed, t.TempDir()), "the seed command uses "+names+",")
	}
}

func TestShortCause(t *testing.T) {
	missing := hostshell.ShellError("exec: /bin/sh: stat /bin/sh: no such file or directory")
	require.Contains(t, ShortCause(fmt.Errorf("the base twin did not come up: %w", missing)), "plain words")
	failed := aferrors.Coded(aferrors.AFRUN005, "service", "web migration", "code", "1\nzed is taken")
	require.Equal(t, "AF-RUN-005 in web migration, the log of this run has the details", ShortCause(fmt.Errorf("up: %w", failed)))
	require.Equal(t, "the log of this run has the details", ShortCause(errors.New("zed is taken")))
	require.Equal(t, "the seed has none", ShortCause(fmt.Errorf("x: %w", whyNot("the seed has none"))))
}

func TestWithoutPort(t *testing.T) {
	web, job := schema.Service{Name: "web", Kind: schema.ServiceWeb, Port: 80}, schema.Service{Name: "nightly", Kind: schema.ServiceCron}
	require.Empty(t, withoutPort(&schema.Manifest{Services: []schema.Service{web, job}}))
	require.Equal(t, "queue", withoutPort(&schema.Manifest{Services: []schema.Service{web, {Name: "queue", Kind: schema.ServiceWorker}}}))
}

// A seed script beside the migrations is no other setting for a base that ran its own.
func TestSettingsUnlike_ABaseThatFilledItsOwnDatabase(t *testing.T) {
	root := t.TempDir()
	put := func(name, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(body), 0o600))
	}
	o := &Orchestrator{opts: Options{Root: root}}
	put("antifailure.yaml", settingsYAML+"database:\n  provider: docker\n  version: 17\n  seed: node db/fill.js\n")
	put("db/fill.js", "a")
	put("mocks/pay.yaml", "a")
	put(".github/workflows/ci.yml", "a")
	ctx := context.Background()
	require.NoError(t, exec.Command("git", "init", "-q", root).Run())
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-qm", "base"}} {
		_, err := o.askGit(ctx, args...)
		require.NoError(t, err)
	}
	m, err := manifest.Load(filepath.Join(root, manifest.FileName))
	require.NoError(t, err)
	o.opts.Manifest = m
	put("db/fill.js", "b")
	require.Contains(t, o.settingsUnlike(ctx, "HEAD", false), "db/fill.js is different")
	require.Empty(t, o.settingsUnlike(ctx, "HEAD", true))
	put(".github/workflows/ci.yml", "b")
	require.Contains(t, o.settingsUnlike(ctx, "HEAD", false), ".github/workflows/ci.yml is different")
	require.Empty(t, o.settingsUnlike(ctx, "HEAD", true), "both versions were started from here")
	put("mocks/pay.yaml", "b")
	require.Contains(t, o.settingsUnlike(ctx, "HEAD", true), "mocks/pay.yaml is different")
}

func TestAllStarted_NamesAServiceThatIsMissing(t *testing.T) {
	o := &Orchestrator{progress: func(string) {}, opts: Options{Redactor: redact.New(), Getenv: func(string) string { return "" }}}
	up := &Result{Services: []provider.RunningService{{Name: "web", State: "running"}, {Name: "migrator", State: provider.NotStarted}}}
	require.EqualError(t, o.allStarted(up, nil, "this change", " there"), "this change did not start migrator there")
	up.Services = up.Services[:1]
	require.NoError(t, o.allStarted(up, nil, "this change", " there"))
	require.ErrorContains(t, o.allStarted(nil, errors.New("zed is taken"), "this change", " there"), "this change did not start there (the log")
}

func TestRestarted_KeepsTheShortLifetime(t *testing.T) {
	o, err := New(Options{Root: t.TempDir(), Branch: "feature", Manifest: &schema.Manifest{Name: "shop"}})
	require.NoError(t, err)
	o.MarkEphemeral(time.Hour)
	again, err := o.restarted(1)
	require.NoError(t, err)
	require.Equal(t, time.Hour, again.ephemeralTTL)
}

func TestEmptiedAt_EachTimeByItself(t *testing.T) {
	got := emptiedAt(&Result{Sessions: &SessionsReport{
		Branch: personas.EmptiedSessions{Taken: []personas.Taken{
			{Table: "public.sessions", Count: 3}, {Table: "public.sessions", Column: "token", Count: 2},
			{Table: "public.users", Column: "seen", Count: 4, How: personas.SessionReference}, {Table: "public.orders", Column: "cart", Count: 5, How: personas.FurtherReference},
		}},
		Migrated: personas.EmptiedSessions{Taken: []personas.Taken{{Table: "public.sessions", Count: 1}, {Table: "public.accounts", Column: "id_token", Count: 6, How: personas.ProviderToken}}},
	}})
	require.Equal(t, insights.Emptied{
		Old: map[insights.TakenFrom]insights.Taken{
			{Table: "public.sessions"}:                  {Count: 3, Why: goneWithSession},
			{Table: "public.sessions", Column: "token"}: {Count: 2, Why: goneWithSession},
			{Table: "public.users", Column: "seen"}:     {Count: 4, Why: "Antifailure takes the reference to a session off at every start"},
			{Table: "public.orders", Column: "cart"}:    {Count: 5, Why: "Antifailure takes the reference to a record that goes with a session off at every start"},
		},
		New: map[insights.TakenFrom]insights.Taken{
			{Table: "public.sessions"}:                     {Count: 1, Why: goneWithSession},
			{Table: "public.accounts", Column: "id_token"}: {Count: 6, Why: "Antifailure clears the tokens of real people at every start"},
		},
	}, got)
	require.Empty(t, emptiedAt(&Result{}))
}

const goneWithSession = "Antifailure removes real people's sessions and what belongs to them at every start"
