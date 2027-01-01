package supply_test

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The same bad source, spelled at random in ways that pip, uv, poetry and
// pipenv still install. Each time there has to be a finding or the word that
// the file was not read. AF_SPELLINGS names a folder to write the samples to,
// for running them through the real tools.
func TestSpelling_ABadSourceIsNeverPassedOverInSilence(t *testing.T) {
	t.Parallel()
	const rounds = 3000
	dump := os.Getenv("AF_SPELLINGS")
	for file, spell := range map[string]func(*rand.Rand) string{
		"requirements.txt": spellRequirements,
		"pyproject.toml":   spellPyproject,
		"uv.lock":          spellUvLock,
		"poetry.lock":      spellPoetryLock,
		"Pipfile":          spellPipfile,
		"Pipfile.lock":     spellPipfileLock,
	} {
		read := 0
		for seed := range int64(rounds) {
			body := spell(rand.New(rand.NewSource(seed)))
			detail, err := compare(t, file, nil, repo{file: body})
			require.True(t, detail != "" || err != nil, "%s, seed %d, says nothing about:\n%q", file, seed, body)
			if detail != "" {
				read++
				require.Contains(t, detail, "evil.example", "%s, seed %d:\n%q", file, seed, body)
			}
			if dump != "" && seed < 300 {
				require.NoError(t, os.WriteFile(filepath.Join(dump, fmt.Sprintf("%03d-%s", seed, file)), []byte(body), 0o600))
			}
		}
		require.Greater(t, read, rounds*8/10, "%s: a file that is hardly ever read hides nothing and helps nobody", file)
	}
}

func pick(r *rand.Rand, of ...string) string { return of[r.Intn(len(of))] }

func randomCase(r *rand.Rand, s string) string {
	return strings.Map(func(c rune) rune {
		if r.Intn(3) == 0 {
			return []rune(strings.ToUpper(string(c)))[0]
		}
		return c
	}, s)
}

func spellRequirements(r *rand.Rand) string {
	const at = "evil.example/x"
	scheme := pick(r, "https", "http", randomCase(r, "https"))
	link := scheme + "://" + pick(r, "", "u:p@", "tok@") + at
	quote := pick(r, "", "", "'", `"`)
	var line string
	option := func(names ...string) string {
		name := pick(r, names...)
		sep := pick(r, " ", "  ")
		if strings.HasPrefix(name, "--") {
			sep = pick(r, " ", "=", "   ")
		} else if quote == "" {
			sep = pick(r, "", " ")
		}
		return name + sep + quote + link + quote
	}
	switch r.Intn(7) {
	case 0:
		line = pick(r, "", "--pre ") + option("-i", "--index-url", "--index", "--ind", "--pypi-url", "--py")
	case 1:
		line = option("--extra-index-url", "--extra", "--ext", "--e"+"xtra-index")
	case 2:
		line = option("-f", "--find-links", "--find", "--f")
	case 3:
		line = randomCase(r, "git") + "+" + link + pick(r, "", "@main", "@main#egg=x", "#subdirectory=a")
	case 4:
		line = pick(r, "-e ", "-e", "--editable ", "--editable=", "--edit ") + quote + "git+" + link + "#egg=x" + quote
	case 5:
		line = "leftpad" + pick(r, "", "[a]", " [a,b]") + pick(r, "@", " @ ", " @", "@ ") + pick(r, "git+", "") + link + "/x.zip"
	case 6:
		line = link + "/x-1.0.tar.gz"
	}
	if r.Intn(3) == 0 && !strings.HasPrefix(line, "-") {
		line += pick(r, " ; python_version > '3'", " ;python_version>'3'")
	}
	line = pick(r, "", " ", "\t", "   ") + line + pick(r, "", " ", "  # a comment", "\t#c", ` # ends with a slash \`)
	// A line can be continued at any place, also inside a word.
	for range r.Intn(4) {
		i := 1 + r.Intn(len(line)-1)
		if line[i-1] == '\\' || strings.HasPrefix(strings.TrimSpace(line[i:]), "#") || line[i] == '\\' || strings.Contains(line[:i], "#c") || strings.Contains(line[:i], "# ") {
			continue
		}
		line = line[:i] + `\` + "\n" + line[i:]
	}
	ends := []string{"\n", "\r\n", "\r", "\f", "\v", "\x1c", "\x1d", "\x1e", "\u0085", "\u2028", "\u2029"}
	end := func() string { return pick(r, ends...) }
	line = strings.ReplaceAll(line, "\n", end())
	var out strings.Builder
	out.WriteString(pick(r, "", "", "\ufeff", "# coding: utf-8\n"))
	for range r.Intn(4) {
		out.WriteString(pick(r, "flask==3.1", "# note", `# note \`, "", "  ", "flask>=3 # x", "--pre", `flask==3.1 --hash=sha256:aa`) + end())
	}
	out.WriteString(line + end())
	for range r.Intn(3) {
		out.WriteString(pick(r, "flask==3.1", "# note", "") + end())
	}
	return out.String()
}

