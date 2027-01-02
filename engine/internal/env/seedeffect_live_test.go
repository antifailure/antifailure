package env

import (
	"context"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/insights"
	reportpkg "github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// TestSeedHelper is no test. It is the program that the seed scripts below call, since a
// machine need not have psql.
func TestSeedHelper(t *testing.T) {
	if os.Getenv("AF_SEED_HELPER_RUNS") == "" {
		return
	}
	conn, err := pgx.Connect(t.Context(), os.Getenv("DATABASE_URL"))
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	for _, name := range flag.Args() {
		body, err := os.ReadFile(name)
		require.NoError(t, err)
		_, err = conn.Exec(t.Context(), string(body))
		require.NoError(t, err)
	}
}

// seededShop is a clone with a seed script that uses a file of the application.
func seededShop(t *testing.T) checkout {
	t.Helper()
	c := pullRequest(t)
	c.write("db/seed.sh", "set -e\nexport AF_SEED_HELPER_RUNS=1\n\"$AF_SEED_HELPER\" -test.run '^TestSeedHelper$' db/tables.sql server/roles.sql $(ls db/migrations/*.sql)\n")
	c.write("db/tables.sql", `CREATE TABLE people (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), role int, email text, made timestamptz DEFAULT now());`)
	c.write("server/roles.sql", `INSERT INTO people (role,email) SELECT CASE WHEN i=1 THEN 9 ELSE 1 END, 'p'||i||'@shop.example' FROM generate_series(1,50) i;`)
	c.write("db/migrations/1.sql", "ALTER TABLE people ADD COLUMN note text;")
	c.write("db/migrations/2.sql", "CREATE ROLE clerk LOGIN; GRANT SELECT ON people TO clerk;")
	c.write("db/compose.sh", "docker compose exec web seed")
	c.commit()
	c.git("push", "-q", "origin", "HEAD:refs/heads/next")
	c.git("update-ref", "refs/remotes/origin/main", "HEAD")
	return c
}

// leftOver is every container of this checkout by its number, and of its environments.
func leftOver(t *testing.T, cli *client.Client, project, root string) map[string]string {
	t.Helper()
	got, err := cli.ContainerList(t.Context(), client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", dockerutil.LabelManaged)})
	require.NoError(t, err)
	out := map[string]string{}
	for _, c := range got.Items {
		if env := c.Labels[dockerutil.LabelEnv]; strings.HasPrefix(env, project+"-") || c.Labels[dockerutil.LabelProject] == dockerutil.ProjectScope(root) {
			out[c.ID] = env
		}
	}
	return out
}

// askedByEffect fills a database copy with the seed of the change, in another checkout, and
// asks whether both sides had the same data. It checks that nothing is left.
func askedByEffect(t *testing.T, c checkout, seed string, persona ...string) (why, said string) {
	t.Helper()
	if os.Getenv("AF_SKIP_DOCKER") != "" {
		t.Skip("skipped: AF_SKIP_DOCKER is set and this starts databases")
	}
	t.Setenv("AF_SEED_HELPER", os.Args[0])
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	cli, err := client.New(client.FromEnv)
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()

	// A name of its own, because another run on this machine can be at the same test, and
	// each would take the databases of the other for its own.
	project := "shop" + dockerutil.ProjectScope(c.root)[:8]
	var lines strings.Builder
	var mu sync.Mutex
	o, err := New(Options{Root: c.root, Branch: "work", Getenv: func(k string) string { return c.env[k] },
		Manifest: &schema.Manifest{Name: project, Database: &schema.Database{Version: 17, Seed: seed}},
		Progress: func(line string) { mu.Lock(); defer mu.Unlock(); lines.WriteString(line + "\n") }})
	require.NoError(t, err)
	for _, command := range persona {
		o.opts.Manifest.Auth = &schema.Auth{Adapter: schema.AuthSeed, Seed: command}
		o.opts.Manifest.Personas = []schema.Persona{{Name: "owner", Email: "owner@example.test", Role: "owner"}}
	}
	// The copy comes from another checkout, which masks the same addresses in another way.
	opts := o.opts
	opts.Root = filepath.Join(t.TempDir(), "elsewhere")
	require.NoError(t, os.CopyFS(opts.Root, os.DirFS(c.root)))
	other, err := New(opts)
	require.NoError(t, err)
	made, err := other.RefreshGolden(ctx)
	require.NoError(t, err)
	defer func() { require.NoError(t, other.DestroyGolden(context.WithoutCancel(ctx), made.Version)) }()
	o.opts.PinGolden, o.seedTook = made.Version, other.seedTook
	policy, err := o.GoldenPolicy()
	require.NoError(t, err)
	before := leftOver(t, cli, project, c.root)

	_, why = o.sameSetup(ctx)
	_, again := o.sameSetup(ctx)
	require.Equal(t, why, again)
	for _, data := range []string{"data", "users"} {
		require.LessOrEqual(t, strings.Count(lines.String(), "to see whether the test "+data), 1, "it ran again for the same answer")
	}

	kept := goldensMadeFor(t, ctx, o.Goldens, policy.OldSeed)
	for id := range kept {
		require.NoError(t, o.DestroyGolden(ctx, id))
	}
	require.Empty(t, kept, "an old seed became a database copy")
	after := leftOver(t, cli, project, c.root)
	for id := range after {
		if _, had := before[id]; !had {
			_, err := cli.ContainerRemove(t.Context(), id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
			require.NoError(t, err)
		}
	}
	require.Equal(t, before, after, "a database was left")
	t.Log(lines.String())
	return why, lines.String()
}

func TestLiveSeedEffect_OneChangedComment(t *testing.T) {
	c := seededShop(t)
	c.write("server/app.py", "two # a comment\n")
	c.write("server/fr.json", "{}")
	c.write("db/other/2.sql", "a migration that the app runs, not the seed")
	c.commit()
	why, said := askedByEffect(t, c, "sh db/seed.sh")
	require.Empty(t, why)
	require.Contains(t, said, "old seed 1: ")
	require.Contains(t, said, "old seed 2: ")
	require.Contains(t, said, "new seed: ")
	require.Contains(t, said, "the same test data as before the change. New in every run, so only their kind was compared: public.people.id, public.people.made")
}

// The seed is held up when it makes the copy and in the first comparison, and never again.
func TestLiveSeedEffect_ASeedThatWasHeldUpOnce(t *testing.T) {
	c := seededShop(t)
	runs := filepath.ToSlash(filepath.Join(t.TempDir(), "runs"))
	script, err := os.ReadFile(filepath.Join(c.root, "db", "seed.sh"))
	require.NoError(t, err)
	c.write("db/seed.sh", string(script)+"echo >> '"+runs+"'\n[ $(wc -l < '"+runs+"') -gt 2 ] || sleep 30\n")
	c.commit()
	why, said := askedByEffect(t, c, "sh db/seed.sh")
	require.Empty(t, why)
	require.Equal(t, 1, strings.Count(said, "Running all three again"), said)
	require.Contains(t, said, "only times differ (the times in made of public.people)")
	require.Contains(t, said, "the same test data as before the change")
}

func TestAComparisonRunsAgainOnlyForASeedThatWasHeldUp(t *testing.T) {
	held := insights.SameData{Differs: []string{"public.people"}, How: []string{"the times in made of public.people"}, HeldUp: true}
	role := insights.SameData{Differs: []string{"public.people"}, How: []string{"the values in role of public.people"}}
	const differs = "the seed as it is now fills public.people differently than before the change"
	for name, tc := range map[string]struct {
		answers []insights.SameData
		runs    int
		why     string
	}{
		"held up once":                        {[]insights.SameData{held, {}}, 2, ""},
		"held up twice":                       {[]insights.SameData{held, held, {}}, 3, ""},
		"slow every time":                     {[]insights.SameData{held, held, held, {}}, 3, differs},
		"another role":                        {[]insights.SameData{role, {}}, 1, differs},
		"held up, and then another role":      {[]insights.SameData{held, role, {}}, 2, differs},
		"held up, and then it cannot be read": {[]insights.SameData{held, {Unread: "no rows"}, {}}, 2, "it is not known whether the change also changed the test data: no rows"},
	} {
		t.Run(name, func(t *testing.T) {
			runs := 0
			why := pullRequest(t).orchestrator().tryOld(t.Context(), "sh seed.sh", "test data", "the seed", "HEAD", nil,
				func(context.Context, string) (insights.SameData, error) {
					runs++
					return tc.answers[runs-1], nil
				})
			require.Equal(t, tc.why, why)
			require.Equal(t, tc.runs, runs)
		})
	}
	runs := 0
	why := pullRequest(t).orchestrator().tryOld(t.Context(), "sh seed.sh", "test data", "the seed", "HEAD", nil,
		func(context.Context, string) (insights.SameData, error) {
			if runs++; runs > 1 {
				return insights.SameData{}, whyNot("the old seed failed")
			}
			return held, nil
		})
	require.Contains(t, why, "it is not known whether the change also changed the test data: ")
	require.Equal(t, 2, runs)
}

// A small machine fills two databases at once, not three.
func TestLiveSeedEffect_OneAfterTheOther(t *testing.T) {
	was := besideEachOther
	besideEachOther = false
	t.Cleanup(func() { besideEachOther = was })
	c := seededShop(t)
	c.write("server/roles.sql", "INSERT INTO people (role) SELECT 1 FROM generate_series(1,50) i;")
	why, said := askedByEffect(t, c, "sh db/seed.sh")
	require.Equal(t, "the test data is not the same: the seed as it is now fills public.people differently than before the change", why)
	for _, old := range []string{"old seed 1: ", "old seed 2: "} {
		require.Less(t, strings.LastIndex(said, old), strings.Index(said, "new seed: "))
	}
}

func TestLiveSeedEffect_TheChangeReachesTheData(t *testing.T) {
	for name, tc := range map[string]struct {
		where string
		do    func(checkout)
	}{
		"a role in a file of the app": {"public.people", func(c checkout) {
			c.write("server/roles.sql", `INSERT INTO people (role) SELECT 1 FROM generate_series(1,50) i;`)
		}},
		"a migration that the seed runs": {"public.people", func(c checkout) {
			c.write("db/migrations/3.sql", "ALTER TABLE people ADD COLUMN plan text DEFAULT 'free';")
		}},
		"a role that sees every row": {"the roles", func(c checkout) { c.write("db/migrations/3.sql", "ALTER ROLE clerk BYPASSRLS;") }},
		"a role in another role":     {"the roles", func(c checkout) { c.write("db/migrations/3.sql", "GRANT pg_read_all_data TO clerk;") }},
		"not committed, and only on disk": {"public.people", func(c checkout) {
			c.write("db/tables.sql", `CREATE TABLE people (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), role int, email text, made timestamptz DEFAULT now()-interval '9 days');`)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			c := seededShop(t)
			tc.do(c)
			why, _ := askedByEffect(t, c, "sh db/seed.sh")
			require.Equal(t, "the test data is not the same: the seed as it is now fills "+tc.where+" differently than before the change", why)
		})
	}
}

func TestLiveSeedEffect_ASeedThatIsNeverTheSame(t *testing.T) {
	c := seededShop(t)
	c.write("server/roles.sql", `INSERT INTO people (role) SELECT 1 FROM generate_series(1,(random()*100000)::int) i;`)
	c.commit()
	c.git("update-ref", "refs/remotes/origin/main", "HEAD")
	c.write("server/app.py", "two # a comment\n")
	why, _ := askedByEffect(t, c, "sh db/seed.sh")
	require.Equal(t, "it is not known whether the change also changed the test data: two runs of the old command made a different number of rows in public.people", why)
}

func TestLiveSeedEffect_AnOldSeedThatFailsIsNoAnswer(t *testing.T) {
	c := seededShop(t)
	c.write("db/new.sh", "sh db/seed.sh\n")
	c.commit()
	why, _ := askedByEffect(t, c, "sh db/new.sh")
	require.Contains(t, why, "it is not known whether the change also changed the test data")
	require.Contains(t, why, "AF-DB-013")
}

// A tool that nobody can follow from the command calls a container.
func TestLiveSeedEffect_AContainerBehindAScriptIsNoAnswer(t *testing.T) {
	c := seededShop(t)
	c.write("server/app.py", "two # a comment\n")
	why, said := askedByEffect(t, c, "sh db/seed.sh && (sh db/compose.sh 2>&1 | grep 'could hold this change' >&2 && exit 1 || exit 0)")
	require.Contains(t, why, "it is not known whether the change also changed the test data")
	require.Contains(t, said, "which could hold this change")
}

// The persona command is asked by its effect too.
func TestLiveSeedEffect_ThePersonaCommand(t *testing.T) {
	const run = "export AF_SEED_HELPER_RUNS=1\n\"$AF_SEED_HELPER\" -test.run '^TestSeedHelper$' "
	const user = `INSERT INTO people (role, note) VALUES (1, 'owner');`
	const failed = "it is not known whether the change also changed the test users: the command that makes them "
	for name, tc := range map[string]struct {
		script, says string
		do           func(checkout)
	}{
		"a comment":     {run + "tools/user.sql\n", "", func(c checkout) { c.write("server/app.py", "two # a comment\n") }},
		"what it reads": {run + "tools/user.sql\n", "the test users are not the same: the persona command as it is now fills public.people differently than before the change", func(c checkout) { c.write("tools/user.sql", strings.Replace(user, "(1,", "(9,", 1)) }},
		"a file git does not hold": {"[ -f local.sql ] && f=local.sql || f=tools/user.sql\n" + run + "$f\n", "the test users are not the same: the persona command as it is now fills public.people differently than before the change", func(c checkout) {
			c.write("server/app.py", "two # a comment\n")
			c.write("local.sql", strings.Replace(user, "(1,", "(9,", 1))
		}},
		"it is new":               {"", failed + "failed on a new copy", func(c checkout) { c.write("tools/user.sh", run+"tools/user.sql\n") }},
		"accounts somewhere else": {"echo made\n", failed + "wrote nothing to the database", func(c checkout) { c.write("server/app.py", "two # a comment\n") }},
		"never the same":          {run + "tools/some.sql\n", "it is not known whether the change also changed the test users: two runs of the old command", func(c checkout) { c.write("server/app.py", "two # a comment\n") }},
	} {
		t.Run(name, func(t *testing.T) {
			c := seededShop(t)
			c.write(".gitignore", "local.sql\n")
			c.write("tools/user.sql", user)
			c.write("tools/some.sql", "INSERT INTO people (role) SELECT 1 FROM generate_series(1,(random()*100000)::int) i;")
			if tc.script != "" {
				c.write("tools/user.sh", tc.script)
			}
			c.commit()
			c.git("update-ref", "refs/remotes/origin/main", "HEAD")
			tc.do(c)
			why, said := askedByEffect(t, c, "sh db/seed.sh", "sh tools/user.sh")
			if tc.says == "" {
				require.Empty(t, why)
				require.Contains(t, said, "the same test users as before the change")
			} else {
				require.Contains(t, why, tc.says)
			}
		})
	}
}

// A program built from this project and installed elsewhere is the same for both versions.
func TestAProgramOfThisProjectIsNotAnOldOne(t *testing.T) {
	away := checkout{t: t, root: t.TempDir()}
	built := func(module, at string) {
		if runtime.GOOS == "windows" {
			at += ".exe"
		}
		away.write("go.mod", "module "+module+"\n\ngo 1.24\n")
		away.write("main.go", "package main\n\nfunc main() {}\n")
		build := exec.Command("go", "build", "-o", filepath.Join(away.root, "bin", at), ".")
		build.Dir, build.Env = away.root, append(os.Environ(), "GOWORK=off", "GOFLAGS=")
		out, err := build.CombinedOutput()
		require.NoErrorf(t, err, "%s", out)
	}
	built("shop.test/api", "shopseed")
	built("other.test/tool", "tool")
	t.Setenv("PATH", filepath.Join(away.root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	c := pullRequest(t)
	built("quoted.test/api", "quotedseed")
	built("noted.test/api", "notedseed")
	built("before.test/api", "beforeseed")
	c.write("api/go.mod", "module shop.test/api\n")
	c.write("quoted/go.mod", "module \"quoted.test/api\"\n")
	c.write("noted/go.mod", "module noted.test/api // the api\n")
	c.write("renamed/go.mod", "module before.test/api\n")
	c.commit()
	from := c.gitOut("rev-parse", "HEAD")
	c.write("renamed/go.mod", "module after.test/api\n")
	c.commit()
	for command, name := range map[string]string{"shopseed --all": "shopseed", "A=1 " + away.root + "/bin/shopseed": away.root + "/bin/shopseed",
		"quotedseed": "quotedseed", "notedseed": "notedseed", "beforeseed": "beforeseed", "tool && ls": "", "go run ./api": "", "sh a.sh": ""} {
		if name != "" {
			name += " is a program built from this project, and nobody knows from which version"
		}
		require.Equal(t, name, c.orchestrator().ownProgram(t.Context(), from, command), command)
	}
	require.Equal(t, "git could not list the Go modules", c.orchestrator().ownProgram(t.Context(), "no-such-commit", "shopseed"))
	require.Empty(t, pullRequest(t).orchestrator().ownProgram(t.Context(), "HEAD", "shopseed"), "a project without a Go module")
	o := c.orchestrator()
	c.write("server/app.py", "three\n")
	o.opts.Manifest = &schema.Manifest{Name: "x", Database: &schema.Database{Seed: "shopseed"}}
	_, why := o.sameSetup(t.Context())
	require.Contains(t, why, "shopseed is a program built from this project")
}

// A real archive is full of bytes that are no text, and pg_restore reads nothing else.
func TestLiveSeedEffect_ARealArchive(t *testing.T) {
	if _, err := exec.LookPath("pg_dump"); err != nil && os.Getenv("AF_REQUIRE_DOCKER") == "" {
		t.Skip("skipped: there is no pg_dump here")
	}
	url := maskEventsDatabase(t, "CREATE TABLE people (id int, role int, note text); INSERT INTO people SELECT i, 1 FROM generate_series(1,50) i;")
	dump := func(c checkout) {
		out, err := exec.Command("pg_dump", "-Fc", "--no-owner", "-f", filepath.Join(c.root, "db/shop.dump"), url.Reveal()).CombinedOutput()
		require.NoErrorf(t, err, "%s", out)
	}
	c := pullRequest(t)
	c.write("db/x", "")
	dump(c)
	c.commit()
	c.git("update-ref", "refs/remotes/origin/main", "HEAD")
	c.write("server/fr.json", "{}")
	c.write("tsconfig.json", "{}")
	const seed = `pg_restore --no-owner -d "$DATABASE_URL" db/shop.dump`
	why, said := askedByEffect(t, c, seed)
	require.Empty(t, why)
	require.NotContains(t, said, "old seed", "nothing had to be tried")

	conn, err := pgx.Connect(t.Context(), url.Reveal())
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(t.Context(), "UPDATE people SET role=9 WHERE id=7")
	require.NoError(t, err)
	dump(c)
	why, _ = askedByEffect(t, c, seed)
	require.Contains(t, why, "fills public.people differently")
}

func TestThePackagesOfTheChangeAreNotThoseOfTheOldSeed(t *testing.T) {
	c := pullRequest(t)
	c.write("web/yarn.lock", "x")
	o := c.orchestrator()
	o.opts.Manifest = &schema.Manifest{Name: "x", Database: &schema.Database{Seed: "node seed.js"}}
	_, why := o.sameSetup(t.Context())
	require.Contains(t, why, "web/yarn.lock, and the old command would run with the packages of this change")
	for p, yes := range map[string]bool{"schema.prisma": true, "api/requirements-dev.txt": true, "patches/a.patch": true, "requirements/base.txt": true, "requirements/base.in": true, "constraints.txt": true, "pdm.lock": true, "api/pylock.toml": true, "pylock.dev.toml": true, "environment.yml": true, "shop.gemspec": true, "docs/base.txt": false, "app.toml": false, "go.mod": false, "web/fr.json": false, "tsconfig.json": false, "Dockerfile": false} {
		require.Equal(t, yes, decidesPackages(p), p)
	}
	for seed, yes := range map[string]bool{`psql "$DATABASE_URL" -f a.sql`: true, "pg_restore a": true, "psql -f a && node b": false, "node a": false, "psql $(node a)": false} {
		require.Equal(t, yes, onlyDatabaseTools(seed), seed)
	}
}

func TestLeadsBack(t *testing.T) {
	const folder, file, points = "seed command names the folder", "file of the version before this change names the folder", "points into this checkout"
	for name, c := range map[string]struct {
		seed, file, body, says string
		tracked, link          bool
	}{
		"nothing":                    {"sh seed.sh", "seed.sh", "psql -f a.sql", "", true, false},
		"the folder":                 {"sh ROOT/seed.sh", "a", "", folder, false, false},
		"the folder in a script":     {"make seed", "Makefile", "seed:\n\tnode ROOT/a.js", file, true, false},
		"an installed app":           {"python a.py", "venv/lib/shop.pth", "ROOT/src", points, false, false},
		"a copy of the app":          {"python a.py", "venv/lib/shop.dist-info/direct_url.json", `{"url":"file://ROOT"}`, points, false, false},
		"an installed app elsewhere": {"python a.py", "venv/lib/shop.pth", "/opt/src", "", false, false},
		"a linked package":           {"node a.js", "node_modules/db", "ROOT/server", points, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			p := pullRequest(t)
			c.seed, c.body = strings.ReplaceAll(c.seed, "ROOT", p.root), strings.ReplaceAll(c.body, "ROOT", p.root)
			tree := checkout{t: t, root: t.TempDir()}
			if c.tracked {
				p.write(c.file, c.body)
				p.commit()
			}
			if c.link {
				require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(tree.root, c.file)), 0o755))
				// npm link goes through a folder of the machine.
				away := filepath.Join(t.TempDir(), "db")
				require.NoError(t, os.Symlink(c.body, away))
				require.NoError(t, os.Symlink(away, filepath.Join(tree.root, c.file)))
			} else {
				tree.write(c.file, c.body)
			}
			o := p.orchestrator()
			o.opts.Manifest = &schema.Manifest{Name: "x", Database: &schema.Database{Seed: c.seed}}
			got := o.leadsBack(t.Context(), "HEAD", tree.root, c.seed)
			if c.says == "" {
				require.Empty(t, got)
			} else {
				require.Contains(t, got, c.says)
			}
		})
	}
}

// The app can be installed in the Python of the machine, outside of any checkout.
func TestLeadsBack_ThePythonOfTheMachine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipped: a script cannot stand in for python there")
	}
	p, away := pullRequest(t), checkout{t: t, root: t.TempDir()}
	away.write("lib/__editable__.shop.pth", p.root+"/src")
	away.write("bin/python3", "#!/bin/sh\necho "+away.root+"/lib\n")
	require.NoError(t, os.Chmod(filepath.Join(away.root, "bin/python3"), 0o700))
	t.Setenv("PATH", filepath.Join(away.root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	o := p.orchestrator()
	o.opts.Manifest = &schema.Manifest{Name: "x", Database: &schema.Database{Seed: "python3 a.py"}}
	require.Contains(t, o.leadsBack(t.Context(), "HEAD", t.TempDir(), "python3 a.py"), "points into this checkout")
}

// Yarn 1 and pnpm copy a package of the project into node_modules, where it looks like
// any other. The one that is there was made from the change.
func TestOldPackages_ACopiedPackage(t *testing.T) {
	for name, c := range map[string]struct {
		file, body string
		copied     bool
	}{
		"a folder":            {"web/package.json", `{"dependencies":{"db":"file:../db"}}`, true},
		"a path":              {"yarn.lock", "db@./db:\n  version \"1.0.0\"\n", true},
		"a path above":        {"web/yarn.lock", "\"@shop/db@../shared/db\":\n  version \"1.0.0\"\n", true},
		"a full path":         {"yarn.lock", "\"db@/srv/db\":\n  version \"1.0.0\"\n", true},
		"a path at home":      {"yarn.lock", "\"db@~/db\":\n  version \"1.0.0\"\n", true},
		"a path for npm":      {"package.json", `{"dependencies":{"db":"./db"}}`, false},
		"no such thing":       {"yarn.lock", "\"@babel/core@^7.0.0\", a@^1:\n  resolved \"https://registry.yarnpkg.com/@babel/core/-/core-7.0.0.tgz#0a\"\n", false},
		"the files of itself": {"package.json", `{"main":"./dist","types":"./src","exports":{".":"./lib"},"bin":"./cli"}`, false},
		"in a lock file":      {"yarn.lock", "\"db@file:./db\":\n  version \"1.0.0\"\n", true},
		"injected":            {"package.json", `{"dependenciesMeta":{"db":{"injected": true}}}`, true},
		"all injected":        {"pnpm-workspace.yaml", "injectWorkspacePackages: true\n", true},
		"all injected, npmrc": {".npmrc", "inject-workspace-packages=true\n", true},
		"of the registry":     {"package.json", `{"dependencies":{"file":"1.0.0"},"scripts":{"a":"node profile:x"}}`, false},
		"some other file":     {"README.md", `"db": "file:../db"`, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := pullRequest(t)
			p.write(c.file, c.body)
			p.commit()
			o := p.orchestrator()
			err := o.oldPackages(t.Context(), "HEAD", t.TempDir(), "node a.js", "")
			if c.copied {
				require.ErrorContains(t, err, "a package comes from a folder of this project")
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, o.oldPackages(t.Context(), "HEAD", t.TempDir(), "psql -f a.sql", ""), "psql needs no package")
		})
	}
}

