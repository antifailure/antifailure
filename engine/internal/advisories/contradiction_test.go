package advisories

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// An entry that says two things is looked up by both, and its file is not read
// in full.
func TestAnEntryThatContradictsItself(t *testing.T) {
	t.Parallel()
	const registry = "source = { registry = \"https://pypi.org/simple\" }\n"
	for name, c := range map[string]struct {
		file, body string
		has        []pkg
	}{
		"uv, a folder with files":         {"uv.lock", "[[package]]\nname=\"bad\"\nversion=\"1.0\"\nsource = { editable = \".\" }\nwheels=[{url=\"https://f.example/bad-1.0-py3-none-any.whl\"}]\n", []pkg{{pypi, "bad", "1.0"}}},
		"uv, two sources":                 {"uv.lock", "[[package]]\nname=\"bad\"\nversion=\"1.0\"\nsource = { registry = \"https://pypi.org/simple\", virtual = \".\" }\n", []pkg{{pypi, "bad", "1.0"}}},
		"uv, a folder outside its source": {"uv.lock", "[[package]]\nname=\"bad\"\nversion=\"1.0\"\neditable=\".\"\n" + registry, []pkg{{pypi, "bad", "1.0"}}},
		"uv, an entry without a name":     {"uv.lock", "[[package]]\nversion=\"1.0\"\n" + registry, nil},
		"uv, git and a download":          {"uv.lock", "[[package]]\nname=\"bad\"\nversion=\"1.0\"\nsource = { git = \"https://g.example/x\", url = \"https://f.example/x.zip\" }\n", []pkg{{pypi, "bad", "1.0"}}},
		"yarn 1, two addresses":           {"yarn.lock", "# yarn lockfile v1\n\nfine@1:\n  version \"1.0.0\"\n  resolved \"https://r.example/bad/-/bad-1.0.0.tgz\"\n  resolved \"https://r.example/fine/-/fine-1.0.0.tgz\"\n", []pkg{{npm, "bad", "1.0.0"}, {npm, "fine", "1.0.0"}}},
		"poetry, a field of uv":           {"poetry.lock", "[[package]]\nname=\"bad\"\nversion=\"1.0\"\nfiles=[]\nvirtual=\".\"\n", []pkg{{pypi, "bad", "1.0"}}},
		"poetry, a folder with files":     {"poetry.lock", "[[package]]\nname=\"bad\"\nversion=\"1.0\"\nfiles=[{file=\"bad-1.0.tar.gz\",hash=\"x\"}]\n[package.source]\ntype=\"directory\"\nurl=\".\"\n", []pkg{{pypi, "bad", "1.0"}}},
		"pylock, a folder with an index":  {"pylock.toml", "[[packages]]\nname=\"bad\"\nversion=\"1.0\"\nindex=\"https://pypi.org/simple\"\ndirectory={path=\".\"}\n", []pkg{{pypi, "bad", "1.0"}}},
		"uv, with the list of pylock":     {"uv.lock", "[[package]]\nname=\"fine\"\nversion=\"1.0\"\n" + registry + "[[packages]]\nname=\"bad\"\nversion=\"1.0\"\n" + registry, []pkg{{pypi, "bad", "1.0"}, {pypi, "fine", "1.0"}}},
		"pipenv, git and a version":       {"Pipfile.lock", `{"_meta":{},"default":{"bad":{"git":"https://g.example/x.git","version":"==1.0"}}}`, []pkg{{pypi, "bad", "1.0"}}},
		"pipenv, a folder and a version":  {"Pipfile.lock", `{"_meta":{},"default":{"bad":{"path":".","version":"==1.0"}}}`, []pkg{{pypi, "bad", "1.0"}}},
		"pnpm, another name inside":       {"pnpm-lock.yaml", "lockfileVersion: '9.0'\npackages:\n  fine@1.0.0:\n    name: bad\n    version: 2.0.0\n    resolution: {integrity: x}\n", []pkg{{npm, "bad", "2.0.0"}, {npm, "fine", "1.0.0"}}},
		"pnpm, a folder with a checksum":  {"pnpm-lock.yaml", "lockfileVersion: '9.0'\npackages:\n  bad@1.0.0:\n    resolution: {integrity: x, directory: ., type: directory}\n", []pkg{{npm, "bad", "1.0.0"}}},
		"npm, a link with a version":      {"package-lock.json", `{"lockfileVersion":3,"packages":{"node_modules/bad":{"link":true,"version":"1.0.0","resolved":"."}}}`, []pkg{{npm, "bad", "1.0.0"}}},
		"yarn 1, two versions":            {"yarn.lock", "# yarn lockfile v1\n\nbad@1:\n  version \"1.0.0\"\n  version \"2.0.0\"\n", []pkg{{npm, "bad", "1.0.0"}, {npm, "bad", "2.0.0"}}},
		"yarn 4, another version":         {"yarn.lock", "__metadata:\n  version: 8\n\"bad@npm:1\":\n  version: 2.0.0\n  resolution: \"bad@npm:1.0.0\"\n", []pkg{{npm, "bad", "1.0.0"}, {npm, "bad", "2.0.0"}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := parserFor(c.file)([]byte(c.body))
			require.NoError(t, err)
			for _, p := range c.has {
				require.Contains(t, got.packages, p)
			}
			require.NotEmpty(t, got.unclear)

			o := newOSV(t)
			r := newRepo(t)
			r.branch2()
			r.write(c.file, c.body)
			r.commit()
			keys := []string{}
			for _, f := range probe(r, o).findings {
				keys = append(keys, f.Rule)
			}
			require.Contains(t, keys, string(KeyNotChecked))
		})
	}
}

