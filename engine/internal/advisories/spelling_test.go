package advisories

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// The files in testdata/locks were written by the package managers themselves.
// Each of them has the package below, which has known vulnerabilities.
var realLocks = []struct {
	file, as string
	has      pkg
	respell  func(*rand.Rand, string) string
}{
	{"npm-v1", "package-lock.json", pkg{npm, "lodash", "4.17.10"}, respellJSON},
	{"npm-v2", "package-lock.json", pkg{npm, "lodash", "4.17.10"}, respellJSON},
	{"npm-v3", "package-lock.json", pkg{npm, "lodash", "4.17.10"}, respellJSON},
	{"yarn-1", "yarn.lock", pkg{npm, "lodash", "4.17.10"}, respellYarn},
	{"yarn-4", "yarn.lock", pkg{npm, "lodash", "4.17.10"}, respellYAML},
	{"pnpm-5", "pnpm-lock.yaml", pkg{npm, "lodash", "4.17.10"}, respellPnpm},
	{"pnpm-6", "pnpm-lock.yaml", pkg{npm, "lodash", "4.17.10"}, respellPnpm},
	{"pnpm-9", "pnpm-lock.yaml", pkg{npm, "lodash", "4.17.10"}, respellPnpm},
	{"poetry", "poetry.lock", pkg{pypi, "django", "4.2.1"}, respellTOML},
	{"uv", "uv.lock", pkg{pypi, "django", "4.2.1"}, respellTOML},
	{"pdm", "pdm.lock", pkg{pypi, "django", "4.2.1"}, respellTOML},
	{"pylock", "pylock.toml", pkg{pypi, "django", "4.2.1"}, respellTOML},
	{"pipenv", "Pipfile.lock", pkg{pypi, "django", "4.2.1"}, respellJSON},
	{"requirements", "requirements.txt", pkg{pypi, "django", "4.2.1"}, respellRequirements},
	{"gomod", "go.mod", pkg{golang, "golang.org/x/net", "v0.17.0"}, respellGoMod},
}

func realLock(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "locks", name))
	require.NoError(t, err)
	return string(raw)
}

func TestALockfileFromTheToolItselfIsReadWhole(t *testing.T) {
	t.Parallel()
	for _, l := range realLocks {
		c, err := parserFor(l.as)([]byte(realLock(t, l.file)))
		require.NoError(t, err, l.file)
		require.Contains(t, c.packages, l.has, l.file)
		require.Empty(t, c.foreign, l.file)
		require.Empty(t, c.loose, l.file)
		require.Empty(t, c.mismatched, l.file)
		require.Zero(t, unreadable(c.packages), l.file)
		if l.has.ecosystem == npm {
			require.Contains(t, c.packages, pkg{npm, "minimist", "1.2.0"}, "%s: the package behind an alias", l.file)
			require.Contains(t, c.packages, pkg{npm, "@babel/traverse", "7.23.0"}, l.file)
		}
	}
}

// Somebody who wants a vulnerable package past this check would write the
// lockfile in a way the package manager reads and this check does not. So each
// real lockfile is written again in many such ways. The answer may be the package
// or a refusal, and never silence. The refusals are counted, because a reader
// that refuses everything would pass too.
func TestNoSpellingOfALockfileReadsAsClean(t *testing.T) {
	t.Parallel()
	const rounds = 400
	for _, l := range realLocks {
		t.Run(l.file, func(t *testing.T) {
			t.Parallel()
			original := realLock(t, l.file)
			refused := 0
			for seed := range uint64(rounds) {
				spelled := l.respell(rand.New(rand.NewPCG(seed, 7)), original)
				c, err := parserFor(l.as)([]byte(spelled))
				if err != nil {
					refused++
					continue
				}
				if !slices.Contains(c.packages, l.has) {
					t.Fatalf("seed %d reads as clean:\n%.3000s", seed, around(spelled, l.has.name))
				}
			}
			require.Less(t, refused, rounds/10, "it refuses what the package manager reads")
		})
	}
}

