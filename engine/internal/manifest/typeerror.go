package manifest

import (
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// typeErrorPattern matches the decoder's wording for a value of the wrong
// type, for example "line 12: cannot unmarshal !!str `3000` into int". A list
// or a block of keys carries no value: "cannot unmarshal !!seq into int".
var typeErrorPattern = regexp.MustCompile("^line ([0-9]+): cannot unmarshal (!![a-z]+)(?: `(.*)`)? into (.+)$")

// maxShownValue bounds what a problem repeats back. It is the longest value the
// decoder itself printed in full; past it the decoder printed seven characters,
// so a problem never repeats more of a value than the decoder's wording did. A
// quoted port or a word in a count is shorter than this, and a value past it,
// such as a password pasted under the wrong key, is described by its type.
const maxShownValue = 10

// secretLikeWords are path segments whose values are never repeated in a
// problem. The type the key takes is still named, which is all the fix needs.
var secretLikeWords = []string{
	"env", "secret", "token", "password", "passwd", "credential", "key",
	"cookie", "header", "session", "private", "cert", "url", "dsn", "conn",
	"value", "args",
}

type typeMismatch struct {
	line   int
	tag    string // the decoder's short tag, for example !!str
	shown  string // the value as the decoder printed it, possibly cut short
	goType string // the Go type the decoder wanted, for example int
}

func parseTypeError(msg string) (typeMismatch, bool) {
	m := typeErrorPattern.FindStringSubmatch(msg)
	if m == nil {
		return typeMismatch{}, false
	}
	line, err := strconv.Atoi(m[1])
	if err != nil {
		return typeMismatch{}, false
	}
	return typeMismatch{line: line, tag: m[2], shown: m[3], goType: m[4]}, true
}

// typeProblem rewrites a decoder type error as a problem that names the key,
// says what was written and what the key takes. It reports false when the
// error is not a type error or the key cannot be found, and the caller keeps
// the decoder's wording.
//
// Nothing is loosened here: a quoted number is still refused. Only the words
// change, from YAML tags and Go types to what the reader wrote and needs.
func typeProblem(msg string, doc *yaml.Node, used map[*yaml.Node]bool) (Problem, bool) {
	tm, ok := parseTypeError(msg)
	if !ok {
		return Problem{}, false
	}
	got := tagNoun(tm.tag)
	if got == "" {
		return Problem{}, false
	}
	f, ok := findMismatch(doc, tm, used)
	if !ok {
		return Problem{}, false
	}
	wants := typeNoun(f.typ)
	if wants == "" {
		return Problem{}, false
	}
	used[f.node] = true
	p := Problem{Line: tm.line, Column: f.node.Column, Path: f.path}
	if !showable(f.path, f.node) {
		p.Message = fmt.Sprintf("The value is %s, and this key takes %s.", got, wants)
		return p, true
	}
	shown := f.node.Value
	if tm.tag == "!!str" {
		shown = strconv.Quote(shown)
	}
	p.Message = fmt.Sprintf("%s is %s, and this key takes %s.", shown, got, wants)
	if tm.tag == "!!str" && parsesAs(f.node.Value, f.typ) {
		if f.key != "" {
			p.Hint = fmt.Sprintf("Write it without quotes: %s: %s", f.key, f.node.Value)
		} else {
			p.Hint = "Write it without quotes."
		}
	}
	return p, true
}

type mismatch struct {
	node *yaml.Node
	path string
	key  string // the mapping key the value sits under, empty for a list item
	typ  reflect.Type
}

// findMismatch walks the document and the manifest's types together, and
// returns the node the decoder refused. A node matches when it is on the
// reported line, carries the reported tag and value, and sits where the
// manifest wants the reported type, which tells apart two keys on one line.
func findMismatch(doc *yaml.Node, tm typeMismatch, used map[*yaml.Node]bool) (mismatch, bool) {
	var found mismatch
	var ok bool
	budget := maxNodes
	var walk func(n *yaml.Node, t reflect.Type, path, key string)
	walk = func(n *yaml.Node, t reflect.Type, path, key string) {
		if ok || n == nil || t == nil || budget <= 0 {
			return
		}
		budget--
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if n.Line == tm.line && !used[n] && n.ShortTag() == tm.tag &&
			t.String() == tm.goType && valueMatches(n, tm) {
			found, ok = mismatch{node: n, path: path, key: key, typ: t}, true
			return
		}
		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				k := n.Content[i].Value
				if ct := childType(t, k); ct != nil {
					walk(n.Content[i+1], ct, joinPath(path, k), k)
				}
			}
		case yaml.SequenceNode:
			if t.Kind() != reflect.Slice && t.Kind() != reflect.Array {
				return
			}
			for i, c := range n.Content {
				walk(c, t.Elem(), fmt.Sprintf("%s[%d]", path, i), "")
			}
		}
	}
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	walk(root, reflect.TypeOf(schema.Manifest{}), "", "")
	return found, ok
}

