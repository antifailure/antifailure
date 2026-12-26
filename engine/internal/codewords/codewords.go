// Package codewords gathers the names and the short values a project's code writes.
//
// A name in a request can be data: a map from mail addresses, a customer in a
// path. The code tells the two apart, because a field it sends is a field it
// names. So only code is read, and of code only what is no text for people:
// comments, sentences, text between tags, data files and tests are where people
// are mentioned.
package codewords

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
	"github.com/antifailure/antifailure/engine/internal/modelcall"
)

const (
	maxFiles = 20000
	maxBytes = 1 << 20
	// maxNames and maxValues keep the lists small enough for the store that
	// carries them into a cluster. What is used most stays.
	maxNames  = 15000
	maxValues = 8000
	// aloneMost is how many different names one file may bring. A file with more is
	// a table that somebody generated, and a table can hold a people.
	aloneMost = 1000
	longest   = 40
)

// List is what the code writes.
type List struct {
	Names, Values []string
	// Skipped are files that brought too many names or say that they were
	// generated. A name that only they hold is hidden from the model.
	Skipped []string
}

type language struct {
	line, open, shut string
	// only cuts out the parts of a file that are code.
	only func(string) string
}

var languages = map[string]language{}

func init() {
	add := func(l language, ext string) {
		for _, e := range strings.Fields(ext) {
			languages[e] = l
		}
	}
	c := language{line: "//", open: "/*", shut: "*/"}
	add(c, ".ts .go .java .kt .kts .scala .rs .c .cc .cpp .h .cs .swift .dart .prisma .proto")
	c.only = withoutTextInTags
	add(c, ".js .jsx .tsx .mjs .cjs .mts .cts")
	c.only = component
	add(c, ".vue .svelte")
	c.only = func(s string) string { return withoutHeredocs(between(s, phpPart)) }
	add(c, ".php")
	hash := language{line: "#", only: withoutHeredocs}
	add(hash, ".py .rb .ex .exs .graphql .gql")
	hash.only = func(s string) string { return between(s, erbPart) }
	add(hash, ".erb .eex .heex")
	add(language{line: "--", open: "/*", shut: "*/", only: sqlNames}, ".sql")
	add(language{only: func(s string) string { return between(s, yamlKey) }}, ".yml .yaml")
	add(language{only: func(s string) string { return between(s, tomlKey) }}, ".toml")
}

var (
	// notCode are folders and files that hold made up people, other people's code,
	// or what was built from the project's own.
	notCode   = regexp.MustCompile(`(?i)(?:^|[._-])(?:tests?|specs?|__tests__|e2e|fixtures?|factory|factories|seeds?|seeders?|mocks?|stories|testdata|examples?|samples?|demo|data|node_modules|vendor|third_party|dist|build|out|target|coverage|locales?|i18n|translations?|lock|generated|gen|pb)(?:$|[._-])|package-lock|\.min\.|_pb2|(?i:test|tests|spec)\.(?:java|kt|cs|swift|php|scala)$`)
	generated = regexp.MustCompile(`(?i)code generated|@generated|do not edit|auto-?generated`)

	phpPart  = regexp.MustCompile(`(?s)<\?(?:php|=)(.*?)(?:\?>|$)`)
	erbPart  = regexp.MustCompile(`(?s)<%[=\-#]?(.*?)-?%>`)
	yamlKey  = regexp.MustCompile(`(?m)^[ \t]*(?:- +)*([A-Za-z_][\w.-]*)[ \t]*:(?:[ \t]|$)`)
	tomlKey  = regexp.MustCompile(`(?m)^[ \t]*\[*([A-Za-z_][\w.-]*)(?:[ \t]*=|\])`)
	script   = regexp.MustCompile(`(?is)<script[^>]*>(.*?)</script>`)
	mustache = regexp.MustCompile(`(?s)\{\{(.*?)\}\}`)
	curly    = regexp.MustCompile(`\{([^{}]*)\}`)
	inTag    = regexp.MustCompile(`<[A-Za-z][^<>]*>`)
	attrName = regexp.MustCompile(`\s[:@#]?([A-Za-z][\w-]*)=`)
	bound    = regexp.MustCompile(`\s(?::|@|v-)[\w.:-]+="([^"]*)"`)

	// afterTag is what stands between a tag's end and the next tag or expression,
	// and afterExpr what stands between an expression and a tag. That is text for
	// people. Code between two comparisons goes with it, which costs a few names.
	afterTag  = regexp.MustCompile(`([^=\-]>)[^<>{}]*([<{])`)
	afterExpr = regexp.MustCompile(`(\})[^<>{};=]*(</|<[A-Za-z]|\{)`)

	heredoc = regexp.MustCompile(`<<[~-]?["']?([A-Za-z_]\w*)["']?`)
	wordRow = regexp.MustCompile(`(?s)%[wWiIqQ]?(?:\[.*?\]|\(.*?\)|\{.*?\})`)

	copyRows  = regexp.MustCompile(`(?is)\bcopy\b[^;]*from\s+stdin\b.*?\n\\\.`)
	sqlText   = regexp.MustCompile(`(?s)'(?:[^']|'')*(?:'|$)`)
	sqlDollar = regexp.MustCompile(`(?s)\$(\w*)\$.*?\$\w*\$`)
)

