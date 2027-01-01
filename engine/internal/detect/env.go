package detect

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// jsonUnmarshal exists so that the third party analyzer does not import
// encoding/json for one call.
func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// EnvAnalyzer finds the environment variables the application reads.
//
// Two sources, and the difference between them matters. Example files say what
// the author intended; source references say what the code actually reads. A
// variable in the code and not in any example file is the interesting case: it
// is the one that will be missing at run time, and it is reported as required
// with an unknown purpose rather than quietly dropped.
type EnvAnalyzer struct{}

// Name identifies the analyzer.
func (*EnvAnalyzer) Name() string { return "env" }

var envExampleNames = []string{
	".env.example", ".env.sample", ".env.template", ".env.defaults",
	".env.local.example", "env.example", ".env.test.example",
}

// envRefPatterns match a variable read from code, per language. Only static
// references count: a name assembled at run time cannot be found by reading,
// and guessing at one would produce noise.
var envRefPatterns = []*regexp.Regexp{
	// JavaScript and TypeScript
	regexp.MustCompile(`process\.env\.([A-Z][A-Z0-9_]{2,})`),
	regexp.MustCompile(`process\.env\[["']([A-Z][A-Z0-9_]{2,})["']\]`),
	regexp.MustCompile(`import\.meta\.env\.([A-Z][A-Z0-9_]{2,})`),
	regexp.MustCompile(`Deno\.env\.get\(["']([A-Z][A-Z0-9_]{2,})["']\)`),
	regexp.MustCompile(`Bun\.env\.([A-Z][A-Z0-9_]{2,})`),
	// Python
	regexp.MustCompile(`os\.environ\[["']([A-Z][A-Z0-9_]{2,})["']\]`),
	regexp.MustCompile(`os\.environ\.get\(\s*["']([A-Z][A-Z0-9_]{2,})["']`),
	regexp.MustCompile(`os\.getenv\(\s*["']([A-Z][A-Z0-9_]{2,})["']`),
	// Go
	regexp.MustCompile(`os\.Getenv\(\s*["'` + "`" + `]([A-Z][A-Z0-9_]{2,})["'` + "`" + `]\)`),
	regexp.MustCompile(`os\.LookupEnv\(\s*["'` + "`" + `]([A-Z][A-Z0-9_]{2,})["'` + "`" + `]\)`),
	// Ruby
	regexp.MustCompile(`ENV\[["']([A-Z][A-Z0-9_]{2,})["']\]`),
	regexp.MustCompile(`ENV\.fetch\(\s*["']([A-Z][A-Z0-9_]{2,})["']`),
	// PHP and shell, which appear in Dockerfiles and entrypoints
	regexp.MustCompile(`getenv\(\s*["']([A-Z][A-Z0-9_]{2,})["']\s*\)`),
	regexp.MustCompile(`\$\{([A-Z][A-Z0-9_]{2,})(?::-[^}]*)?\}`),
	// Application helpers that wrap the read, such as serverEnv("X"), requireEnv("X")
	// or getEnv("X"). The helper's name is any identifier containing "env", so one
	// pattern covers the common spellings without listing each helper.
	regexp.MustCompile(`\b[A-Za-z_]*[Ee]nv[A-Za-z_]*\(\s*["']([A-Z][A-Z0-9_]{2,})["']`),
}

// sourceExtensions are the files worth scanning for variable references.
var sourceExtensions = []string{
	".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".py", ".go", ".rb",
	".php", ".java", ".kt", ".rs", ".sh", ".yml", ".yaml",
}

var sqlitePython = regexp.MustCompile(`(?im)^[ \t]*(?:import[ \t]+sqlite3\b|from[ \t]+sqlite3[ \t]+import\b)|^[^#\n]*\b(?:sqlite3\.connect\(|django\.db\.backends\.sqlite3\b|sqlite(?:\+\w+)?://)`)

func sqliteFinding(file, source string) Finding {
	return Finding{Kind: KindDatabase, Subject: "sqlite", Value: source, Confidence: High,
		Evidence: file, Detail: file + " uses SQLite."}
}

// maxSourceFiles bounds the reference scan. A repository with a hundred
// thousand source files does not need all of them read to find its
// configuration, and reading them all is how detection blows its time budget.
const maxSourceFiles = 4000

