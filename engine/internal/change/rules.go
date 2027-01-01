package change

import (
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// classify produces every fact about one file.
//
// The order matters and is the reason this is a list rather than a map. A
// path can look like three things at once: db/migrate/schema.rb is a
// migration and a Ruby file, .github/workflows/ci.yml is a pipeline and a
// YAML config, docs/api/openapi.yaml is prose and a specification. The first
// rule that claims a path wins, and the list is written most specific first,
// so adding a general rule cannot silently take a path away from a specific
// one.
func classify(f File, m *schema.Manifest, engine *policy.Engine) []Fact {
	var out []Fact

	base, rule, evidence := baseSurface(f.Path, m)
	if base != SurfaceUnknown {
		out = append(out, Fact{
			Path: f.Path, Status: f.Status, Surface: base,
			Rule: rule, Evidence: evidence,
		})
	}

	// Service attribution is an addition, not a replacement. It is applied
	// only to the kinds of file a service is actually made of: attributing
	// README.md to the api service because the manifest says the service
	// lives at "." would be true and useless, and it would make a docs only
	// pull request select the workflows.
	if attributable(base) {
		out = append(out, serviceFacts(f, m)...)
	}

	if readable(base) {
		out = append(out, hostFacts(f, engine)...)
	}

	// The infrastructure content rules, gated on the file already being
	// infrastructure rather than on a list of their own. That gate is what
	// keeps `replicas` in a Go file from being read as a fleet size and
	// `cpu` in a benchmark from being read as an instance size, and it is
	// asserted rather than assumed: a test puts a line written for each of
	// these rules into a file of every other surface and requires none of them
	// to fire, with a control on an infrastructure file so that a rule which
	// had stopped firing anywhere could not pass by refusing everything.
	if base == SurfaceInfrastructure {
		out = append(out, iacFacts(f, m)...)
	}
	return out
}

// attributable reports whether a surface is the kind of file a service is
// built from.
func attributable(s Surface) bool {
	switch s {
	case SurfaceCode, SurfaceAsset, SurfaceBuild, SurfaceDependency,
		SurfaceConfig, SurfaceSchema, SurfaceAuth:
		return true
	}
	return false
}

// readable reports whether the OUTBOUND HOST rule should read a file's added
// lines. A URL in a README is a link and not a call, and a URL in a lockfile
// is a registry the build reaches rather than something the application does
// at runtime.
//
// Infrastructure is deliberately absent, and it is the entry somebody will
// want to add. A URL in a Terraform file is more often a module source or a
// provider registry than a call the application makes, which is the lockfile
// case again, so reading them would report the build's own downloads as this
// change's new outbound hosts. What a Terraform file says about the network is
// read instead by the network rule in iac.go, which matches a firewall rule
// rather than a URL and so does not have to guess.
func readable(s Surface) bool {
	switch s {
	case SurfaceCode, SurfaceConfig, SurfaceManifest:
		return true
	}
	return false
}

// pathRule is one entry in the classification table.
type pathRule struct {
	// name is stable and appears in every fact the rule produces. Renaming one
	// changes a report somebody may be diffing against, so do not.
	name string
	// why is the sentence the fact carries, in the present tense.
	why string
	// surface is what the rule assigns.
	surface Surface
	// match reports whether the rule claims a path. It is given the path with
	// forward slashes, the lowercase base name, and the lowercase extension.
	match func(p, base, ext string) bool
}

// segment reports whether any directory component of p equals one of names.
func segment(p string, names ...string) bool {
	parts := strings.Split(path.Dir(p), "/")
	for _, part := range parts {
		for _, n := range names {
			if strings.EqualFold(part, n) {
				return true
			}
		}
	}
	return false
}

// otherSource are the endings of files that hold source code as well, and that
// a rule of their own, or none, gives a surface.
var otherSource = []string{
	".sql", ".prisma", ".html", ".htm", ".css", ".scss", ".gradle", ".erb",
	".coffee", ".tf",
}

// SourceEndings are all the endings that this engine calls source code, with
// the dot and in small letters. It is the one list for whoever has to tell code
// from other files by the name alone.
func SourceEndings() []string { return slices.Concat(sourceEndings, otherSource) }

// IsSourceEnding says that an ending, with its dot, is one of source code.
func IsSourceEnding(ending string) bool {
	return slices.Contains(SourceEndings(), strings.ToLower(ending))
}

func hasExt(ext string, list ...string) bool {
	for _, e := range list {
		if ext == e {
			return true
		}
	}
	return false
}

func isBase(base string, list ...string) bool {
	for _, b := range list {
		if base == b {
			return true
		}
	}
	return false
}

// DependencyNames are the package manifests and lockfiles that are known by name,
// in lower case. The ones pip reads are known by IsPipRequirements. The supply
// chain check says for each of them whether it reads it, and a test there walks
// this list.
var DependencyNames = []string{
	"package.json", "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "npm-shrinkwrap.json",
	"go.mod", "go.sum",
	"pipfile", "pipfile.lock", "poetry.lock", "pyproject.toml", "uv.lock",
	"gemfile", "gemfile.lock", "cargo.toml", "cargo.lock",
	"composer.json", "composer.lock", "mix.exs", "mix.lock",
	"pubspec.yaml", "pubspec.lock", "gradle.lockfile",
}

// IsPipRequirements reports whether a path is a requirements or constraints
// file, by the names that pythonPackages knows.
func IsPipRequirements(p string) bool {
	base := strings.ToLower(path.Base(p))
	return pythonPackages(p, base, path.Ext(base))
}

// pythonPackages reports a file pip installs from or pins with: requirements.txt,
// requirements-dev.txt, dev-requirements.txt, requirements/dev.txt, and the same
// with constraints.
func pythonPackages(p, base, ext string) bool {
	if ext != ".txt" {
		return false
	}
	for _, name := range []string{"requirements", "constraints"} {
		if strings.HasPrefix(base, name) || strings.HasSuffix(base, name+".txt") || segment(p, name) {
			return true
		}
	}
	return false
}

// sourceEndings are the endings of source code.
var sourceEndings = []string{
	".go", ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs",
	".py", ".pyw", ".pyx", ".rb", ".rake", ".java", ".kt", ".kts", ".groovy", ".php", ".phtml", ".rs", ".cs", ".vb", ".fs", ".fsx",
	".ex", ".exs", ".erl", ".hrl", ".scala", ".swift", ".m", ".mm",
	".c", ".cc", ".cpp", ".cxx", ".h", ".hpp", ".clj", ".cljs", ".cljc", ".hs", ".ml", ".mli",
	".vue", ".svelte", ".astro", ".dart", ".lua", ".pl", ".pm", ".sh", ".bash", ".zsh", ".ksh", ".fish", ".bat", ".cmd",
	".ps1", ".psm1", ".proto", ".graphql", ".gql", ".r", ".jl", ".zig", ".nim", ".sol",
}

// pathRules is the classification table, most specific first.
//
// Every rule here is a claim about a convention, and a convention is a thing
// projects break. That is what the manifest's change.rules exist for, and it
// is why an unmatched path selects everything rather than being dropped.
var pathRules = []pathRule{
	{
		name: "path.migration", surface: SurfaceSchema,
		why: "the path is inside a migrations directory",
		match: func(p, base, ext string) bool {
			// migrations/, db/migrate/, prisma/migrations/, and alembic's
			// versions/, which is the one that needs its parent named because
			// "versions" on its own is a directory anything could have.
			return segment(p, "migrations", "migrate") ||
				(segment(p, "versions") && segment(p, "alembic"))
		},
	},
	{
		name: "path.sql", surface: SurfaceSchema,
		why:   "it is a .sql file",
		match: func(p, base, ext string) bool { return ext == ".sql" },
	},
	{
		name: "path.schema_definition", surface: SurfaceSchema,
		why: "it is a schema definition a migration tool reads",
		match: func(p, base, ext string) bool {
			return ext == ".prisma" || ext == ".dbml" ||
				isBase(base, "schema.rb", "structure.sql", "atlas.hcl") ||
				(segment(p, "db") && isBase(base, "schema.rb"))
		},
	},
	{
		name: "path.docs", surface: SurfaceDocs,
		why: "it is prose",
		match: func(p, base, ext string) bool {
			// By its ending a list of Python packages is prose, and by what it
			// does it decides what is installed. The dependency rule is below.
			if pythonPackages(p, base, ext) {
				return false
			}
			return hasExt(ext, ".md", ".mdx", ".rst", ".txt", ".adoc") ||
				isBase(base, "license", "notice", "codeowners") ||
				segment(p, "docs", "doc", ".changes")
		},
	},
	{
		name: "path.test", surface: SurfaceTest,
		why: "it is part of your own test suite",
		match: func(p, base, ext string) bool {
			if segment(p, "test", "tests", "spec", "specs", "__tests__", "e2e",
				"testdata", "fixtures", "cypress", "playwright") {
				return true
			}
			return strings.HasSuffix(base, "_test.go") ||
				strings.HasSuffix(base, "_test.py") ||
				strings.HasPrefix(base, "test_") ||
				strings.HasSuffix(base, "_spec.rb") ||
				strings.Contains(base, ".test.") ||
				strings.Contains(base, ".spec.") ||
				isBase(base, "conftest.py")
		},
	},
	{
		name: "path.pipeline", surface: SurfacePipeline,
		why: "it configures continuous integration",
		match: func(p, base, ext string) bool {
			return IsPipeline(p)
		},
	},
	{
		name: "path.infrastructure", surface: SurfaceInfrastructure,
		why: "it is infrastructure as code",
		match: func(p, base, ext string) bool {
			if hasExt(ext, ".tf", ".tfvars", ".bicep", ".hcl") || strings.HasSuffix(base, ".tfvars.json") || strings.HasSuffix(base, ".tf.json") {
				return true
			}
			if segment(p, "terraform", "infra", "infrastructure", "helm", "charts",
				"k8s", "kubernetes", "ansible", "deploy", "manifests") {
				return true
			}
			return isBase(base, "serverless.yml", "serverless.yaml", "pulumi.yaml",
				"cloudformation.yaml", "cloudformation.yml", "chart.yaml", "kustomization.yaml")
		},
	},
	{
		name: "path.build", surface: SurfaceBuild,
		why: "it decides how the application is built",
		match: func(p, base, ext string) bool {
			if strings.HasPrefix(base, "dockerfile") || strings.HasSuffix(base, ".dockerfile") {
				return true
			}
			if strings.HasPrefix(base, "docker-compose") || strings.HasPrefix(base, "compose.") {
				return true
			}
			return isBase(base, "makefile", "justfile", "procfile", ".dockerignore",
				"nixpacks.toml", "earthfile", "build.gradle", "build.gradle.kts",
				"pom.xml", "go.work", "rakefile", "webpack.config.js", "vite.config.ts",
				"vite.config.js", "tsconfig.json", "next.config.js", "next.config.mjs",
				"turbo.json", "nx.json") ||
				ext == ".csproj" || ext == ".mk"
		},
	},
	{
		name: "path.dependency", surface: SurfaceDependency,
		why: "it is a package manifest or a lockfile",
		match: func(p, base, ext string) bool {
			return isBase(base, DependencyNames...) || pythonPackages(p, base, ext)
		},
	},
	{
		name: "path.asset", surface: SurfaceAsset,
		why: "it is something the application serves",
		match: func(p, base, ext string) bool {
			return IsTemplate(p) || hasExt(ext, ".css", ".scss", ".sass", ".less",
				".png", ".jpg", ".jpeg", ".gif", ".svg", ".webp", ".ico", ".avif",
				".woff", ".woff2", ".ttf", ".otf", ".eot",
				".mp3", ".mp4", ".webm", ".wav", ".pdf")
		},
	},
	{
		name: "path.auth", surface: SurfaceAuth,
		why: "it governs who may do what",
		// Above path.code on purpose, so a guard reads as a security boundary
		// rather than as ordinary source, and BROAD on purpose. lane-rbac: a
		// real control was evaded not by a wrong rule but by an ABSENT one (a
		// field present that no policy read), so the routing must reach the
		// whole who-may-do-what surface: authentication and authorization
		// middleware, route guards, the organisation policy package, the
		// entitlement catalogue, licence gating and the extension request
		// shape. Below the test, docs and pipeline rules that come before it,
		// so an auth_test file stays a test and a doc about auth stays prose;
		// row level security in a migration is tagged as a schema subject
		// rather than pulled onto this surface, which keeps first rule wins.
		match: func(p, base, ext string) bool {
			return segment(p, "auth", "authn", "authz", "authentication",
				"authorization", "middleware", "middlewares", "guard", "guards",
				"rbac", "abac", "permission", "permissions", "policy", "policies",
				"entitlement", "entitlements", "licence", "licences", "license",
				"licenses", "licensing", "gating", "session", "sessions") ||
				isBase(base, "middleware.ts", "middleware.js", "auth.ts", "auth.js",
					"authz.ts", "authorization.ts", "policy.rb", "ability.rb",
					"casl.ts", "entitlements.ts", "entitlement.ts", "licensing.ts",
					"gate.ts", "guard.ts")
		},
	},
	{
		name: "path.code", surface: SurfaceCode,
		why: "it is application source",
		match: func(p, base, ext string) bool {
			return hasExt(ext, sourceEndings...)
		},
	},
	{
		name: "path.config", surface: SurfaceConfig,
		why: "it is configuration the application reads",
		match: func(p, base, ext string) bool {
			if strings.HasPrefix(base, ".env") || strings.HasSuffix(base, ".env") {
				return true
			}
			if hasExt(ext, ".yaml", ".yml", ".json", ".toml", ".ini", ".conf", ".cfg",
				".properties", ".xml", ".plist") {
				return true
			}
			return segment(p, "config", "configs", "settings") ||
				strings.HasPrefix(base, ".") // a dotfile with no extension is tooling configuration
		},
	},
}

// baseSurface returns the one surface a path falls into, the rule that decided
// it, and the sentence the fact carries.
//
// The manifest is consulted first, for two paths it names exactly and for the
// rules a project adds. A project's own rule beats the built in table, because
// the project knows its layout and this file is guessing at conventions.
// SurfaceOf reports the base surface a path classifies to, the same one the
// full classification starts from, so a caller that has read a diff can pick
// out the files of one surface without re-implementing the path rules. It is
// the base classification only: the content rules that add egress and service
// facts do not change which surface a file's PATH belongs to, and a caller
// selecting dependency files wants exactly that base answer.
func SurfaceOf(p string, m *schema.Manifest) Surface {
	s, _, _ := baseSurface(p, m)
	return s
}

// IsTemplate reports whether a served file can hold code, such as a loop. The other
// kinds of template have no rule, and what no rule knows holds every check.
func IsTemplate(p string) bool {
	return hasExt(strings.ToLower(path.Ext(p)), ".html", ".htm", ".hbs", ".ejs", ".erb", ".haml", ".pug", ".liquid", ".twig")
}

// IsPipeline reports whether a file configures continuous integration, whatever
// another rule makes of its name, such as a test_api.yml.
func IsPipeline(p string) bool {
	return strings.HasPrefix(p, ".github/") ||
		strings.HasPrefix(p, ".gitlab/") ||
		strings.HasPrefix(p, ".circleci/") ||
		strings.HasPrefix(p, ".buildkite/") ||
		isBase(strings.ToLower(path.Base(p)), ".gitlab-ci.yml", "jenkinsfile", "azure-pipelines.yml", ".travis.yml")
}

func baseSurface(p string, m *schema.Manifest) (Surface, string, string) {
	p = path.Clean(strings.ReplaceAll(p, "\\", "/"))
	base := strings.ToLower(path.Base(p))
	ext := strings.ToLower(path.Ext(p))

	if isBase(base, "antifailure.yaml", "antifailure.yml") {
		return SurfaceManifest, "path.manifest", "it is antifailure.yaml"
	}
	if m != nil && m.Database != nil && m.Database.MaskingRules != "" {
		if path.Clean(m.Database.MaskingRules) == p {
			return SurfaceMasking, "manifest.masking_rules",
				"antifailure.yaml names it as the masking rules file"
		}
	}
	if s, rule, why, ok := manifestRule(p, m); ok {
		return s, rule, why
	}
	for _, r := range pathRules {
		if r.match(p, base, ext) {
			return r.surface, r.name, r.why
		}
	}
	return SurfaceUnknown, "", ""
}

// manifestRule applies the rules a project declared under change.rules.
//
// Longest matching pattern wins, so a project can say "everything under
// packages/ is code" and then say "packages/ops is infrastructure" without
// the order of the two mattering. Order deciding would mean appending a rule
// could silently change what an existing one does, which is the same reason
// the egress policy is decided by specificity.
func manifestRule(p string, m *schema.Manifest) (Surface, string, string, bool) {
	if m == nil || m.Change == nil {
		return "", "", "", false
	}
	best := -1
	var win schema.ChangeRule
	for _, r := range m.Change.Rules {
		if !globMatch(r.Path, p) {
			continue
		}
		if len(r.Path) > best {
			best, win = len(r.Path), r
		}
	}
	if best < 0 {
		return "", "", "", false
	}
	why := "antifailure.yaml's change rule " + win.Path + " claims it"
	if win.Note != "" {
		why = win.Note
	}
	return Surface(win.Surface), "manifest.change_rule", why, true
}

// globMatch matches a path against a pattern with * and ** .
//
// * does not cross a slash and ** does. Written here rather than taken from
// path.Match because path.Match has no **, and a monorepo rule that cannot say
// "anything under this directory" is a rule nobody can write.
func globMatch(pattern, p string) bool {
	return globParts(strings.Split(pattern, "/"), strings.Split(p, "/"))
}

func globParts(pat, seg []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			if len(pat) == 1 {
				return true
			}
			for i := 0; i <= len(seg); i++ {
				if globParts(pat[1:], seg[i:]) {
					return true
				}
			}
			return false
		}
		if len(seg) == 0 {
			return false
		}
		if !segMatch(pat[0], seg[0]) {
			return false
		}
		pat, seg = pat[1:], seg[1:]
	}
	return len(seg) == 0
}

