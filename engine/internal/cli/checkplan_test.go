package cli

import (
	"fmt"
	"io/fs"
	"math/rand/v2"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// planManifest has every part of the check turned on, so that a part missing
// from a plan was left out because of the change.
func planManifest() *schema.Manifest {
	return &schema.Manifest{
		Services:   []schema.Service{{Name: "web", Kind: schema.ServiceWeb, Path: "app"}},
		Workflows:  []schema.Workflow{{Name: "sign-in"}, {Name: "pay"}},
		Invariants: []schema.Invariant{{Name: "paid"}},
		Load:       &schema.Load{Enabled: true},
		Chaos:      &schema.Chaos{Enabled: true},
		Checks:     []schema.Check{{Name: "lint"}, {Name: "in-web", Service: "web"}},
		Database:   &schema.Database{MaskingRules: "masking.yaml"},
	}
}

func planOf(t *testing.T, m *schema.Manifest, root fs.FS, paths ...string) checkPlan {
	t.Helper()
	var files []change.File
	for _, p := range paths {
		files = append(files, change.File{Path: p, Status: change.StatusModified})
	}
	return planForChange(m, root, change.Analyze(change.Options{Manifest: m, Files: files}))
}

func skippedNames(p checkPlan) []string {
	var out []string
	for _, s := range p.Skipped {
		out = append(out, s.Check)
	}
	return out
}

func TestFeatureMigrationSelection(t *testing.T) {
	m := planManifest()
	root := fstest.MapFS{"migrations/001.sql": {Data: []byte("CREATE TABLE orders(id integer);")}}
	for _, scope := range []string{"feature:pay", "feature:in", "feature:lint"} {
		p, err := scopePlan(m, CheckOptions{Scope: scope})
		require.NoError(t, err)
		require.False(t, p.withFeatureMigrations(m, fstest.MapFS{}).Migration)
		planned := p.withFeatureMigrations(m, root)
		require.Equal(t, scope != "feature:lint", planned.Migration)
		require.Equal(t, p.Only, planned.Only)
		require.False(t, planned.Faults || planned.Load || planned.Masking)
	}
	p, err := planOnly(m, []string{"pay"})
	require.NoError(t, err)
	require.False(t, p.withFeatureMigrations(m, root).Migration)
	m.Database.Provider = schema.DBNone
	p, err = scopePlan(m, CheckOptions{Scope: "feature:pay"})
	require.NoError(t, err)
	require.False(t, p.withFeatureMigrations(m, root).Migration)
}

func TestPlanForChange(t *testing.T) {
	type want struct{ app, masking, migration, load, faults bool }
	all := want{true, true, true, true, true}
	for _, c := range []struct {
		name  string
		paths []string
		want  want
	}{
		// Something reads it, or it would have been answered before this.
		{"prose that is read", []string{"README.md", "docs/a.md"}, want{app: true}},
		{"tests", []string{"README.md", "app/a_test.go"}, all},
		{"code in a folder named test", []string{"src/test/handler.ts"}, all},
		{"a script beside the tests", []string{"tests/run.sh"}, all},
		{"code in a folder named docs", []string{"docs/conf.py"}, all},
		{"a pipeline", []string{".github/workflows/a.yml"}, all},
		{"code", []string{"app/main.go"}, want{app: true, load: true, faults: true}},
		{"a migration", []string{"migrations/0002.sql"}, want{app: true, migration: true, load: true, faults: true}},
		{"a migration among prose", []string{"README.md", "migrations/0002.sql"},
			want{app: true, migration: true, load: true, faults: true}},
		{"a stylesheet", []string{"static/a.css"}, want{app: true}},
		{"the masking rules", []string{"masking.yaml"}, want{app: true, masking: true}},
		{"the manifest", []string{"antifailure.yaml"}, all},
		{"a file no rule knows", []string{"README.md", "data/blob.zzz"}, all},
		{"nothing at all", nil, all},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := planOf(t, planManifest(), nil, c.paths...)
			require.Equal(t, c.want, want{p.App, p.Masking, p.Migration, p.Load, p.Faults})
			// Whatever is off is named, with a reason.
			named := map[string]bool{
				"the workflows": !p.App, "the migration test": !p.Migration,
				"the personal data scan": !p.Masking, "load": !p.Load, "the faults you listed": !p.Faults,
			}
			for part, off := range named {
				require.Equal(t, off, slices.Contains(skippedNames(p), part), "%s", part)
			}
			for _, s := range p.Skipped {
				require.NotEmpty(t, s.Why)
			}
		})
	}
}