// Analyze reports every variable the application appears to need.
func (a *EnvAnalyzer) Analyze(_ context.Context, r *Repo) ([]Finding, error) {
	var out []Finding

	declared := map[string]string{}
	for _, name := range envExampleNames {
		for _, p := range r.Glob(name) {
			body, ok := r.ReadString(p)
			if !ok {
				continue
			}
			for _, v := range parseDotenvNames(body) {
				if _, exists := declared[v]; !exists {
					declared[v] = p
				}
			}
		}
	}
	for v, file := range declared {
		out = append(out, Finding{
			Kind: KindEnvVar, Subject: v, Value: "declared",
			Confidence: High, Evidence: file,
			Detail: fmt.Sprintf("%s lists %s.", file, v),
		})
	}

	// turbo.json declares which variables affect a build, which is an
	// authoritative list for a monorepo.
	if b, ok := r.Read("turbo.json"); ok {
		for _, v := range turboEnvNames(b) {
			if _, exists := declared[v]; exists {
				continue
			}
			declared[v] = "turbo.json"
			out = append(out, Finding{
				Kind: KindEnvVar, Subject: v, Value: "declared",
				Confidence: High, Evidence: "turbo.json",
				Detail: "turbo.json lists it as a build input.",
			})
		}
	}

	referenced := map[string]string{}
	scanned := 0
	for _, p := range r.Files() {
		if scanned >= maxSourceFiles {
			break
		}
		// A read in a script, a worker or a test is not a fact about the web
		// application's environment. Declarations in the example files are kept
		// whatever directory they sit in, because the author wrote them down.
		if !hasAnySuffix(p, sourceExtensions) || isExamplePath(p) || !isAppSourcePath(p) {
			continue
		}
		body, ok := r.ReadString(p)
		if !ok {
			continue
		}
		scanned++
		if strings.HasSuffix(p, ".py") && sqlitePython.MatchString(body) {
			out = append(out, sqliteFinding(p, "python"))
		}
		for _, re := range envRefPatterns {
			for _, m := range re.FindAllStringSubmatch(body, -1) {
				name := m[1]
				if isNoiseEnvName(name) {
					continue
				}
				if _, exists := referenced[name]; !exists {
					referenced[name] = p
				}
			}
		}
	}

	// The interesting set: read by the code, declared nowhere. These are the
	// variables that will be missing at run time.
	var undeclared []string
	for name := range referenced {
		if _, ok := declared[name]; !ok {
			undeclared = append(undeclared, name)
		}
	}
	sort.Strings(undeclared)
	for _, name := range undeclared {
		out = append(out, Finding{
			Kind: KindEnvVar, Subject: name, Value: "referenced",
			Confidence: Medium, Evidence: referenced[name],
			Detail: fmt.Sprintf(
				"%s reads %s, and no example file declares it, so its purpose is unknown.",
				referenced[name], name),
		})
	}
	return out, nil
}