// uv began to write group-requires-python in 2026. A new note about a package is
// no contradiction, or every new version of a tool would raise a false alarm.
func TestANewFieldThatSaysNothingAboutTheSourceIsLetThrough(t *testing.T) {
	t.Parallel()
	c, err := parserFor("uv.lock")([]byte("[[package]]\nname=\"app\"\nversion=\"1.0\"\nsource = { editable = \".\" }\n[package.group-requires-python]\ndocs=\">=3.12\"\n"))
	require.NoError(t, err)
	require.Empty(t, c.unclear)
	require.Equal(t, []string{"."}, c.folders)
}

func TestAnOldGoModIsNotTheWholeList(t *testing.T) {
	t.Parallel()
	for line, whole := range map[string]bool{"": false, "go 1.16\n": false, "go 1.17\n": true, "go 1.26.0\n": true, "go 1.9\n": false} {
		c, err := parseGoMod([]byte("module m\n" + line + "require example.com/x v1.0.0\n"))
		require.NoError(t, err)
		require.Equal(t, whole, c.partial == "", line)
	}
	c, err := parseGoMod([]byte("module m\n"))
	require.NoError(t, err)
	require.Empty(t, c.partial, "it needs nothing")
}

// The fields somebody could add to make an entry look like something harmless.
var harmless = []struct {
	name  string
	value any
}{
	{"editable", "."}, {"virtual", "."}, {"directory", "."}, {"directory", table{"path": "."}}, {"path", "."}, {"url", "https://e.example/x.zip"},
	{"git", "https://e.example/x.git"}, {"vcs", table{"type": "git", "url": "https://e.example/x.git"}}, {"archive", table{"path": "x.zip"}}, {"link", true}, {"link", "yes"},
	{"type", "directory"}, {"source", table{"type": "directory", "url": "."}}, {"source", table{"virtual": "."}}, {"source", "."}, {"version", "99.0.0"}, {"version", "==99.0.0"},
	{"name", "harmless"}, {"resolved", "https://registry.npmjs.org/harmless/-/harmless-1.0.0.tgz"}, {"resolved", "."}, {"resolution", table{"type": "directory", "directory": "."}},
	{"resolution", "harmless@npm:1.0.0"}, {"resolution", "harmless@workspace:."}, {"wheels", []any{table{"url": "https://e.example/harmless-1.0-py3-none-any.whl"}}},
	{"files", []any{}}, {"index", "https://pypi.org/simple"}, {"registry", "x"}, {"Version", "99.0.0"}, {"extraneous", true}, {"dev", true}, {"linkType", "soft"},
}