func TestPlanForChange_AChangeNobodyCouldReadRunsEverything(t *testing.T) {
	p := planForChange(planManifest(), nil, nil)
	require.True(t, p.App && p.Masking && p.Migration && p.Load && p.Faults)
	require.Empty(t, p.Skipped)
	require.Nil(t, p.Checks, "nil runs every check")
}

// Load and faults are the project's to turn on. A change never does it.
func TestPlanForChange_NeverTurnsOnWhatTheManifestLeavesOff(t *testing.T) {
	m := planManifest()
	m.Load.Enabled, m.Chaos.Enabled = false, false
	p := planForChange(m, nil, nil)
	require.False(t, p.Load)
	require.False(t, p.Faults)
	require.NotContains(t, skippedNames(p), "load", "nothing was left out")
}

// The folder of these tools is in their own settings, which nothing here reads. A
// revision in it is a file of code like any other.
func TestPlanForChange_AToolThatDoesNotNameItsFolderIsRehearsedForAnyCode(t *testing.T) {
	for name, c := range map[string]struct {
		root     fstest.MapFS
		revision string
	}{
		"alembic": {fstest.MapFS{"alembic.ini": {Data: []byte("[alembic]")}}, "app/db/revisions/3f_lock.py"},
		"django":  {fstest.MapFS{"manage.py": {Data: []byte("import django")}}, "shop/changes/0002_lock.py"},
		"knex":    {fstest.MapFS{"knexfile.js": {Data: []byte("module.exports={}")}}, "server/steps/2_lock.js"},
	} {
		t.Run(name, func(t *testing.T) {
			require.Empty(t, insights.Locate(c.root, planManifest()).Dir)
			p := planOf(t, planManifest(), c.root, c.revision)
			require.True(t, p.Migration)
			require.NotContains(t, skippedLine(p.Skipped), "no migration")
			require.False(t, planOf(t, planManifest(), c.root, "static/a.css").Migration, "a stylesheet is none")
		})
	}
	m := planManifest()
	m.Services[0].Migrate = "sh migrate.sh"
	require.True(t, planOf(t, m, fstest.MapFS{}, "steps/two.rb").Migration, "a command of the project's own")
	require.False(t, planOf(t, planManifest(), fstest.MapFS{}, "app/main.go").Migration)
}

// What af insights reads beside the rehearsal is named too, when it is left out.
func TestPlanForChange_NamesWhatInsightsWouldRead(t *testing.T) {
	const reads = "the slowest queries, queries in a loop and unused indexes"
	m, off := planManifest(), false
	require.Contains(t, skippedLine(planOf(t, m, nil, "app/main.go").Skipped), reads)
	m.Insights = &schema.Insights{MigrationRehearsal: &off, PlanDiff: &off}
	p := planOf(t, m, nil, "app/main.go")
	require.Contains(t, skippedLine(p.Skipped), reads)
	require.NotContains(t, skippedNames(p), "the migration test", "the project turned it off")
	require.True(t, planOf(t, m, nil, "migrations/0002.sql").Migration, "the rest is still read")
	m.Insights.Enabled = &off
	require.NotContains(t, skippedLine(planOf(t, m, nil, "app/main.go").Skipped), reads)
}

func TestPlanForChange_AMigrationWithTheRehearsalOffIsSaid(t *testing.T) {
	m := planManifest()
	off := false
	m.Insights = &schema.Insights{Enabled: &off}
	p := planOf(t, m, nil, "migrations/0002.sql")
	require.False(t, p.Migration)
	require.Contains(t, skippedLine(p.Skipped),
		"the migration test, because insights turns it off in antifailure.yaml")
}