func between(s string, part *regexp.Regexp) string {
	var b strings.Builder
	for _, m := range part.FindAllStringSubmatch(s, -1) {
		b.WriteString(m[1] + "\n")
	}
	return b.String()
}

// withoutTextInTags leaves out what a page shows: Meet Jane Doe.
func withoutTextInTags(s string) string {
	for range 2 {
		// Twice, because one match ends on the character the next begins with.
		s = afterTag.ReplaceAllString(s, "$1 $2")
		s = afterExpr.ReplaceAllString(s, "$1 $2")
	}
	return s
}

// component is a page's file: its script, the names of attributes, and expressions.
func component(s string) string {
	var b strings.Builder
	b.WriteString(withoutTextInTags(between(s, script)))
	rest := script.ReplaceAllString(s, "")
	for _, t := range inTag.FindAllString(rest, -1) {
		b.WriteString(between(t, attrName) + between(t, bound))
	}
	b.WriteString(between(rest, mustache) + between(rest, curly))
	return b.String()
}

func withoutHeredocs(s string) string {
	s = wordRow.ReplaceAllString(s, " ")
	for {
		m := heredoc.FindStringSubmatchIndex(s)
		if m == nil {
			return s
		}
		end := regexp.MustCompile(`(?m)^[ \t]*` + s[m[2]:m[3]] + `\b`).FindStringIndex(s[m[1]:])
		if end == nil {
			s = s[:m[0]] + " " + s[m[1]:]
			continue
		}
		s = s[:m[0]] + "\n" + s[m[1]+end[1]:]
	}
}

func sqlNames(s string) string {
	return sqlText.ReplaceAllString(sqlDollar.ReplaceAllString(copyRows.ReplaceAllString(s, " "), " "), " ")
}

