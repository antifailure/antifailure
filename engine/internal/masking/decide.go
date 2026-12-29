package masking

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/privatefs"
)

// maxWhyRunes is the longest reason a decision may carry. A rule's why is
// printed by af mask plan and read in a file, so a paragraph belongs in a
// document, not in the rule that points at it.
const maxWhyRunes = 400

// decideHeader opens a masking file that af mask decide creates. It says what
// the file is without claiming af mask init wrote it.
const decideHeader = `# Masking rules. https://antifailure.dev/docs/concepts/masking
#
# Each rule says why. Edit freely, and 'af mask plan' shows the result column
# by column. A column no rule names is emptied by default and listed by the
# plan, so this file cannot go stale silently.
#
# Numbers, times and identifiers are not listed: nothing is done to them.

rules:
`

// decideMu serialises the read, change and write of the masking file within
// this process. Two decides in one process therefore both land: the second
// reads the first one's result. Two separate processes are not serialised, so
// the later rename wins and the earlier decision is lost. The rename itself is
// atomic, so the file is never half written by either.
var decideMu sync.Mutex

// DecideRule records one decision in the masking file at path.
//
// The rule replaces the existing rule for the same table and column, in the
// same position, or becomes the first one when there is none or when it would
// lose there. Every other rule, every comment and the order of the file are
// kept as parsed. Formatting of the
// untouched rules may be normalised, because the file is rewritten through
// yaml.v3's node tree, which keeps the content and the comments but not the
// exact whitespace.
//
// A file that does not parse is refused and left as it is, so a hand edit that
// is half finished is never overwritten by a decision.
func DecideRule(path string, r Rule) (replaced bool, err error) {
	if err := checkDecision(r); err != nil {
		return false, err
	}
	decideMu.Lock()
	defer decideMu.Unlock()

	body, mode, err := readDecisionFile(path)
	if err != nil {
		return false, err
	}
	doc, err := parseDecisionDocument(path, body)
	if err != nil {
		return false, err
	}
	rules, err := rulesSequence(doc)
	if err != nil {
		return false, fmt.Errorf("masking: %s: %w", path, err)
	}
	replaced = placeDecision(rules, r)

	out, err := encodeDecisionDocument(doc)
	if err != nil {
		return false, fmt.Errorf("masking: write %s: %w", path, err)
	}
	if err := writeFileAtomic(path, out, mode); err != nil {
		return false, err
	}
	return replaced, nil
}

// checkDecision refuses a rule that a decision cannot hold. Each message names
// the field and the rule, never a value the file holds.
func checkDecision(r Rule) error {
	if r.Table == "" || r.Column == "" {
		return errors.New("masking: a decision names one table and one column")
	}
	if strings.ContainsAny(r.Table, "*") || strings.ContainsAny(r.Column, "*") {
		return errors.New("masking: a decision names one column, so the table and column cannot hold *")
	}
	if r.Type != "" {
		return errors.New("masking: a decision names a column, not a type; type rules are written in the file")
	}
	if _, ok := Lookup(r.Transform); !ok {
		return fmt.Errorf("masking: the transform %q does not exist", r.Transform)
	}
	why := strings.TrimSpace(r.Why)
	if why == "" {
		return errors.New("masking: a decision needs a reason")
	}
	if utf8.RuneCountInString(why) > maxWhyRunes {
		return fmt.Errorf("masking: the reason is longer than %d characters", maxWhyRunes)
	}
	for _, s := range []string{r.Table, r.Column, r.Transform, r.Link, why} {
		if strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return errors.New("masking: a decision cannot hold control characters")
		}
	}
	return nil
}

// readDecisionFile returns the file's bytes and mode. A missing file is not an
// error: it is created with the header and a rules list, at mode 0644.
func readDecisionFile(path string) ([]byte, os.FileMode, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return []byte(decideHeader), 0o644, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("masking: read %s: %w", path, err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, fmt.Errorf("masking: read %s: %w", path, err)
	}
	return body, info.Mode().Perm(), nil
}

// parseDecisionDocument parses the file into a node tree. The error names the
// path and the yaml error, which is what a person needs to find the line.
func parseDecisionDocument(path string, body []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("masking: %s does not parse, so nothing was written: %w", path, err)
	}
	if doc.Kind != yaml.DocumentNode {
		return parseDecisionDocument(path, append(body, "\nrules:\n"...)) // only comments, which stay
	}
	if len(doc.Content) == 0 || isNullNode(doc.Content[0]) {
		root := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		doc.Content = []*yaml.Node{root}
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("masking: %s is not a mapping with a rules list, so nothing was written", path)
	}
	return &doc, nil
}

// rulesSequence returns the top level rules list, creating it when the file
// has none and refusing when the key holds something other than a list.
func rulesSequence(doc *yaml.Node) (*yaml.Node, error) {
	root := doc.Content[0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "rules" {
			continue
		}
		v := root.Content[i+1]
		if isNullNode(v) {
			seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			root.Content[i+1] = seq
			return seq, nil
		}
		if v.Kind != yaml.SequenceNode {
			return nil, errors.New("the rules key is not a list, so nothing was written")
		}
		return v, nil
	}
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	root.Content = append(root.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "rules"}, seq)
	return seq, nil
}

