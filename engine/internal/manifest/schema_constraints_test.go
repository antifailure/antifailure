package manifest_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
)

// A constraint declared in schemas/manifest.v1.json, located at the place in a
// manifest where it applies.
type constraint struct {
	Path    string // instance path, dotted, [] for the first array element
	Keyword string
	Detail  string
}

func (c constraint) id() string {
	if c.Detail == "" {
		return c.Path + " " + c.Keyword
	}
	return c.Path + " " + c.Keyword + "=" + c.Detail
}

// cnode is the part of a JSON Schema this walks. Every keyword the manifest
// schema actually uses has a field here; anything it grows later that is not
// listed is invisible, which is why TestSchemaConstraintInventoryIsComplete
// compares this walk against a raw count of the file.
type cnode struct {
	Ref                  string            `json:"$ref"`
	Defs                 map[string]*cnode `json:"$defs"`
	Type                 any               `json:"type"`
	Properties           map[string]*cnode `json:"properties"`
	Items                *cnode            `json:"items"`
	AdditionalProperties json.RawMessage   `json:"additionalProperties"`
	Required             []string          `json:"required"`
	Enum                 []any             `json:"enum"`
	Pattern              string            `json:"pattern"`
	MinLength            *int              `json:"minLength"`
	MaxLength            *int              `json:"maxLength"`
	MinItems             *int              `json:"minItems"`
	MaxItems             *int              `json:"maxItems"`
	MinProperties        *int              `json:"minProperties"`
	MaxProperties        *int              `json:"maxProperties"`
	PropertyNames        *cnode            `json:"propertyNames"`
	UniqueItems          *bool             `json:"uniqueItems"`
	Minimum              *float64          `json:"minimum"`
	Maximum              *float64          `json:"maximum"`
}

func (n *cnode) resolve(root *cnode) *cnode {
	for n != nil && n.Ref != "" {
		n = root.Defs[strings.TrimPrefix(n.Ref, "#/$defs/")]
	}
	return n
}

func (n *cnode) typeIs(want string) bool {
	switch t := n.Type.(type) {
	case string:
		return t == want
	case []any:
		for _, e := range t {
			if s, ok := e.(string); ok && s == want {
				return true
			}
		}
	}
	return false
}

// apSchema returns the schema additionalProperties names, when it is a schema
// rather than the boolean false.
func (n *cnode) apSchema() *cnode {
	if len(n.AdditionalProperties) == 0 {
		return nil
	}
	var sub cnode
	if err := json.Unmarshal(n.AdditionalProperties, &sub); err != nil {
		return nil
	}
	return &sub
}

func (n *cnode) apIsFalse() bool {
	return strings.TrimSpace(string(n.AdditionalProperties)) == "false"
}

func loadConstraintSchema(t *testing.T) *cnode {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "schemas", "manifest.v1.json"))
	require.NoError(t, err)
	var root cnode
	require.NoError(t, json.Unmarshal(raw, &root))
	return &root
}

// enumerate walks the schema from the root and returns every constraint it
// declares, each located at the instance path where a manifest would violate
// it. Order is deterministic so the inventory is diffable.
func enumerate(root *cnode) []constraint {
	var out []constraint
	var walk func(n *cnode, path string, depth int)
	walk = func(n *cnode, path string, depth int) {
		n = n.resolve(root)
		if n == nil || depth > 24 {
			return
		}
		if n.Type != nil {
			out = append(out, constraint{Path: path, Keyword: "type"})
		}
		if n.Pattern != "" {
			out = append(out, constraint{Path: path, Keyword: "pattern"})
		}
		if len(n.Enum) > 0 {
			out = append(out, constraint{Path: path, Keyword: "enum"})
		}
		if n.MinLength != nil {
			out = append(out, constraint{Path: path, Keyword: "minLength"})
		}
		if n.MaxLength != nil {
			out = append(out, constraint{Path: path, Keyword: "maxLength"})
		}
		if n.Minimum != nil {
			out = append(out, constraint{Path: path, Keyword: "minimum"})
		}
		if n.Maximum != nil {
			out = append(out, constraint{Path: path, Keyword: "maximum"})
		}
		if n.MinItems != nil {
			out = append(out, constraint{Path: path, Keyword: "minItems"})
		}
		if n.MaxItems != nil {
			out = append(out, constraint{Path: path, Keyword: "maxItems"})
		}
		if n.MinProperties != nil {
			out = append(out, constraint{Path: path, Keyword: "minProperties"})
		}
		if names := n.PropertyNames; names != nil {
			if names.MinLength != nil {
				out = append(out, constraint{Path: path, Keyword: "propertyNames", Detail: "minLength"})
			}
			if names.MaxLength != nil {
				out = append(out, constraint{Path: path, Keyword: "propertyNames", Detail: "maxLength"})
			}
		}
		if n.MaxProperties != nil {
			out = append(out, constraint{Path: path, Keyword: "maxProperties"})
		}
		if n.UniqueItems != nil && *n.UniqueItems {
			out = append(out, constraint{Path: path, Keyword: "uniqueItems"})
		}
		for _, r := range n.Required {
			out = append(out, constraint{Path: path, Keyword: "required", Detail: r})
		}
		if n.apIsFalse() {
			out = append(out, constraint{Path: path, Keyword: "additionalProperties"})
		}
		names := make([]string, 0, len(n.Properties))
		for name := range n.Properties {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			child := path + "." + name
			if path == "" {
				child = name
			}
			walk(n.Properties[name], child, depth+1)
		}
		if sub := n.apSchema(); sub != nil {
			child := path + ".*"
			if path == "" {
				child = "*"
			}
			walk(sub, child, depth+1)
		}
		if n.Items != nil {
			walk(n.Items, path+"[]", depth+1)
		}
	}
	walk(root, "", 0)
	return out
}

// ---------------------------------------------------------------------------
// Instance generation.
//
// A base manifest is generated from the schema itself: every property present,
// every value chosen to satisfy the constraint declared on it. Then one place
// is mutated per constraint, producing a document the published schema rejects
// and that differs from the base in exactly one place.
// ---------------------------------------------------------------------------

// stringCandidates is tried in order. The first that matches the property's
// pattern and length bounds is used, so nothing here is mapped to a field by
// hand: a new pattern in the schema either matches one of these or the
// generator refuses to guess and the cell is reported as unmeasured.
var stringCandidates = []string{
	"web", "web-one", "web_one", "Web_One1", "a",
	"1h", "30s", "500ms", "10m", "2d", "1", "60", "1.5m", "512Mi", "10/s",
	"web.main", "an example sentence that is long enough",
}

var badString = "!! not a valid value !!"

func matches(pattern, s string) bool {
	if pattern == "" {
		return true
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return false
	}
	return re.MatchString(s)
}

// sampleString picks a value satisfying the declared pattern and lengths.
func sampleString(n *cnode) (string, bool) {
	if len(n.Enum) > 0 {
		if s, ok := n.Enum[0].(string); ok {
			return s, true
		}
	}
	for _, c := range stringCandidates {
		if !matches(n.Pattern, c) {
			continue
		}
		if n.MinLength != nil && len(c) < *n.MinLength {
			continue
		}
		if n.MaxLength != nil && len(c) > *n.MaxLength {
			continue
		}
		return c, true
	}
	return "", false
}

// generator builds instances and records the paths it could not fill.
type generator struct {
	root      *cnode
	overrides map[string]any
	unfilled  []string
}

func (g *generator) sample(n *cnode, path string, depth int) any {
	n = n.resolve(g.root)
	if n == nil || depth > 24 {
		return nil
	}
	if v, ok := g.overrides[path]; ok {
		return v
	}
	switch {
	case n.typeIs("object"):
		obj := map[string]any{}
		names := make([]string, 0, len(n.Properties))
		for name := range n.Properties {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			child := path + "." + name
			if path == "" {
				child = name
			}
			if v := g.sample(n.Properties[name], child, depth+1); v != nil {
				obj[name] = v
			}
		}
		if sub := g.apSchemaOf(n); sub != nil {
			child := path + ".*"
			if path == "" {
				child = "*"
			}
			if v := g.sample(sub, child, depth+1); v != nil {
				obj[mapKeyFor(path)] = v
			}
		}
		return obj
	case n.typeIs("array"):
		if n.Items == nil {
			return []any{}
		}
		v := g.sample(n.Items, path+"[]", depth+1)
		if v == nil {
			return []any{}
		}
		return []any{v}
	case n.typeIs("string"):
		s, ok := sampleString(n)
		if !ok {
			g.unfilled = append(g.unfilled, path)
			return nil
		}
		return s
	case n.typeIs("integer"), n.typeIs("number"):
		if len(n.Enum) > 0 {
			return n.Enum[0]
		}
		v := 1.0
		if n.Minimum != nil && *n.Minimum > v {
			v = *n.Minimum
		}
		if n.Maximum != nil && *n.Maximum < v {
			v = *n.Maximum
		}
		if n.typeIs("integer") {
			return int(v)
		}
		return v
	case n.typeIs("boolean"):
		return true
	}
	g.unfilled = append(g.unfilled, path)
	return nil
}