// A Python revision in a directory with a name of its own reads as code. The
// rehearsal knows where the directory is.
func TestPlanForChange_AsksTheRehearsalWhereMigrationsLive(t *testing.T) {
	m := planManifest()
	m.Database.Migrations = &schema.Migrations{Dir: "db/revisions"}
	root := fstest.MapFS{"db/revisions/0001.sql": {Data: []byte("SELECT 1;")}}
	require.True(t, planOf(t, m, root, "db/revisions/0002_lock.py").Migration)
	require.True(t, planOf(t, m, root, "backend/db/revisions/0002_lock.py").Migration,
		"the manifest is in a directory of its own")
	require.False(t, planOf(t, m, root, "db/revisionsold/a.py").Migration)
}

// Nothing here answers without the application, whatever a file is called. A
// folder name is enough to be classified, and it is no proof of what a file does.
func TestPlanForChange_AFileThatCanRunNeverSkipsTheApp(t *testing.T) {
	whole := everything(planManifest(), false)
	for _, folder := range []string{"test", "tests", "spec", "e2e", "__tests__", "docs", "doc", "examples", ".github", "ci"} {
		for _, name := range []string{"handler.ts", "run.sh", "seed.sql", "build.py", "Makefile", "page.mdx", "notes.txt", "data.json"} {
			for _, path := range []string{folder + "/" + name, "src/" + folder + "/" + name} {
				require.False(t, isProse(path), path)
				p := planOf(t, planManifest(), nil, path)
				require.True(t, p.App, path)
				require.Nil(t, p.Checks, "%s: nil runs every check", path)
				switch surface := change.SurfaceOf(path, planManifest()); surface {
				case change.SurfaceDocs, change.SurfaceTest, change.SurfacePipeline:
					require.Empty(t, more(whole, p), path)
				}
			}
		}
	}
}

// more reports what small runs and big does not, and is empty when big runs at
// least as much.
func more(small, big checkPlan) []string {
	var out []string
	for name, on := range map[string][2]bool{
		"the app":                {small.App, big.App},
		"the personal data scan": {small.Masking, big.Masking},
		"the rehearsal":          {small.Migration, big.Migration},
		"load":                   {small.Load, big.Load},
		"the faults":             {small.Faults, big.Faults},
		"a new database":         {small.NewDatabase, big.NewDatabase},
	} {
		if on[0] && !on[1] {
			out = append(out, name)
		}
	}
	switch {
	case big.Checks == nil:
	case small.Checks == nil:
		out = append(out, "all of the checks")
	default:
		for _, c := range small.Checks {
			if !slices.Contains(big.Checks, c) {
				out = append(out, "the check "+c)
			}
		}
	}
	return out
}

// samples has a path for every surface, and one that no rule knows.
var samples = []string{
	"README.md", "docs/a.md", "app/main.go", "app/main_test.go", "tests/a.py", "migrations/0002.sql",
	"db/revisions/0003.py", "schema.prisma", "static/a.css", "masking.yaml", "antifailure.yaml", "Dockerfile",
	"package.json", "config/app.yaml", "main.tf", ".github/workflows/a.yml", "app/auth/session.go", "x.zzz", "noext",
}

func planOfFiles(m *schema.Manifest, files []change.File) checkPlan {
	root := fstest.MapFS{"db/revisions/0001.sql": {Data: []byte("SELECT 1;")}}
	return planForChange(m, root, change.Analyze(change.Options{Manifest: m, Files: files}))
}