// It waits for a container that it cannot reach, below the shell that runs it.
func TestLiveSeedEffect_AnOldSeedThatWaitsForEver(t *testing.T) {
	c := seededShop(t)
	const wait = "echo $$ >> \"$AF_WAITS\"\nuntil docker compose exec db pg_isready; do sleep 1; done\n"
	c.write("db/wait.sh", wait)
	c.commit()
	c.git("push", "-qf", "origin", "HEAD:refs/heads/next")
	c.git("update-ref", "refs/remotes/origin/main", "HEAD")
	c.write("db/wait.sh", "true\n")
	c.commit()
	pids := filepath.Join(t.TempDir(), "pids")
	t.Setenv("AF_WAITS", pids)
	why, _ := askedByEffect(t, c, "sh db/wait.sh; sh db/seed.sh")
	require.Equal(t, "it is not known whether the change also changed the test data: the command did not end within 30s", why)
	list, err := os.ReadFile(pids)
	require.NoError(t, err)
	require.Len(t, strings.Fields(string(list)), 2, "both old seeds waited")
	for _, pid := range strings.Fields(string(list)) {
		require.Eventually(t, func() bool {
			// ps, because a signal also reaches a process that has ended and waits for its parent.
			state, _ := exec.Command("ps", "-o", "stat=", "-p", pid).Output()
			return strings.TrimSpace(string(state)) == "" || strings.HasPrefix(string(state), "Z")
		}, 10*time.Second, 100*time.Millisecond, "a process of the old seed is left")
	}
}