func (g *generator) apSchemaOf(n *cnode) *cnode {
	return n.apSchema()
}

// mapKeyFor names the single key generated for a free form map.
func mapKeyFor(path string) string {
	switch path {
	case "personas[].attributes", "auth.attribute_columns":
		return "team"
	}
	return "sample_key"
}

// ---------------------------------------------------------------------------
// Path navigation over the generated instance.
// ---------------------------------------------------------------------------

// walkTo returns the container holding the last path element, and that element
// as a key or index.
func walkTo(doc any, path string) (any, string, bool) {
	segs := strings.Split(path, ".")
	cur := doc
	for i, seg := range segs {
		last := i == len(segs)-1
		arrays := 0
		for strings.HasSuffix(seg, "[]") {
			seg = strings.TrimSuffix(seg, "[]")
			arrays++
		}
		if last && arrays == 0 {
			return cur, soleKey(cur, seg), true
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, "", false
		}
		next, ok := m[soleKey(cur, seg)]
		if !ok {
			return nil, "", false
		}
		for a := 0; a < arrays; a++ {
			arr, ok := next.([]any)
			if !ok || len(arr) == 0 {
				return nil, "", false
			}
			if last && a == arrays-1 {
				return arr, "0", true
			}
			next = arr[0]
		}
		cur = next
	}
	return nil, "", false
}

// soleKey turns the free form map wildcard into the key the generator wrote.
func soleKey(container any, seg string) string {
	if seg != "*" {
		return seg
	}
	m, ok := container.(map[string]any)
	if !ok {
		return seg
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return seg
	}
	return keys[0]
}

func valueAt(doc any, path string) (any, bool) {
	if path == "" {
		return doc, true
	}
	holder, key, ok := walkTo(doc, path)
	if !ok {
		return nil, false
	}
	switch h := holder.(type) {
	case map[string]any:
		v, ok := h[key]
		return v, ok
	case []any:
		if len(h) == 0 {
			return nil, false
		}
		return h[0], true
	}
	return nil, false
}

func setAt(doc any, path string, value any) bool {
	if path == "" {
		return false
	}
	holder, key, ok := walkTo(doc, path)
	if !ok {
		return false
	}
	switch h := holder.(type) {
	case map[string]any:
		h[key] = value
		return true
	case []any:
		if len(h) == 0 {
			return false
		}
		h[0] = value
		return true
	}
	return false
}

func deleteAt(doc any, path string) bool {
	holder, key, ok := walkTo(doc, path)
	if !ok {
		return false
	}
	m, ok := holder.(map[string]any)
	if !ok {
		return false
	}
	if _, present := m[key]; !present {
		return false
	}
	delete(m, key)
	return true
}