// Gather reads the code below root. known are values that must not be on a list
// whatever the code says: secrets, and the names and passwords of the people that
// the environment signs in.
func Gather(root string, known []string) List {
	names, values := map[string]int{}, map[string]int{}
	var out List
	files := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // A file that cannot be read adds no names.
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || notCode.MatchString(name)) {
				return filepath.SkipDir
			}
			return nil
		}
		lang, code := languages[strings.ToLower(path.Ext(name))]
		if !code || !d.Type().IsRegular() || notCode.MatchString(name) {
			return nil
		}
		if files++; files > maxFiles {
			return filepath.SkipAll
		}
		if info, err := d.Info(); err != nil || info.Size() > maxBytes {
			return nil //nolint:nilerr // The same.
		}
		body, err := os.ReadFile(p) //nolint:gosec // The path came from walking the project's own tree.
		if err != nil {
			return nil //nolint:nilerr // The same.
		}
		text := string(body)
		one := found{map[string]int{}, map[string]int{}}
		// Each begun heredoc is looked for to the end of the file, so a file with very
		// many would take minutes.
		crowded := len(heredoc.FindAllStringIndex(text, aloneMost+1)) > aloneMost
		if lang.only != nil && !crowded {
			text = lang.only(text)
		}
		if !crowded {
			one.read(text, lang)
		}
		if crowded || len(one.names) > aloneMost || len(one.values) > aloneMost || generated.MatchString(string(body[:min(len(body), 1000)])) {
			if rel, err := filepath.Rel(root, p); err == nil {
				out.Skipped = append(out.Skipped, filepath.ToSlash(rel))
			}
			return nil
		}
		for n, c := range one.names {
			names[n] += c
		}
		for v, c := range one.values {
			values[v] += c
		}
		return nil
	})
	packs, err := mockpack.BuiltinJSON()
	if err == nil {
		for _, p := range packs {
			// A service's own library writes these, so a project may never spell
			// them, and they are ours and hold nobody's data.
			for _, m := range packPair.FindAllStringSubmatch(p, -1) {
				names[modelcall.Fold(m[1])]++
				if modelcall.IsValue(m[2]) {
					values[m[2]]++
				}
			}
		}
	}
	for _, k := range known {
		delete(names, modelcall.Fold(k))
		for v := range values {
			if strings.EqualFold(v, k) {
				delete(values, v)
			}
		}
	}
	out.Names, out.Values = most(names, maxNames), most(values, maxValues)
	return out
}

func most(count map[string]int, limit int) []string {
	all := make([]string, 0, len(count))
	for w := range count {
		all = append(all, w)
	}
	sort.Slice(all, func(i, j int) bool {
		if count[all[i]] != count[all[j]] {
			return count[all[i]] > count[all[j]]
		}
		return all[i] < all[j]
	})
	all = all[:min(len(all), limit)]
	slices.Sort(all)
	return all
}

var (
	packPair   = regexp.MustCompile(`"([A-Za-z_$][\w$.-]{0,60})"\s*:\s*(?:"([^"\\]*)")?`)
	identifier = regexp.MustCompile(`[A-Za-z_$][\w$]*`)
	fieldTag   = regexp.MustCompile(`\b[a-z]+:"([A-Za-z_][\w.-]*)`)
	// address is a text that is an address or a path of one. An import is none, and
	// neither is America/St_Thomas.
	address     = regexp.MustCompile(`^(?:https?://[^/\s]*|\$?\{[^{}]*\}|<[^<>]*>)?/[^\s]*$|^[a-z0-9_{}$:<>-]+(?:/[a-z0-9_{}$:<>.-]*)+$`)
	placeholder = regexp.MustCompile(`\$?\{[^{}]*\}|<[^<>]*>|\[[^\[\]]*\]|:[A-Za-z_]\w*`)
	pathName    = regexp.MustCompile(`^[A-Za-z_][\w.-]*$`)
	param       = regexp.MustCompile(`[?&]([A-Za-z_][\w-]*)=`)
	setter      = regexp.MustCompile(`(?i)(?:\.|->)(?:set|append|add|field|attach|header|setheader|addheader)\(\s*$`)
	graphql     = regexp.MustCompile(`(?s)^\s*(?:query|mutation|subscription|fragment)\b[^"]*\{`)
)

type found struct{ names, values map[string]int }

func (f found) name(n string) {
	if n = modelcall.Fold(n); n != "" && len(n) <= longest {
		f.names[n]++
	}
}

func (f found) identifiers(s string) {
	for _, id := range identifier.FindAllString(s, -1) {
		f.name(id)
	}
}

