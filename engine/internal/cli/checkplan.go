package cli

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/lastrun"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const queryStatistics = "what af insights reads (the slowest queries, queries in a loop and unused indexes)"

// checkPlan is what one run looks at.
//
// af ci looks at everything. af test looks at what the change calls for. Every
// part it leaves out is in Skipped with the reason, so that a part nobody ran is
// never read as a part that passed.
type checkPlan struct {
	workerOnly     bool
	decisionRun    string
	part           *check.JourneyPart
	offerParts     bool
	pathSelection  *check.PathSelection
	pathAnchor     string
	pathChange     string
	pathRoot       string
	Scope, Feature string
	Priority       []string
	// App is what drives the running application: the workflows, the exploration,
	// the access probes, the invariants, the interface and the security families.
	// They go together. A change that can reach the application can break any of
	// them, and which one is not something a list of paths can say.
	App              bool
	Masking          bool
	Migration        bool
	featureMigration bool // A required rehearsal can be disabled in the manifest.
	Load             bool
	AutomaticLoad    bool
	Faults           bool
	// NewDatabase asks for a new branch of the masked copy, because the change can
	// be to how that copy is made. A copy whose database is proven to be made the
	// way the project says now keeps it.
	NewDatabase bool
	// Only names the workflows and checks somebody asked for. Nothing else runs.
	Only []string
	// Checks are the manifest's own commands to run. Nil runs them all.
	Checks  []string
	Skipped []skippedPart
}

// skippedPart is one part of the check that did not run, and why.
type skippedPart = lastrun.Part

// copyNeeded reports whether any of it needs the application up.
func (p checkPlan) copyNeeded() bool {
	return p.App || p.Masking || p.Migration || p.Load || p.Faults
}

// Workflows and service commands share the copy's schema. A feature name
// cannot prove which migrations they need, even when the diff omits SQL.
func (p checkPlan) withFeatureMigrations(m *schema.Manifest, root fs.FS) checkPlan {
	if p.Feature == "" || m.ChecksOnly() || !m.HasPostgres() {
		return p
	}
	if p.App || slices.ContainsFunc(m.Checks, func(c schema.Check) bool {
		return c.Service != "" && slices.Contains(p.Checks, c.Name)
	}) {
		p.featureMigration = insights.Locate(root, m).Tool != insights.ToolNone
		cfg := insights.Configure(m.Insights)
		p.Migration = p.featureMigration && cfg.Enabled && cfg.MigrationRehearsal
	}
	return p
}

// everything is the plan of af ci.
func everything(m *schema.Manifest, withLoad bool) checkPlan {
	db := m.HasPostgres()
	return checkPlan{Scope: "app", App: true, Masking: db, Migration: db, Faults: true, NewDatabase: db,
		AutomaticLoad: !withLoad && m.AutomaticLoad(), Load: shouldRunLoad(m, withLoad)}
}

// planOnly is the quick path of af test: the workflows and checks somebody
// named, and nothing that was not named.
func planOnly(m *schema.Manifest, only []string) (checkPlan, error) {
	p := checkPlan{Only: only, Checks: only}
	known := map[string]bool{}
	var workflows []string
	for _, w := range m.Workflows {
		workflows = append(workflows, w.Name)
	}
	for _, w := range m.TerminalWorkflows {
		workflows = append(workflows, w.Name)
	}
	for _, c := range m.Checks {
		known[c.Name] = true
	}
	for _, name := range only {
		switch {
		case slices.Contains(workflows, name):
			p.App = true
		case !known[name]:
			// Refused before a copy is started, which takes minutes.
			return p, &usageError{err: fmt.Errorf(
				"af test: antifailure.yaml has no task or check named %q", name)}
		}
	}
	return p, nil
}