func deepCopy(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

// violate returns a copy of base that breaks exactly the one constraint, and
// reports whether it could construct one.
func violate(root *cnode, base any, c constraint) (any, bool) {
	doc := deepCopy(base)
	if doc == nil {
		return nil, false
	}
	node := nodeAtPath(root, c.Path)
	if node == nil {
		return nil, false
	}
	switch c.Keyword {
	case "required":
		p := c.Detail
		if c.Path != "" {
			p = c.Path + "." + c.Detail
		}
		return doc, deleteAt(doc, p)
	case "additionalProperties":
		v, ok := valueAt(doc, c.Path)
		if !ok {
			return nil, false
		}
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		m["af_not_a_declared_property"] = "x"
		return doc, true
	case "minProperties":
		return doc, setAt(doc, c.Path, map[string]any{})
	case "propertyNames":
		v, ok := valueAt(doc, c.Path)
		if !ok {
			return nil, false
		}
		m, ok := v.(map[string]any)
		if !ok || len(m) == 0 {
			return nil, false
		}
		old := soleKey(m, "*")
		length := *node.PropertyNames.MaxLength + 1
		if c.Detail == "minLength" {
			length = atLeastZero(*node.PropertyNames.MinLength - 1)
		}
		renamed := strings.Repeat("a", length)
		m[renamed] = m[old]
		delete(m, old)
		return doc, true
	case "maxProperties":
		v, ok := valueAt(doc, c.Path)
		if !ok {
			return nil, false
		}
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		for i := 0; i <= *node.MaxProperties; i++ {
			m[fmt.Sprintf("k%d", i)] = "v"
		}
		return doc, true
	case "type":
		if c.Path == "" {
			return "af: a manifest that is not an object", true
		}
		var wrong any = map[string]any{"af": "wrong type"}
		if node.typeIs("object") {
			wrong = "af not an object"
		}
		return doc, setAt(doc, c.Path, wrong)
	case "enum":
		var wrong any = badString
		if _, isNum := node.Enum[0].(float64); isNum {
			wrong = 999999
		}
		return doc, setAt(doc, c.Path, wrong)
	case "pattern":
		return doc, setAt(doc, c.Path, badString)
	case "minLength":
		return doc, setAt(doc, c.Path, strings.Repeat("a", atLeastZero(*node.MinLength-1)))
	case "maxLength":
		seed, ok := sampleString(node)
		if !ok || seed == "" {
			seed = "a"
		}
		s := strings.Repeat(seed, (*node.MaxLength/len(seed) + 2))
		return doc, setAt(doc, c.Path, s[:*node.MaxLength+1])
	case "minimum":
		return doc, setAt(doc, c.Path, *node.Minimum-1)
	case "maximum":
		return doc, setAt(doc, c.Path, *node.Maximum+1)
	case "minItems":
		return doc, setAt(doc, c.Path, []any{})
	case "maxItems":
		v, ok := valueAt(doc, c.Path)
		if !ok {
			return nil, false
		}
		arr, ok := v.([]any)
		if !ok || len(arr) == 0 {
			return nil, false
		}
		out := make([]any, 0, *node.MaxItems+1)
		for i := 0; i <= *node.MaxItems; i++ {
			out = append(out, uniquify(deepCopy(arr[0]), i))
		}
		return doc, setAt(doc, c.Path, out)
	case "uniqueItems":
		v, ok := valueAt(doc, c.Path)
		if !ok {
			return nil, false
		}
		arr, ok := v.([]any)
		if !ok || len(arr) == 0 {
			return nil, false
		}
		return doc, setAt(doc, c.Path, []any{arr[0], deepCopy(arr[0])})
	}
	return nil, false
}

// uniquify makes the nth copy of an array element distinct, so that a maxItems
// violation is not also a duplicate name violation.
func uniquify(v any, i int) any {
	m, ok := v.(map[string]any)
	if !ok {
		if s, ok := v.(string); ok && i > 0 {
			return fmt.Sprintf("%s-%d", s, i)
		}
		return v
	}
	for _, key := range []string{"name", "id", "goal", "host", "sql", "path"} {
		if s, ok := m[key].(string); ok && i > 0 {
			m[key] = fmt.Sprintf("%s-%d", s, i)
		}
	}
	return m
}

// nodeAtPath resolves an instance path back to the schema node that declares
// the constraints on it.
func nodeAtPath(root *cnode, path string) *cnode {
	n := root.resolve(root)
	if path == "" {
		return n
	}
	for _, seg := range strings.Split(path, ".") {
		arrays := 0
		for strings.HasSuffix(seg, "[]") {
			seg = strings.TrimSuffix(seg, "[]")
			arrays++
		}
		if n == nil {
			return nil
		}
		var next *cnode
		if seg == "*" {
			next = n.apSchema()
		} else {
			next = n.Properties[seg]
		}
		if next == nil {
			return nil
		}
		next = next.resolve(root)
		for a := 0; a < arrays; a++ {
			if next == nil || next.Items == nil {
				return nil
			}
			next = next.Items.resolve(root)
		}
		n = next
	}
	return n
}

func atLeastZero(n int) int {
	if n < 0 {
		return 0
	}
	return n
}

// baseOverrides supplies a value for a path the generator cannot infer from
// the schema alone, because the engine validates it beyond what the schema
// says: a cron expression, a read only SQL statement, a host pattern. Every
// entry here is a place the published schema is weaker than the engine, which
// is the opposite of the drift this file measures and is therefore fine.
var baseOverrides = map[string]any{}

// tuning is read from the file named by AF_SCHEMA_TUNING, so that the base
// manifests can be adjusted without recompiling. The build lock on this
// machine had a thirty deep queue, and a compiled test binary plus a data file
// is the difference between one hold and twenty.
//
// There is more than one base because the manifest has mutually exclusive
// fields: a database is built from a source or from a seed and never both, an
// egress rule in block mode may not carry a credential, a web service may not
// carry a cron schedule. A single maximal document is refused by twenty four
// of the engine's own rules, so each constraint is measured in the first base
// that both contains it and the engine accepts.
type baseSpec struct {
	Name      string           `json:"name"`
	Why       string           `json:"why"`
	Overrides map[string]any   `json:"overrides"`
	Prune     []string         `json:"prune"`
	Append    map[string][]any `json:"append"`
}

type tuning struct {
	Bases []baseSpec `json:"bases"`
	// RefusedFields are paths the engine refuses whatever value they carry,
	// because the field is in the schema and nothing reads it. A constraint
	// under one of these is reported separately rather than counted as
	// enforced, because refusing the field is not the same as keeping the
	// promise the constraint makes.
	RefusedFields map[string]string `json:"refused_fields"`
}

// defaultTuning is the base corpus the gate runs on. AF_SCHEMA_TUNING points
// it at a file instead, which is how it is developed without recompiling.
//
// More than one base because the manifest has mutually exclusive fields, and a
// document carrying all of them at once is refused by twenty four of the
// engine's own cross field rules: a database is built from a source or from a
// seed and never both, an egress rule in block mode may not carry a
// credential, a web service may not carry a cron schedule. The second base is
// the other side of every one of those pairs, so nothing is left unmeasured
// because it could not share a document with its opposite.
//
// The third exists because a datastore stance is a three way exclusion rather
// than a pair. topics belongs to topics_only and rebuild to derived, each is
// refused on every other stance, and golden takes neither, so no two documents
// can carry all three. Without it the sixteen constraints under topics were
// reported unmeasured, which this gate correctly refuses to call a pass.
const defaultTuning = `{
  "bases": [
    {
      "name": "source",
      "why": "a web service built from an image, a golden from production, egress in sandbox mode",
      "overrides": {
        "checks[].name": "unit-suite",
        "checks[].timeout": "90s",
        "checks[].env[]": "FOO_FLAG",
        "checks[].image": "python:3.13",
        "database.provider": "docker",
        "chaos.faults[].kind": "process_kill",
        "database.golden.schedule": "0 3 * * *",
        "database.golden.max_age": "720h",
        "database.volume.max_age": "720h",
        "database.subset.virtual_relationships[].from": "orders.user_id",
        "database.subset.virtual_relationships[].to": "users.id",
        "egress.rules[].mode": "sandbox",
        "explore.goals[].name": "explore-goal",
        "invariants[].sql": "SELECT id FROM orders WHERE id IS NULL",
        "invariants[].timeout": "30s",
        "invariants[].always": false,
        "invariants[].wait": "500ms",
        "load.source": "otel",
        "load.sql.source": "statement_statistics",
        "load.traffic.max_age": "336h",
        "load.unsafe_routes": [
          "/admin"
        ],
        "oracle.ignore.fields[]": "$.field",
        "oracle.probes[].method": "POST",
        "personas[].email": "person@example.com",
        "auth.keep_sessions": ["kept_table"],
        "diversity.personalities[].id": "skeptic",
        "workflows[].personality": "skeptic",
        "terminal_workflows[].name": "deploy-plan",
        "terminal_workflows[].follow_controls[]": "Continue",
        "desktop.kind": "macos",
        "workflows[].alternative_controls[]": "Delivery",
        "workflows[].surface": "desktop",
        "terminal_workflows[].expect[]": "\"Applied 3 changes\"",
        "terminal_workflows[].input[]": "y",
        "terminal_workflows[].never[]": "rollback started",
        "security.access.objects[].route": "/api/orders/{id}",
        "services[].build.strategy": "image",
        "services[].optional": false,
        "services[].env[].public_url": false,
        "services[].create_if_empty": "make create-tables",
        "services[].depends_on": [
          "dep"
        ],
        "services[].env[].value": "http://example.com",
        "load.source_config": {
          "path": "telemetry/traces.json"
        }
      },
      "prune": [
        "terminal_workflows[].alternative_controls",
        "terminal_workflows[].nested_controls",
        "terminal_workflows[].input",
        "services[].command",
        "checks[].env",
        "checks[].service",
        "chaos.faults[].delay",
        "chaos.faults[].jitter",
        "chaos.faults[].service",
        "chaos.faults[].headroom_bytes",
        "chaos.faults[].max_fill_bytes",
        "database.seed",
        "datastores[].from",
        "datastores[].topics",
        "datastores[].rebuild",
        "egress.rules[].fixtures",
        "egress.rules[].emulator",
        "services[].schedule",
        "services[].method",
        "services[].resources",
        "load.thresholds.query_count_increase",
        "load.sql.script",
        "services[].env[].from",
        "services[].env[].sandbox",
        "services[].env[].scope",
        "mobile"
      ],
      "append": {
        "services": [
          {
            "name": "dep",
            "kind": "worker"
          }
        ]
      }
    },
    {
      "name": "seed",
      "why": "the other side of every mutually exclusive pair: a seeded database, a cron service, an egress rule in mock mode, a derived datastore, a variable read from the environment",
      "overrides": {
        "checks[].name": "unit-suite",
        "checks[].timeout": "90s",
        "checks[].env[]": "FOO_FLAG",
        "checks[].image": "python:3.13",
        "database.provider": "docker",
        "chaos.faults[].kind": "disk_fill",
        "chaos.faults[].max_fill_bytes": 1073741824,
        "database.golden.schedule": "0 3 * * *",
        "database.golden.max_age": "720h",
        "database.volume.max_age": "720h",
        "database.subset.virtual_relationships[].from": "orders.user_id",
        "database.subset.virtual_relationships[].to": "users.id",
        "egress.rules[].mode": "mock",
        "explore.goals[].name": "explore-goal",
        "invariants[].sql": "SELECT id FROM orders WHERE id IS NULL",
        "invariants[].timeout": "30s",
        "invariants[].always": false,
        "invariants[].wait": "500ms",
        "load.source": "otel",
        "load.sql.source": "declared",
        "load.sql.script": "db/workload.yaml",
        "load.traffic.max_age": "336h",
        "load.unsafe_routes": [
          "/admin"
        ],
        "oracle.ignore.fields[]": "$.field",
        "oracle.probes[].method": "POST",
        "personas[].email": "person@example.com",
        "auth.keep_sessions": ["kept_table"],
        "diversity.personalities[].id": "skeptic",
        "workflows[].personality": "skeptic",
        "terminal_workflows[].name": "deploy-plan",
        "terminal_workflows[].alternative_controls[]": "Delivery",
        "terminal_workflows[].nested_controls": {"Delivery": ["Standard", "Express"]},
        "desktop.kind": "macos",
        "workflows[].alternative_controls[]": "Delivery",
        "workflows[].surface": "desktop",
        "terminal_workflows[].expect[]": "\"Applied 3 changes\"",
        "terminal_workflows[].input[]": "y",
        "terminal_workflows[].never[]": "rollback started",
        "security.access.objects[].route": "/api/orders/{id}",
        "services[].kind": "cron",
        "services[].schedule": "0 3 * * *",
        "datastores[].stance": "derived",
        "services[].env[].from": "OTHER_VAR",
        "services[].env[].public_url": false,
        "services[].create_if_empty": "make create-tables",
        "load.source_config": {
          "path": "telemetry/traces.json"
        },
        "datastores[].from": "primary"
      },
      "prune": [
        "terminal_workflows[].input",
        "terminal_workflows[].follow_controls",
        "services[].args",
        "chaos.faults[].delay",
        "chaos.faults[].jitter",
        "checks[].service",
        "checks[].image",
        "chaos.faults[].service",
        "chaos.faults[].process",
        "database.source_url_env",
        "datastores[].topics",
        "egress.rules[].credential",
        "egress.rules[].emulator",
        "egress.rules[].record",
        "egress.rules[].rate_limit",
        "services[].port",
        "services[].build.image",
        "services[].depends_on",
        "services[].resources",
        "load.thresholds.query_count_increase",
        "load.sql.writes",
        "load.sql.max_statements",
        "load.sql.thresholds.mean_increase",
        "services[].env[].value",
        "mobile"
      ]
    },
    {
      "name": "topics",
      "why": "the third side the other two cannot carry: a topics_only broker, whose topics key is refused on every other stance. It also carries the network_delay fault, the one kind that takes a delay, pinned to durations the validator accepts",
      "overrides": {
        "checks[].name": "unit-suite",
        "checks[].timeout": "90s",
        "checks[].env[]": "FOO_FLAG",
        "checks[].image": "python:3.13",
        "database.provider": "docker",
        "chaos.faults[].kind": "network_delay",
        "chaos.faults[].delay": "300ms",
        "chaos.faults[].jitter": "50ms",
        "database.golden.schedule": "0 3 * * *",
        "database.golden.max_age": "720h",
        "database.volume.max_age": "720h",
        "database.subset.virtual_relationships[].from": "orders.user_id",
        "database.subset.virtual_relationships[].to": "users.id",
        "datastores[].stance": "topics_only",
        "egress.rules[].mode": "sandbox",
        "explore.goals[].name": "explore-goal",
        "invariants[].sql": "SELECT id FROM orders WHERE id IS NULL",
        "invariants[].timeout": "30s",
        "invariants[].always": false,
        "invariants[].wait": "500ms",
        "load.source": "otel",
        "load.sql.source": "statement_statistics",
        "load.traffic.max_age": "336h",
        "load.unsafe_routes": [
          "/admin"
        ],
        "oracle.ignore.fields[]": "$.field",
        "oracle.probes[].method": "POST",
        "personas[].email": "person@example.com",
        "auth.keep_sessions": ["kept_table"],
        "diversity.personalities[].id": "skeptic",
        "workflows[].personality": "skeptic",
        "terminal_workflows[].name": "deploy-plan",
        "desktop.kind": "macos",
        "workflows[].alternative_controls[]": "Delivery",
        "workflows[].surface": "desktop",
        "terminal_workflows[].expect[]": "\"Applied 3 changes\"",
        "terminal_workflows[].input[]": "y",
        "terminal_workflows[].never[]": "rollback started",
        "security.access.objects[].route": "/api/orders/{id}",
        "services[].build.strategy": "image",
        "services[].optional": false,
        "services[].env[].public_url": false,
        "services[].create_if_empty": "make create-tables",
        "services[].depends_on": [
          "dep"
        ],
        "services[].env[].value": "http://example.com",
        "load.source_config": {
          "path": "telemetry/traces.json"
        }
      },
      "prune": [
        "terminal_workflows[].control",
        "terminal_workflows[].alternative_controls",
        "terminal_workflows[].nested_controls",
        "terminal_workflows[].follow_controls",
        "services[].args",
        "checks[].env",
        "checks[].image",
        "chaos.faults[].service",
        "chaos.faults[].process",
        "chaos.faults[].headroom_bytes",
        "chaos.faults[].max_fill_bytes",
        "database.seed",
        "datastores[].from",
        "datastores[].rebuild",
        "egress.rules[].fixtures",
        "egress.rules[].emulator",
        "services[].schedule",
        "services[].method",
        "services[].resources",
        "load.thresholds.query_count_increase",
        "load.sql.script",
        "services[].env[].from",
        "services[].env[].sandbox",
        "services[].env[].scope",
        "mobile"
      ],
      "append": {
        "services": [
          {
            "name": "dep",
            "kind": "worker"
          }
        ]
      }
    },
    {
      "name": "emulate",
      "why": "the third side of the egress mode pair: a rule answered by an emulator inside the environment, which is the only mode that may carry an emulator and may carry neither a credential nor a rate limit. It is also the phone base: one manifest drives one surface, and a declared application that no workflow drives is refused in both directions, so the desktop block and the mobile block can never both be accepted in one document. This base drives ios and prunes desktop, and every other base prunes mobile, so each block is measured where it is driven",
      "overrides": {
        "checks[].name": "unit-suite",
        "checks[].timeout": "90s",
        "checks[].env[]": "FOO_FLAG",
        "checks[].image": "python:3.13",
        "database.provider": "docker",
        "chaos.faults[].kind": "container_kill",
        "chaos.faults[].target": "service",
        "chaos.faults[].service": "web",
        "database.golden.schedule": "0 3 * * *",
        "database.golden.max_age": "720h",
        "database.volume.max_age": "720h",
        "database.subset.virtual_relationships[].from": "orders.user_id",
        "database.subset.virtual_relationships[].to": "users.id",
        "egress.rules[].mode": "emulate",
        "egress.rules[].emulator": "localstack",
        "load.traffic.max_age": "336h",
        "explore.goals[].name": "explore-goal",
        "invariants[].sql": "SELECT id FROM orders WHERE id IS NULL",
        "invariants[].timeout": "30s",
        "invariants[].always": false,
        "invariants[].wait": "500ms",
        "load.source": "otel",
        "load.sql.source": "statement_statistics",
        "load.unsafe_routes": [
          "/admin"
        ],
        "oracle.ignore.fields[]": "$.field",
        "oracle.probes[].method": "POST",
        "personas[].email": "person@example.com",
        "auth.keep_sessions": ["kept_table"],
        "diversity.personalities[].id": "skeptic",
        "workflows[].personality": "skeptic",
        "terminal_workflows[].name": "deploy-plan",
        "desktop.kind": "macos",
        "workflows[].alternative_controls[]": "Delivery",
        "workflows[].surface": "ios",
        "terminal_workflows[].expect[]": "\"Applied 3 changes\"",
        "terminal_workflows[].input[]": "y",
        "terminal_workflows[].never[]": "rollback started",
        "security.access.objects[].route": "/api/orders/{id}",
        "services[].build.strategy": "image",
        "services[].optional": false,
        "services[].env[].public_url": false,
        "services[].create_if_empty": "make create-tables",
        "services[].depends_on": [
          "dep"
        ],
        "services[].env[].value": "http://example.com",
        "load.source_config": {
          "path": "telemetry/traces.json"
        }
      },
      "prune": [
        "terminal_workflows[].control",
        "terminal_workflows[].alternative_controls",
        "terminal_workflows[].nested_controls",
        "terminal_workflows[].follow_controls",
        "services[].args",
        "checks[].env",
        "checks[].image",
        "chaos.faults[].delay",
        "chaos.faults[].jitter",
        "chaos.faults[].process",
        "chaos.faults[].headroom_bytes",
        "chaos.faults[].max_fill_bytes",
        "database.seed",
        "datastores[].from",
        "datastores[].topics",
        "datastores[].rebuild",
        "egress.rules[].fixtures",
        "egress.rules[].record",
        "egress.rules[].credential",
        "egress.rules[].rate_limit",
        "services[].schedule",
        "services[].method",
        "services[].resources",
        "load.thresholds.query_count_increase",
        "load.sql.script",
        "services[].env[].from",
        "services[].env[].sandbox",
        "services[].env[].scope",
        "desktop"
      ],
      "append": {
        "services": [
          {
            "name": "dep",
            "kind": "worker"
          }
        ]
      }
    }
  ],
  "refused_fields": {
    "services[].resources": "the engine refuses resources.cpu and resources.memory outright: nothing reads them, so a limit in the manifest would be applied nowhere",
    "load.thresholds.query_count_increase": "the engine refuses this outright: a load run counts requests, not statements, so nothing could measure it"
  }
}`

func loadTuning() tuning {
	var tn tuning
	raw := []byte(defaultTuning)
	if path := os.Getenv("AF_SCHEMA_TUNING"); path != "" {
		var err error
		raw, err = os.ReadFile(path) //nolint:gosec // a developer named this file
		if err != nil {
			panic("AF_SCHEMA_TUNING: " + err.Error())
		}
	}
	if err := json.Unmarshal(raw, &tn); err != nil {
		panic("AF_SCHEMA_TUNING: " + err.Error())
	}
	if len(tn.Bases) == 0 {
		tn.Bases = []baseSpec{{Name: "generated"}}
	}
	return tn
}

// builtBase is one generated document and what the engine said about it.
type builtBase struct {
	spec     baseSpec
	doc      any
	err      string
	unfilled []string
}

func buildBases(root *cnode, tn tuning) []builtBase {
	out := make([]builtBase, 0, len(tn.Bases))
	for _, spec := range tn.Bases {
		overrides := map[string]any{}
		for k, v := range baseOverrides {
			overrides[k] = v
		}
		for k, v := range spec.Overrides {
			overrides[k] = v
		}
		g := &generator{root: root, overrides: overrides}
		doc := g.sample(root, "", 0)
		for _, p := range spec.Prune {
			deleteAt(doc, p)
		}
		for path, extra := range spec.Append {
			if v, ok := valueAt(doc, path); ok {
				if arr, ok := v.([]any); ok {
					setAt(doc, path, append(arr, extra...))
				}
			}
		}
		out = append(out, builtBase{spec: spec, doc: doc, err: parseErr(doc), unfilled: g.unfilled})
	}
	return out
}

// present reports whether the constraint has somewhere to be violated in doc.
func present(doc any, c constraint) bool {
	if c.Path == "" {
		return true
	}
	if c.Keyword == "required" {
		_, ok := valueAt(doc, c.Path)
		return ok
	}
	_, ok := valueAt(doc, c.Path)
	return ok
}

type verdict struct {
	c      constraint
	status string
	reason string
	base   string
	engine string
}

const (
	statusEnforced = "ENFORCED"
	statusNot      = "NOT-ENFORCED"
	statusRefused  = "REFUSED-FIELD"
	statusNoLook   = "COULD-NOT-LOOK"
	// statusElsewhere is a refusal that names a path other than the one that
	// was mutated. It is not evidence the constraint is kept.
	statusElsewhere = "REFUSED-ELSEWHERE"
	// statusExcepted is a constraint schemabounds.go deliberately does not
	// enforce, with a reason recorded beside it in the one shared list.
	statusExcepted = "EXCEPTED"
)

// exceptedConstraint reads the pass's own exception list rather than a second
// copy of it.
func exceptedConstraint(c constraint) (string, bool) {
	key := c.Keyword
	if c.Detail != "" {
		key += "=" + c.Detail
	}
	for _, e := range manifest.BoundsExceptionsForTest() {
		if indexed.ReplaceAllString(e[0], "") == indexed.ReplaceAllString(c.Path, "") && e[1] == key {
			return e[2], true
		}
	}
	return "", false
}

func measure(t *testing.T) ([]verdict, []builtBase) {
	t.Helper()
	root := loadConstraintSchema(t)
	tn := loadTuning()
	bases := buildBases(root, tn)

	dumpDir := os.Getenv("AF_SCHEMA_DUMP")
	if dumpDir != "" {
		_ = os.MkdirAll(dumpDir, 0o750)
		for i, b := range bases {
			raw, _ := json.MarshalIndent(b.doc, "", "  ")
			_ = os.WriteFile(filepath.Join(dumpDir, fmt.Sprintf("base_%d_%s.json", i, b.spec.Name)), raw, 0o600)
		}
	}

	var out []verdict
	for _, c := range enumerate(root) {
		v := verdict{c: c}
		if why, ok := exceptedConstraint(c); ok {
			v.status = statusExcepted
			v.reason = why
			out = append(out, v)
			continue
		}
		if why, ok := refusedField(tn.RefusedFields, c.Path); ok {
			v.status = statusRefused
			v.reason = why
			out = append(out, v)
			continue
		}
		measured := false
		var reasons []string
		for _, b := range bases {
			if b.err != "" {
				reasons = append(reasons, b.spec.Name+": base refused")
				continue
			}
			if !present(b.doc, c) {
				reasons = append(reasons, b.spec.Name+": absent")
				continue
			}
			bad, ok := violate(root, b.doc, c)
			if !ok {
				reasons = append(reasons, b.spec.Name+": no violating document")
				continue
			}
			if dumpDir != "" {
				raw, _ := json.MarshalIndent(bad, "", "  ")
				name := strings.NewReplacer("/", "_", " ", "_", "*", "star", "[", "", "]", "").Replace(c.id())
				_ = os.WriteFile(filepath.Join(dumpDir, "bad__"+name+".json"), raw, 0o600)
			}
			r := ask(bad)
			v.base = b.spec.Name
			switch {
			case !r.refused:
				v.status = statusNot
			case !attributable(c.Path, r):
				v.status = statusElsewhere
				v.engine = firstProblem(r.text)
			default:
				v.status = statusEnforced
				v.engine = firstProblem(r.text)
			}
			measured = true
			break
		}
		if !measured {
			v.status = statusNoLook
			v.reason = strings.Join(reasons, "; ")
		}
		out = append(out, v)
	}
	return out, bases
}

// refusedField reports whether path is, or is under, a field the engine
// refuses outright.
func refusedField(refused map[string]string, path string) (string, bool) {
	for p, why := range refused {
		if path == p || strings.HasPrefix(path, p+".") || strings.HasPrefix(path, p+"[") {
			return why, true
		}
	}
	return "", false
}

func firstProblem(e string) string {
	for _, l := range strings.Split(e, "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "antifailure.yaml") {
			return l
		}
	}
	return strings.TrimSpace(e)
}

