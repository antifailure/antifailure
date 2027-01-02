package env

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// byEffect stands in for the answer that the seeds give.
const byEffect = "the effect of the seed was asked"

func setupOf(c checkout, m *schema.Manifest) string {
	o := c.orchestrator()
	o.opts.Manifest = m
	// The two runs of the old command need containers. seedeffect_live_test.go does them.
	o.seeds.asked, o.seeds.why = true, byEffect
	_, why := o.sameSetup(context.Background())
	return why
}

func shopManifest() *schema.Manifest {
	return &schema.Manifest{
		Name:     "shop",
		Services: []schema.Service{{Name: "server", Path: "server", Kind: "web", Command: "python3 server/app.py"}},
		Database: &schema.Database{MaskingRules: "rules/mask.yaml", Seed: `psql "$DATABASE_URL" -f db/seed.sql`},
	}
}

func TestAChangedSetupExcusesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		do   func(checkout)
		says string
	}{
		"a file of the application":     {func(c checkout) { c.write("server/app.py", "three\n") }, byEffect},
		"a document":                    {func(c checkout) { c.write("README.md", "x") }, byEffect},
		"a new file of the application": {func(c checkout) { c.write("server/views.py", "x") }, byEffect},
		"the manifest":                  {func(c checkout) { c.write("antifailure.yaml", "name: other") }, "the change touches the manifest"},
		"the masking rules":             {func(c checkout) { c.write("rules/mask.yaml", "x") }, "the change touches the masking rules"},
		"an environment file":           {func(c checkout) { c.write("server/.env.production", "A=1") }, "the change touches settings"},
		"a pull request template":       {func(c checkout) { c.write(".github/pull_request_template.md", "x") }, byEffect},
		"a pipeline":                    {func(c checkout) { c.write(".github/workflows/ci.yml", "x") }, "the change touches settings"},
		"the seed":                      {func(c checkout) { c.write("db/seed.sql", "x") }, byEffect},
		"the seed of the personas":      {func(c checkout) { c.write("tools/person.sql", "x") }, byEffect},
		"rows nobody names":             {func(c checkout) { c.write("tools/names.csv", "x") }, byEffect},
	} {
		for _, committed := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				c := pullRequest(t)
				c.write("db/seed.sql", "select 1;\n")
				c.write("tools/person.sql", "select 1;\n")
				c.commit()
				c.git("update-ref", "refs/remotes/origin/main", "HEAD")
				tc.do(c)
				if committed {
					c.commit()
				}
				why := setupOf(c, shopManifest())
				require.Contains(t, why, tc.says)
			})
		}
	}
}

func TestAnArchiveNeedsNoSecondSeed(t *testing.T) {
	c := checkout{t: t, root: t.TempDir()}
	c.write("db/shop.dump", "PGDMP\x01\x00")
	c.write("db/list", "1")
	c.write("db/dir/toc.dat", "PGDMP\x01\x00")
	c.write("page.ts", "x")
	require.NoError(t, os.Symlink("../page.ts", filepath.Join(c.root, "db/linked.dump")))
	const app = "web/fr.json"
	for command, changed := range map[string]string{
		`pg_restore --no-owner -d "$DATABASE_URL" db/shop.dump`:                     app,
		`pg_restore --clean --if-exists -O --dbname="$DATABASE_URL" ./db/shop.dump`: app,
		"": "seed.sql",
	} {
		require.True(t, readsOnlyItsArchive(c.root, command, []string{changed}), command)
	}
	for command, changed := range map[string]string{
		`pg_restore -d "$DATABASE_URL" db/shop.dump`:                  "db/shop.dump",
		`pg_restore -d "$DATABASE_URL" db/dir`:                        "db/dir/toc.dat",
		`pg_restore -d "$DATABASE_URL" ./db/dir`:                      app,
		`pg_restore -Ldb/list -d "$DATABASE_URL" db/shop.dump`:        "db/list",
		`pg_restore -cLdb/list -d "$DATABASE_URL" db/shop.dump`:       "db/list",
		`pg_restore --filter=db/list -d "$DATABASE_URL" db/shop.dump`: app,
		`pg_restore -d "$DATABASE_URL" /db/shop.dump`:                 app,
		`pg_restore -d "$DATABASE_URL" ../shop.dump`:                  app,
		`cd db && pg_restore -d "$DATABASE_URL" shop.dump`:            app,
		`make seed`: "Makefile",
		`pg_restore --use-list=db/list -d "$DATABASE_URL" db/shop.dump`: "db/list",
		`pg_restore -L db/list -d "$DATABASE_URL" db/shop.dump`:         "db/list",
		`pg_restore -d "$DATABASE_URL" db/linked.dump`:                  "page.ts",
		`pg_restore -d "$DATABASE_URL" "$DUMP"`:                         app,
		`pg_restore -d "$DATABASE_URL" gone.dump`:                       app,
		`pg_restore -d "$DATABASE_URL" db/shop.dump && node page.ts`:    app,
		`psql "$DATABASE_URL" -f db/list`:                               app,
		`node db/list`:                                                  app,
	} {
		require.False(t, readsOnlyItsArchive(c.root, command, []string{changed}), command)
	}
}

