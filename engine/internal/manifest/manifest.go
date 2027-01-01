// Package manifest loads, validates, normalizes, and explains antifailure.yaml.
//
// Three properties matter more than anything else here.
//
// Unknown keys are errors, not warnings. A typo in a manifest is the failure
// mode this product exists to prevent: a silently ignored key means an
// environment that is subtly not what the user asked for, and the user finds
// out in production. Every rejection names the line.
//
// Errors are collected, not returned one at a time. Fixing a manifest by
// running the command eight times, each showing the next problem, is a bad
// experience that a validator can trivially avoid.
//
// Normalization happens exactly once, at load. Every later package reads a
// manifest whose defaults are filled in and whose paths are cleaned and
// confined, so no downstream code has to remember what the default health path
// was.
package manifest

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// FileName is the manifest's name at the repository root.
const FileName = "antifailure.yaml"

// MaxSize bounds the manifest. A manifest describes services; it does not
// contain them. The limit is what stops a hostile or generated file from
// turning parsing into a memory problem.
const MaxSize = 1 << 20 // 1 MiB

// maxDepth bounds YAML nesting. Combined with alias expansion being disabled,
// it closes the billion laughs class of attack.
const maxDepth = 32

// maxProblems bounds how many problems are reported from one manifest.
//
// It is a performance bound as much as a usability one. Locating a problem
// walks the document to find the line, so reporting every problem in a file
// with ten thousand bad keys is quadratic. It is also useless: nobody reads
// the two hundredth message, and the first twenty are what get fixed.
const maxProblems = 40

// maxNodes bounds how many YAML nodes the structural checks walk.
//
// A generous real manifest, with fifty services, five hundred egress rules,
// and two hundred workflows, comes to roughly twenty thousand nodes. This is
// more than twice that, and well inside the one mebibyte size limit, so it is
// reachable by a hostile document and unreachable by a real one.
const maxNodes = 50000

// Problem is one validation failure, located in the file.
type Problem struct {
	// Line and Column are one based, and zero when the problem is not
	// attributable to a node, for example a missing required section.
	Line, Column int
	// Path is the dotted location, for example services[1].port.
	Path string
	// Message says what is wrong, in the second person.
	Message string
	// Hint says what to do about it, when there is something specific to say.
	Hint string
	// Code is a stable identifier for a problem that a test, a tool or a
	// reader may need to recognise, such as egress_wildcard_platform_allow.
	// It is empty for most problems.
	Code string
}

func (p Problem) String() string {
	var b strings.Builder
	if p.Line > 0 {
		fmt.Fprintf(&b, "line %d", p.Line)
		if p.Column > 0 {
			fmt.Fprintf(&b, ", column %d", p.Column)
		}
		b.WriteString(": ")
	}
	if p.Path != "" {
		b.WriteString(p.Path)
		if p.Code != "" {
			b.WriteString(" [" + p.Code + "]")
		}
		b.WriteString(": ")
	}
	b.WriteString(p.Message)
	if p.Hint != "" {
		b.WriteString(" ")
		b.WriteString(p.Hint)
	}
	return b.String()
}

// Errors is the set of problems found in one manifest.
type Errors struct {
	Path     string
	Problems []Problem
}

// Unwrap gives the problem list an error code.
//
// Without it, a typo in somebody's manifest is reported as AF-GEN-000, whose
// next step is "this is an unclassified failure, please report it". Telling a
// user to file a bug for their own configuration mistake is worse than saying
// nothing, and it is exactly the failure the error catalog exists to prevent.
func (e *Errors) Unwrap() error {
	return aferrors.Coded(aferrors.AFMAN002, "path", e.Path, "detail", e.detail())
}

func (e *Errors) detail() string {
	switch len(e.Problems) {
	case 0:
		return "no problem was recorded, which is itself a bug"
	case 1:
		return e.Problems[0].String()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d problems.", len(e.Problems))
	for _, p := range e.Problems {
		b.WriteString("\n  ")
		b.WriteString(p.String())
	}
	return b.String()
}

func (e *Errors) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s is not valid (%d problem", e.Path, len(e.Problems))
	if len(e.Problems) != 1 {
		b.WriteString("s")
	}
	b.WriteString("):")
	for _, p := range e.Problems {
		b.WriteString("\n  ")
		b.WriteString(p.String())
	}
	return b.String()
}

// Find walks up from dir looking for a manifest, and returns its path.
//
// Walking up rather than requiring the repository root means a command works
// from anywhere inside the repository, which is where people actually run it.
func Find(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("manifest: resolve %s: %w", dir, err)
	}
	cur := abs
	for {
		candidate := filepath.Join(cur, FileName)
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", aferrors.Coded(aferrors.AFMAN001, "path", abs)
		}
		cur = parent
	}
}