func parseErr(doc any) string {
	raw, err := json.Marshal(doc)
	if err != nil {
		return "marshal: " + err.Error()
	}
	if _, err := manifest.Parse(raw, "antifailure.yaml", ""); err != nil {
		return err.Error()
	}
	return ""
}

// refusal is what the engine said about one document: whether it refused it,
// and which paths it named.
type refusal struct {
	refused bool
	text    string
	paths   []string
}

func ask(doc any) refusal {
	raw, err := json.Marshal(doc)
	if err != nil {
		return refusal{refused: true, text: "marshal: " + err.Error()}
	}
	_, err = manifest.Parse(raw, "antifailure.yaml", "")
	if err == nil {
		return refusal{}
	}
	r := refusal{refused: true, text: err.Error()}
	var errs *manifest.Errors
	if errors.As(err, &errs) {
		for _, p := range errs.Problems {
			if p.Path != "" {
				r.paths = append(r.paths, p.Path)
			}
		}
	}
	return r
}

// attributable reports whether the engine's complaint is about the place that
// was mutated, rather than about something the mutation disturbed by accident.
//
// This exists because a cell can read ENFORCED for the wrong reason. Deleting
// a required field or lengthening a name can break a cross field rule
// somewhere else, and an instrument that only asks "was it refused" would
// score that as the constraint being kept. A refusal that names no path at all
// is the YAML decoder rejecting the document before the validator ran, which
// is a real refusal of that value, so it counts.
func attributable(target string, r refusal) bool {
	if len(r.paths) == 0 {
		return true
	}
	target = indexed.ReplaceAllString(target, "")
	for _, p := range r.paths {
		p = indexed.ReplaceAllString(p, "")
		if p == target || strings.HasPrefix(p, target+".") || strings.HasPrefix(p, target+"[") ||
			strings.HasPrefix(target, p+".") || target == "" {
			return true
		}
		if starred.MatchString(target) && underWildcard(target, p) {
			return true
		}
	}
	return false
}