// What it makes can only be compared in a database.
func TestAPersonaCommandNeedsADatabase(t *testing.T) {
	c := pullRequest(t)
	c.write("server/app.py", "three\n")
	o := c.orchestrator()
	o.opts.Manifest = &schema.Manifest{Name: "x", Auth: &schema.Auth{Adapter: schema.AuthSeed, Seed: "node person.js"}, Personas: []schema.Persona{{Name: "owner"}}}
	_, why := o.sameSetup(t.Context())
	require.Contains(t, why, "it is not known whether the change also changed the test users: there is no database to compare them in")

	o = c.orchestrator()
	o.opts.Manifest = &schema.Manifest{Name: "x", Auth: &schema.Auth{Adapter: schema.AuthSeed, Seed: "node person.js"}, Personas: []schema.Persona{{Name: "guest", Login: schema.LoginNone}}}
	_, why = o.sameSetup(t.Context())
	require.Empty(t, why, "nobody signs in, so it never runs")
}

// The interface runs in an environment of its own, beside this one.
func TestOneRunComparesOnce(t *testing.T) {
	c := pullRequest(t)
	c.write("server/app.py", "three\n")
	var tries atomic.Int32
	o := c.orchestrator()
	opts := o.opts
	opts.Manifest = &schema.Manifest{Name: "x", Auth: &schema.Auth{Adapter: schema.AuthSeed, Seed: "node person.js"}, Personas: []schema.Persona{{Name: "owner"}}}
	opts.Progress = func(line string) {
		if strings.Contains(line, "running the command of the version before this change twice") {
			tries.Add(1)
		}
	}
	o, err := New(opts)
	require.NoError(t, err)
	side, err := o.interfaceOrchestrator("golden")
	require.NoError(t, err)
	_, first := side.sameSetup(t.Context())
	_, second := o.sameSetup(t.Context())
	require.NotEmpty(t, first)
	require.Equal(t, first, second)
	require.EqualValues(t, 1, tries.Load())
}

// Whoever opens the pull request chooses the name.
func TestAChangedFileCannotSpeakInTheReason(t *testing.T) {
	c := pullRequest(t)
	name := "rules/mask.yaml/x\u202ehello"
	if runtime.GOOS != "windows" {
		name += "\n::error::hello\x1b[31m" // no file has such a name there
	}
	c.write(name, "x")
	c.commit()
	o := c.orchestrator()
	o.opts.Manifest = shopManifest()
	rep := &uiinspect.Report{Findings: []uiinspect.Finding{{Kind: "low_contrast", Severity: "defect"}}}
	(&targetBranch{of: o}).ask(context.Background(), "server", nil, rep, []int{0})
	require.Contains(t, rep.NotCompared, "the change touches the masking rules, rules/mask.yaml/x?hello")
	require.NotContains(t, rep.NotCompared, "\n")
	require.NotContains(t, rep.NotCompared, "\x1b")
	require.Nil(t, rep.Findings[0].Before)
}