// CI uses the same starting order as af test, but never drops checks based on the diff.
func changeFocus(m *schema.Manifest, profile *change.Profile) (map[change.Surface]bool, bool, []string) {
	touched := map[change.Surface]bool{}
	// unknown is a change that nobody read in full, so nothing is left out for it.
	unknown := profile == nil || profile.Everything
	if profile != nil {
		for _, f := range profile.Facts {
			touched[f.Surface] = true
			switch f.Surface {
			case change.SurfaceDocs, change.SurfaceTest, change.SurfacePipeline:
				unknown = unknown || !isProse(f.Path)
			}
		}
	}
	all := unknown || touched[change.SurfaceManifest]

	var priority []string
	if !all {
		files := map[string]bool{}
		for _, f := range profile.Facts {
			for _, part := range strings.Split(f.Path, "/") {
				stem, _, _ := strings.Cut(part, ".")
				files[stem] = true
			}
		}
		for _, w := range m.Workflows {
			route, _, _ := strings.Cut(w.StartPath, "?")
			for _, part := range strings.Split(route, "/") {
				if w.Independent && part != "" && files[part] {
					priority = append(priority, w.Name)
					break
				}
			}
		}
	}
	return touched, all, priority
}

// planForChange is what a change calls for. The application always runs: the one
// change that needs nothing has been answered by nothingToCheckOnDisk before.
//
// It leaves a part out only when every file of the change was classified and
// none of them can reach that part. A change that could not be read, one with a
// file no rule knows, and one to antifailure.yaml itself run everything.
//
// So does one with a file that was called a test, documentation or a pipeline
// file, unless it is plain prose. A folder name is enough to be called that, and
// src/test/handler.ts can be a part of the application.
func planForChange(m *schema.Manifest, root fs.FS, profile *change.Profile) checkPlan {
	touched, all, priority := changeFocus(m, profile)
	calls := func(c change.Check) bool { return all || profile.Selects(c) }
	p := checkPlan{App: true, Priority: priority}
	// skip records a part this project has and this change does not call for. A
	// part the project never set up is not something this run left out.
	skip := func(check string, has bool, reason string) {
		if has {
			p.Skipped = append(p.Skipped, skippedPart{Check: check, Why: reason})
		}
	}

	if m.HasPostgres() {
		migrates := calls(change.CheckMigration) || mayMigrate(m, root, profile, touched)
		cfg := insights.Configure(m.Insights)
		rehearses := cfg.Enabled && (cfg.MigrationRehearsal || cfg.PlanDiff)
		if p.Migration = migrates && cfg.Enabled; !p.Migration {
			skip(queryStatistics,
				cfg.Enabled, "there is no migration; a write or failure can still call for query statistics")
		}
		if migrates {
			skip("the migration test", !rehearses, "insights turns it off in antifailure.yaml")
		} else {
			skip("the migration test", rehearses, "this change has no migration")
		}

		p.Masking = calls(change.CheckMasking)
		if !p.Masking {
			skip("the personal data scan", report.Configure(m.Policy).Masking != report.LevelIgnore,
				"this change does not touch the masking rules")
		}
		p.NewDatabase = all || touched[change.SurfaceMasking]
	}

	p.AutomaticLoad = m.AutomaticLoad()
	p.Load = p.AutomaticLoad || (shouldRunLoad(m, false) && calls(change.CheckLoad))
	if !p.Load {
		skip("load", shouldRunLoad(m, false), "this change does not touch code or the database")
	}

	declared := m.Chaos != nil && m.Chaos.Enabled
	p.Faults = declared && (all || reachesServices(touched))
	if !p.Faults {
		skip("the faults you listed", declared, "this change touches no service")
	}
	return p
}

// reachesServices reports whether a change can alter what a service does when
// something under it breaks. A stylesheet cannot.
func reachesServices(touched map[change.Surface]bool) bool {
	for s := range touched {
		switch s {
		case change.SurfaceAsset, change.SurfaceMasking, change.SurfaceEgress,
			change.SurfaceDocs, change.SurfaceTest, change.SurfacePipeline:
		default:
			return true
		}
	}
	return false
}