// underWildcard is the same comparison for a constraint on a map's VALUES.
//
// additionalProperties on a map is written here as a star segment, so the
// maxLength every value under auth.table.attributes carries has the path
// auth.table.attributes.* and the engine, refusing, names the key it actually
// read: auth.table.attributes.sample_key. Those two are the same place and
// compare as different strings, so all four such constraints scored
// REFUSED-ELSEWHERE while the engine was keeping every one of them. That is
// the defect `indexed` fixes for array subscripts, a level over: an index and
// a map key are both a position the constraint does not name and the refusal
// does.
//
// A star stands for exactly ONE segment, never a run of them, so
// personas[].attributes.* does not claim a refusal deeper inside a value.
func underWildcard(target, p string) bool {
	ts := strings.Split(target, ".")
	ps := strings.Split(p, ".")
	if len(ps) < len(ts) {
		return false
	}
	for i, seg := range ts {
		if seg != "*" && seg != ps[i] {
			return false
		}
	}
	return true
}

// starred is a path carrying a map key position. Matched as a whole segment so
// that a literal star inside a name, if one ever appears, is not a wildcard.
var starred = regexp.MustCompile(`(^|\.)\*(\.|$)`)

// indexed erases array subscripts, so that the constraint path
// services[].env[].name and the engine's services[0].env[2].name are the
// same place. Erasing it on only one side is a bug this had: it scored 119
// correct refusals as REFUSED-ELSEWHERE.
var indexed = regexp.MustCompile(`\[[0-9]*\]`)