// segMatch matches one path component against a pattern that may hold *.
func segMatch(pattern, s string) bool {
	ok, err := path.Match(pattern, s)
	return err == nil && ok
}

// DeploymentOwners resolves a manifest-relative path, including infrastructure
// files that do not normally produce service facts. A root service claims
// every file, so it cannot identify the owner of shared infrastructure.
func DeploymentOwners(file string, surface Surface, m *schema.Manifest) []string {
	if !attributable(surface) && surface != SurfaceInfrastructure {
		return nil
	}
	names, root := serviceOwners(file, m)
	if root && (surface == SurfaceInfrastructure || surface == SurfaceSchema || surface == SurfaceConfig) {
		return nil
	}
	return names
}

// serviceOwners attributes a file to the services whose declared path contains
// it.
//
// Longest path wins, so in a monorepo where one service is declared at "." and
// another at "services/billing", a file under services/billing belongs to
// billing alone. A tie attributes to all of them, sorted, because two services
// declaring the same directory is the project saying both are built from it.
func serviceOwners(file string, m *schema.Manifest) ([]string, bool) {
	if m == nil {
		return nil, false
	}
	p := path.Clean(file)
	best := -1
	var names []string
	for _, s := range m.Services {
		dir := path.Clean(s.Path)
		if s.Path == "" {
			dir = "."
		}
		if !underDir(p, dir) {
			continue
		}
		n := len(dir)
		if dir == "." {
			n = 0
		}
		switch {
		case n > best:
			best, names = n, []string{s.Name}
		case n == best:
			names = append(names, s.Name)
		}
	}
	if best < 0 {
		return nil, false
	}
	sort.Strings(names)
	return names, best == 0
}