// parseDotenvNames reads names from a dotenv file, ignoring the values.
//
// Values are ignored deliberately. An example file sometimes contains a real
// credential by accident, and reading the value would put it into a finding,
// then into an event, then into a log.
func parseDotenvNames(body string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range strings.Split(body, "\n") {
		lineText := strings.TrimSpace(raw)
		if lineText == "" || strings.HasPrefix(lineText, "#") {
			continue
		}
		lineText = strings.TrimPrefix(lineText, "export ")
		i := strings.IndexByte(lineText, '=')
		if i <= 0 {
			continue
		}
		name := strings.TrimSpace(lineText[:i])
		if !validEnvName(name) || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func validEnvName(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i, c := range s {
		ok := c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') ||
			(i > 0 && c >= '0' && c <= '9')
		if !ok {
			return false
		}
	}
	return true
}

// turboEnvNames reads the env arrays from a turbo pipeline.
func turboEnvNames(b []byte) []string {
	var doc struct {
		GlobalEnv []string `json:"globalEnv"`
		Tasks     map[string]struct {
			Env []string `json:"env"`
		} `json:"tasks"`
		Pipeline map[string]struct {
			Env []string `json:"env"`
		} `json:"pipeline"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(names []string) {
		for _, n := range names {
			n = strings.TrimPrefix(n, "$")
			if validEnvName(n) && !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	add(doc.GlobalEnv)
	for _, t := range doc.Tasks {
		add(t.Env)
	}
	for _, t := range doc.Pipeline {
		add(t.Env)
	}
	sort.Strings(out)
	return out
}

// isNoiseEnvName filters names that are set by the platform rather than by the
// operator, which would otherwise fill a manifest with variables nobody has to
// supply.
func isNoiseEnvName(name string) bool {
	switch name {
	case "NODE_ENV", "PATH", "HOME", "PWD", "USER", "SHELL", "TERM", "LANG",
		"TZ", "CI", "PORT", "HOSTNAME", "TMPDIR", "GOPATH", "GOROOT",
		"PYTHONPATH", "RAILS_ENV", "RACK_ENV", "DEBUG", "LOG_LEVEL",
		"NODE_OPTIONS", "npm_config_registry", "VERCEL", "VERCEL_ENV",
		"NEXT_RUNTIME", "AWS_REGION", "AWS_DEFAULT_REGION":
		return true
	}
	return strings.HasPrefix(name, "GITHUB_") || strings.HasPrefix(name, "RUNNER_") ||
		strings.HasPrefix(name, "CI_")
}

func hasAnySuffix(s string, suffixes []string) bool {
	for _, suf := range suffixes {
		if strings.HasSuffix(s, suf) {
			return true
		}
	}
	return false
}

// collectEnvNames gathers declared variable names for the third party
// analyzer's corroboration step.
func collectEnvNames(r *Repo) map[string]string {
	out := map[string]string{}
	for _, name := range envExampleNames {
		for _, p := range r.Glob(name) {
			body, ok := r.ReadString(p)
			if !ok {
				continue
			}
			for _, v := range parseDotenvNames(body) {
				if _, exists := out[v]; !exists {
					out[v] = p
				}
			}
		}
	}
	return out
}

// MigrationAnalyzer finds the database migration tool and its command.
//
// Getting this right is what makes migration rehearsal possible: without the
// command, there is nothing to rehearse, and the most valuable database check
// in the product does not run.
type MigrationAnalyzer struct{}

// Name identifies the analyzer.
func (*MigrationAnalyzer) Name() string { return "migrations" }

// Analyze reports the migration tool and command.
func (a *MigrationAnalyzer) Analyze(_ context.Context, r *Repo) ([]Finding, error) {
	var out []Finding

	for _, p := range r.Glob("schema.prisma") {
		dir := dirOf(path.Dir(p)) // prisma/schema.prisma sits one level down
		body, _ := r.ReadString(p)
		provider := prismaProvider(body)
		out = append(out,
			Finding{Kind: KindMigration, Subject: sanitizeServiceName(baseNameFor(dir, r)),
				Value: "npx prisma migrate deploy", Confidence: High, Evidence: p,
				Detail: fmt.Sprintf("%s defines a Prisma schema.", p),
				Extra:  map[string]string{"tool": "prisma", "dir": dir}},
		)
		if provider != "" {
			out = append(out, Finding{
				Kind: KindDatabase, Subject: provider, Value: "prisma",
				Confidence: High, Evidence: p,
				Detail: fmt.Sprintf("The Prisma datasource provider is %s.", provider),
			})
		}
	}

	for _, p := range r.Glob("drizzle.config.ts", "drizzle.config.js", "drizzle.config.json") {
		dir := dirOf(p)
		out = append(out, Finding{
			Kind: KindMigration, Subject: sanitizeServiceName(baseNameFor(dir, r)),
			Value: "npx drizzle-kit migrate", Confidence: High, Evidence: p,
			Detail: fmt.Sprintf("%s configures Drizzle.", p),
			Extra:  map[string]string{"tool": "drizzle", "dir": dir},
		})
		if body, ok := r.ReadString(p); ok && strings.Contains(body, "postgres") {
			out = append(out, Finding{
				Kind: KindDatabase, Subject: "postgres", Value: "drizzle",
				Confidence: High, Evidence: p,
			})
		}
	}

	// Supabase migrations are plain SQL under a known directory.
	if r.Exists("supabase/config.toml") {
		out = append(out,
			Finding{Kind: KindMigration, Subject: "supabase",
				Value: "supabase db push", Confidence: High, Evidence: "supabase/config.toml",
				Extra: map[string]string{"tool": "supabase", "dir": ""}},
			Finding{Kind: KindDatabase, Subject: "postgres", Value: "supabase",
				Confidence: High, Evidence: "supabase/config.toml",
				Detail: "The project is a Supabase project, so its database is Postgres.",
				Extra:  map[string]string{"project": supabaseProjectRef(r)}},
		)
	}

	for _, p := range r.Glob("alembic.ini") {
		dir := dirOf(p)
		command := "alembic upgrade head"
		// Flask supplies the database through its app when it runs migrations.
		if path.Base(dir) == "migrations" && r.Exists(joinDir(dirOf(dir), "manage.py")) {
			body, _ := r.ReadString(joinDir(dir, "env.py"))
			if strings.Contains(body, "current_app.extensions[\"migrate\"]") || strings.Contains(body, "current_app.extensions['migrate']") {
				dir, command = dirOf(dir), "python manage.py db upgrade"
			}
		}
		out = append(out, Finding{
			Kind: KindMigration, Subject: sanitizeServiceName(baseNameFor(dir, r)),
			Value: command, Confidence: High, Evidence: p,
			Extra: map[string]string{"tool": "alembic", "dir": dir},
		})
	}
	for _, p := range r.Glob("knexfile.js", "knexfile.ts") {
		dir := dirOf(p)
		out = append(out, Finding{
			Kind: KindMigration, Subject: sanitizeServiceName(baseNameFor(dir, r)),
			Value: "npx knex migrate:latest", Confidence: High, Evidence: p,
			Extra: map[string]string{"tool": "knex", "dir": dir},
		})
	}

	// A plain SQL migration directory, which many projects have with no tool
	// at all. This used to become a KindNote and nothing else: it had no
	// Subject any candidate loop reads, so a directory of numbered SQL files
	// was reported to nobody and af init wrote a manifest with no migrate key
	// at all, silently, on the project's own showcase example. A directory
	// whose files are numbered (0001_init.sql, 0002_add_orders.sql, and so on)
	// has a real, unambiguous replay order, so this now guesses the plain
	// psql invocation those files imply and reports it as a migration finding
	// like any recognised tool's command, at Low confidence so an ambiguous
	// owner still becomes a question rather than a silent choice. A directory
	// whose files are NOT numbered has no ordering evidence at all, and
	// guessing one would be worse than the gap it replaces, so that case still
	// becomes the note it always was: a question rather than a silent guess.
	sqlDirs := map[string][]string{}
	for _, p := range r.WithExtension(".sql") {
		d := path.Dir(p)
		if strings.Contains(d, "migration") || strings.Contains(d, "migrate") {
			sqlDirs[d] = append(sqlDirs[d], path.Base(p))
		}
	}
	dirs := make([]string, 0, len(sqlDirs))
	for d := range sqlDirs {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	numberedFile := regexp.MustCompile(`^[0-9]`)
	for _, d := range dirs {
		files := append([]string(nil), sqlDirs[d]...)
		// Redundant, deliberately, and not observable from any fixture. The
		// paths come out of the repository index, which NewRepo sorts and
		// Exists binary searches, so they arrive in name order already;
		// removing this line turns no test red, which is how it was found.
		// It stays because the order it guarantees is the order a database
		// replays these files in, and applying migrations out of order
		// against a real one can corrupt it in a way no later check would
		// notice. The guarantee itself is checked where it is made, by
		// TestNewRepo_TheIndexIsSortedRatherThanInWalkOrder, on the one
		// fixture where the walk and the sort disagree.
		sort.Strings(files)
		numbered := len(files) > 0
		for _, f := range files {
			if !numberedFile.MatchString(f) {
				numbered = false
				break
			}
		}
		if !numbered {
			out = append(out, Finding{
				Kind: KindNote, Subject: "migrations.sql", Value: d,
				Confidence: Low, Evidence: d,
				Detail: fmt.Sprintf(
					"%s holds %d SQL files and looks like a migration directory, but no migration tool was recognised.",
					d, len(files)),
			})
			continue
		}
		// The owner is the directory a migrate command runs from: the
		// migrations directory's parent, normalized the same way merge.go
		// normalizes every other candidate's directory, so a service whose
		// Dockerfile builds from that same directory is found as the unique
		// local owner instead of asking who can run it.
		owner := normalizeDir(path.Dir(d))
		relDir := d
		if owner != "" {
			relDir = strings.TrimPrefix(d, owner+"/")
		}
		flags := make([]string, 0, len(files))
		for _, f := range files {
			flags = append(flags, "-f "+relDir+"/"+f)
		}
		cmd := "psql $DATABASE_URL -v ON_ERROR_STOP=1 " + strings.Join(flags, " ")
		out = append(out, Finding{
			Kind: KindMigration, Subject: sanitizeServiceName(baseNameFor(owner, r)),
			Value: cmd, Confidence: Low, Evidence: d,
			Detail: fmt.Sprintf(
				"%s holds %d numbered SQL files and no migration tool was recognised, so this guesses "+
					"the plain psql invocation the file order implies. Check it: a runner that applies "+
					"these files differently, or reads them from a table this did not find, needs its own "+
					"migrate command written in by hand.",
				d, len(files)),
			Extra: map[string]string{"tool": "sql", "dir": owner, "files": strconv.Itoa(len(files))},
		})
	}

	out = append(out, databaseDrivers(r)...)
	for _, p := range slices.Concat(r.Files(), r.Skipped()) {
		if hasAnySuffix(p, []string{".sqlite", ".sqlite3"}) && isAppSourcePath(p) && !isExamplePath(p) {
			out = append(out, sqliteFinding(p, "file"))
			break
		}
	}

	// Look at the scheme only. A commented example is not a setting.
	connection := regexp.MustCompile(`(?im)^[ \t]*(?:export[ \t]+)?(\w+)[ \t]*=[ \t]*["']?(postgres(?:ql)?|sqlite)(?:\+\w+)?://`)
	for _, name := range envExampleNames {
		for _, p := range r.Glob(name) {
			body, ok := r.ReadString(p)
			if !ok {
				continue
			}
			for _, match := range connection.FindAllStringSubmatch(body, -1) {
				if strings.EqualFold(match[2], "sqlite") {
					if isDatabaseURLName(match[1]) && isAppSourcePath(path.Dir(p)) {
						out = append(out, sqliteFinding(p, "connection-string"))
					}
					continue
				}
				out = append(out, Finding{
					Kind: KindDatabase, Subject: "postgres", Value: "connection-string",
					Confidence: High, Evidence: p,
					Detail: fmt.Sprintf("%s contains a Postgres connection string.", p),
				})
			}
		}
	}
	return out, nil
}

var prismaProviderRe = regexp.MustCompile(`(?s)datasource\s+\w+\s*\{[^}]*provider\s*=\s*["'](\w+)["']`)

// nodePostgres, goPostgres and pythonPostgres are packages that speak to
// Postgres and to nothing else, so depending on one answers the question af
// init used to ask: whether the application uses Postgres at all.
var (
	goSQLite       = regexp.MustCompile(`(?m)^\s*(?:require\s+)?(?:github\.com/mattn/go-sqlite3|modernc\.org/sqlite|gorm\.io/driver/sqlite)\s+v[^\s]+\s*$`)
	nodePostgres   = []string{"pg", "postgres", "@neondatabase/serverless", "@vercel/postgres"}
	goPostgres     = regexp.MustCompile(`(?m)^\s*(?:require\s+)?(github\.com/jackc/pgx(?:/v\d+)?|github\.com/lib/pq)\s+v[^\s]+\s*$`)
	pythonPostgres = []string{"psycopg", "psycopg2", "psycopg2-binary", "asyncpg"}
)

// databaseDrivers looks for direct Postgres and SQLite dependencies.
// A Go module lists what its dependencies need too, marked indirect, and those
// say nothing about the application.
func databaseDrivers(r *Repo) []Finding {
	found := func(file, driver string) Finding {
		return Finding{
			Kind: KindDatabase, Subject: "postgres", Value: "driver", Confidence: High, Evidence: file,
			Detail: fmt.Sprintf("%s depends on %s, which only speaks to Postgres.", file, driver),
		}
	}
	var out []Finding
	node := func() {
		for _, p := range r.Glob("package.json") {
			var pkg packageJSON
			if b, ok := r.Read(p); isExamplePath(p) || !ok || json.Unmarshal(b, &pkg) != nil {
				continue
			}
			for _, driver := range []string{"better-sqlite3", "sqlite3", "sqlite"} {
				if _, ok := pkg.Dependencies[driver]; ok && isAppSourcePath(p) {
					out = append(out, sqliteFinding(p, driver))
					break
				}
			}
			for _, driver := range nodePostgres {
				if _, ok := pkg.Dependencies[driver]; ok {
					out = append(out, found(p, driver))
					return
				}
			}
		}
	}
	golang := func() {
		for _, p := range r.Glob("go.mod") {
			body, _ := r.ReadString(p)
			if isAppSourcePath(p) && goSQLite.MatchString(body) {
				out = append(out, sqliteFinding(p, "driver"))
			}
			if m := goPostgres.FindStringSubmatch(body); m != nil && !isExamplePath(p) {
				out = append(out, found(p, m[1]))
				return
			}
		}
	}
	python := func() {
		for _, dir := range pythonProjectDirs(r) {
			if isAppSourcePath(dir) && hasPythonDriver(r, dir, "aiosqlite") {
				out = append(out, sqliteFinding(pythonEvidence(r, dir), "aiosqlite"))
			}
			for _, driver := range pythonPostgres {
				if !isExamplePath(dir) && hasPythonDriver(r, dir, driver) {
					out = append(out, found(pythonEvidence(r, dir), driver))
					return
				}
			}
		}
	}
	node()
	golang()
	python()
	return out
}

// Lock files and development groups also list drivers the app never installs.
func hasPythonDriver(r *Repo, dir, driver string) bool {
	dep := regexp.MustCompile(`(?im)^[ \t]*` + regexp.QuoteMeta(driver) + `(?:$|[\s\[<>=!~@;])`)
	for _, name := range pythonDepFiles {
		if strings.HasSuffix(name, ".lock") {
			continue
		}
		body, ok := r.ReadString(joinDir(dir, name))
		if !ok {
			continue
		}
		switch name {
		case "pyproject.toml", "Pipfile":
			var cfg struct {
				Project struct {
					Dependencies []string
					Optional     map[string][]string `toml:"optional-dependencies"`
				}
				Tool struct {
					Poetry struct{ Dependencies map[string]any }
				}
				Packages map[string]any
			}
			if toml.Unmarshal([]byte(body), &cfg) != nil {
				continue
			}
			for group, deps := range cfg.Project.Optional {
				switch group {
				case "dev", "test", "tests", "development":
					continue
				}
				cfg.Project.Dependencies = append(cfg.Project.Dependencies, deps...)
			}
			for _, d := range cfg.Project.Dependencies {
				if dep.MatchString(d) {
					return true
				}
			}
			if cfg.Tool.Poetry.Dependencies[driver] != nil || cfg.Packages[driver] != nil {
				return true
			}
		case "setup.py":
			if regexp.MustCompile(`(?i)["']` + regexp.QuoteMeta(driver) + `["'\[><=,\s]`).MatchString(body) {
				return true
			}
		default:
			if dep.MatchString(body) {
				return true
			}
		}
	}
	return false
}

// cronNameFromPath names a scheduled job after the meaningful part of its
// route.
//
// A route is usually a prefix nobody cares about followed by the job's actual
// name: /api/cron/dunning is one job called dunning, not a job called
// api-cron-dunning. The last segment carries the meaning, and the segment
// before it is kept only when the last one is too generic to stand alone.
func cronNameFromPath(p string) string {
	segments := []string{}
	for _, s := range strings.Split(p, "/") {
		if s == "" || s == "api" || s == "cron" || s == "crons" || s == "jobs" || s == "tasks" {
			continue
		}
		segments = append(segments, s)
	}
	if len(segments) == 0 {
		return "cron"
	}
	last := segments[len(segments)-1]
	switch last {
	case "run", "index", "route", "handler":
		if len(segments) > 1 {
			last = segments[len(segments)-2] + "-" + last
		}
	}
	return sanitizeServiceName("cron-" + last)
}

func prismaProvider(body string) string {
	if m := prismaProviderRe.FindStringSubmatch(body); m != nil {
		switch m[1] {
		case "postgresql", "postgres":
			return "postgres"
		default:
			return m[1]
		}
	}
	return ""
}

// ScheduleAnalyzer finds scheduled jobs.
type ScheduleAnalyzer struct{}

// Name identifies the analyzer.
func (*ScheduleAnalyzer) Name() string { return "schedules" }

// Analyze reports cron definitions from the places they are declared.
func (a *ScheduleAnalyzer) Analyze(_ context.Context, r *Repo) ([]Finding, error) {
	var out []Finding

	// Vercel declares crons as route plus schedule, which maps directly onto a
	// cron service that calls an endpoint.
	seenCron := map[string]bool{}
	for _, f := range vercelScheduleFindings(r) {
		if f.Kind == KindCron {
			key := f.Extra["path"] + "|" + f.Value + "|" + f.Extra["method"]
			if seenCron[key] {
				continue
			}
			seenCron[key] = true
		}
		out = append(out, f)
	}

	// A GitHub Actions schedule is usually CI rather than the application, so
	// it is reported as a note rather than as a service.
	for _, p := range r.Files() {
		if !strings.HasPrefix(p, ".github/workflows/") {
			continue
		}
		body, ok := r.ReadString(p)
		if !ok {
			continue
		}
		for _, m := range regexp.MustCompile(`cron:\s*["']([^"']+)["']`).FindAllStringSubmatch(body, -1) {
			out = append(out, Finding{
				Kind: KindNote, Subject: "ci-schedule", Value: m[1],
				Confidence: High, Evidence: p,
				Detail: fmt.Sprintf("%s runs on the schedule %s. This is continuous integration rather than an application job.", p, m[1]),
			})
		}
	}
	return out, nil
}

// supabaseProjectRef is the reference of the Supabase project a repository is
// linked to, or empty when the repository does not say.
//
// database.project is required for this provider and af init used to leave it
// out, so the first af up after an init failed on a key the init had every
// means to fill. Two files carry it. supabase link writes the reference alone
// into supabase/.temp/project-ref. supabase/config.toml has a project_id, which
// is the reference in a project created from the dashboard and a made up name
// in one created with supabase init, so it is taken only when it has the
// shape of a reference.
//
// The shape is twenty lower case letters and nothing else is accepted, digits
// included: the value becomes part of a host name the environment is refused
// or allowed by, and a wrong one is a wrong project. Nothing here reads a key
// or a token. The same directory holds both, and neither belongs in a
// manifest.
func supabaseProjectRef(r *Repo) string {
	if body, ok := r.ReadString("supabase/.temp/project-ref"); ok {
		if ref := strings.TrimSpace(body); isSupabaseRef(ref) {
			return ref
		}
	}
	body, ok := r.ReadString("supabase/config.toml")
	if !ok {
		return ""
	}
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			// project_id is a top level key. The first table ends the top
			// level, and a key of the same name under one is something else.
			return ""
		}
		key, value, found := strings.Cut(line, "=")
		// The whole key, so that project_id_alias or a longer name that
		// begins the same way is not read as this one.
		if !found || strings.TrimSpace(key) != "project_id" {
			continue
		}
		if comment := strings.Index(value, "#"); comment >= 0 {
			value = value[:comment]
		}
		if ref := strings.Trim(strings.TrimSpace(value), "\"'"); isSupabaseRef(ref) {
			return ref
		}
		return ""
	}
	return ""
}

// isSupabaseRef reports whether a string has the shape of a Supabase project
// reference: exactly twenty lower case letters.
func isSupabaseRef(s string) bool {
	if len(s) != 20 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}

// vercelConfigNames are the files a Vercel project declares its schedules in.
var vercelConfigNames = []string{"vercel.ts", "vercel.mts", "vercel.js", "vercel.mjs"}

var (
	tsPathRe     = regexp.MustCompile(`\bpath\s*:\s*['"]([^'"$]+)['"]`)
	tsScheduleRe = regexp.MustCompile(`\bschedule\s*:\s*['"]([^'"]+)['"]`)
	tsMethodRe   = regexp.MustCompile(`\brequestMethod\s*:\s*['"]([A-Za-z]+)['"]`)
	tsObjectRe   = regexp.MustCompile(`\{[^{}]*\}`)
)

// vercelScheduleFindings reads the schedules a Vercel project declares.
//
// Two shapes, both in vercel.json and in the TypeScript or JavaScript config.
// `crons` is a list of {path, schedule} and Vercel always calls it with GET.
// `schedules` is keyed by name and a target is a path, a private function or a
// queue topic; a path target is called with POST unless requestMethod says
// otherwise. Only a path has an address anything outside Vercel can call, so
// a function or topic target is reported as a note and is never a service: a
// cron nobody can fire is not worth a service that claims to be one.
func vercelScheduleFindings(r *Repo) []Finding {
	var out []Finding
	cron := func(file, path, schedule, method string) Finding {
		extra := map[string]string{"path": path, "dir": dirOf(file)}
		// GET is what a crons entry means, so it is left unwritten and the
		// manifest stays what it was.
		if method != "" && method != "GET" {
			extra["method"] = method
		}
		return Finding{
			Kind: KindCron, Subject: cronNameFromPath(path),
			Value: schedule, Confidence: High, Evidence: file,
			Detail: fmt.Sprintf("%s runs %s on the schedule %s.", file, path, schedule),
			Extra:  extra,
		}
	}
	private := func(file, name, target string) Finding {
		return Finding{
			Kind: KindNote, Subject: "cron-private", Value: name,
			Confidence: High, Evidence: file,
			Detail: fmt.Sprintf("%s declares the schedule %s with %s as its target. That target has no public "+
				"address, so Antifailure cannot fire it, and it is not written as a service.", file, name, target),
		}
	}

	if b, ok := r.Read("vercel.json"); ok {
		var doc struct {
			Crons []struct {
				Path     string `json:"path"`
				Schedule string `json:"schedule"`
			} `json:"crons"`
			Schedules map[string]struct {
				Schedule      string `json:"schedule"`
				Path          string `json:"path"`
				RequestMethod string `json:"requestMethod"`
				Function      string `json:"function"`
				Topic         string `json:"topic"`
			} `json:"schedules"`
		}
		if json.Unmarshal(b, &doc) == nil {
			for _, c := range doc.Crons {
				if c.Path == "" || c.Schedule == "" {
					continue
				}
				out = append(out, cron("vercel.json", c.Path, c.Schedule, "GET"))
			}
			names := make([]string, 0, len(doc.Schedules))
			for name := range doc.Schedules {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				e := doc.Schedules[name]
				switch {
				case e.Path != "" && e.Schedule != "":
					method := strings.ToUpper(e.RequestMethod)
					if method == "" {
						method = "POST"
					}
					out = append(out, cron("vercel.json", e.Path, e.Schedule, method))
				case e.Function != "":
					out = append(out, private("vercel.json", name, "the function "+e.Function))
				case e.Topic != "":
					out = append(out, private("vercel.json", name, "the queue topic "+e.Topic))
				}
			}
		}
	}

	for _, file := range vercelConfigNames {
		body, ok := r.ReadString(file)
		if !ok || (!strings.Contains(body, "crons") && !strings.Contains(body, "schedules")) {
			continue
		}
		found := false
		for _, obj := range tsObjectRe.FindAllString(body, -1) {
			p, sc := tsPathRe.FindStringSubmatch(obj), tsScheduleRe.FindStringSubmatch(obj)
			if p == nil || sc == nil {
				continue
			}
			found = true
			method := "GET"
			if strings.Contains(body, "schedules") && !strings.Contains(body, "crons") {
				method = "POST"
			}
			if m := tsMethodRe.FindStringSubmatch(obj); m != nil {
				method = strings.ToUpper(m[1])
			}
			out = append(out, cron(file, p[1], sc[1], method))
		}
		if !found {
			out = append(out, Finding{
				Kind: KindNote, Subject: "cron-private", Value: file,
				Confidence: Low, Evidence: file,
				Detail: file + " mentions crons or schedules, but no route and schedule could be read out of it " +
					"without running it, so none were written as services. Add them to antifailure.yaml by hand.",
			})
		}
	}
	return out
}