// TestSchemaConstraintReport prints the measurement. It asserts nothing; the
// gate is TestEverySchemaConstraintIsEnforced.
func TestSchemaConstraintReport(t *testing.T) {
	if os.Getenv("AF_SCHEMA_REPORT") == "" {
		t.Skip("set AF_SCHEMA_REPORT=1 for the constraint report")
	}
	verdicts, bases := measure(t)
	for _, b := range bases {
		t.Logf("base %-10s accepted=%v unfilled=%v", b.spec.Name, b.err == "", b.unfilled)
		if b.err != "" {
			t.Logf("  %s", b.err)
		}
	}
	counts := map[string]int{}
	byKeyword := map[string]map[string]int{}
	for _, v := range verdicts {
		counts[v.status]++
		if byKeyword[v.c.Keyword] == nil {
			byKeyword[v.c.Keyword] = map[string]int{}
		}
		byKeyword[v.c.Keyword][v.status]++
		if v.status != statusEnforced {
			t.Logf("%-14s %-58s %s%s", v.status, v.c.id(), v.reason, v.base)
		}
	}
	t.Logf("TOTAL %d  %v", len(verdicts), counts)
	keys := make([]string, 0, len(byKeyword))
	for k := range byKeyword {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t.Logf("  %-22s %v", k, byKeyword[k])
	}
	if out := os.Getenv("AF_SCHEMA_JSON"); out != "" {
		type row struct{ Path, Keyword, Detail, Status, Reason, Base, Engine string }
		rows := make([]row, 0, len(verdicts))
		for _, v := range verdicts {
			rows = append(rows, row{v.c.Path, v.c.Keyword, v.c.Detail, v.status, v.reason, v.base, v.engine})
		}
		raw, _ := json.MarshalIndent(rows, "", " ")
		require.NoError(t, os.WriteFile(out, raw, 0o600))
	}
}

