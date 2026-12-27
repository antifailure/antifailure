package detect

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// MaxDraftedChecks bounds how many checks a drafted manifest carries. A draft
// is something a person reads once before committing it, and a long list of
// proposed commands is read as noise. The checks past the bound are still
// findings, so the summary can name them and say why they were left out.
const MaxDraftedChecks = 6

// CheckAnalyzer proposes the commands a repository already runs to prove itself:
// a Node test script, a type checker or a linter script, go test for a Go module
// that has tests, pytest for a Python project and cargo test for a Rust crate.
//
// Nothing is executed to find them. Each one is read from the file that declares
// it, which is the rule every analyzer in this package follows, because the
// repository is untrusted input.
type CheckAnalyzer struct{}

// Name identifies the analyzer.
func (*CheckAnalyzer) Name() string { return "checks" }

// Analyze reports every check the repository declares, one finding each. Names
// are made unique across the whole repository, because --only selects a check by
// name and two checks that shared one would be a run nobody could read.
func (a *CheckAnalyzer) Analyze(_ context.Context, r *Repo) ([]Finding, error) {
	names := &checkNamer{taken: map[string]bool{}}
	var out []Finding
	out = append(out, nodeCheckFindings(r, names)...)
	out = append(out, goCheckFindings(r, names)...)
	out = append(out, pythonCheckFindings(r, names)...)
	out = append(out, cargoCheckFindings(r, names)...)
	return out, nil
}

// checkNamer hands out check names. A check at the repository root keeps its
// base name, such as test or go-test. A check in a directory is prefixed with
// that directory's name, so that the test script of packages/api and the one of
// packages/web do not both claim test. A clash that remains gets a numeric
// suffix. The analyzers walk sorted paths, so the names are the same on every run.
type checkNamer struct{ taken map[string]bool }

func (n *checkNamer) name(dir, base string) string {
	name := base
	if dir != "" {
		name = sanitizeServiceName(path.Base(dir)) + "-" + base
	}
	candidate := name
	for i := 2; n.taken[candidate]; i++ {
		candidate = fmt.Sprintf("%s-%d", name, i)
	}
	n.taken[candidate] = true
	return candidate
}

// checkFinding is the one shape every check takes. Value is the command line as a
// person would type it. The argv travels in Extra, because the merger has to
// rebuild the manifest's command from it and must not have to parse a display
// string to do so.
func checkFinding(n *checkNamer, dir, base, evidence, command string, args []string, conf Confidence, detail string) Finding {
	return Finding{
		Kind:       KindCheck,
		Subject:    n.name(dir, base),
		Value:      displayArgv(command, args),
		Confidence: conf,
		Evidence:   evidence,
		Detail:     detail,
		Extra: map[string]string{
			"command": command,
			"args":    joinArgs(args),
			"cwd":     dir,
		},
	}
}

// checkFiles returns the indexed files with one of the base names, leaving out
// any inside a directory a check must never run from: a vendored dependency, a
// build output, or a testdata fixture. The walk already skips the first kind,
// but testdata is not skipped by the walk because analyzers do read fixtures, so
// it is excluded here.
func checkFiles(r *Repo, names ...string) []string {
	var out []string
	for _, p := range r.Glob(names...) {
		if !inSkippedDir(p) {
			out = append(out, p)
		}
	}
	return out
}

// inSkippedDir reports whether a file sits under a directory that is never a
// project's own source: the walk's skip list, plus testdata.
func inSkippedDir(p string) bool {
	for _, seg := range strings.Split(path.Dir(p), "/") {
		if seg == "testdata" || skipDir(seg) {
			return true
		}
	}
	return false
}

// underDir reports whether p is inside dir, where the empty dir is the root.
func underDir(p, dir string) bool {
	return dir == "" || strings.HasPrefix(p, dir+"/")
}

// nodeCheckScripts are the package.json scripts proposed as checks, in the order
// a reader expects them.
var nodeCheckScripts = []string{"test", "typecheck", "lint"}

// npmPlaceholderTest is what npm writes when a project never set a test script.
// It fails on purpose, so it is not a test and must not become a check.
const npmPlaceholderTest = "no test specified"