func TestAFileTheManifestNamesIsPartOfTheSetup(t *testing.T) {
	m := shopManifest()
	m.Database.Seed = ""
	m.Egress = &schema.Egress{Rules: []schema.EgressRule{{Host: "api.test", Mode: schema.ModeMock, Fixtures: "mocks"}}}
	require.Contains(t, setupChanged(t.TempDir(), m, []string{"mocks/api.json"}, nil), "which the manifest names")
	require.Empty(t, setupChanged(t.TempDir(), m, []string{"server/mocks.py"}, nil), "a service's own folder is in its image")
}

func TestWhereNobodyCanSayWhatTheChangeBeganAt(t *testing.T) {
	c := pullRequest(t)
	c.env["GITHUB_BASE_REF"] = "release"
	require.Contains(t, setupOf(c, shopManifest()), "is not in this checkout")

	c = pullRequest(t)
	c.git("checkout", "-q", "main")
	require.Contains(t, setupOf(c, shopManifest()), "this is the target branch itself")

	c = pullRequest(t)
	c.git("update-index", "--assume-unchanged", "server/app.py")
	require.Contains(t, setupOf(c, shopManifest()), "could not list")
}

// Both sides run the image that a registry holds, so nothing in it can be told apart.
func TestAPublishedImageIsNotCompared(t *testing.T) {
	c := pullRequest(t)
	c.write("server/views.py", "x")
	m := shopManifest()
	m.Database, m.Auth = nil, nil
	require.Empty(t, setupOf(c, m))
	m.Services = append(m.Services, schema.Service{Name: "side", Build: &schema.Build{Strategy: schema.BuildImage}})
	for image, compared := range map[string]bool{
		"redis":                                      true,
		"redis:7-alpine":                             true,
		"docker.io/library/postgres:17":              true,
		"docker.io/axllent/mailpit":                  true,
		"axllent/mailpit:v1":                         true,
		"mailhog/mailhog":                            true,
		"redis:7@sha256:" + strings.Repeat("ab", 32): true,
		"registry.test/pages:latest":                 false,
		"ghcr.io/acme/redis":                         false,
		"ghcr.io/redis":                              false,
		"localhost:5000/redis":                       false,
		"acme/redis:7":                               false,
		"redis-custom":                               false,
		"mailpit":                                    false,
		"library/axllent/mailpit":                    false,
		"${REGISTRY}/redis":                          false,
		"redis:${TAG}":                               false,
	} {
		m.Services[1].Build.Image, m.Services[1].Build.External = image, false
		if compared {
			require.Empty(t, setupOf(c, m), image)
		} else {
			require.Regexp(t, `^side runs the image .*, which both sides would run \(external: true under its build says that this project does not make it\)$`, setupOf(c, m), image)
		}
		m.Services[1].Build.External = true
		require.Empty(t, setupOf(c, m), "%s, which the project says is not its own", image)
	}
	m.Services = m.Services[:1]
	c.write("server/Dockerfile", "FROM redis:7\n")
	require.Contains(t, setupOf(c, m), "server runs the image redis", "it is built here")
	m.Services[0].Build = &schema.Build{Strategy: schema.BuildDockerfile, Image: "redis"}
	require.Contains(t, setupOf(c, m), "server runs the image redis", "and an image beside that says nothing")
}