// mayMigrate asks where this project keeps its migrations, which the rehearsal
// knows and a rule about paths can only guess at. A Python revision under a
// directory with a name of its own reads as code.
//
// Alembic, Django and Knex keep them where their own settings say, and only the
// tool can read those. Nor does anything here know what a migrate command of the
// project's own reads. Then any change to code can be a migration, and it is
// rehearsed as one.
func mayMigrate(m *schema.Manifest, root fs.FS, profile *change.Profile, touched map[change.Surface]bool) bool {
	if profile == nil || root == nil {
		return false
	}
	set := insights.Locate(root, m)
	dir := strings.Trim(set.Dir, "/")
	if dir == "" || dir == "." {
		migrates := slices.ContainsFunc(m.Services, func(s schema.Service) bool { return s.Migrate != "" })
		return (set.Tool != insights.ToolNone || migrates) && reachesServices(touched)
	}
	for _, f := range profile.Facts {
		// Paths are from the top of the repository, and dir is from the manifest,
		// which may be in a directory below it.
		if strings.HasPrefix(f.Path, dir+"/") || strings.Contains(f.Path, "/"+dir+"/") {
			return true
		}
	}
	return false
}

func englishAnd(words []string) string {
	switch len(words) {
	case 0:
		return ""
	case 1:
		return words[0]
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// skippedLine says in one line what did not run and why, reasons that are the
// same said once.
func skippedLine(parts []skippedPart) string {
	if len(parts) == 0 {
		return ""
	}
	var order []string
	by := map[string][]string{}
	for _, p := range parts {
		if _, seen := by[p.Why]; !seen {
			order = append(order, p.Why)
		}
		by[p.Why] = append(by[p.Why], p.Check)
	}
	clauses := make([]string, 0, len(order))
	for _, why := range order {
		clauses = append(clauses, englishAnd(by[why])+", because "+why)
	}
	return "Not run: " + strings.Join(clauses, "; ") + "."
}

// checkedPart is one thing the whole check looks at, in the words of the person
// who asks. The help of af test and af ci prints this list, and a test runs the
// check and asks each line for the step behind it, so the help cannot promise a
// step that is gone.
type checkedPart struct {
	says string
	// ran reports whether the step behind the line was part of a run.
	ran func(steps []string, families []string) bool
}

func step(name string) func([]string, []string) bool {
	return func(steps, _ []string) bool { return slices.Contains(steps, name) }
}

func family(name string) func([]string, []string) bool {
	return func(_, families []string) bool { return slices.Contains(families, name) }
}

var checkedParts = []checkedPart{
	{"migrations: if they apply to your data, what they lock, if a query of your app\n  now reads the whole table, and if the release that is still running can work\n  with them", step("migrations")},
	{"access rules in migrations: a table left open to every customer or every role", family("db_security")},
	{"user flows: your tasks (workflows in antifailure.yaml), in a real browser", step("workflows")},
	{"screens: the pages your change can reach, on a phone and a laptop", step("interface")},
	{"data: your data rules (invariants in antifailure.yaml), and personal data left in the copy", step("masking")},
	{"customers: if one can read what belongs to another, for the objects you list\n  under security.access", func(s, f []string) bool {
		return step("access")(s, f) && family("authz")(s, f)
	}},
	{"injection: if a value in an address runs as SQL, as a command or as a template", family("injection")},
	{"dependencies: a new package that runs a script when it is installed, or that comes\n  from a new place", family("supply_chain")},
	{"leaks: keys and personal data that a page shows", family("canary_leak")},
	{"side effects: more charges, emails or deletions than before your change", family("side_effect")},
	{"outside calls: addresses your app called that antifailure.yaml does not name, and\n  calls to internal addresses", func(s, f []string) bool {
		return step("network log")(s, f) && family("ssrf")(s, f)
	}},
}

// checkedList is that list as the help prints it.
func checkedList() string {
	var b strings.Builder
	for _, p := range checkedParts {
		b.WriteString("- " + p.says + "\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}