// Load reads, validates, and normalizes the manifest at path.
//
// The returned manifest has every default applied and every path cleaned and
// confined to the repository, so callers never repeat that work.
func Load(path string) (*schema.Manifest, error) {
	m, _, err := LoadWithSource(path)
	return m, err
}

// LoadWithSource is Load, and returns the bytes it read. A caller that keeps the
// manifest can tell with them whether the file changed since.
func LoadWithSource(path string) (*schema.Manifest, []byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, aferrors.Coded(aferrors.AFMAN001, "path", filepath.Dir(path))
		}
		return nil, nil, fmt.Errorf("manifest: stat %s: %w", path, err)
	}
	if st.Size() > MaxSize {
		return nil, nil, aferrors.Coded(aferrors.AFMAN005,
			"path", path, "limit", humanBytes(MaxSize))
	}
	// Read through the limit rather than trusting the size above. Stat reports
	// zero for a pipe and for a device, and a manifest in somebody's pull
	// request can be a link to either, so the size that was checked is not the
	// size that is read: a link to /dev/zero was read until the process ran out
	// of memory. One byte past the limit is enough for Parse to refuse it.
	f, err := os.Open(path) //nolint:gosec // the path is chosen by the user, which is the point
	if err != nil {
		return nil, nil, fmt.Errorf("manifest: read %s: %w", path, err)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxSize+1))
	_ = f.Close()
	if err != nil {
		return nil, nil, fmt.Errorf("manifest: read %s: %w", path, err)
	}
	m, err := Parse(data, path, filepath.Dir(path))
	return m, data, err
}

// Parse validates and normalizes manifest bytes.
//
// root is the repository root that paths are confined to. Passing an empty
// root skips confinement, which only the schema example tests do.
func Parse(data []byte, displayPath, root string) (*schema.Manifest, error) {
	m, doc, err := decode(data, displayPath)
	if err != nil {
		return nil, err
	}
	normalize(m, root)
	if problems := validate(m, doc, root); len(problems) > 0 {
		sort.SliceStable(problems, func(i, j int) bool {
			if problems[i].Line != problems[j].Line {
				return problems[i].Line < problems[j].Line
			}
			return problems[i].Path < problems[j].Path
		})
		problems = capProblems(problems)
		return nil, &Errors{Path: displayPath, Problems: problems}
	}
	return m, nil
}

// ReadSecretEnvNames is SecretEnvNames of manifest bytes that need not be valid.
//
// Parse also looks for the files a manifest names, so what it says about one of
// another commit depends on the files of this one. Here only the bytes count: a
// manifest gives its names as long as it is YAML with the fields of a manifest.
func ReadSecretEnvNames(data []byte, displayPath string) ([]string, error) {
	m, _, err := decode(data, displayPath)
	if err != nil {
		return nil, err
	}
	normalize(m, "")
	return SecretEnvNames(m), nil
}

// ReadCheckEnvNames returns the names that the checks of a manifest list in env. The
// bytes need not be a valid manifest, as for ReadSecretEnvNames.
func ReadCheckEnvNames(data []byte, displayPath string) ([]string, error) {
	m, _, err := decode(data, displayPath)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, c := range m.Checks {
		names = append(names, c.Env...)
	}
	return names, nil
}