// nodeManager follows the same lockfile search as the installer. A nested
// project can have a different manager from the workspace above it.
func nodeManager(r *Repo, dir string) string {
	var manager string
	upwards(dir, func(d string) bool {
		for _, file := range check.NodeLockfiles() {
			if !r.Exists(joinDir(d, file)) {
				continue
			}
			switch file {
			case "pnpm-lock.yaml":
				manager = "pnpm"
			case "yarn.lock":
				manager = "yarn"
			case "bun.lockb", "bun.lock":
				manager = "bun"
			default:
				manager = "npm"
			}
			return true
		}
		return false
	})
	return manager
}

// nodeScriptArgv is the invocation that runs one script. `test` is the verb every
// package manager understands, except bun, whose own `bun test` is its test
// runner and would not run the project's script. Everything else goes through
// `run`, which all four managers accept.
func nodeScriptArgv(mgr, script string) (string, []string) {
	if script == "test" && mgr != "bun" {
		return mgr, []string{"test"}
	}
	return mgr, []string{"run", script}
}

// nodeCheckFindings reports each package.json that declares a test, typecheck or
// lint script. The placeholder test script npm writes is not reported.
func nodeCheckFindings(r *Repo, n *checkNamer) []Finding {
	jobs := readCI(r)
	var out []Finding
	for _, p := range checkFiles(r, "package.json") {
		b, ok := r.Read(p)
		if !ok {
			continue
		}
		var pkg packageJSON
		if err := json.Unmarshal(b, &pkg); err != nil {
			// NodeAnalyzer already reports an invalid package.json as a note.
			continue
		}
		dir := dirOf(p)
		mgr := nodeManager(r, dir)
		image := ""
		locked := mgr != ""
		if !locked {
			mgr = "npm"
		} else {
			image = nodeImage(r, dir, pkg)
		}
		for _, script := range nodeCheckScripts {
			body := strings.TrimSpace(pkg.Scripts[script])
			if body == "" {
				continue
			}
			if script == "test" && strings.Contains(body, npmPlaceholderTest) {
				continue
			}
			cmd, args := nodeScriptArgv(mgr, script)
			f := checkFinding(n, dir, script, p, cmd, args, High,
				fmt.Sprintf("%s has a %q script.", p, script))
			f.Extra["image"] = image
			if note := jobs.omission(dir, script, pkg.Scripts); note != "" {
				f.Extra["ci_skip"] = note
			}
			if locked && image == "" {
				f.Extra["note"] = "not in the draft because no supported image could be selected for engines.node. Set image to a Node version the project accepts"
			}
			out = append(out, f)
		}
	}
	return out
}

// goCheckFindings reports each Go module that has test files. A module with none
// is not reported: `go test ./...` over it reports "no test files" and passes,
// which is a check that proves nothing and would read as coverage.
func goCheckFindings(r *Repo, n *checkNamer) []Finding {
	var out []Finding
	for _, mod := range checkFiles(r, "go.mod") {
		dir := dirOf(mod)
		tests := 0
		for _, p := range r.WithExtension("_test.go") {
			if underDir(p, dir) && !inSkippedDir(p) {
				tests++
			}
		}
		if tests == 0 {
			continue
		}
		body, _ := r.ReadString(mod)
		out = append(out, checkFinding(n, dir, "go-test", mod, "go", []string{"test", "./..."}, Medium,
			fmt.Sprintf("%s declares module %s, and its packages have test files.",
				mod, goModulePath(body))))
	}
	return out
}

// pytestDepRe matches a pytest dependency on a line of its own, as a requirements
// file and a Pipfile write it, or quoted inside a pyproject array. The character
// after the name must end it, so pytest-cov does not count as pytest.
var pytestDepRe = regexp.MustCompile(
	`(?im)^\s*["']?pytest["']?\s*(==|>=|<=|~=|!=|=|\[|$|,|")|["']pytest["'\[><=~!,\s]`)

// pytestDeclaration says how a directory runs pytest: the file that proves it, the
// reason in words for the finding, and how sure the analyzer is. A configuration
// file is explicit, so it is high confidence. A dependency only says pytest is
// installed, so it is medium.
type pytestDeclaration struct {
	evidence string
	reason   string
	conf     Confidence
}