// tomlText is a string in one of the ways TOML has to write it.
func tomlText(r *rand.Rand, s string) string {
	escaped := func() string {
		var b strings.Builder
		for _, c := range s {
			switch r.Intn(6) {
			case 0:
				fmt.Fprintf(&b, `\u%04x`, c)
			case 1:
				fmt.Fprintf(&b, `\U%08X`, c)
			default:
				b.WriteRune(c)
			}
		}
		return b.String()
	}
	switch r.Intn(5) {
	case 0:
		return "'" + s + "'"
	case 1:
		return `"` + escaped() + `"`
	case 2:
		return "'''" + s + "'''"
	case 3:
		i := r.Intn(len(s))
		return `"""` + s[:i] + "\\\n   " + s[i:] + `"""`
	}
	return `"` + s + `"`
}

func tomlKey(r *rand.Rand, k string) string {
	return pick(r, k, k, `"`+k+`"`, "'"+k+"'", fmt.Sprintf(`"\u%04x%s"`, k[0], k[1:]))
}

func tomlPath(r *rand.Rand, keys ...string) string {
	var out []string
	for _, k := range keys {
		out = append(out, tomlKey(r, k))
	}
	return strings.Join(out, pick(r, ".", " . ", ". "))
}

// tomlPut writes one value at a path, as a table, a dotted key or an inline
// table.
func tomlPut(r *rand.Rand, value string, keys ...string) string {
	eq := pick(r, "=", " = ", "\t=  ")
	last := len(keys) - 1
	switch r.Intn(3) {
	case 0:
		return pick(r, "[", "[ ", " [") + tomlPath(r, keys[:last]...) + "]" + pick(r, "", " # note") + "\n" + tomlPath(r, keys[last]) + eq + value + pick(r, "", " # git") + "\n"
	case 1:
		return tomlPath(r, keys...) + eq + value + "\n"
	}
	cut := 1 + r.Intn(last)
	return tomlPath(r, keys[:cut]...) + eq + "{ " + tomlPath(r, keys[cut:]...) + eq + value + " }\n"
}

func tomlList(r *rand.Rand, items ...string) string {
	gap := pick(r, " ", "\n  ", "\n  # note\n  ")
	return "[" + gap + strings.Join(items, ","+gap) + pick(r, "", ",") + gap + "]"
}

const evil = "https://evil.example/x"