func around(s, name string) string {
	i := max(strings.Index(strings.ToLower(s), name), 0)
	return fmt.Sprintf("%q", s[max(0, i-300):min(len(s), i+600)])
}

func one[T any](r *rand.Rand, of ...T) T { return of[r.IntN(len(of))] }

// jsonValue keeps the order of keys, and keys that come twice.
type jsonValue struct {
	keys   []string
	values []*jsonValue
	scalar any
	kind   json.Delim
}

func readJSON(d *json.Decoder) *jsonValue {
	tok, err := d.Token()
	if err != nil {
		panic(err)
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return &jsonValue{scalar: tok}
	}
	v := &jsonValue{kind: delim}
	for d.More() {
		if delim == '{' {
			k, _ := d.Token()
			v.keys = append(v.keys, k.(string))
		}
		v.values = append(v.values, readJSON(d))
	}
	_, _ = d.Token()
	return v
}

func respellJSON(r *rand.Rand, s string) string {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var b strings.Builder
	space := func() { b.WriteString(one(r, "", "", " ", "\n", "\t", "\r\n  ")) }
	text := func(s string) {
		b.WriteByte('"')
		for _, c := range s {
			if r.IntN(12) == 0 && c < 0x10000 {
				fmt.Fprintf(&b, one(r, `\u%04x`, `\u%04X`), c)
				continue
			}
			q, _ := json.Marshal(string(c))
			b.Write(q[1 : len(q)-1])
		}
		b.WriteByte('"')
	}
	var write func(v *jsonValue)
	write = func(v *jsonValue) {
		switch v.kind {
		case '{':
			b.WriteByte('{')
			order := r.Perm(len(v.keys))
			for n, i := range order {
				if n > 0 {
					b.WriteByte(',')
				}
				if r.IntN(6) == 0 {
					// The last of two equal keys counts, and one in another case never does.
					space()
					text(v.keys[i])
					b.WriteString(one(r, `:null,`, `:{"version":"99.0.0"},`, `:"99.0.0",`))
				}
				space()
				text(v.keys[i])
				space()
				b.WriteByte(':')
				space()
				write(v.values[i])
				if other := strings.ToUpper(v.keys[i]); r.IntN(6) == 0 && slices.Contains([]string{"version", "resolved", "name", "packages", "dependencies", "default"}, v.keys[i]) {
					b.WriteByte(',')
					text(other)
					b.WriteString(one(r, `:null`, `:"99.0.0"`, `:true`, `:{}`))
				}
				space()
			}
			b.WriteByte('}')
		case '[':
			b.WriteByte('[')
			for i, x := range v.values {
				if i > 0 {
					b.WriteByte(',')
				}
				write(x)
			}
			b.WriteByte(']')
		default:
			if s, ok := v.scalar.(string); ok {
				text(s)
				return
			}
			q, _ := json.Marshal(v.scalar)
			b.Write(q)
		}
	}
	write(readJSON(d))
	return b.String()
}

func respellYAML(r *rand.Rand, s string) string {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(s), &doc); err != nil {
		panic(err)
	}
	var walk func(n *yaml.Node, flow bool)
	walk = func(n *yaml.Node, flow bool) {
		switch n.Kind {
		case yaml.MappingNode:
			if !flow && r.IntN(5) == 0 && len(n.Content) < 40 {
				n.Style, flow = yaml.FlowStyle, true
			}
			for i := len(n.Content)/2 - 1; i > 0; i-- {
				j := r.IntN(i + 1)
				n.Content[2*i], n.Content[2*j] = n.Content[2*j], n.Content[2*i]
				n.Content[2*i+1], n.Content[2*j+1] = n.Content[2*j+1], n.Content[2*i+1]
			}
		case yaml.ScalarNode:
			if n.Tag == "!!str" {
				n.Style = one(r, n.Style, yaml.SingleQuotedStyle, yaml.DoubleQuotedStyle)
			}
			if !flow && r.IntN(10) == 0 {
				n.LineComment = "# lodash@1.0.0:"
			}
		}
		for _, c := range n.Content {
			walk(c, flow)
		}
	}
	walk(&doc, false)
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(one(r, 2, 4, 7))
	if err := e.Encode(&doc); err != nil {
		panic(err)
	}
	var was, is any
	if yaml.Unmarshal([]byte(s), &was) != nil || yaml.Unmarshal(b.Bytes(), &is) != nil || !reflect.DeepEqual(was, is) {
		return s
	}
	return one(r, "", "---\n", "# x\n") + b.String()
}