func TestHowLongAnOldSeedMayRun(t *testing.T) {
	o := &Orchestrator{}
	require.Equal(t, 5*time.Minute, o.oldSeedLimit(t.Context()))
	o.seedTook = time.Minute
	require.Equal(t, 3*time.Minute, o.oldSeedLimit(t.Context()))
	o.seedTook = time.Second
	require.Equal(t, 30*time.Second, o.oldSeedLimit(t.Context()))
	o.seedTook = time.Hour
	require.Equal(t, 5*time.Minute, o.oldSeedLimit(t.Context()))
	ctx, stop := context.WithTimeout(t.Context(), time.Minute)
	defer stop()
	require.InDelta(t, 20, o.oldSeedLimit(ctx).Seconds(), 1)
}

func TestSeedEnviron(t *testing.T) {
	c := pullRequest(t)
	c.write("apps/web/a", "")
	root, tree := filepath.Join(c.root, "apps/web"), t.TempDir()
	o := &Orchestrator{opts: Options{Root: root, SeedRoot: tree}}
	require.Equal(t, []string{"PWD=" + tree, "PATH=" + tree + "/node_modules/.bin:/bin", "LIB=" + filepath.Join(tree, "not-in-this-copy") + "/libs"},
		o.seedEnviron([]string{"PWD=" + root, "PATH=" + root + "/node_modules/.bin:/bin", "LIB=" + c.root + "/libs"}))
	o.opts.SeedRoot = ""
	require.Equal(t, []string{"PWD=" + root}, o.seedEnviron([]string{"PWD=" + root}))

	// Above a link to the project is a folder that has nothing to do with it.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		require.Equal(t, "windows", runtime.GOOS, "%v", err)
		return
	}
	require.NotContains(t, topsOf(link), filepath.Dir(filepath.Dir(link)))
	require.Contains(t, topsOf(root), c.root)
}