// pytestIn returns the declaration pytest has in a directory, if it has one.
func pytestIn(r *Repo, dir string) (pytestDeclaration, bool) {
	at := func(name string) string { return joinDir(dir, name) }
	if r.Exists(at("pytest.ini")) {
		return pytestDeclaration{at("pytest.ini"), "pytest.ini configures pytest.", High}, true
	}
	for _, c := range []struct{ file, marker string }{
		{"pyproject.toml", "[tool.pytest"},
		{"setup.cfg", "[tool:pytest]"},
		{"tox.ini", "[pytest]"},
	} {
		if body, ok := r.ReadString(at(c.file)); ok && strings.Contains(body, c.marker) {
			return pytestDeclaration{at(c.file), c.file + " configures pytest.", High}, true
		}
	}
	names := append([]string{"pyproject.toml"}, check.PythonRequirements...)
	for _, name := range append(names, "Pipfile", "setup.py", "setup.cfg") {
		if body, ok := r.ReadString(at(name)); ok && pytestDepRe.MatchString(body) {
			return pytestDeclaration{at(name), name + " declares pytest as a dependency.", Medium}, true
		}
	}
	return pytestDeclaration{}, false
}

// pythonCheckFindings reports each Python directory that runs pytest. Only the
// directories that hold a Python project file are looked at, sorted, so that a
// project with several is reported in the same order on every run.
func pythonCheckFindings(r *Repo, n *checkNamer) []Finding {
	seen := map[string]bool{}
	var dirs []string
	for _, p := range checkFiles(r, "pyproject.toml", "pytest.ini", "setup.cfg", "tox.ini",
		"requirements.txt", "requirements-dev.txt", "requirements-test.txt", "dev-requirements.txt",
		"test-requirements.txt", "Pipfile", "setup.py") {
		if d := dirOf(p); !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	sort.Strings(dirs)
	var out []Finding
	for _, dir := range dirs {
		decl, ok := pytestIn(r, dir)
		if !ok {
			continue
		}
		f := checkFinding(n, dir, "pytest", decl.evidence, "pytest", nil, decl.conf, decl.reason)
		f.Extra["image"] = pythonImage(r, dir)
		out = append(out, f)
	}
	return out
}

// cargoCheckFindings reports each Cargo.toml that is a crate of its own. A crate
// inside a workspace is left out: `cargo test` in the workspace root runs every
// member, so a check per member would run the same tests more than once.
func cargoCheckFindings(r *Repo, n *checkNamer) []Finding {
	var out []Finding
	for _, manifest := range checkFiles(r, "Cargo.toml") {
		dir := dirOf(manifest)
		if underCargoWorkspace(r, dir) {
			continue
		}
		out = append(out, checkFinding(n, dir, "cargo-test", manifest, "cargo", []string{"test"}, Medium,
			manifest+" declares a Rust crate."))
	}
	return out
}

// underCargoWorkspace reports whether an ancestor directory holds a Cargo.toml
// that declares a workspace. The root is the last ancestor looked at.
func underCargoWorkspace(r *Repo, dir string) bool {
	for dir != "" {
		// dirOf also works on a directory: its parent, with the root as "".
		dir = dirOf(dir)
		body, ok := r.ReadString(joinDir(dir, "Cargo.toml"))
		if ok && strings.Contains(body, "[workspace]") {
			return true
		}
	}
	return false
}

// displayArgv is argv written the way a person types it at a shell. Only what
// needs quoting is quoted, so `go test ./...` reads as itself.
func displayArgv(command string, args []string) string {
	parts := []string{shellWord(command)}
	for _, a := range args {
		parts = append(parts, shellWord(a))
	}
	return strings.Join(parts, " ")
}

// shellSafe are the punctuation characters that need no quoting in a word.
const shellSafe = "_@%+=:,./-"

func shellWord(s string) string {
	if s == "" {
		return "''"
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		alnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !alnum && strings.IndexByte(shellSafe, c) < 0 {
			return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
	}
	return s
}

// joinArgs and splitArgs carry an argument list through Finding.Extra, which is
// a map of strings. The unit separator cannot appear in an argument the
// analyzers write, so the round trip is exact.
func joinArgs(args []string) string { return strings.Join(args, "\x1f") }

func splitArgs(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\x1f")
}

// ProposedCheck is one check detection found and what became of it. Drafted
// says whether the draft carries it. A check that is not drafted has a Note
// saying why, so the summary can say something other than that it was missed.
type ProposedCheck struct {
	Name       string   `json:"name"`
	Command    string   `json:"command"`
	Args       []string `json:"args,omitempty"`
	Cwd        string   `json:"cwd,omitempty"`
	Confidence string   `json:"confidence"`
	Evidence   string   `json:"evidence"`
	Reason     string   `json:"reason"`
	Drafted    bool     `json:"drafted"`
	Note       string   `json:"note,omitempty"`
}

// CommandLine is the check's command as a person would type it, without the
// directory it runs in, which the caller shows beside it.
func (p ProposedCheck) CommandLine() string { return displayArgv(p.Command, p.Args) }

// mergeChecks decides which proposed checks the draft carries. Checks are
// drafted on the machine itself only when no web service is. A web project's run
// holds the address of its real database, and such a check could read it out of
// the engine's process. So beside a web service a check is drafted with an
// image, which runs it where there is nothing to read, and one that cannot be
// is left for a person to decide.
// Every check is returned, drafted or not, so that nothing the repository
// declares is silently dropped.
//
// The order is by evidence file and then name, which is what makes the first
// MaxDraftedChecks the same on every run.
func mergeChecks(findings []Finding, services []schema.Service) ([]schema.Check, []ProposedCheck) {
	hasWeb := false
	for _, s := range services {
		if s.Kind == schema.ServiceWeb {
			hasWeb = true
		}
	}
	found := OfKind(findings, KindCheck)
	sort.SliceStable(found, func(i, j int) bool {
		if found[i].Evidence != found[j].Evidence {
			return found[i].Evidence < found[j].Evidence
		}
		return found[i].Subject < found[j].Subject
	})

	var drafted []schema.Check
	var proposals []ProposedCheck
	for _, f := range found {
		p := ProposedCheck{
			Name:       f.Subject,
			Command:    f.Extra["command"],
			Args:       splitArgs(f.Extra["args"]),
			Cwd:        f.Extra["cwd"],
			Confidence: f.Confidence.String(),
			Evidence:   f.Evidence,
			Reason:     f.Detail,
		}
		switch {
		case hasWeb && f.Extra["ci_skip"] != "":
			p.Note = f.Extra["ci_skip"]
		case hasWeb && f.Extra["note"] != "":
			p.Note = f.Extra["note"]
		case hasWeb && p.Command == "go":
			p.Note = "not in the draft because Go checks need an explicit image beside a web service. Set image to the Go toolchain your project uses"
		case hasWeb && f.Extra["image"] == "":
			p.Note = "not in the draft because no test image was selected. A host check could read the real database's address. Set image to run the check in its own container"
		case len(drafted) == MaxDraftedChecks:
			p.Note = fmt.Sprintf("not in the draft, because a draft takes at most %d checks", MaxDraftedChecks)
		default:
			p.Drafted = true
			c := schema.Check{Name: p.Name, Command: p.Command, Args: p.Args, Cwd: p.Cwd}
			if hasWeb {
				c.Image = f.Extra["image"]
			}
			drafted = append(drafted, c)
		}
		proposals = append(proposals, p)
	}
	return drafted, proposals
}

// clearEnvironment removes from a drafted manifest what needs an environment to
// be brought up. A checks-only manifest is refused by validation if it declares
// any of these, because the checks would then sit beside something that has to
// run first. Detection wrote them for services this draft does not have, so they
// are dropped with the services, not kept as orphans.
//
// The questions about the database go too. They were asked because no Postgres
// was found, and a checks-only draft has no database to be present or absent:
// asking would put a question and a default into the summary about a thing the
// draft does not contain.
func clearEnvironment(m *schema.Manifest, questions []Question) []Question {
	m.Database = nil
	m.Datastores = nil
	m.Egress = nil
	m.Personas = nil
	m.Auth = nil
	m.Workflows = nil
	kept := questions[:0]
	for _, q := range questions {
		if !strings.HasPrefix(q.ID, "database.") {
			kept = append(kept, q)
		}
	}
	return kept
}