// wantConstraints is the number of constraints schemas/manifest.v1.json
// declares. Pinned so that DELETING one fails this test: a constraint removed
// from that file removes a row from the published reference page that
// tools/schemadoc generates, which is a promise withdrawn from users, and a
// gate that only noticed additions would be half an instrument.
//
// The number moves whenever anybody edits the schema, which is the pin working
// rather than the pin being a nuisance: it was 567 while this branch was
// written and is 593 against the main it landed on. Two lanes changed the
// published contract in between. One opened runtime.provider in the same
// direction this branch did, trading an enum for a maxLength, and gave
// datastore.source_url_env a pattern. The other added the placement feature,
// runtime.targets and runtime.requires, which is most of the difference. Not
// one of them needed anything added here to be enforced, because the pass is
// driven by the published document: a bound another lane writes into the
// schema is kept the moment it lands, and the only thing this constant does is
// refuse to let one leave without somebody saying so.
//
// It is 600 rather than 593 because #315 added load.traffic, whose seven
// constraints are profile and max_age with a type and a maxLength each, plus
// the block's own type, additionalProperties and required. 593 was never
// measured against a working fixture. #315 also omitted the tuning override for
// load.traffic.max_age, so the base manifest this test builds was itself
// refused from that commit onward and execution never reached this assertion.
// The number was then written down by a later lane that could not have run it
// either. So the pin held a figure nobody had been able to check for as long as
// the fixture was broken, which is the failure mode of a gate that stops at its
// first assertion: everything below it looks alive and is unreachable.
//
// It is 630. The twenty five before that were the datastore key gaining topics
// and rebuild with the two definitions they point at, and two more came from
// the bounds #367 published. This branch adds the last three:
// egress.rules[].emulator declares a type, a pattern and a maxLength.
//
// COUNTED, NEVER INCREMENTED, because adding to a number you have read is how
// 593 came to stand for as long as it did with nobody able to check it. The
// walk behind 630 is a separate implementation of the rules enumerate uses,
// resolving only #/$defs/ the way cnode.resolve does and stopping at the same
// depth. The control is that it returns exactly 627 on 6081cee0, the figure
// main arrived at independently and for different reasons, and that its
// inventory diff against that tree carries three added rows and not one
// removed row. A counter that reproduces a known number on one tree and
// differs by exactly the keywords this branch adds on the other is measuring
// what it claims to.
//
// The paragraph above used to say 625 while the constant under it said 627,
// because #367 moved the fact and left the sentence about it alone. Corrected
// here rather than carried, since a comment that disagrees with its own
// constant teaches the next reader to trust neither.
// It is 632. The two are services[].env[].scope, which declares a type and an
// enum of one value, and both come back ENFORCED because validation refuses a
// scope that is not a scope by name.
//
// COUNTED TWICE AND NOT INCREMENTED, for the reason the paragraph above gives.
// The gate's own walk reports 632, and a separate walk of the published
// document written for this branch reports 632 as well, resolving only #/$defs/
// and stopping at the same depth. The tuning above gained one prune line per
// base for the same field: the generator fills every property it can, so a base
// carried scope: service beside a literal value, which the engine refuses
// because a literal is that service's own already. Three of the four bases were
// refused outright by it, which is the #315 failure exactly: the gate reported
// red while measuring nothing. The seed base prunes value, so it is the base
// the two new constraints are measured in.
//
// Then 635. The security spine added the policy.security object, and it carries
// three constraints the walk counts: the object's own type, the value schema it
// declares under additionalProperties, and the enum of three levels on that
// value. All three come back ENFORCED: the decoder refuses a non-object and a
// non-string level, and the validator refuses a level that is not one of the
// three by name, the same way every other policy key is checked. The generated
// base carries security: {sample_key: ignore}, which validates, so no base is
// refused and the enum is measured in every base.
//
// Then 661. The personality engine added the top level diversity block, its
// personality items, and a personality pin on a workflow. Twenty six
// constraints across them, every one ENFORCED and measured in every base: the
// bounds pass keeps the enums (mix, variance), the ranges (agents_per_workflow
// 1..10, weight 0..100), the lengths, the array cap, the id pattern and the
// required id from the schema, and the validator refuses a personality id or a
// workflow pin that names no built in. The tuning above gained two overrides
// per base, diversity.personalities[].id and workflows[].personality set to a
// real built in, without which the generator fills them with the app name and
// the validator refuses the base itself, which is the #315 failure exactly.
// Then 663. The static code reviewer added the policy.review key, a string with
// the same three-level enum every other policy key carries. Two constraints, its
// type and its enum, both ENFORCED and measured in every base: the decoder
// refuses a non-string and the validator refuses a level that is not one of the
// three by name, exactly as it does for masking and cleanup. The generated base
// fills it with a valid level, so no base is refused.
//
// Then 699. The security access-probe block landed: a security object with an
// access object with an owner. The 36 new constraints are the type and
// additionalProperties on each of the three new objects, the type and length
// (and the route's ^/ pattern) on route, id, object_class, canary and the
// owner's persona, tenant, user and role, the canary_kind enum, and the five
// required fields on an access object. The generator fills the route with a
// candidate that has no leading slash, so the tuning above overrides it to
// /api/orders/{id} in every base, without which the base is refused for a route
// that names no path, which is the #315 failure exactly. Every other new field
// the generator fills with a value the validator accepts, and the generated
// owner persona is the generated persona's own name, so the owner resolves.
//
// Then 743. The terminal surface landed: terminal_workflows, a list of its own
// with a screen and a budget under each entry. The 44 new constraints are the
// list's own type and maxItems, and then on a terminal workflow the type, the
// additionalProperties and the four required fields, the type, pattern and
// maxLength on name, the type and both lengths on description, the type and
// both lengths on command, the type, maxItems and item type and maxLength on
// args, input and expect, expect's minItems, the type and maxLength on cwd,
// and under screen and budget the type, additionalProperties, and the ranges
// and pattern on rows, cols and duration. The generator fills name, expect and
// input with the app name, which collides with the browser workflow's name and
// makes the expectation the same string the workflow types, so the tuning
// above overrides all three in every base; without them the base is refused by
// this feature's own two cross field rules, which is the #315 failure exactly.
//
// Then 770. load.sql, the concurrent SQL workload: the block's own type and
// additionalProperties, the type and enum on source, the type and maxLength on
// script, the type and range on clients, transactions and max_statements, the
// type and pattern on duration and think_time, the type on writes, and under
// thresholds the type, additionalProperties and the ranges on mean_increase
// and error_rate. Four of its keys belong to one source and are read by
// nothing under the other, so no single document can carry all of them: the
// tuning above sets source to statement_statistics in three bases and prunes
// script there, and to declared in the fourth, where it prunes writes,
// max_statements and thresholds.mean_increase instead. Without that split the
// base manifest is refused by this feature's own three cross field rules,
// which is the #315 failure exactly.
//
// Then 755. The three keys that say what the Postgres a golden is built in
// actually is: database.image, which declares a type and a maxLength;
// database.extensions and database.preload_libraries, each of which declares a
// type and a maxItems of its own and a type, a pattern and a maxLength on its
// items. Twelve, every one ENFORCED and measured in every base.
//
// COUNTED, NEVER INCREMENTED, and counted TWICE because this branch was
// rebased across the terminal surface landing. The control is a separate walk
// of the published document, written for this branch, resolving only #/$defs/
// and stopping at the same depth. Before the rebase it returned 699 on the
// main of the day and 711 here; after it, it returns 743 on origin/main, which
// is the figure the constant above arrived at independently and for entirely
// different reasons, and 755 here. Reproducing somebody else's number on their
// tree is what makes the number on this one worth anything. Both times the per
// keyword inventory accounts for the difference exactly and with no row lost:
// type +5, maxLength +3, maxItems +2, pattern +2, and every other keyword
// unchanged.
//
// The tuning above gained one override per base, database.provider set to
// docker. These three keys configure the container the docker provider starts
// and are refused beside a provider that has no container, and the generator
// fills provider with a candidate string that is not a provider at all, so
// without the override the base manifest was itself refused and the gate
// reported red having measured NOTHING. That is the #315 failure exactly, and
// it is the second time this file has caught it, which is the argument for the
// base being asserted before the verdicts are.
//
// Then 772, which is neither branch's number: the SQL workload above and the
// surface below landed in parallel and each measured 743 plus its own, so the
// figure was recounted from the schema rather than added. A workflow gained
// `surface`, naming all five the product knows
// rather than only the two this build drives, so that a manifest asking for a
// surface with no driver is refused BY NAME instead of read as a typo. Two
// constraints, its type and its enum, both ENFORCED: the decoder refuses a
// non-string and the validator refuses a value that is not a surface, a
// surface this build cannot drive, and `terminal` written in the wrong list,
// each with its own sentence. The generator fills the field with the first
// enum value, which is `web`, so no base is refused and no tuning override is
// needed.
//
// Then 786, with load.comparison on top of the SQL workload's keys. The count
// was RECOUNTED from the tree by this gate rather than added to the previous
// total, because two branches raised it for different reasons and a number
// nobody has measured on the tree it describes is worth nothing. the base branch comparison, which is the
// only part of load that measures a delta against another build. The 16 new
// constraints are the block's own type and additionalProperties, the type and
// default on enabled, the type, enum and default on baseline, the type and
// maxLength on base_ref, the thresholds object's type and additionalProperties,
// the type and minimum on p95_increase and on error_rate_increase, and the
// type, minimum and maximum on throughput_drop. None of the three thresholds
// carries a default, and that is deliberate rather than an omission the
// generator can fill: identical builds on one machine differ by more than any
// default worth writing, so the comparison reports until somebody declares a
// limit. The generator fills every field here with a value the validator
// accepts, so no tuning override was needed.
// Then 799, read from this gate's own count of the tree. It was read TWICE,
// which is the part worth recording: this branch measured 787 against the base
// it was written on, and 799 after a rebase onto a main that had moved, and
// neither figure was arrived at by adding fifteen to the one before it. The
// arithmetic would have agreed both times, which is exactly why doing the
// arithmetic feels safe and is not.
//
// The `desktop` block arrived: which application a workflow driving
// that surface is driven in, without which the surface above is a name the
// runner refuses after an environment has been built. Its own type and
// additionalProperties, the two required keys, the type and enum on kind, the
// type and both lengths on application, the type and maxItems on args with the
// type and maxLength on their items, and the type and both lengths on process.
//
// TWO TUNING OVERRIDES, and each answers a cross field rule rather than
// weakening one. `desktop.kind` has an enum and no type, so the generator
// cannot infer a value and the base was refused for a missing required key; it
// is set to macos rather than electron because the generator also fills
// `process`, which is refused on an Electron application that is launched
// directly and never looked up. And `workflows[].surface` is set to desktop,
// because a declared application that no workflow drives is refused in the
// other direction: the block would be a setting somebody believes they have
// made and nothing reads. Both are the #315 shape, caught here by the gate
// saying in its own words that the base was refused and every cell had
// measured nothing.
//
// Then 815, and this one is the case the recount rule exists for. Two branches
// raised this number at once against the same main: the base branch comparison
// measured 800 on its tree and the desktop block measured 799 on its tree, and
// BOTH were right about the tree each was counted on. Whichever landed second
// would have inherited a constant that described neither. It was read from
// this gate's own failure message on the merged tree, which is the only
// reading anybody has verified against the repository it describes.
//
// The arithmetic HAPPENS to agree here, 784 plus sixteen plus fifteen, and
// that is worth writing down rather than leaving out: it agreed on both of the
// previous recounts too. A method that gives the right answer whenever you
// check it and no answer you can check is not evidence, which is why the
// number above comes from the gate every time and not from a sum.
// Then 840. The infrastructure section, which says where the infrastructure
// as code lives. The block's own type, additionalProperties and its one
// required field, then on the stacks list the type, minItems, maxItems and
// uniqueItems, and on a stack the type, additionalProperties and two required
// fields, the type and enum on source, the type and both lengths on path, the
// type, maxLength and pattern on workspace, and the type, maxItems and
// uniqueItems on var_files with the type and both lengths on its items.
//
// This one needed NO tuning entry at all, which is worth saying because every
// feature above it needed several: the generator's first string candidate
// satisfies every field here, and the enum has one member so its first value
// is the only value.
//
// The number is what the gate counted on THIS tree, read from its own failure
// message, and it has now been read four times on four different bases as this
// branch was rebased across the surface enum, the base branch comparison, the
// desktop block and the emulator seeding: 792, 795, 809 and 840. Not one of
// those was reached by adding anything to the one before it, and the last two
// bases each carried two other lanes' keys. A branch that added its own delta
// would have been wrong by the width of whatever landed while it waited.
//
// The shape cost three more constraints than the flat one this section was
// built as first, where source, workspace and var_files sat over a list of
// paths. That shape needed a cross field rule to hold it together, a workspace
// may be given only beside exactly one path, and per stack there is no such
// rule: three constraints for one less thing anybody has to know. The flat
// version's own note is worth keeping for the reason it gave, because it
// applies to whatever is added next: that rule fired only ABOVE one path, on
// purpose, because a rule that fired at one would have made the all fields
// base manifest impossible to build. That is the #315 failure from the other
// direction, not a value the fixture cannot invent but a fixture the rule
// cannot permit, and it is the thing to check before adding any cross field
// rule to a section the generator fills.
//
// Then 888. The chaos block landed: faults a rehearsal may inject and the
// durability proof run around one. 48 new constraints, counted from the schema
// rather than by adding to the previous number. 44 of them are the chaos block
// itself: type and additionalProperties on chaos, on a fault, and on
// crash_recovery; type on enabled and on faults, with the array's maxItems;
// the two required fields on a fault, name and kind; the fault's name with its
// type, pattern and two lengths; the kind and target enums with their types;
// the type and maxLength on process and on service; the type and pattern on
// after and on hold; the type, minimum and maximum on headroom_bytes and on
// max_fill_bytes; and inside crash_recovery, the type on enabled, the type,
// minimum and maximum on writers and on commits_before_fault, the
// synchronous_commit enum with its type, and recovery_timeout's type and
// pattern. The other 4 are the two new policy keys, chaos_failure and
// chaos_unverified, each a string with the same three level enum every other
// policy key carries. Every one comes back ENFORCED from the bounds pass.
//
// The tuning above gained a kind override and three or four prunes per base,
// which is the #315 failure being avoided rather than a gap. The generator
// fills every property it can, and a fault that carries BOTH a process and a
// fill cap, or a database target and a service name, is refused by the
// validator's cross field rules: the base manifest would be refused and every
// cell measured against it would say nothing. So each base pins a kind and
// prunes the parameters that belong to the other kinds, and the seed base
// takes disk_fill with a cap above its headroom so that the fill only bounds
// are still exercised on a base where they are legal.
//
// 791 is a count of the merged schema and not 743 plus 48. Counting the whole
// file again is the only version of this that survives a rebase: the terminal
// surface and the chaos block landed in parallel, and adding one lane's delta
// to the other lane's total would agree with itself whatever the file says.
// 888 comes from the GATE, which is the only source for it. This number has
// been wrong twice tonight from arithmetic that felt safe, because four lanes
// added a top level key each and every one of them counted a different tree.
// The gate was asked on the tree this rebase produced and said 888. Two
// independent routes then agreed with it rather than replacing it: walking the
// merged schema by hand also gives 888, and 888 less the 48 that are the chaos
// block and its two policy keys is 840, which is exactly the number main's own
// constant carries. A method that agrees with the gate whenever the gate is
// available, and is unavailable when it is not, is not a method, so the gate is
// the source and the other two are the check on it.
//
// Then 900. The `mobile` block: which application a workflow driving a phone
// is driven in. The desktop block's shape, one surface over, and it closes the
// same defect, which had shipped for iOS: the surface was accepted, the driver
// selected, and the runner refused every run for want of an identifier no
// manifest had a field for. Its own type and additionalProperties, the one
// required key, and the type and both lengths on each of id, app and device.
//
// ONE TUNING CHANGE, and it is the cross field kind again rather than a
// weakening. One manifest drives one surface, and a declared application no
// workflow drives is refused for both blocks, so a document holding both the
// desktop block and the mobile block can never be accepted. The emulate base
// now drives ios and prunes desktop, and the other three prune mobile, so each
// block is measured in a base that drives it. Desktop is still measured in the
// source base, where it always was. Read from this gate's own failure message
// on this tree, not added to 888.
//
// Then 911. A terminal workflow's `never`: what the program must not show at
// any point. The array's type and maxItems, and the type and both lengths on
// each entry. The tuning names an entry in every base, "rollback started",
// because the fixture's own filler could collide with the base's expectation
// or its typed input, and either collision is a manifest the cross field rules
// refuse, which would make every cell under it measure nothing. Read from this
// gate's own failure message on this tree, not added to 906.
// 919 is 915 plus the four constraints the eventual invariant fields add, a
// type and a maxLength on each of invariants[].wait and invariants[].timeout.
// Their values are pinned in every base as overrides, so the duration rules
// the validator applies are the ones the gate measures against.
//
// Then 926. The policy.coverage block adds seven: its type, its level (type and
// enum) and its minimum (type, minimum, maximum), on top of the 919 above.
//
// Then 927: load.during_agents adds one typed property, and its boolean type is
// the constraint the pass counts for it.
// Then 931. The network_delay fault adds delay and jitter, a type and a pattern
// on each: four. Its kind is in the existing enum, which is counted already. The
// delay and jitter are pruned from every base that pins another kind, because
// the validator refuses a delay on those, and measured in the topics base, which
// pins network_delay with durations the validator accepts, so a generated value
// cannot land outside the range the engine can apply and refuse the base.