// placeDecision puts the decision where it wins: in place of the rule for the same table
// and column, or first when there is none or when a rule above that one is as specific. A
// comment written above the old item is kept above the new one, because it usually explains
// the rule and not the value.
//
// A rule that names a type beats one that does not. The file does not say which type the
// column has, so the decision stands without a type and once more with each such type.
func placeDecision(rules *yaml.Node, r Rule) (replaced bool) {
	schema, name, _ := strings.Cut(r.Table, ".")
	score := func(rule Rule) int {
		if rule.compile() != nil {
			return 0 // The whole file is refused when it is read.
		}
		n, _ := rule.matches(Table{Schema: schema, Name: name}, ColumnInfo{Name: r.Column, Type: rule.Type})
		return n
	}
	at, loses, comment, types, rest := 0, false, "", []string{""}, []*yaml.Node(nil)
	for _, existing := range rules.Content {
		if mappingValue(existing, "table") == r.Table && mappingValue(existing, "column") == r.Column {
			if !replaced && !loses {
				at = len(rest)
			}
			replaced, comment = true, cmp.Or(comment, existing.HeadComment)
			if mappingValue(existing, "keep_keys") == "true" && inPlace(r.Transform) {
				r.KeepKeys = true // a decision about the values says nothing about the keys
			}
			continue
		}
		var other Rule
		if existing.Decode(&other) == nil && score(other) >= score(Rule{Table: r.Table, Column: r.Column, Transform: PreserveTransform}) {
			loses = true
			if !slices.Contains(types, other.Type) {
				types = append(types, other.Type)
			}
		}
		rest = append(rest, existing)
	}
	var decided []*yaml.Node
	for _, r.Type = range types {
		decided = append(decided, decisionNode(r))
	}
	decided[0].HeadComment = comment
	rules.Content = slices.Insert(rest, at, decided...)
	return replaced
}

// mappingValue returns the scalar under key in a mapping node, or "" when the
// key is absent or not a scalar.
func mappingValue(m *yaml.Node, key string) string {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key && m.Content[i+1].Kind == yaml.ScalarNode {
			return m.Content[i+1].Value
		}
	}
	return ""
}

// decisionNode builds one rule as a mapping in the order the file reads:
// table, column, type, transform, link, why, satisfies_checks, keep_keys. The strings a person
// wrote are double quoted, and a transform is quoted only when it holds
// characters a plain scalar cannot carry, the same rule RulesFile follows.
func decisionNode(r Rule) *yaml.Node {
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	add := func(key, value string, style yaml.Style) {
		m.Content = append(m.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value, Style: style})
	}
	transformStyle := yaml.Style(0)
	if needsTransformQuotes(r.Transform) {
		transformStyle = yaml.DoubleQuotedStyle
	}
	add("table", r.Table, yaml.DoubleQuotedStyle)
	add("column", r.Column, yaml.DoubleQuotedStyle)
	if r.Type != "" {
		add("type", r.Type, 0)
	}
	add("transform", r.Transform, transformStyle)
	if r.Link != "" {
		add("link", r.Link, yaml.DoubleQuotedStyle)
	}
	add("why", strings.TrimSpace(r.Why), yaml.DoubleQuotedStyle)
	if r.SatisfiesChecks {
		addTrue(m, "satisfies_checks")
	}
	if r.KeepKeys {
		addTrue(m, "keep_keys")
	}
	return m
}

func addTrue(m *yaml.Node, key string) {
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
}

// encodeDecisionDocument renders the tree with the two space indent the rules
// file uses, and checks that the result reads back as the struct the engine
// loads, before anything is written over the old file.
func encodeDecisionDocument(doc *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	var check struct {
		Rules []Rule `yaml:"rules"`
	}
	if err := yaml.Unmarshal(buf.Bytes(), &check); err != nil {
		return nil, fmt.Errorf("the result does not read back: %w", err)
	}
	return buf.Bytes(), nil
}

// isNullNode reports whether a node is an absent or null value.
func isNullNode(n *yaml.Node) bool {
	return n == nil || (n.Kind == yaml.ScalarNode && n.Tag == "!!null")
}

// writeFileAtomic writes through a temporary file in the same directory, so a
// reader sees the old bytes or the new ones and never a partial file. The file
// is synced before the rename so a crash cannot leave a renamed empty file.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("masking: create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".af-masking-*.tmp")
	if err != nil {
		return fmt.Errorf("masking: create a temporary file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("masking: write the temporary file for %s: %w", path, err)
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("masking: set the mode of %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("masking: sync %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("masking: close the temporary file for %s: %w", path, err)
	}
	if err := privatefs.Replace(tmpName, path); err != nil {
		return fmt.Errorf("masking: replace %s: %w", path, err)
	}
	return nil
}