// disguise adds or replaces fields of the entry and of the tables in it. It says
// whether the entry still says its own name and version somewhere.
func disguise(r *rand.Rand, entry table) {
	for range 1 + r.IntN(3) {
		h := harmless[r.IntN(len(harmless))]
		// A copy, or one table could end up inside itself.
		h.value = clone(h.value)
		into := entry
		for _, k := range []string{"source", "resolution"} {
			if inner, ok := entry[k].(table); ok && r.IntN(3) == 0 {
				into = inner
			}
		}
		if old, there := into[h.name]; there && reflect.TypeOf(old) == reflect.TypeOf(h.value) {
			// What replaces a field is no contradiction by itself. Another file
			// would just say something else.
			if _, isTable := old.(table); !isTable {
				continue
			}
			for k, v := range h.value.(table) {
				if _, has := old.(table)[k]; !has {
					old.(table)[k] = v
				}
			}
			continue
		}
		if _, there := into[h.name]; !there {
			into[h.name] = h.value
		}
	}
}

// clone keeps the runs apart.
func clone(v any) any {
	switch v := v.(type) {
	case table:
		out := table{}
		for k, x := range v {
			out[k] = clone(x)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = clone(x)
		}
		return out
	}
	return v
}

func TestNoDisguiseOfAVulnerablePackageReadsAsClean(t *testing.T) {
	t.Parallel()
	type kind struct {
		decode func([]byte, any) error
		encode func(any) ([]byte, error)
	}
	js := kind{json.Unmarshal, json.Marshal}
	ym := kind{yaml.Unmarshal, yaml.Marshal}
	tm := kind{toml.Unmarshal, toml.Marshal}
	kinds := map[string]kind{"npm-v1": js, "npm-v2": js, "npm-v3": js, "pipenv": js, "yarn-4": ym, "pnpm-5": ym, "pnpm-6": ym, "pnpm-9": ym,
		"poetry": tm, "uv": tm, "pdm": tm, "pylock": tm}
	// entries finds every entry of the vulnerable package.
	entries := func(doc table, name string) (out []table) {
		for _, list := range []string{"packages", "dependencies", "default", "package", ""} {
			var v any = doc
			if list != "" {
				v = doc[list]
			}
			if byName, ok := v.(table); ok {
				for id, e := range byName {
					id = strings.TrimPrefix(strings.TrimPrefix(id, "node_modules/"), "/")
					if e, ok := e.(table); ok && (id == name || strings.HasPrefix(id, name+"@") || strings.HasPrefix(id, name+"/")) {
						out = append(out, e)
					}
				}
			}
			if rows, ok := v.([]any); ok {
				for _, e := range rows {
					if e := e.(table); e["name"] == name {
						out = append(out, e)
					}
				}
			}
		}
		return out
	}
	for _, l := range realLocks {
		k, ok := kinds[l.file]
		if !ok {
			continue
		}
		t.Run(l.file, func(t *testing.T) {
			t.Parallel()
			var original table
			require.NoError(t, k.decode([]byte(realLock(t, l.file)), &original))
			require.NotEmpty(t, entries(original, l.has.name))
			read := 0
			for seed := range uint64(1500) {
				r := rand.New(rand.NewPCG(seed, 11))
				doc := clone(original).(table)
				for _, e := range entries(doc, l.has.name) {
					disguise(r, e)
				}
				raw, err := k.encode(doc)
				require.NoError(t, err)
				c, err := parserFor(l.as)(raw)
				if err != nil {
					continue
				}
				read++
				quiet := len(c.foreign) == 0 && len(c.unclear) == 0 && len(c.mismatched) == 0 && len(c.loose) == 0 && unreadable(c.packages) == 0
				if quiet && !slices.Contains(c.packages, l.has) {
					t.Fatalf("seed %d reads as clean: %s", seed, fmt.Sprint(entries(doc, l.has.name)))
				}
			}
			require.Greater(t, read, 700, "too many are refused to say anything")
		})
	}
}