// decode reads manifest bytes and nothing else. The document comes with it for the
// line numbers of what validate finds.
func decode(data []byte, displayPath string) (*schema.Manifest, *yaml.Node, error) {
	if len(data) > MaxSize {
		return nil, nil, aferrors.Coded(aferrors.AFMAN005,
			"path", displayPath, "limit", humanBytes(MaxSize))
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, nil, aferrors.Coded(aferrors.AFMAN002,
			"path", displayPath, "detail", cleanYAMLError(err))
	}
	if doc.Kind == 0 {
		return nil, nil, &Errors{Path: displayPath, Problems: []Problem{{
			Message: "antifailure.yaml is empty.",
			Hint:    "Run 'af init' to generate one from your repository.",
		}}}
	}

	// Aliases are rejected rather than expanded. A manifest has no legitimate
	// need for them, and expansion is how a small document becomes a large one.
	// The structural walk is bounded so that a hostile document cannot make
	// validation itself the denial of service.
	budget := maxNodes
	aliasProblem := findAlias(&doc, "", &budget)
	if budget <= 0 {
		// The scan gave up before finishing, so it cannot say there are no
		// aliases. The decoder below expands them, so passing an unscanned
		// document to it would defeat the check entirely. A document this
		// large is not a manifest, so refusing is both safe and correct.
		return nil, nil, &Errors{Path: displayPath, Problems: []Problem{{
			Message: fmt.Sprintf("antifailure.yaml has more than %d nodes.", maxNodes),
			Hint:    "antifailure.yaml describes services. It does not contain them. This is almost always a generated or checked in file that does not belong here.",
		}}}
	}
	if aliasProblem != nil {
		return nil, nil, &Errors{Path: displayPath, Problems: []Problem{*aliasProblem}}
	}
	budget = maxNodes
	if p := checkDepth(&doc, "", 0, &budget); p != nil {
		return nil, nil, &Errors{Path: displayPath, Problems: []Problem{*p}}
	}

	// The version is read before anything else, so that a manifest from a
	// newer build is rejected with an upgrade instruction rather than with a
	// list of unknown keys.
	version, versionNode, present := readVersion(&doc)
	switch {
	case !present:
		// A manifest with no version is assumed to be version 1. Refusing
		// would be pedantic for a field that has only ever had one value, and
		// the assumption is recorded as a warning by the caller.
		version = schema.ManifestVersion
	case version > schema.ManifestVersion:
		return nil, nil, aferrors.Coded(aferrors.AFMAN003,
			"path", displayPath, "found", strconv.Itoa(version))
	case version < 1:
		return nil, nil, &Errors{Path: displayPath, Problems: []Problem{{
			Line: line(versionNode), Column: col(versionNode), Path: "version",
			Message: fmt.Sprintf("The schema version must be %d.", schema.ManifestVersion),
		}}}
	}

	var m schema.Manifest
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		problems := unknownFieldProblems(err, &doc)
		if len(problems) == 0 {
			problems = []Problem{{Message: cleanYAMLError(err)}}
		}
		return nil, nil, &Errors{Path: displayPath, Problems: problems}
	}
	if err := afterManifest(dec, displayPath); err != nil {
		return nil, nil, err
	}
	m.Version = version
	// Recorded before normalize, which fills defaults in: ChecksOnly reads the
	// keys the author wrote, not the sections normalization gave values to.
	keys := topLevelKeys(&doc)
	if declaredAt(&doc, "load.enabled") {
		keys = append(keys, "load.enabled")
	}
	m.SetDeclaredKeys(keys)
	for i, s := range m.Services {
		for j, v := range s.Env {
			if v.Value == "" && declaredAt(&doc, fmt.Sprintf("services[%d].env[%d].value", i, j)) {
				s.Env[j].SetLiteral("")
			}
		}
		if n := nodeAt(&doc, fmt.Sprintf("services[%d].port", i)); n != nil && s.Port > 0 {
			m.Services[i].PortGuessed = n.LineComment == portNote(s.Port)
		}
	}
	return &m, &doc, nil
}