// childType is the type a mapping key decodes into, or nil when the key is
// not one the type has.
func childType(t reflect.Type, key string) reflect.Type {
	switch t.Kind() {
	case reflect.Map:
		return t.Elem()
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
			if name == "-" {
				continue
			}
			if name == "" {
				name = strings.ToLower(f.Name)
			}
			if name == key {
				return f.Type
			}
		}
	}
	return nil
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// valueMatches compares a node with the value the decoder printed, which it
// cuts to seven characters and an ellipsis past ten.
func valueMatches(n *yaml.Node, tm typeMismatch) bool {
	if tm.tag == "!!seq" || tm.tag == "!!map" {
		return true
	}
	if len(n.Value) > 10 && strings.HasSuffix(tm.shown, "...") {
		return strings.HasPrefix(n.Value, strings.TrimSuffix(tm.shown, "..."))
	}
	return n.Value == tm.shown
}

// showable says whether a value may be repeated back. Only a short single
// line scalar under a key that is not secret-like is; anything else is
// described by its type alone.
func showable(path string, n *yaml.Node) bool {
	if n.Kind != yaml.ScalarNode || len(n.Value) > maxShownValue ||
		strings.ContainsAny(n.Value, "\r\n") {
		return false
	}
	lower := strings.ToLower(path)
	for _, w := range secretLikeWords {
		if strings.Contains(lower, w) {
			return false
		}
	}
	return true
}

// parsesAs says whether a quoted value would be accepted without its quotes,
// which is when "write it without quotes" is the whole fix. The plain form
// must also mean the number that was written: YAML reads a plain 010 as
// eight, so "010" is not offered that hint.
func parsesAs(v string, t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if t == reflect.TypeOf(time.Duration(0)) {
			return false
		}
		n, err := strconv.ParseInt(v, 10, 64)
		return err == nil && plainMeans(v, float64(n))
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(v, 64)
		return err == nil && plainMeans(v, f)
	case reflect.Bool:
		return v == "true" || v == "false"
	}
	return false
}

// plainMeans says whether v, written without quotes, is read by YAML as the
// number want.
func plainMeans(v string, want float64) bool {
	var got float64
	if err := yaml.Unmarshal([]byte(v), &got); err != nil {
		return false
	}
	return got == want
}

// tagNoun names what a YAML tag is in plain words.
func tagNoun(tag string) string {
	switch tag {
	case "!!str":
		return "text"
	case "!!int":
		return "a whole number"
	case "!!float":
		return "a number"
	case "!!bool":
		return "a true or false value"
	case "!!seq":
		return "a list"
	case "!!map":
		return "a block of keys"
	case "!!timestamp":
		return "a date"
	}
	return ""
}

// typeNoun names what a manifest key takes in plain words.
func typeNoun(t reflect.Type) string {
	if t == reflect.TypeOf(time.Duration(0)) {
		return "a duration, for example 30s"
	}
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "a whole number"
	case reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.Bool:
		return "true or false"
	case reflect.String:
		return "text"
	case reflect.Slice, reflect.Array:
		return "a list"
	case reflect.Map, reflect.Struct:
		return "a block of keys"
	}
	return ""
}