func TestAPackageFileStopsOnlyWhatReadsIt(t *testing.T) {
	const old = `{"version":"1.0.0","dependencies":{"react":"18.0.0","@supabase/supabase-js":"2.0.0"}}`
	setup := func(t *testing.T, seed, now string) string {
		c := pullRequest(t)
		c.write("db/seed.sql", "select 1;\n")
		c.write("package.json", old)
		c.write("web/package.json", old)
		for _, p := range []string{"package-lock.json", "pnpm-lock.yaml", "yarn.lock"} {
			c.write(p, "1")
		}
		c.commit()
		c.git("update-ref", "refs/remotes/origin/main", "HEAD")
		for _, p := range []string{"package-lock.json", "pnpm-lock.yaml", "web/yarn.lock"} {
			c.write(p, "2")
		}
		c.write("web/package.json", now)
		c.commit()
		m := shopManifest()
		m.Database.Seed, m.Personas = seed, []schema.Persona{{Name: "owner"}}
		return setupOf(c, m)
	}
	const dump = `psql "$DATABASE_URL" -f db/seed.sql`
	require.Equal(t, byEffect, setup(t, dump, `{"version":"1.0.1","dependencies":{"react":"19.0.0","@supabase/supabase-js":"2.1.0"}}`))
	require.Equal(t, byEffect, setup(t, dump, `{"devDependencies":{"@supabase/supabase-js":"2.0.0"}}`))
	require.Contains(t, setup(t, "node db/seed.js", `{"version":"1.0.1","dependencies":{"@supabase/supabase-js":"2.0.0"}}`), byEffect)
	for _, now := range []string{
		`{"dependencies":{"@supabase/supabase-js":"2.0.0","@supabase/ssr":"1.0.0"}}`, `{"dependencies":{"react":"18.0.0"}}`, `{"dependencies":`, ``,
	} {
		require.Contains(t, setup(t, dump, now), "web/package.json, which decides how a persona is signed in", now)
	}
	c := pullRequest(t)
	c.write("web/package.json", old)
	c.commit()
	m := shopManifest()
	m.Database, m.Auth, m.Personas = nil, nil, []schema.Persona{{Name: "owner"}}
	require.Contains(t, setupOf(c, m), "web/package.json, which decides", "it was not there before")
	m.Personas = nil
	require.Empty(t, setupOf(c, m), "nobody signs in")
}

func TestWhatIsCommittedInTheStateDirectoryCounts(t *testing.T) {
	start := func(t *testing.T) (checkout, *schema.Manifest) {
		c := pullRequest(t)
		c.write("db/seed.sql", "select 1;\n")
		c.write("tools/person.sql", "select 1;\n")
		c.write(StateDir+"/seed.sql", "select 1;\n")
		c.git("add", "-f", StateDir)
		c.commit()
		c.git("update-ref", "refs/remotes/origin/main", "HEAD")
		c.commit("--allow-empty")
		m := shopManifest()
		m.Database.Seed = `psql "$DATABASE_URL" -f ` + StateDir + "/seed.sql"
		return c, m
	}
	c, m := start(t)
	require.Empty(t, setupOf(c, m), "nothing changed")
	c.write(StateDir+"/report.sql", "what a run leaves\n")
	require.Empty(t, setupOf(c, m), "a file of the run itself")

	c.write(StateDir+"/seed.sql", "select 2;\n")
	require.Contains(t, setupOf(c, m), byEffect, "not committed")
	c.git("add", "-f", StateDir+"/seed.sql")
	c.commit()
	require.Contains(t, setupOf(c, m), byEffect)

	c, m = start(t)
	m.Database.Seed, m.Database.MaskingRules = "", StateDir+"/mask.yaml"
	c.write(StateDir+"/mask.yaml", "x")
	c.git("add", "-f", StateDir+"/mask.yaml")
	c.commit()
	require.Contains(t, setupOf(c, m), "the change touches the masking rules")
}

func TestSettingsFileBoundaries(t *testing.T) {
	for _, p := range []string{"app/.envrc", ".github/workflows/test.yml", "app/.forgejo/workflows/test.yml",
		"../.github/workflows/test.yml", ".github/actions/up/action.yml", ".github/scripts/env.sh",
		".github/workflows/ask.md", ".github/actions/up/README.md", ".github/actions/CODEOWNERS", ".github/.env"} {
		require.True(t, settingsFile(p), p)
	}
	for _, p := range []string{"app/.github-old/test.yml", "app/prefix.github/test.yml", "app/.forgejo", "app/config.go",
		".github/pull_request_template.md", "../.github/pull_request_template.md", ".github/CODEOWNERS",
		".github/ISSUE_TEMPLATE/bug.yml", ".github/PULL_REQUEST_TEMPLATE/a.txt", ".github/FUNDING.yml", ".github/dependabot.yml"} {
		require.False(t, settingsFile(p), p)
	}
}

func BenchmarkSettingsFile(b *testing.B) {
	for b.Loop() {
		settingsFile("server/internal/orders/service.go")
	}
}