// respellPnpm puts the packages in any of several documents, as pnpm does with
// the packages it needs for itself.
func respellPnpm(r *rand.Rand, s string) string {
	other := "lockfileVersion: '9.0'\nimporters: {}\n"
	s = strings.TrimPrefix(respellYAML(r, s), "---\n")
	return one(r, s, other+"---\n"+s, s+"\n---\n"+other, "---\n"+other+"...\n---\n"+s)
}

func respellYarn(r *rand.Rand, s string) string {
	entries := strings.Split(strings.TrimSpace(s), "\n\n")
	head, entries := entries[0], entries[1:]
	r.Shuffle(len(entries), func(i, j int) { entries[i], entries[j] = entries[j], entries[i] })
	for i, e := range entries {
		lines := strings.Split(strings.TrimSpace(e), "\n")
		specs := strings.Split(strings.TrimSuffix(lines[0], ":"), ", ")
		for k, spec := range specs {
			spec = strings.Trim(spec, `"`)
			if r.IntN(2) == 0 || strings.ContainsAny(spec, " :@") && spec[0] == '@' || strings.Contains(spec, ":") {
				spec = `"` + spec + `"`
			}
			specs[k] = spec
		}
		lines[0] = strings.Join(specs, one(r, ", ", ",")) + ":"
		for k := 1; k < len(lines); k++ {
			if strings.HasPrefix(lines[k], "  version ") {
				lines[k] = one(r, lines[k], strings.Replace(lines[k], "version ", `"version" `, 1), strings.Replace(lines[k], "version ", "version   ", 1),
					strings.Replace(lines[k], "version ", "version: ", 1), lines[k]+" # 9.9.9", `  version "9.9.9"`+"\n"+lines[k])
			}
			if r.IntN(8) == 0 {
				lines[k] = "# " + `version "9.9.9"` + "\n" + lines[k]
			}
		}
		entries[i] = strings.Join(lines, "\n")
	}
	out := head + "\n\n" + strings.Join(entries, one(r, "\n", "\n\n", "\n\n\n")) + one(r, "", "\n")
	return one(r, out, strings.ReplaceAll(out, "\n", "\r\n"), "\ufeff"+out)
}