func serviceFacts(f File, m *schema.Manifest) []Fact {
	names, root := serviceOwners(f.Path, m)
	out := make([]Fact, 0, len(names))
	for _, n := range names {
		why := "antifailure.yaml declares the service " + n + " at this path"
		if root {
			// A service declared at the repository root claims every file,
			// which is true and says nothing about this one. Saying which is
			// the difference between a reader trusting the attribution and
			// wondering why a migration belongs to the web service.
			why = "antifailure.yaml declares the service " + n +
				" at the repository root, so every file in the repository is part of it"
		}
		out = append(out, Fact{
			Path: f.Path, Status: f.Status, Surface: SurfaceService, Subject: n,
			Rule: "manifest.service", Evidence: why,
		})
	}
	return out
}

func underDir(p, dir string) bool {
	if dir == "." || dir == "" {
		return true
	}
	return p == dir || strings.HasPrefix(p, dir+"/")
}

// urlPattern finds absolute http and https URLs in an added line.
var urlPattern = regexp.MustCompile(`https?://[A-Za-z0-9._~%\-]+(?::\d+)?[^\s"'` + "`" + `)\]}>,;]*`)

// notEndpoints are hosts that appear in source constantly and are never a call
// the application makes. Skipping them is the difference between a report with
// three hosts in it and a report with forty.
var notEndpoints = map[string]bool{
	"localhost": true, "127.0.0.1": true, "0.0.0.0": true, "::1": true,
	"example.com": true, "example.org": true, "example.net": true,
	"www.example.com": true, "www.w3.org": true, "w3.org": true,
	"schema.org": true, "json-schema.org": true, "spdx.org": true,
	"creativecommons.org": true, "opensource.org": true,
	"go.dev": true, "golang.org": true, "pkg.go.dev": true,
}