// Whatever calls a container, the old seed cannot reach it.
func TestAnOldSeedReachesNoContainer(t *testing.T) {
	if runtime.GOOS == "windows" {
		require.Error(t, standIns(t.TempDir()))
		return
	}
	real, bin, c := t.TempDir(), t.TempDir(), pullRequest(t)
	require.NoError(t, os.WriteFile(filepath.Join(real, "docker"), []byte("#!/bin/sh\necho reached $DOCKER_HOST \"$@\"\n"), 0o700)) //nolint:gosec // a program has to run
	t.Setenv("PATH", real+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DOCKER_HOST", "unix:///real one")
	require.NoError(t, standIns(bin))
	c.write("web/seed.sh", "docker compose exec web seed")
	c.write("Makefile", "seed:\n\t@docker exec web seed\n")
	o := &Orchestrator{opts: Options{Root: c.root, SeedRoot: c.root}, seedPath: bin}
	for seed, reached := range map[string]bool{
		"docker exec web seed":                       false,
		"cd web && sh seed.sh":                       false,
		"docker-compose run web seed":                false,
		"kubectl exec web -- seed":                   false,
		"docker run shop seed":                       false,
		"docker run --rm shop -U postgres":           false,
		"docker run --rm shop postgres:17":           false,
		"docker run --privileged shop postgres:17":   false,
		"docker run -e postgres:17 shop":             false,
		"docker -H tcp://x run postgres:17":          false,
		"docker run --rm -i postgres:17 psql -f a":   true,
		"docker run -v a:b pgvector/pgvector:pg17 x": true,
	} {
		cmd := exec.Command("sh", "-c", seed)
		cmd.Dir, cmd.Env = c.root, o.seedEnviron(os.Environ())
		out, err := cmd.CombinedOutput()
		if reached {
			require.NoErrorf(t, err, "%s: %s", seed, out)
			require.Contains(t, string(out), "reached unix:///real one run", seed)
		} else {
			require.Error(t, err, seed)
			require.NotContains(t, string(out), "reached", seed)
			require.Contains(t, string(out), "which could hold this change", seed)
		}
	}
	if _, err := exec.LookPath("make"); err == nil {
		cmd := exec.Command("make", "seed")
		cmd.Dir, cmd.Env = c.root, o.seedEnviron(os.Environ())
		out, err := cmd.CombinedOutput()
		require.Error(t, err)
		require.NotContains(t, string(out), "reached")
	}
	require.Contains(t, o.seedEnviron(nil), "DOCKER_HOST="+noDaemon)
}

// openAfterAsking asks the target branch about a defect of this change, and returns what
// the report says when the comparison of the test data has no answer.
func openAfterAsking(t *testing.T, ctx context.Context, o *Orchestrator, reason string) {
	t.Helper()
	ui := &uiinspect.Report{Verdict: "fail", Findings: []uiinspect.Finding{
		{Kind: "low_contrast", URL: "/a", Severity: "defect", Detail: "Seen."},
		{Kind: "dead_control", URL: "/b", Severity: "defect", Detail: "Seen."},
	}}
	(&targetBranch{of: o}).ask(ctx, "", nil, ui, []int{0, 1})
	require.Contains(t, ui.NotCompared, reason)
	run := reportpkg.Run{InterfaceInspected: true, Findings: uiinspect.Findings(ui, nil, reportpkg.Configure(nil)), Unfinished: uiinspect.NotAsked(ui)}
	require.Len(t, run.Findings, 2)
	for _, f := range run.Findings {
		require.Equal(t, reportpkg.LevelFail, f.Level, f.Rule)
		require.True(t, f.NotChecked, f.Rule)
	}
	require.Equal(t, reportpkg.VerdictFail, run.Verdict(), "it is no pass")
	comment := run.Comment()
	require.Contains(t, comment, "### Antifailure: Could not tell if this is ready to merge\n\n2 problems were found, and nobody knows whether this change made them.")
	require.Equal(t, 1, strings.Count(comment, reportpkg.AsText(reason)), comment)
}

// changedShop is a project with a change that the seed may or may not read.
func changedShop(t *testing.T, seed string, said func(string)) *Orchestrator {
	t.Helper()
	c := seededShop(t)
	c.write("server/app.py", "two # a comment\n")
	c.commit()
	o, err := New(Options{Root: c.root, Branch: "work", Getenv: func(k string) string { return c.env[k] }, Progress: said,
		Manifest: &schema.Manifest{Name: "shop" + dockerutil.ProjectScope(c.root)[:8], Database: &schema.Database{Version: 17, Seed: seed}}})
	require.NoError(t, err)
	return o
}

// One changed comment got 29 problems to fix on a machine that was too busy to compare.
func TestLiveSeedEffect_TheTimeRunsOut(t *testing.T) {
	if os.Getenv("AF_SKIP_DOCKER") != "" {
		t.Skip("skipped: AF_SKIP_DOCKER is set and this starts databases")
	}
	cli, err := client.New(client.FromEnv)
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var began sync.Once
	o := changedShop(t, "sleep 120", func(line string) {
		if strings.Contains(line, "to see whether the test data would be the same") {
			began.Do(func() { time.AfterFunc(2*time.Second, cancel) })
		}
	})
	openAfterAsking(t, ctx, o, "it is not known whether the change also changed the test data: the time ran out")
	require.Empty(t, leftOver(t, cli, o.opts.Manifest.Name, o.opts.Root), "a database was left")
}

// Nothing answers at that address, so no copy starts.
func TestSeedEffect_ACopyThatDoesNotStart(t *testing.T) {
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:1")
	var mu sync.Mutex
	var lines strings.Builder
	o := changedShop(t, "sh db/seed.sh", func(line string) { mu.Lock(); defer mu.Unlock(); lines.WriteString(line + "\n") })
	openAfterAsking(t, t.Context(), o, "it is not known whether the change also changed the test data: ")
	require.Contains(t, lines.String(), "to see whether the test data would be the same")
	if runtime.GOOS == "windows" {
		// The old command cannot be kept away from containers there, so it stops before the copy.
		require.Contains(t, lines.String(), "old seed 1: the old command could not be kept away from containers")
	} else {
		require.Contains(t, strings.ToLower(lines.String()), "docker", "the copy is what did not start")
	}
	t.Log(lines.String())
}