// Leaving a part out takes proof, so more change never means less checking.
func TestPlanForChange_MoreChangeNeverMeansLessChecking(t *testing.T) {
	m := planManifest()
	m.Database.Migrations = &schema.Migrations{Dir: "db/revisions"}
	statuses := []change.Status{change.StatusAdded, change.StatusModified, change.StatusDeleted}
	rnd := rand.New(rand.NewPCG(1, 2))
	one := func() change.File {
		f := change.File{Path: samples[rnd.IntN(len(samples))], Status: statuses[rnd.IntN(len(statuses))]}
		if rnd.IntN(3) == 0 {
			f.Status, f.OldPath = change.StatusRenamed, samples[rnd.IntN(len(samples))]
		}
		f.Opaque = rnd.IntN(20) == 0
		return f
	}
	some := func() []change.File {
		var out []change.File
		for range 1 + rnd.IntN(3) {
			out = append(out, one())
		}
		return out
	}
	check := func(a, b []change.File) {
		t.Helper()
		both := planOfFiles(m, append(slices.Clone(a), b...))
		for _, part := range [][]change.File{a, b} {
			require.Empty(t, more(planOfFiles(m, part), both), "%+v with %+v", a, b)
		}
	}
	for _, x := range samples {
		for _, y := range samples {
			check([]change.File{{Path: x, Status: change.StatusModified}}, []change.File{{Path: y, Status: change.StatusModified}})
			moved := planOfFiles(m, []change.File{{Path: y, OldPath: x, Status: change.StatusRenamed}})
			apart := planOfFiles(m, []change.File{{Path: x, Status: change.StatusDeleted}, {Path: y, Status: change.StatusAdded}})
			require.Empty(t, more(apart, moved), "%s moved to %s", x, y)
		}
	}
	for range 3000 {
		check(some(), some())
	}
}

// What nobody could read in full is checked as af ci checks it.
func TestPlanForChange_WhatIsNotKnownGetsThePlanOfAfCI(t *testing.T) {
	m := planManifest()
	whole := everything(m, false)
	many := make([]change.File, change.MaxFiles+1)
	for i := range many {
		many[i] = change.File{Path: fmt.Sprintf("docs/%d.md", i), Status: change.StatusAdded}
	}
	prose := []change.File{{Path: "README.md", Status: change.StatusModified}}
	for name, p := range map[string]checkPlan{
		"no answer":           planForChange(m, nil, nil),
		"no file":             planOfFiles(m, nil),
		"too many files":      planOfFiles(m, many),
		"a cut diff":          planForChange(m, nil, change.Analyze(change.Options{Manifest: m, Files: prose, Truncated: true})),
		"a file nobody knows": planOfFiles(m, append(slices.Clone(prose), change.File{Path: "x.zzz"})),
		"a submodule":         planOfFiles(m, append(slices.Clone(prose), change.File{Path: "docs/theme", Opaque: true})),
		"the manifest":        planOfFiles(m, append(slices.Clone(prose), change.File{Path: "antifailure.yaml"})),
	} {
		require.Empty(t, more(whole, p), name)
		require.Empty(t, p.Skipped, name)
	}
}

func TestPlanForChange_NewMaskingRulesNeedANewDatabase(t *testing.T) {
	require.True(t, planOf(t, planManifest(), nil, "masking.yaml").NewDatabase)
	require.False(t, planOf(t, planManifest(), nil, "app/main.go").NewDatabase)
}

func TestPlanOnly(t *testing.T) {
	m := planManifest()
	p, err := planOnly(m, []string{"pay"})
	require.NoError(t, err)
	require.True(t, p.App)
	require.False(t, p.Migration || p.Masking || p.Load || p.Faults)

	p, err = planOnly(m, []string{"lint"})
	require.NoError(t, err)
	require.False(t, p.copyNeeded(), "a check on the host needs no copy")

	_, err = planOnly(m, []string{"pay", "sing-in"})
	require.ErrorContains(t, err, `"sing-in"`)
}

func TestSkippedLine_SaysAReasonOnce(t *testing.T) {
	require.Empty(t, skippedLine(nil))
	require.Equal(t, "Not run: a, b and c, because x; d, because y.", skippedLine([]skippedPart{
		{Check: "a", Why: "x"}, {Check: "b", Why: "x"}, {Check: "d", Why: "y"}, {Check: "c", Why: "x"},
	}))
}