// 967 is 931 plus the 37 the plain command block adds, less the one row
// services.minItems withdrew: the checks list, the check definition and its
// fields, and the check_failed policy key.
// 976 is 974 plus the unevaluated policy key, a string with an enum, which adds
// two constraints.
// 974 is 973 plus the record flag on an egress rule. It is a boolean, so it adds
// one type constraint. The seed and emulate bases prune it, because their modes
// refuse record.
//
// 998 is 976 plus 22: 20 in the ui block and its accepted findings, and the
// policy.ui key, a string with an enum. Every one comes back ENFORCED.
//
// 1000 is 998 plus policy.rolling_compatibility, a string with an enum. Both
// come back ENFORCED.
//
// 1001 is 1000 plus services.build.external, a boolean, and it is ENFORCED.
//
// 1005 is 1001 plus the four of a check's image: its type, both lengths and the
// pattern. The source base carries it, and prunes env and service, which cannot
// stand beside it.
// 1007 is that plus policy.service_crash, a string with an enum.
// The service args list adds four checks and services.optional one.
//
// 1018 is that plus 6: the type of an invariant's always and of its must_happen,
// and the policy keys must_happen and invariant_healed, a string with an enum
// each. always is pinned to false in every base, because the timeout pinned
// beside it contradicts it and the validator refuses the pair.
// The public URL flag adds a type. The create command adds a type and a length limit.
//
// 1025 is that plus auth.keep_sessions: an array, its length, and its strings with
// theirs. All four come back ENFORCED.
//
// 1060 is the map form of terminal_workflows[].nested_controls. It counts eleven: the
// type of the map, its smallest and largest size, both lengths of its key, and the type
// and both bounds of the list and of each label in it.
const wantConstraints = 1060

// wantExceptions is how many constraints schemabounds.go deliberately does not
// enforce. Every one is a published row that is wrong rather than a gap, and
// the goal is zero.
const wantExceptions = 0

// TestEverySchemaConstraintIsEnforced is the gate.
//
// For every constraint the published schema declares, it generates a manifest
// that violates exactly that one and requires the engine to refuse it, and to
// refuse it for that reason rather than for something the mutation disturbed
// by accident. It measures behaviour, never names, because enforcement moves:
// normalizeDatastores copies database.source_url_env onto the primary
// datastore's entry, so one check can keep the promise made about two fields,
// and a sweep pairing a schema field with a Go check by name would score one
// of them wrong in each direction.
func TestEverySchemaConstraintIsEnforced(t *testing.T) {
	verdicts, bases := measure(t)

	for _, b := range bases {
		require.Emptyf(t, b.err, "the generated base manifest %q is itself refused, so every cell measured against it says nothing:\n%s", b.spec.Name, b.err)
		require.Emptyf(t, b.unfilled, "no value could be generated for %v, so those fields carry no constraint anywhere in the corpus", b.unfilled)
	}

	// The exception list is the one escape hatch in this gate, so its size is
	// pinned too. Without this, quietly adding an entry would turn a broken
	// promise into a passing build, which is the shape of every check in this
	// repository that could not say no.
	require.Lenf(t, manifest.BoundsExceptionsForTest(), wantExceptions,
		"schemabounds.go now excuses %d constraints and this test was written against %d. "+
			"Adding one means the engine publishes a promise it will not keep, so argue for it "+
			"in the commit and change this number deliberately.",
		len(manifest.BoundsExceptionsForTest()), wantExceptions)

	require.Lenf(t, verdicts, wantConstraints,
		"schemas/manifest.v1.json declares %d constraints and this test was written against %d. "+
			"Adding one is fine: update wantConstraints. Removing one withdraws a row from the "+
			"published reference page, so say why in the commit.", len(verdicts), wantConstraints)

	var unenforced, elsewhere, unmeasured []string
	for _, v := range verdicts {
		switch v.status {
		case statusNot:
			unenforced = append(unenforced, v.c.id())
		case statusElsewhere:
			elsewhere = append(elsewhere, v.c.id()+" -> "+v.engine)
		case statusNoLook:
			unmeasured = append(unmeasured, v.c.id()+" ("+v.reason+")")
		}
	}

	require.Emptyf(t, unenforced,
		"the schema declares these and the engine accepts a manifest that breaks them, so they are "+
			"published to users as a promise and kept by nothing:\n  %s",
		strings.Join(unenforced, "\n  "))
	require.Emptyf(t, elsewhere,
		"these were refused, but for a path other than the one that was broken, so the refusal is "+
			"not evidence the constraint is kept:\n  %s", strings.Join(elsewhere, "\n  "))
	require.Emptyf(t, unmeasured,
		"these could not be measured at all, which is not a pass:\n  %s", strings.Join(unmeasured, "\n  "))
}

// TestTheEmbeddedSchemaIsThePublishedOne. The engine embeds a copy of
// schemas/manifest.v1.json because go:embed cannot reach outside the module.
// A copy that drifts would enforce yesterday's contract while the site
// published today's, which is the exact failure this whole file exists for,
// one level down.
func TestTheEmbeddedSchemaIsThePublishedOne(t *testing.T) {
	published, err := os.ReadFile(filepath.Join("..", "..", "..", "schemas", "manifest.v1.json"))
	require.NoError(t, err)
	embedded, err := os.ReadFile("manifest.v1.json")
	require.NoError(t, err)
	require.Equal(t, string(published), string(embedded),
		"engine/internal/manifest/manifest.v1.json is a generated copy and it is stale. Run 'just generate'.")
}