// afterManifest refuses a file that holds a second YAML document.
//
// The decoder reads the first document in the file and stops, so everything
// after the "---" that ends it was accepted and never read: a security
// section, an egress rule or a policy written there did not reach the
// environment, a typo in it was not reported, and nothing said so. That is the
// silently ignored key this package exists to refuse, at the size of a whole
// document.
//
// A "---" with nothing after it holds no keys, so it is left alone rather than
// refusing a file that has always loaded as written.
func afterManifest(dec *yaml.Decoder, displayPath string) error {
	for {
		var extra yaml.Node
		err := dec.Decode(&extra)
		if aferrors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			// Text that is not YAML is refused here the way it is in the
			// first document, with the parser's own complaint.
			return aferrors.Coded(aferrors.AFMAN002,
				"path", displayPath, "detail", cleanYAMLError(err))
		}
		content := &extra
		if extra.Kind == yaml.DocumentNode && len(extra.Content) > 0 {
			content = extra.Content[0]
		}
		// A document with nothing in it decodes to a null: a bare "---", one
		// followed only by comments, or a null somebody wrote out. The loop
		// goes on, because a document with keys in it can follow an empty one.
		if content.Kind == yaml.ScalarNode && content.Tag == "!!null" {
			continue
		}
		return &Errors{Path: displayPath, Problems: []Problem{{
			Line: content.Line, Column: content.Column,
			Message: "antifailure.yaml holds a second YAML document, and nothing in it would be read.",
			Hint:    "Remove the '---' before it and keep every section in one document.",
		}}}
	}
}

// capProblems bounds a report. Nobody reads the fortieth message, and locating
// each one walks the document, so an unbounded report is quadratic as well as
// unhelpful.
func capProblems(ps []Problem) []Problem {
	if len(ps) <= maxProblems {
		return ps
	}
	out := append([]Problem(nil), ps[:maxProblems]...)
	return append(out, Problem{
		Message: fmt.Sprintf("There are %d more problems, not listed.", len(ps)-maxProblems),
		Hint:    "Fix these first; the rest are often the same mistake repeated.",
	})
}

// readVersion returns the declared version, its node, and whether the key was
// present at all. Presence is separate from the value because "version: 0" is
// an error and an omitted version is not, and a bare integer cannot say which
// of the two it is.
func readVersion(doc *yaml.Node) (version int, node *yaml.Node, present bool) {
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return 0, nil, false
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "version" {
			continue
		}
		v, err := strconv.Atoi(root.Content[i+1].Value)
		if err != nil {
			return -1, root.Content[i+1], true
		}
		return v, root.Content[i+1], true
	}
	return 0, nil, false
}

func findAlias(n *yaml.Node, path string, budget *int) *Problem {
	if n == nil || *budget <= 0 {
		return nil
	}
	*budget--
	if n.Kind == yaml.AliasNode {
		return &Problem{
			Line: n.Line, Column: n.Column, Path: path,
			Message: "YAML anchors and aliases are not allowed in antifailure.yaml.",
			Hint:    "Write the value out. Expansion is how a small file becomes a large one.",
		}
	}
	for _, c := range n.Content {
		if p := findAlias(c, path, budget); p != nil {
			return p
		}
	}
	return nil
}

func checkDepth(n *yaml.Node, path string, depth int, budget *int) *Problem {
	if n == nil || *budget <= 0 {
		return nil
	}
	*budget--
	if depth > maxDepth {
		return &Problem{
			Line: n.Line, Column: n.Column, Path: path,
			Message: fmt.Sprintf("antifailure.yaml nests deeper than %d levels.", maxDepth),
			Hint:    "Nothing in antifailure.yaml needs that depth. This usually means a generated file.",
		}
	}
	for _, c := range n.Content {
		if p := checkDepth(c, path, depth+1, budget); p != nil {
			return p
		}
	}
	return nil
}

// unknownFieldProblems turns the decoder's field errors into located problems
// with a suggestion when a near miss exists.
//
// The decoder reports the line but not a suggestion, and a suggestion is what
// turns "unknown field healthpath" into a fix rather than a search.
func unknownFieldProblems(err error, doc *yaml.Node) []Problem {
	var te *yaml.TypeError
	if !aferrors.As(err, &te) {
		return nil
	}
	out := make([]Problem, 0, min(len(te.Errors), maxProblems))
	used := map[*yaml.Node]bool{}
	for _, msg := range te.Errors {
		if len(out) >= maxProblems {
			out = append(out, Problem{
				Message: fmt.Sprintf("There are %d more problems, not listed.",
					len(te.Errors)-maxProblems),
				Hint: "Fix these first; the rest are often the same mistake repeated.",
			})
			break
		}
		if p, ok := typeProblem(msg, doc, used); ok {
			out = append(out, p)
			continue
		}
		p := Problem{Message: cleanOne(msg)}
		if l, ok := parseLine(msg); ok {
			p.Line = l
		}
		if field, ok := parseUnknownField(msg); ok {
			p.Message = fmt.Sprintf("Unknown key %q.", field)
			if field == "platform_goals" {
				p.Message = "Replace platform_goals with control in workflows for desktop or mobile, or in terminal_workflows for menus."
				p.Hint = "Keep existing checks. For an advisory menu, add expect and save fresh decisions."
			} else if near := suggest(field, keysAt(doc, p.Line)); near != "" {
				p.Hint = fmt.Sprintf("Did you mean %q?", near)
			} else {
				p.Hint = "The antifailure.yaml reference lists every key. Unknown keys are refused so that a typo cannot silently change an app copy."
			}
		}
		out = append(out, p)
	}
	return out
}