func spellPyproject(r *rand.Rand) string {
	req := pick(r, "leftpad @ ", "leftpad@", "leftpad[a] @ ") + pick(r, "git+"+evil, evil+"/x.zip") + pick(r, "", " ; python_version > '3'")
	req = strings.ReplaceAll(req, "'", pick(r, `"`, "'"))
	text := func(s string) string {
		if strings.ContainsAny(s, `"'`) {
			return "'''" + s + "'''"
		}
		return tomlText(r, s)
	}
	list := tomlList(r, `"flask>=3"`, text(req), "'attrs'")
	key := pick(r, "git", "url")
	table := "{" + tomlKey(r, key) + " = " + tomlText(r, evil) + pick(r, "", ", rev = 'abc'") + "}"
	switch r.Intn(8) {
	case 0:
		return tomlPut(r, list, "project", "dependencies")
	case 1:
		return tomlPut(r, list, "project", "optional-dependencies", "test")
	case 2:
		return tomlPut(r, list, "dependency-groups", "dev")
	case 3:
		return tomlPut(r, list, "build-system", "requires")
	case 4:
		return tomlPut(r, table, "tool", "poetry", pick(r, "dependencies", "dev-dependencies"), "leftpad")
	case 5:
		return tomlPut(r, table, "tool", "poetry", "group", "dev", "dependencies", "leftpad")
	case 6:
		return tomlPut(r, pick(r, table, "["+table+"]"), "tool", "uv", "sources", "leftpad")
	}
	return "[[" + tomlPath(r, "tool", "uv", "index") + "]]\n" + tomlKey(r, "url") + " = " + tomlText(r, evil) + "\n"
}

func spellUvLock(r *rand.Rand) string {
	head := "version = 1\n[[" + tomlKey(r, "package") + "]]\nname = 'leftpad'\nversion = '1'\n"
	key := pick(r, "git", "url", "registry")
	switch r.Intn(3) {
	case 0:
		return head + tomlKey(r, "source") + " = {" + tomlKey(r, key) + " = " + tomlText(r, evil) + "}\n"
	case 1:
		return head + tomlPath(r, "source", key) + " = " + tomlText(r, evil) + "\n"
	}
	return head + "source = { registry = 'https://pypi.org/simple' }\n" + tomlKey(r, "wheels") + " = " +
		tomlList(r, "{ url = 'https://files.pythonhosted.org/a.whl' }", "{"+tomlKey(r, "url")+" = "+tomlText(r, evil+"/a.whl")+"}") + "\n"
}

func spellPoetryLock(r *rand.Rand) string {
	return "[[package]]\nname = 'leftpad'\nversion = '1'\n" + pick(r, "", "\n# note\n") + "[" + tomlPath(r, "package", "source") + "]\n" +
		tomlKey(r, "url") + " = " + tomlText(r, evil) + "\n" + tomlKey(r, "type") + " = " + tomlText(r, pick(r, "git", "url", "legacy")) + "\n"
}

func spellPipfile(r *rand.Rand) string {
	if r.Intn(4) == 0 {
		return "[[" + tomlKey(r, "source") + "]]\n" + tomlKey(r, "url") + " = " + tomlText(r, evil) + "\n"
	}
	return tomlPut(r, "{"+tomlKey(r, pick(r, "git", "file"))+" = "+tomlText(r, evil)+"}", pick(r, "packages", "dev-packages", "docs"), "leftpad")
}

func spellPipfileLock(r *rand.Rand) string {
	text := func(s string) string {
		var b strings.Builder
		for _, c := range s {
			if r.Intn(4) == 0 {
				fmt.Fprintf(&b, `\u%04x`, c)
			} else if c == '/' && r.Intn(2) == 0 {
				b.WriteString(`\/`)
			} else {
				b.WriteRune(c)
			}
		}
		return `"` + b.String() + `"`
	}
	gap := func() string { return pick(r, "", " ", "\n\t") }
	body := "{" + gap() + text(pick(r, "default", "develop", "docs")) + gap() + ":" + gap() + "{" + text("leftpad") + ":{" +
		text(pick(r, "git", "file")) + gap() + ":" + gap() + text(evil) + "}" + gap() + "}" + gap() + "}"
	if r.Intn(4) == 0 {
		body = `{"_meta":{"sources":[{` + text("url") + ":" + text(evil) + "}]}}"
	}
	if !json.Valid([]byte(body)) {
		panic(body)
	}
	return body
}
