package advisories

import (
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
)

func read(t *testing.T, file, body string) ([]string, contents) {
	t.Helper()
	parse := parserFor(file)
	require.NotNil(t, parse, "%s is not known as a lockfile", file)
	c, err := parse([]byte(body))
	require.NoError(t, err)
	out := []string{}
	for _, p := range c.packages {
		out = append(out, p.ecosystem+" "+p.name+" "+p.version)
	}
	sort.Strings(out)
	return out, c
}

func TestEveryLockfileIsRead(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		file, body string
		want       []string
		loose      int
		foreign    int
		mismatched int
		folders    int
		unclear    int
	}{
		"npm": {file: "web/package-lock.json", body: `{"lockfileVersion":3,"packages":{
			"":{"name":"app","version":"1.0.0"},
			"packages/own":{"version":"1.0.0"},
			"node_modules/own":{"resolved":"packages/own","link":true},
			"node_modules/a":{"version":"1.2.3","resolved":"https://registry.npmjs.org/a/-/a-1.2.3.tgz"},
			"node_modules/a/node_modules/@s/b":{"version":"2.0.0"},
			"node_modules/alias":{"name":"real","version":"3.0.0"},
			"node_modules/mirrored":{"version":"4.0.0","resolved":"https://npm.corp.example/mirrored/-/mirrored-4.0.0.tgz"},
			"node_modules/fork":{"version":"5.0.0","resolved":"git+ssh://git@github.com/x/fork.git#abc"},
			"node_modules/local":{"version":"6.0.0","resolved":"file:local.tgz"}}}`,
			want: []string{"npm @s/b 2.0.0", "npm a 1.2.3", "npm fork 5.0.0", "npm local 6.0.0", "npm mirrored 4.0.0", "npm real 3.0.0"}, foreign: 2, folders: 1},
		"npm before version 7": {file: "npm-shrinkwrap.json", body: `{"lockfileVersion":1,"dependencies":{
			"a":{"version":"1.2.3","dependencies":{"b":{"version":"2.0.0"}}},
			"alias":{"version":"npm:@s/real@3.0.0"},
			"fork":{"version":"git+https://github.com/x/fork.git#abc"},
			"download":{"version":"https://example.com/d.tgz"}}}`,
			want: []string{"npm @s/real 3.0.0", "npm a 1.2.3", "npm b 2.0.0"}, foreign: 2},
		"pnpm 9": {file: "pnpm-lock.yaml", body: "lockfileVersion: '9.0'\npackages:\n" +
			"  a@1.2.3:\n    resolution: {integrity: x}\n  '@s/b@2.0.0':\n    resolution: {integrity: x}\n" +
			"  'local@file:local':\n    resolution: {type: directory, directory: local}\n",
			want: []string{"npm @s/b 2.0.0", "npm a 1.2.3"}, folders: 1},
		"pnpm 6": {file: "pnpm-lock.yaml", body: "lockfileVersion: '6.0'\npackages:\n  /a@1.2.3(react@18.0.0):\n    dev: true\n  /@s/b@2.0.0:\n    dev: true\n",
			want: []string{"npm @s/b 2.0.0", "npm a 1.2.3"}},
		"pnpm 5": {file: "pnpm-lock.yaml", body: "lockfileVersion: 5.4\npackages:\n  /a/1.2.3_react@18.0.0:\n    dev: true\n  /@s/b/2.0.0:\n    dev: true\n",
			want: []string{"npm @s/b 2.0.0", "npm a 1.2.3"}},
		"yarn 1": {file: "yarn.lock", body: "# yarn lockfile v1\n\n\"@s/b@^2.0.0\", \"@s/b@^2.0.1\":\n  version \"2.0.1\"\n  resolved \"https://registry.yarnpkg.com/@s/b/-/b-2.0.1.tgz#x\"\n  dependencies:\n    a \"^1\"\n\n" +
			"a@^1:\n  version \"1.2.3\"\n\nalias@npm:real@^3:\n  version \"3.0.0\"\n\nfork@x/fork:\n  version \"5.0.0\"\n  resolved \"https://codeload.github.com/x/fork/tar.gz/abc\"\n",
			want: []string{"npm @s/b 2.0.1", "npm a 1.2.3", "npm fork 5.0.0", "npm real 3.0.0"}, foreign: 1},
		"yarn 4": {file: "yarn.lock", body: "# This file is generated\n\n__metadata:\n  version: 8\n\n\"@s/b@npm:^2.0.0\":\n  version: 2.0.0\n  resolution: \"@s/b@npm:2.0.0\"\n\n" +
			"\"app@workspace:.\":\n  version: 0.0.0-use.local\n  resolution: \"app@workspace:.\"\n\n" +
			"\"ts@patch:ts@npm%3A5.0.0#optional!builtin<x>\":\n  version: 5.0.0\n  resolution: \"ts@patch:ts@npm%3A5.0.0#optional!builtin<x>::version=5.0.0&hash=a\"\n\n" +
			"\"moved@npm:1.0.0\":\n  version: 1.0.0\n  resolution: \"moved@npm:1.0.0::__archiveUrl=https%3A%2F%2Fregistry.npmjs.org%2Fbad%2F-%2Fbad-2.0.0.tgz\"\n\n" +
			"\"g@x/g\":\n  version: 1.0.0\n  resolution: \"g@https://github.com/x/g.git#commit=a\"\n",
			want: []string{"npm @s/b 2.0.0", "npm bad 2.0.0", "npm moved 1.0.0", "npm ts 5.0.0"}, mismatched: 1, folders: 1, foreign: 1},
		"go": {file: "engine/go.mod", body: "module example.com/app\n\ngo 1.26.0\n\nrequire example.com/one v1.0.0\nrequire (\n\texample.com/two v2.0.0+incompatible // indirect\n\texample.com/three v1.3.0\n\texample.com/four v1.4.0\n)\n\n" +
			"replace example.com/three => ../three\nreplace example.com/four v1.4.0 => example.com/fork v1.4.1\nexclude example.com/one v0.9.0\n",
			want: []string{"Go example.com/fork v1.4.1", "Go example.com/one v1.0.0", "Go example.com/two v2.0.0+incompatible"}, folders: 1},
		// The go command reads all of these, and a reader of lines misses some.
		"go, in other layouts": {file: "go.mod", body: "module m\nrequire(\n\texample.com/one v1.0.0\n)\nrequire \"example.com/two\" v2.0.0+incompatible\n",
			want: []string{"Go example.com/one v1.0.0", "Go example.com/two v2.0.0+incompatible"}},
		"npm, with keys that only look right": {file: "package-lock.json", body: `{"lockfileVersion":3,
			"packages":{"node_modules/hidden":{"version":"9.9.9"}},
			"packages":{"node_modules/a":{"version":"1.0.0","Version":"9.9.9"},"node_modules/b":{"version":"1.0.0","Link":true},"node_modules/c":{"version":"1.0.0","Resolved":"file:x"}},
			"Packages":{}}`,
			want: []string{"npm a 1.0.0", "npm b 1.0.0", "npm c 1.0.0"}, unclear: 3},
		"npm, with an address of something else": {file: "package-lock.json", body: `{"lockfileVersion":3,"packages":{
			"node_modules/fine":{"version":"1.0.0","resolved":"https://registry.npmjs.org/bad/-/bad-4.0.0.tgz"},
			"node_modules/newer":{"version":"2.0.0","resolved":"https://registry.npmjs.org/newer/-/newer-1.0.0.tgz"},
			"node_modules/@s/b":{"version":"1.0.0","resolved":"https://npm.pkg.github.com/download/@s/b/1.0.0/abc"},
			"node_modules/@s/c":{"version":"1.0.0","resolved":"https://a.example/npm/@s%2fc/-/@s/c-1.0.0.tgz"},
			"node_modules/odd":{"version":"1.0.0","resolved":"https://example.com/odd.tgz"}}}`,
			want: []string{"npm @s/b 1.0.0", "npm @s/c 1.0.0", "npm bad 4.0.0", "npm fine 1.0.0", "npm newer 1.0.0", "npm newer 2.0.0", "npm odd 1.0.0"}, mismatched: 2, foreign: 1},
		"yarn, with an address of something else": {file: "yarn.lock", body: "# yarn lockfile v1\n\nfine@^1:\n  version \"1.0.0\"\n  resolved \"https://registry.yarnpkg.com/bad/-/bad-4.0.0.tgz#x\"\n",
			want: []string{"npm bad 4.0.0", "npm fine 1.0.0"}, mismatched: 1},
		"pnpm, with an address of something else": {file: "pnpm-lock.yaml", body: "lockfileVersion: '9.0'\npackages:\n  fine@1.0.0:\n    resolution: {integrity: x, tarball: https://registry.npmjs.org/bad/-/bad-4.0.0.tgz}\n",
			want: []string{"npm bad 4.0.0", "npm fine 1.0.0"}, mismatched: 1},
		"uv, with an address of something else": {file: "uv.lock", body: "[[package]]\nname = \"fine\"\nversion = \"1.0\"\nsource = { registry = \"https://pypi.org/simple\" }\nsdist = { url = \"https://files.pythonhosted.org/packages/a/fine-1.0.tar.gz\" }\nwheels = [{ url = \"https://files.pythonhosted.org/packages/b/bad-4.0-py3-none-any.whl\" }]\n",
			want: []string{"PyPI bad 4.0", "PyPI fine 1.0"}, mismatched: 1},
		"requirements, in odd layouts": {file: "requirements.txt", body: "one==1.0  # https://example.com\n# ends in a backslash \\\ntwo==2.0\nthree (==3.0)\nfour @ https://example.com/four-4.0.tar.gz\n./own\n-e .\n-e git+https://github.com/x/y\n./five-5.0-py3-none-any.whl\nsix${V}==6\n",
			want: []string{"PyPI one 1.0", "PyPI three 3.0", "PyPI two 2.0"}, foreign: 4, folders: 2},
		// npm 6 installs what the second half says, and the newer ones the first.
		"npm, with halves that differ": {file: "package-lock.json", body: `{"lockfileVersion":2,
			"packages":{"node_modules/a":{"version":"2.0.0"}},"dependencies":{"a":{"version":"1.0.0"}}}`,
			want: []string{"npm a 1.0.0", "npm a 2.0.0"}},
		"npm before version 7, without the newer part": {file: "package-lock.json", body: `{"lockfileVersion":1,"packages":null,"dependencies":{"a":{"version":"1.0.0","VERSION":"9.9.9"}}}`,
			want: []string{"npm a 1.0.0"}, unclear: 1},
		"pipenv, with a key that only looks right": {file: "Pipfile.lock", body: `{"_meta":{},"default":{"django":{"version":"==4.2.1","Version":"==9"}}}`,
			want: []string{"PyPI django 4.2.1"}, unclear: 1},
		"requirements": {file: "requirements/base.txt", body: "# comment\n-r other.txt\n--index-url https://pypi.corp.example\nDjango==4.2.1  # why\nzope.interface[test]==5.0 ; python_version > '3'\nhashed==1.0 \\\n    --hash=sha256:abc \\\n    --hash=sha256:def\nloose>=1\nany\nstar==1.*\ngit+https://github.com/x/y\n",
			want: []string{"PyPI django 4.2.1", "PyPI hashed 1.0", "PyPI zope-interface 5.0"}, loose: 3, foreign: 1},
		"poetry": {file: "poetry.lock", body: "[[package]]\nname = \"Django\"\nversion = \"4.2.1\"\nfiles = [\n    {file = \"x\", hash = \"y\"},\n]\n\n[package.dependencies]\nname = \"not-this\"\n\n[[package]]\nname = \"fork\"\nversion = \"1.0\"\n\n[package.source]\ntype = \"git\"\nurl = \"x\"\n\n[[package]]\nname = \"mirrored\"\nversion = \"2.0\"\n\n[package.source]\ntype = \"legacy\"\n\n[metadata]\nlock-version = \"2.0\"\n",
			want: []string{"PyPI django 4.2.1", "PyPI mirrored 2.0"}, foreign: 1},
		"uv": {file: "uv.lock", body: "version = 1\n\n[[package]]\nname = \"app\"\nversion = \"0.1.0\"\nsource = { editable = \".\" }\n\n[[package]]\nname = \"django\"\nversion = \"4.2.1\"\nsource = { registry = \"https://pypi.org/simple\" }\n",
			want: []string{"PyPI django 4.2.1"}, folders: 1},
		"pipenv": {file: "Pipfile.lock", body: `{"_meta":{},"default":{"django":{"version":"==4.2.1"},"fork":{"git":"x"}},"develop":{"pytest":{"version":"==7.0"}}}`,
			want: []string{"PyPI django 4.2.1", "PyPI pytest 7.0"}, foreign: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, all := read(t, c.file, c.body)
			require.Equal(t, c.want, got)
			require.Len(t, all.loose, c.loose, "without an exact version")
			require.Equal(t, c.foreign, all.foreign, "from git or a file")
			require.Len(t, all.mismatched, c.mismatched, "an address of another package")
			require.Len(t, all.folders, c.folders, "a folder")
			require.Len(t, all.unclear, c.unclear, "%v say two things", all.unclear)
		})
	}
}

func TestAYarnEntryWithoutAVersionIsRefused(t *testing.T) {
	t.Parallel()
	_, err := parseYarn([]byte("# yarn lockfile v1\n\na@1:\n  resolved \"https://registry.yarnpkg.com/a/-/a-1.0.0.tgz\"\n"))
	require.ErrorContains(t, err, "no version")
}

// A file that is not what its name says must not read as a file without packages.
func TestAFileThatIsNoLockfileIsRefused(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"package-lock.json", "pnpm-lock.yaml", "yarn.lock", "go.mod", "poetry.lock", "uv.lock", "Pipfile.lock"} {
		for _, body := range []string{"", "{}", "<<<<<<< HEAD", "version = 1", `{"lockfileVersion": 3}`, "lockfileVersion: '9.0'\ndependencies:\n  a:\n    version: 1.0.0\n"} {
			_, err := parserFor(file)([]byte(body))
			require.Errorf(t, err, "%s holding %q", file, body)
		}
	}
}

func TestOtherFilesAreNotLockfiles(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"package.json", "docs/notes.txt", "go.sum", "Cargo.lock", ""} {
		require.Nil(t, parserFor(file), file)
	}
}