func respellTOML(r *rand.Rand, s string) string {
	var doc table
	if err := toml.Unmarshal([]byte(s), &doc); err != nil {
		panic(err)
	}
	text := func(s string) string {
		if !strings.ContainsAny(s, "'\n") && r.IntN(2) == 0 {
			return one(r, "'"+s+"'", "'''"+s+"'''")
		}
		var b strings.Builder
		for _, c := range s {
			if r.IntN(15) == 0 {
				fmt.Fprintf(&b, `\U%08x`, c)
				continue
			}
			q, _ := json.Marshal(string(c))
			b.Write(q[1 : len(q)-1])
		}
		return `"` + b.String() + `"`
	}
	key := func(s string) string {
		return one(r, text(s), text(s), func() string {
			if strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") == "" {
				return s
			}
			return text(s)
		}())
	}
	keys := func(t table) []string {
		out := make([]string, 0, len(t))
		for k := range t {
			out = append(out, k)
		}
		slices.Sort(out)
		r.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
		return out
	}
	single := func(s string) string { return strings.NewReplacer("'''", "'").Replace(s) }
	var inline func(v any) string
	inline = func(v any) string {
		switch v := v.(type) {
		case string:
			return text(v)
		case table:
			var parts []string
			for _, k := range keys(v) {
				parts = append(parts, single(key(k))+one(r, "=", " = ")+inline(v[k]))
			}
			return "{" + strings.Join(parts, one(r, ",", ", ")) + "}"
		case []any:
			var b strings.Builder
			for _, x := range v {
				b.WriteString(inline(x) + one(r, ",", ",\n", ", # x\n"))
			}
			return "[" + b.String() + "]"
		case fmt.Stringer:
			return v.String()
		}
		raw, _ := json.Marshal(v)
		return string(raw)
	}
	body := func(t table) string {
		var b strings.Builder
		for _, k := range keys(t) {
			b.WriteString(single(key(k)) + one(r, "=", " = ", "  =\t") + inline(t[k]) + one(r, "\n", " # name = \"x\"\n"))
		}
		return b.String()
	}
	name := "package"
	if doc[name] == nil {
		name = "packages"
	}
	list, _ := doc[name].([]any)
	delete(doc, name)
	var b strings.Builder
	if r.IntN(3) == 0 {
		b.WriteString(body(doc) + name + " = " + inline(list) + "\n")
	} else {
		b.WriteString(body(doc))
		for _, p := range list {
			b.WriteString(one(r, "[["+name+"]]", "[[ "+name+" ]]", "  [["+name+"]] # x", `[["`+name+`"]]`, "[['"+name+"']]") + "\n" + body(p.(table)))
		}
	}
	var was, is table
	if toml.Unmarshal([]byte(s), &was) != nil || toml.Unmarshal([]byte(b.String()), &is) != nil || !reflect.DeepEqual(was[name], is[name]) {
		return s
	}
	return one(r, b.String(), strings.ReplaceAll(b.String(), "\n", "\r\n"))
}

func respellRequirements(r *rand.Rand, s string) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if !strings.HasPrefix(line, "django==4.2.1") {
			out = append(out, line)
			continue
		}
		name := one(r, "django", "Django", "DJANGO")
		spec := one(r, "==4.2.1", " == 4.2.1", "===4.2.1", "==  4.2.1", " (==4.2.1)", "==4.2.1,>=4", "<5,==4.2.1", "[argon2]==4.2.1", " [argon2,bcrypt] ==4.2.1")
		tail := one(r, "", " ; python_version >= '3'", ";python_version>='3.10'", " --hash=sha256:aa", " \\\n    --hash=sha256:aa \\\n    --hash=sha256:bb")
		end := one(r, "", " # https://example.com/x", "  # why, see git+https://x", "\t#c")
		if strings.Contains(tail, "\n") {
			end = ""
		}
		before := one(r, "", "# a note \\\n", "  # a note \\\n", "# https://example.com \\\n", "other==1.0 # x\f", "# x\r", "# x\u2028", "other==1.0\v", "\\\n", "fine>=1\n")
		out = append(out, before+one(r, "", " ", "\t")+name+spec+tail+end)
	}
	return one(r, "", "\ufeff") + strings.Join(out, one(r, "\n", "\r\n"))
}

func respellGoMod(r *rand.Rand, s string) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "require golang.org/x/net v0.17.0" {
			out = append(out, line)
			continue
		}
		path := one(r, "golang.org/x/net", `"golang.org/x/net"`)
		version := one(r, "v0.17.0", `"v0.17.0"`)
		end := one(r, "", " // indirect", "\t// v9.9.9")
		out = append(out, one(r,
			"require "+path+" "+version+end,
			"\trequire\t"+path+"   "+version+end,
			"require (\n"+path+" "+version+end+"\n)",
			"require(\n\t// golang.org/x/net v9.9.9\n\t"+path+" "+version+end+"\n)",
			"require (\n\n\texample.com/y v1.0.0\n\t"+path+" "+version+end+"\n)",
		))
	}
	return strings.Join(out, one(r, "\n", "\r\n"))
}