// hostFacts reports the outbound hosts an added line names, and what the
// firewall would do about each.
//
// The decision comes from internal/policy, the same pure function the sidecar
// asks per request and af net explain asks about a hypothetical. Asking the
// real engine rather than reimplementing the match is the whole reason this is
// worth saying: a second implementation would eventually disagree with the one
// that decides real traffic, and the one that disagreed would be this one.
func hostFacts(f File, engine *policy.Engine) []Fact {
	if f.Binary || engine == nil {
		return nil
	}
	seen := map[string]int{}
	var order []string
	for _, line := range f.forRules() {
		if len(order) >= MaxHostsPerFile {
			break
		}
		for _, raw := range urlPattern.FindAllString(line.Text, -1) {
			u, err := url.Parse(raw)
			if err != nil || u.Hostname() == "" {
				continue
			}
			host := strings.ToLower(u.Hostname())
			if notEndpoints[host] || strings.HasSuffix(host, ".local") ||
				strings.HasSuffix(host, ".example.com") || !strings.Contains(host, ".") {
				continue
			}
			if _, ok := seen[host]; ok {
				continue
			}
			seen[host] = line.N
			order = append(order, host)
			if len(order) >= MaxHostsPerFile {
				break
			}
		}
	}
	sort.Strings(order)

	out := make([]Fact, 0, len(order))
	for _, host := range order {
		d := engine.Evaluate(policy.Request{Host: host, Method: "GET", Path: "/", TLS: true})
		var why string
		if d.ScopeDecided() {
			// Neither a rule nor the default decided, so neither sentence
			// below is true of it. The decision's own reason is.
			why = "an added line names " + host + ". " + d.Reason()
		} else if d.Matched() {
			why = "an added line names " + host + ", which antifailure.yaml routes to mode " + string(d.Mode)
		} else {
			why = "an added line names " + host + ", which no rule for outside calls matches, so the default of " +
				string(d.Mode) + " applies"
		}
		out = append(out, Fact{
			Path: f.Path, Status: f.Status, Surface: SurfaceEgress, Subject: host,
			Rule: "content.outbound_host", Evidence: why, Line: seen[host],
		})
	}
	return out
}