// read takes the names out of code. Comments are passed over.
func (f found) read(s string, l language) {
	start := 0
	for i := 0; i < len(s); {
		switch {
		case l.line != "" && strings.HasPrefix(s[i:], l.line):
			f.identifiers(s[start:i])
			for i < len(s) && s[i] != '\n' {
				i++
			}
			start = i
		case l.open != "" && strings.HasPrefix(s[i:], l.open):
			f.identifiers(s[start:i])
			end := strings.Index(s[i+len(l.open):], l.shut)
			if end < 0 {
				return
			}
			i += len(l.open) + end + len(l.shut)
			start = i
		case strings.HasPrefix(s[i:], `"""`) || strings.HasPrefix(s[i:], `'''`):
			f.identifiers(s[start:i])
			end := strings.Index(s[i+3:], s[i:i+3])
			if end < 0 {
				return
			}
			f.query(s[i+3 : i+3+end])
			i += 6 + end
			start = i
		case s[i] == '"' || s[i] == '\'' || s[i] == '`':
			f.identifiers(s[start:i])
			j := i + 1
			for j < len(s) && s[j] != s[i] && (s[j] != '\n' || s[i] == '`') {
				if s[j] == '\\' {
					j++
				}
				j++
			}
			if j < len(s) && s[j] == s[i] {
				f.text(s, i, j)
				j++
			}
			// An apostrophe in prose opens nothing: the line's end closes it.
			i = min(j, len(s))
			start = i
		default:
			i++
		}
	}
	f.identifiers(s[start:])
}

// text reads one text of the code, which stands from open to shut. As a name it
// counts when it is a key or the path of an address, and as a value when it is one
// word.
func (f found) text(s string, open, shut int) {
	text := s[open+1 : shut]
	before := strings.TrimRight(s[max(0, open-200):open], " \t\r\n")
	after := strings.TrimLeft(s[shut+1:min(len(s), shut+200)], " \t\r\n")
	if modelcall.IsValue(text) || pathName.MatchString(text) {
		subscript := strings.HasSuffix(before, "[") && len(before) > 1 && strings.HasPrefix(after, "]") &&
			(identifier.MatchString(before[len(before)-2:len(before)-1]) || strings.ContainsRune(")]?.", rune(before[len(before)-2])))
		if strings.HasPrefix(after, ":") || strings.HasPrefix(after, "=>") || subscript ||
			(strings.HasPrefix(after, ",") && setter.MatchString(before)) {
			f.name(text)
		}
		if !listed(text, before, after) {
			f.values[text]++
		}
		return
	}
	if strings.Contains(text, ",") && !strings.ContainsAny(text, " \t\n") && !listed(text, before, after) {
		for _, v := range strings.Split(text, ",") {
			if modelcall.IsValue(v) {
				f.values[v]++
			}
		}
	}
	for _, m := range fieldTag.FindAllStringSubmatch(text, -1) {
		f.name(m[1])
	}
	if address.MatchString(text) {
		p, _, _ := strings.Cut(text, "?")
		if _, rest, ok := strings.Cut(p, "://"); ok {
			_, p, _ = strings.Cut(rest, "/")
		}
		for _, piece := range strings.Split(placeholder.ReplaceAllString(p, ""), "/") {
			if pathName.MatchString(piece) {
				f.name(piece)
			}
		}
		for _, m := range param.FindAllStringSubmatch(text, -1) {
			f.name(m[1])
		}
	}
	f.query(text)
}

// query reads a GraphQL document, which code writes as one text.
func (f found) query(text string) {
	if graphql.MatchString(text) {
		inner := found{f.names, map[string]int{}}
		inner.read(text, language{line: "#"})
	}
}

// listed says that a text with a capital stands in a list, as in ["Ann", "Bo"].
// That is data somebody wrote into the code.
func listed(text, before, after string) bool {
	return text[0] >= 'A' && text[0] <= 'Z' && before != "" && strings.ContainsRune("[,{(", rune(before[len(before)-1])) &&
		after != "" && strings.ContainsRune(",]})", rune(after[0])) && (before[len(before)-1] != '(' || after[0] == ',')
}