func parseLine(msg string) (int, bool) {
	// The decoder formats messages as "line 12: ...".
	if !strings.HasPrefix(msg, "line ") {
		return 0, false
	}
	rest := msg[len("line "):]
	i := strings.IndexByte(rest, ':')
	if i < 0 {
		return 0, false
	}
	n, err := strconv.Atoi(rest[:i])
	if err != nil {
		return 0, false
	}
	return n, true
}

func parseUnknownField(msg string) (string, bool) {
	const marker = "field "
	i := strings.Index(msg, marker)
	if i < 0 || !strings.Contains(msg, "not found in type") {
		return "", false
	}
	rest := msg[i+len(marker):]
	j := strings.IndexByte(rest, ' ')
	if j < 0 {
		return "", false
	}
	return rest[:j], true
}

func cleanOne(msg string) string {
	if i := strings.Index(msg, ": "); i >= 0 && strings.HasPrefix(msg, "line ") {
		msg = msg[i+2:]
	}
	msg = strings.ReplaceAll(msg, "schema.", "")
	if msg == "" {
		return "The value is not valid here."
	}
	return strings.ToUpper(msg[:1]) + msg[1:] + "."
}

func cleanYAMLError(err error) string {
	msg := err.Error()
	msg = strings.ReplaceAll(msg, "yaml: ", "")
	msg = strings.ReplaceAll(msg, "schema.", "")
	return msg
}

// keysAt returns the sibling keys of the mapping containing a line, which is
// the candidate set a suggestion is drawn from.
func keysAt(doc *yaml.Node, targetLine int) []string {
	var best []string
	var bestSpan = 1 << 30
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n == nil {
			return
		}
		if n.Kind == yaml.MappingNode {
			lo, hi := 1<<30, 0
			var keys []string
			for i := 0; i+1 < len(n.Content); i += 2 {
				k := n.Content[i]
				keys = append(keys, k.Value)
				if k.Line < lo {
					lo = k.Line
				}
				if k.Line > hi {
					hi = k.Line
				}
			}
			if targetLine >= lo && targetLine <= hi && hi-lo < bestSpan {
				best, bestSpan = keys, hi-lo
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(doc)
	return best
}

// suggest returns the closest known key within a small edit distance.
func suggest(got string, siblings []string) string {
	candidates := append([]string(nil), knownKeys...)
	candidates = append(candidates, siblings...)
	best, bestDist := "", 3
	for _, c := range candidates {
		if c == got {
			continue
		}
		d := editDistance(strings.ToLower(got), strings.ToLower(c))
		if d < bestDist {
			best, bestDist = c, d
		}
	}
	return best
}

// knownKeys is every key name the manifest uses, at any level. A suggestion
// only has to be close enough to be useful, so one flat list beats tracking
// which keys are legal in which position.
var knownKeys = []string{
	"version", "name", "services", "database", "datastores", "egress", "personas", "auth", "workflows",
	"invariants", "insights", "change", "explore", "fidelity",
	"load", "policy", "runtime", "github", "infrastructure", "stacks", "workspace", "var_files",
	"path", "kind", "build", "command", "port", "health_path", "health_timeout", "optional",
	"env", "replicas", "resources", "schedule", "method", "create_if_empty", "migrate", "depends_on",
	"strategy", "dockerfile", "target", "context", "image", "external", "args", "allow_hosts",
	"required", "sandbox", "value", "from", "public_url", "scope", "cpu", "memory",
	"provider", "source_url_env", "url_env", "masking_rules", "golden", "subset", "seed",
	// What the Postgres a golden is built in actually is. `image` is already
	// above, because a service build declares one too, and one flat list is
	// the point.
	"extensions", "preload_libraries",
	"max_age", "retain", "storage", "storage_url", "volume", "profile",
	// The filesystem the branch's data directory gets of its own, which is
	// what a disk_fill fault needs to have somewhere contained to fill.
	"data_filesystem", "size_bytes",
	"engine", "stance", "because",
	// The declarations a stance the engine ACTS on has to carry. A typo in
	// any of them is a key the parser refuses, and without a suggestion the
	// message is that the key is unknown rather than that it is one letter
	// out.
	"topics", "partitions", "consumer_groups", "rebuild", "service",
	"enabled", "seed_table", "seed_where", "max_rows", "follow_dependents",
	"virtual_relationships", "default", "allow_ipv6", "rules",
	"host", "mode", "paths", "methods", "rate_limit", "credential", "fixtures",
	"webhook_path", "note", "emulator", "record",
	"email", "phone", "role", "login", "mfa", "attributes", "sign_in_path", "session_storage",
	"description", "persona", "start_path", "independent", "budget", "expect", "tags",
	"steps", "usd", "duration", "sql",
	// The polling keys of an invariant. Listed here so that a typo of either is
	// refused with the suggestion every other key gets, rather than as an
	// unknown key with no hint.
	"wait", "timeout",
	// The terminal surface: its own list of workflows, what is typed at the
	// program, what it must never show, where it runs, and the screen it is
	// given when it draws one. command and args are already above, under the
	// service build block.
	"control", "nested_controls", "controls", "alternative_controls", "follow_controls", "terminal_workflows", "input", "never", "cwd", "screen", "rows", "cols",
	"goals", "goal", "slow_ms",
	// The diversity block: how many personality varied agents drive each
	// workflow, which personalities may be drawn, and a workflow's personality
	// pin. A typo of any of these is a key the parser refuses, and it deserves
	// the same suggestion as every other key. seed, enabled and id are already
	// above.
	"diversity", "mix", "variance", "agents_per_workflow", "personalities", "personality", "weight",
	"migration_rehearsal", "query_regression", "plan_diff", "regression_factor",
	"regression_min_ms", "large_table_rows", "rolling_compatibility", "when", "against",
	"source", "source_config", "scale", "safe_routes", "unsafe_routes", "thresholds",
	"traffic", "during_agents",
	"scenarios", "iterations", "start_after",
	"p95_increase", "error_rate", "query_count_increase",
	// The SQL workload block. sql, source, duration, thresholds and enabled
	// are already above, so these are the keys that appear nowhere else.
	"script", "clients", "transactions", "think_time", "writes",
	"max_statements", "mean_increase",
	// The base branch comparison block. p95_increase is spelled under both
	// load.thresholds and load.comparison.thresholds and means a different
	// denominator in each, which is exactly why both are listed: a suggestion
	// names the key, and the reference page is where a reader learns which of
	// the two baselines they are configuring.
	"comparison", "throughput_drop", "error_rate_increase",
	"migration_lock", "warn_ms", "fail_ms", "migration_failed", "migration_rewrite",
	"migration_lint", "plan_regression", "load_regression", "egress_surprise",
	"workflows_unverified", "coverage", "level", "min_ratio",
	// The plain command block. name, description, command, args, cwd, service
	// and timeout are already above, because a terminal workflow and a service
	// spell them the same way. These are the four that appear nowhere else:
	// the list itself, what counts as a pass, what the result depends on, and
	// the policy key for a failing one.
	"checks", "expect_exit", "inputs", "check_failed", "unevaluated",
	"must_happen", "invariant_healed", "always",
	"masking", "cleanup", "review", "security",
	"p95_increase", "error_rate", "query_count_increase", "require",
	"ttl", "max_ttl", "idle_sleep", "domain", "namespace_prefix", "kubeconfig_context",
	"requires", "targets",
	"comment", "fork_policy", "teardown_on",
	"adapter", "token_env", "url", "connection", "table", "sessions", "keep_sessions", "password",
	"schema", "id", "json", "timestamps", "min_length", "symbols", "forbid",
	// These four were declared in schemas/manifest.v1.json and missing here,
	// so a typo of any of them got no suggestion. Found by the drift test,
	// which is the point of having one.
	"project", "api_key_env", "max_branches", "to",
	"migrations", "dir", "format",
	"surface",
	// The desktop application a workflow with surface: desktop is driven in.
	// kind and args are already above.
	"desktop", "application", "process",
	// The mobile application a workflow with surface: ios is driven in. id is
	// already above.
	"mobile", "app", "device",
	"oracle", "baseline", "base_ref", "fail_on", "probes", "method", "body",
	"compare_timestamps", "compare_uuids", "ignore", "headers", "fields",
	"tables", "exclude",
	// The security access-probe block: the ownership-scoped objects the
	// authenticated authorization differential reaches and who owns them. A
	// typo of any of these is a key the parser refuses, and it deserves the
	// same suggestion as every other key. security, persona, role and id are
	// already above.
	"access", "objects", "route", "object_class", "canary", "canary_kind",
	"owner", "tenant", "user",
	// The chaos block: the faults a rehearsal may inject and the durability
	// proof run around one. enabled, name, kind, target, service and process
	// are already above, and so is timeout; the rest are only ever written
	// here, and a typo of one of them deserves the same suggestion as a typo
	// anywhere else.
	"chaos", "faults", "crash_recovery", "after", "hold", "process",
	"headroom_bytes", "max_fill_bytes", "delay", "jitter", "writers", "commits_before_fault",
	"synchronous_commit", "recovery_timeout", "chaos_failure", "chaos_unverified",
	// The interface block. enabled, duration, ignore, kind and path are above.
	"ui", "reason", "service_crash",
}

func editDistance(a, b string) int {
	if a == b {
		return 0
	}
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min3(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

func line(n *yaml.Node) int {
	if n == nil {
		return 0
	}
	return n.Line
}

func col(n *yaml.Node) int {
	if n == nil {
		return 0
	}
	return n.Column
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%d MiB", n>>20)
	case n >= 1<<10:
		return fmt.Sprintf("%d KiB", n>>10)
	default:
		return fmt.Sprintf("%d bytes", n)
	}
}

// ParseDuration accepts the manifest's duration spellings, which are a
// deliberate subset of Go's: a plain integer with one unit, plus d for days,
// which Go does not support and which reads far better for a seven day TTL.
func ParseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, fmt.Errorf("manifest: the duration is empty")
	}
	if strings.HasSuffix(s, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil {
			return 0, fmt.Errorf("manifest: %q is not a duration: %w", s, err)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("manifest: %q is not a duration, expected a number with ms, s, m, h, or d", s)
	}
	return d, nil
}

// confine cleans p and reports whether it stays inside the repository.
//
// It is the check that stops a manifest from naming ../../etc as a service
// directory or a Dockerfile. Absolute paths are refused for the same reason:
// a manifest is committed and shared, so it must not depend on one machine's
// layout.
func confine(p string) (string, bool) {
	if p == "" {
		return "", true
	}
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") {
		return "", false
	}
	// Cleaning with path rather than filepath keeps the result in forward
	// slashes, which is what the manifest and the container both use, and
	// makes the check identical on Windows.
	clean := path.Clean(filepath.ToSlash(p))
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	if clean == "." {
		return "", true
	}
	return clean, true
}

// topLevelKeys is the key of every entry in the document's root mapping, in the
// order written. A document that is not a mapping has none.
func topLevelKeys(doc *yaml.Node) []string {
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return nil
	}
	keys := make([]string, 0, len(root.Content)/2)
	for i := 0; i+1 < len(root.Content); i += 2 {
		keys = append(keys, root.Content[i].Value)
	}
	return keys
}

// Include the number so that editing just the value clears the guess.
func portNote(port int) string {
	return fmt.Sprintf("# Starting point. af init guessed port %d.", port)
}

// MarkPortGuesses puts the note beside the value it describes.
func MarkPortGuesses(doc *yaml.Node, services []schema.Service) {
	for i, s := range services {
		if s.PortGuessed && s.Port > 0 {
			nodeAt(doc, fmt.Sprintf("services[%d].port", i)).LineComment = portNote(s.Port)
		}
	}
}
