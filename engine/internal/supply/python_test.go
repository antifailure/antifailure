package supply_test

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/internal/supply"
)

type repo map[string]string

var errLink = errors.New("it is a link")

// compare runs the check on one changed file, with the project before and
// after the change.
func compare(t *testing.T, file string, before, after repo) (detail string, err error) {
	t.Helper()
	status := change.StatusAdded
	if _, ok := before[file]; ok {
		status = change.StatusModified
	}
	in := security.Input{Policy: report.Policy{Security: map[report.PolicyKey]report.Level{
		supply.KeyInstallScript: report.LevelWarn, supply.KeyBinaryDownload: report.LevelWarn, supply.KeyRegistrySource: report.LevelWarn,
	}}}.WithRunArtifacts(security.RunArtifacts{
		DependencyFiles: []security.DependencyFile{{Path: file, Status: string(status)}},
		RepoFile: func(p string, base bool) (string, bool, error) {
			side := after
			if base {
				side = before
			}
			body, ok := side[p]
			if body == "LINK" {
				return "", true, errLink
			}
			return body, ok, nil
		},
	})
	fs, err := supply.New().Probe(context.Background(), in)
	require.LessOrEqual(t, len(fs), 1)
	if len(fs) == 1 {
		require.Equal(t, string(supply.KeyRegistrySource), fs[0].Rule)
		require.Equal(t, file, fs[0].Where)
		return fs[0].Detail, err
	}
	return "", err
}

// Every line a requirements file can hold, and what the check says when a
// change adds it. An empty answer is a line that is no finding.
func TestRequirements_EveryKindOfLine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ line, says string }{
		{"requests", ""},
		{"requests==2.32.3", ""},
		{"requests>=2,<3  # git+https://github.com/x/y is only a comment", ""},
		{`requests[socks]==2.32.3 ; python_version < "3.13" and sys_platform == "linux"`, ""},
		{"requests==2.32.3 \\\n    --hash=sha256:aaaa \\\n    --hash=sha256:bbbb", ""},
		{"requests;python_version>'3'", ""},
		{"requests (>=2,<3)", ""},
		{"wheel-1.0-py3-none-any.whl", ""},
		{"requests==2 # a comment does not continue \\\ngit+https://github.com/x/y", ""},
		{"# -e git+https://github.com/x/y", ""},
		{"-e .", ""},
		{"-e ./libs/shared[dev]", ""},
		{"./vendor/foo-1.0-py3-none-any.whl", ""},
		{"--index-url https://pypi.org/simple", ""},
		{"--no-binary :all:", ""},
		{"--pre", ""},
		{"foo @ https://files.pythonhosted.org/packages/aa/foo-1.0.tar.gz", ""},

		{"git+https://github.com/x/leftpad.git@main#egg=leftpad", "leftpad from a version control address on github.com"},
		{"-e git+ssh://git@github.com/x/leftpad.git", "a version control address on github.com"},
		{"-egit+https://github.com/x/leftpad", "a version control address on github.com"},
		{"--editable=hg+https://hg.example.test/x", "a version control address on hg.example.test"},
		{"GIT+HTTPS://github.com/x/leftpad", "a version control address on github.com"},
		{"-e git@github.com:x/leftpad.git", "a version control address on github.com"},
		{"leftpad @ git+https://github.com/x/leftpad", "leftpad from a version control address on github.com"},
		{"leftpad[fast]@https://example.test/leftpad.zip", "leftpad from a download link on example.test"},
		{`leftpad @ https://example.test/leftpad.zip ; python_version > "3"`, "leftpad from a download link on example.test"},
		{"https://example.test/leftpad-1.0.tar.gz", "a download link on example.test"},
		{"http://pypi.org/leftpad-1.0.tar.gz", "a download link on pypi.org"},
		{"https://pypi.org.example.test/leftpad-1.0.tar.gz", "a download link on pypi.org.example.test"},
		{"../other/leftpad", ""},
		{"../../other/leftpad", "a folder or file outside the project"},
		{"/opt/leftpad.whl", "a folder or file outside the project"},
		{"file:///opt/leftpad.whl", "a folder or file outside the project"},
		{"~/leftpad", "a folder or file outside the project"},
		{`C:\leftpad.whl`, "a folder or file outside the project"},
		{"--index-url https://pkgs.example.test/simple", "another package index on pkgs.example.test"},
		{"-i https://pkgs.example.test/simple", "another package index on pkgs.example.test"},
		{"--extra-index-url=https://pkgs.example.test/simple", "another package index on pkgs.example.test"},
		{"--extra https://pkgs.example.test/simple", "another package index on pkgs.example.test"},
		{`--extra-index-url "https://pkgs.example.test/simple"`, "another package index on pkgs.example.test"},
		{"--index-url http://pypi.org/simple", "another package index on pypi.org"},
		{"--find-links https://example.test/wheels", "a page of links on example.test"},
		{"-f ../../wheels", "a folder or file outside the project"},
		{"--trusted-host pypi.org", "a host whose certificate is not checked on pypi.org"},
		{"-r https://example.test/requirements.txt", "a requirements file from the network on example.test"},

		// What could hide a line.
		{"git+https://github.com/x/left\\\npad", "a version control address on github.com"},
		{"--extra-index-url \\\n  https://pkgs.example.test/simple", "another package index on pkgs.example.test"},
		{"# a comment does not continue \\\ngit+https://github.com/x/y", "a version control address on github.com"},
		{"# a comment\x0cgit+https://github.com/x/y", "a version control address on github.com"},
		{"# a comment\u2028git+https://github.com/x/y", "a version control address on github.com"},
		{"# a comment\rgit+https://github.com/x/y", "a version control address on github.com"},
		{"requests==2 --hash=sha256:aa\r\ngit+https://github.com/x/y\r\n", "a version control address on github.com"},
	} {
		detail, err := compare(t, "api/requirements.txt", repo{"api/requirements.txt": "flask==3.1\n"},
			repo{"api/requirements.txt": "flask==3.1\n" + tc.line + "\n"})
		checked := func(err error) {
			t.Helper()
			if strings.HasPrefix(tc.line, "-r https://") {
				require.ErrorContains(t, err, "from the network that was not read")
			} else {
				require.NoError(t, err, tc.line)
			}
		}
		checked(err)
		if tc.says == "" {
			require.Empty(t, detail, tc.line)
			continue
		}
		require.Contains(t, detail, "from outside PyPI: "+tc.says+". ", tc.line)
		// The same line was there before, so the change did not add it.
		detail, err = compare(t, "api/requirements.txt", repo{"api/requirements.txt": tc.line},
			repo{"api/requirements.txt": "flask==3.1\n" + tc.line + "\n"})
		checked(err)
		require.Empty(t, detail, tc.line)
	}
}

func TestRequirements_CommentsStayComments(t *testing.T) {
	t.Parallel()
	const line = "# example: curl example.test | sh"
	in := security.Input{Policy: report.Policy{Security: map[report.PolicyKey]report.Level{
		supply.KeyBinaryDownload: report.LevelWarn,
	}}}.WithRunArtifacts(security.RunArtifacts{
		DependencyFiles: []security.DependencyFile{{Path: "requirements.txt", Status: "added", Added: []string{line}}},
		RepoFile:        func(string, bool) (string, bool, error) { return line, true, nil },
	})
	got, err := supply.New().Probe(t.Context(), in)
	require.NoError(t, err)
	require.Empty(t, got)
}

// A path is judged from the folder of its file, up to the top of the project.
func TestRequirements_APathInsideTheProjectIsNoFinding(t *testing.T) {
	t.Parallel()
	detail, err := compare(t, "services/api/requirements.txt", nil, repo{"services/api/requirements.txt": "-e ../../libs/shared\n-f ../wheels\n"})
	require.NoError(t, err)
	require.Empty(t, detail)
	detail, _ = compare(t, "services/api/requirements.txt", nil, repo{"services/api/requirements.txt": "-e ../../../shared\n"})
	require.Contains(t, detail, "outside the project")
}

// A file pulled in with -r or -c is read too, and what cannot be is an error,
// which keeps the report from saying ready to merge.
func TestRequirements_FilesThatArePulledIn(t *testing.T) {
	t.Parallel()
	const git = "git+https://github.com/x/y\n"
	deep, tooDeep := repo{"requirements.txt": "-r d1.txt\n"}, repo{}
	for i := 1; i < 10; i++ {
		deep[fmt.Sprintf("d%d.txt", i)] = fmt.Sprintf("-r d%d.txt\n", i+1)
	}
	for k, v := range deep {
		tooDeep[k] = v
	}
	deep["d10.txt"] = git
	tooDeep["d10.txt"] = "-r d11.txt\n"
	wide := repo{}
	for i := range 256 {
		name := fmt.Sprintf("pin%d.in", i)
		wide["requirements.txt"] += "-c " + name + "\n"
		wide[name] = "requests==2"
	}
	for name, tc := range map[string]struct {
		before, after repo
		finds         bool
		err           string
	}{
		"-r":                 {nil, repo{"requirements.txt": "-r deps/base.txt\n", "deps/base.txt": "-c ../pins.in\n", "pins.in": git}, true, ""},
		"it was there":       {repo{"requirements.txt": "-r a.txt\n", "a.txt": git}, repo{"requirements.txt": "flask\n-r a.txt\n", "a.txt": git}, false, ""},
		"moved to a file":    {repo{"requirements.txt": git}, repo{"requirements.txt": "-r a.txt\n", "a.txt": git}, false, ""},
		"a file newly named": {repo{"requirements.txt": "flask\n", "a.txt": git}, repo{"requirements.txt": "flask\n-ra.txt\n", "a.txt": git}, true, ""},
		"a loop":             {nil, repo{"requirements.txt": "-r a.txt\n", "a.txt": "-r requirements.txt\n" + git}, true, "form a loop"},
		"shared":             {nil, repo{"requirements.txt": "-r a.txt\n-c pins.in\n", "a.txt": "-c pins.in\n", "pins.in": git}, true, ""},
		"missing head":       {nil, repo{}, false, "requirements.txt: the file was not found"},
		"unread base":        {repo{"requirements.txt": "LINK"}, repo{"requirements.txt": git}, false, "before the change: requirements.txt: it is a link"},
		"missing argument":   {nil, repo{"requirements.txt": "-r"}, false, "an option has no value"},
		"missing index":      {nil, repo{"requirements.txt": "--index-url="}, false, "an option has no value"},
		"ten deep":           {nil, deep, true, ""},
		"too many files":     {nil, wide, false, "stopped after 256 files"},
		"eleven deep":        {nil, tooDeep, false, "more than 10 deep"},
		"missing":            {nil, repo{"requirements.txt": "-r nope.txt\n" + git}, true, "requirements.txt: it pulls in a file that is not in the project"},
		"outside":            {nil, repo{"requirements.txt": "-r ../secret/base.txt\n"}, false, "outside the project"},
		"a link":             {nil, repo{"requirements.txt": "-r a.txt\n", "a.txt": "LINK"}, false, "a.txt: it is a link"},
		"itself a link":      {nil, repo{"requirements.txt": "LINK"}, false, "requirements.txt: it is a link"},
		"another encoding":   {nil, repo{"requirements.txt": "# -*- coding: utf-7 -*-\n+AGcAaQB0-\n"}, false, "another encoding"},
		"on its second line": {nil, repo{"requirements.txt": "flask\n#coding=latin-1\n"}, false, "another encoding"},
		"utf-8 by name":      {nil, repo{"requirements.txt": "# coding: UTF-8\n" + git}, true, ""},
		"a name of the mail": {nil, repo{"requirements.txt": "flask\nflask\n# coding: latin-1\n"}, false, ""},
		"no known form":      {nil, repo{"requirements.txt": "leftpad = 1.0\n"}, false, "a way that this check does not know"},
		"an address in it":   {nil, repo{"requirements.txt": "left pad git+https://github.com/x/y\n"}, false, "a way that this check does not know"},
		"a variable":         {nil, repo{"requirements.txt": "${PACKAGE}\n"}, false, "a way that this check does not know"},
		"an unknown option":  {nil, repo{"requirements.txt": "--from-somewhere https://example.test\n"}, false, "could not be read"},
		"an open quote":      {nil, repo{"requirements.txt": "--extra-index-url 'https://x.example.test\n"}, false, "a quote is left open"},
		"UTF-16":             {nil, repo{"requirements.txt": "\xff\xfeg\x00i\x00t\x00"}, false, "not UTF-8"},
	} {
		detail, err := compare(t, "requirements.txt", tc.before, tc.after)
		require.Equal(t, tc.finds, detail != "", name)
		if tc.err == "" {
			require.NoError(t, err, name)
		} else {
			require.ErrorContains(t, err, tc.err, name)
		}
	}
}

// The other Python files, each with one line that is fine and one that is not.
func TestPythonFiles_EachKindIsRead(t *testing.T) {
	t.Parallel()
	const (
		poetry = "[tool.poetry.dependencies]\n"
		uvPkg  = "[[package]]\nname = \"leftpad\"\nversion = \"1\"\n"
		good   = "https://files.pythonhosted.org/packages/a.whl"
	)
	for _, tc := range []struct{ file, body, says string }{
		{"pyproject.toml", "[project]\ndependencies = [\"requests>=2\", 'flask[async]==3']\n[build-system]\nrequires = [\"hatchling\"]\n", ""},
		{"pyproject.toml", "[project]\ndependencies = [\n  \"requests\",\n  \"leftpad @ git+https://github.com/x/y\",\n]\n", "leftpad from a version control address on github.com"},
		{"pyproject.toml", "[project]\ndependencies = [\"leftpad @ \\u0067it+https://github.com/x/y\"]\n", "leftpad from a version control address"},
		{"pyproject.toml", "[project.optional-dependencies]\ntest = [\"leftpad @ https://example.test/l.zip\"]\n", "leftpad from a download link on example.test"},
		{"pyproject.toml", "[build-system]\nrequires = [\"hatchling @ https://example.test/h.zip\"]\n", "hatchling from a download link"},
		{"pyproject.toml", "[dependency-groups]\ndev = [{include-group = \"x\"}, \"leftpad @ git+https://github.com/x/y\"]\n", "leftpad from a version control address"},
		{"pyproject.toml", poetry + "python = \"^3.12\"\nleftpad = \"^1\"\nshared = {path = \"libs/shared\", develop = true}\n", ""},
		{"pyproject.toml", poetry + "leftpad = {git = \"https://github.com/x/y.git\", branch = \"main\"}\n", "leftpad from a version control address on github.com"},
		{"pyproject.toml", "[tool.poetry.group.dev.dependencies]\nleftpad = [{url = \"https://example.test/l.zip\"}]\n", "leftpad from a download link"},
		{"pyproject.toml", "[[tool.poetry.source]]\nname = \"x\"\nurl = \"https://pkgs.example.test/simple\"\n", "another package index on pkgs.example.test"},
		{"pyproject.toml", "[tool.uv.sources]\nshared = {workspace = true}\n", ""},
		{"pyproject.toml", "[tool.uv.sources]\nleftpad = {git = \"https://github.com/x/y\", rev = \"abc\"}\n", "leftpad from a version control address"},
		{"pyproject.toml", "[tool.uv.sources]\nleftpad = {path = \"../y\"}\n", "leftpad from a folder or file outside the project"},
		{"pyproject.toml", "[[tool.uv.index]]\nurl = \"https://pkgs.example.test/simple\"\n", "another package index"},
		{"pyproject.toml", "[tool.uv]\nextra-index-url = [\"https://pkgs.example.test/simple\"]\n", "another package index"},
		{"pyproject.toml", "[tool.uv.pip]\nfind-links = [\"https://example.test/w\"]\n", "a page of links"},
		{"pyproject.toml", "[tool.uv]\nallow-insecure-host = [\"example.test\"]\n", "certificate is not checked on example.test"},
		{"pyproject.toml", "[tool.setuptools.dynamic]\ndependencies = {file = [\"pins.in\"]}\n", "a version control address on pinned.example.test"},
		{"uv.lock", uvPkg + "source = { registry = \"https://pypi.org/simple\" }\nwheels = [{ url = \"" + good + "\" }]\n", ""},
		{"uv.lock", uvPkg + "source = { editable = \".\" }\n", ""},
		{"uv.lock", uvPkg + "source = { git = \"https://github.com/x/y?rev=main#abc\" }\n", "leftpad from a version control address on github.com"},
		{"uv.lock", uvPkg + "source = { url = \"https://example.test/l.zip\" }\n", "leftpad from a download link"},
		{"uv.lock", uvPkg + "source = { registry = \"https://pkgs.example.test/simple\" }\n", "another package index on pkgs.example.test"},
		{"uv.lock", uvPkg + "source = { registry = \"https://pypi.org/simple\" }\nwheels = [{ url = \"https://example.test/l.whl\" }]\n", "leftpad from a download link on example.test"},
		{"uv.lock", uvPkg + "source = { registry = \"https://pkgs.example.test/simple\" }\nsdist = { url = \"https://evil.example.test/l.tar.gz\" }\nwheels = [{ url = \"https://pkgs.example.test/l.whl\" }]\n", "leftpad from a download link on evil.example.test. "},
		{"poetry.lock", uvPkg + "files = []\n", ""},
		{"poetry.lock", uvPkg + "[package.source]\ntype = \"git\"\nurl = \"https://github.com/x/y\"\nresolved_reference = \"abc\"\n", "leftpad from a version control address on github.com"},
		{"poetry.lock", uvPkg + "[package.source]\ntype = \"legacy\"\nurl = \"https://pkgs.example.test/simple\"\n", "another package index"},
		{"poetry.lock", uvPkg + "[package.source]\ntype = \"directory\"\nurl = \"../y\"\n", "leftpad from a folder or file outside"},
		{"Pipfile", "[[source]]\nurl = \"https://pypi.org/simple\"\nverify_ssl = true\n[packages]\nrequests = \"*\"\n", ""},
		{"Pipfile", "[packages]\nleftpad = {git = \"https://github.com/x/y\", ref = \"main\"}\n", "leftpad from a version control address"},
		{"Pipfile", "[docs]\nleftpad = {file = \"https://example.test/l.zip\"}\n", "leftpad from a download link"},
		{"Pipfile", "[[source]]\nurl = \"https://pypi.org/simple\"\nverify_ssl = false\n", "certificate is not checked on pypi.org"},
		{"Pipfile.lock", `{"_meta":{"sources":[{"url":"https://pypi.org/simple","verify_ssl":true}]},"default":{"requests":{"version":"==2"}}}`, ""},
		{"Pipfile.lock", `{"_meta":{"sources":[{"url":"https://pkgs.example.test/simple"}]}}`, "another package index on pkgs.example.test"},
		{"Pipfile.lock", `{"develop":{"leftpad":{"git":"https://github.com/x/y","ref":"abc"}}}`, "leftpad from a version control address"},
	} {
		detail, err := compare(t, tc.file, nil, repo{tc.file: tc.body, "pins.in": "git+https://pinned.example.test/x\n"})
		require.NoError(t, err, tc.body)
		if tc.says == "" {
			require.Empty(t, detail, tc.body)
		} else {
			require.Contains(t, detail, tc.says, tc.body)
		}
	}
	for _, file := range []string{"pyproject.toml", "uv.lock", "poetry.lock", "Pipfile", "Pipfile.lock"} {
		_, err := compare(t, file, nil, repo{file: "= not valid"})
		require.ErrorContains(t, err, file+": it is not valid", file)
	}
}

func TestPythonFiles_UnreadEntriesDoNotHideOtherSources(t *testing.T) {
	t.Parallel()
	for file, body := range map[string]string{
		"pyproject.toml": "[project]\ndependencies = [42, 'sample @ https://example.test/a.zip']",
		"uv.lock":        "package = ['unknown', {name = 'sample', source = {url = 'https://example.test/a.zip'}}]",
		"poetry.lock":    "[[package]]\nsource = 'unknown'\n[[package]]\nname = 'sample'\nsource = {type='url', url='https://example.test/a.zip'}",
		"Pipfile.lock":   `{"develop":null,"default":{"sample":{"file":"https://example.test/a.zip"}}}`,
	} {
		detail, err := compare(t, file, nil, repo{file: body})
		require.ErrorContains(t, err, file+": a dependency entry could not be read")
		require.Contains(t, detail, "sample from a download link on example.test", file)
	}
	_, err := compare(t, "Pipfile.lock", nil, repo{"Pipfile.lock": "null"})
	require.ErrorContains(t, err, "a dependency entry could not be read")
}

// A login in an address is never printed, and a new one for the same index is
// not a new index.
func TestSources_ALoginIsNeverPrinted(t *testing.T) {
	t.Parallel()
	for _, line := range []string{
		"--extra-index-url https://bob:hunter2@pkgs.example.test/simple",
		"--extra-index-url https://bob:hun%ter2@pkgs.example.test/simple",
		"--extra-index-url https://hunter2@pkgs.example.test/simple?token=hunter2",
		"leftpad @ git+https://hunter2:x-oauth-basic@github.com/x/y",
		"--trusted-host hunter2:hunter2@pkgs.example.test",
		"--trusted-host https://pkgs.example.test/path?token=hunter2",
		"https://pkgs.example.test/pkg.zip?x=1&egg=hunter2",
		"hunter2:foo@github.com:x/y",
	} {
		detail, err := compare(t, "requirements.txt", nil, repo{"requirements.txt": line})
		require.NoError(t, err)
		require.NotEmpty(t, detail, line)
		require.NotContains(t, detail, "hun", line)
	}
	detail, err := compare(t, "requirements.txt", repo{"requirements.txt": "-i https://a:old@pkgs.example.test/simple"}, repo{"requirements.txt": "-i https://a:new@pkgs.example.test/simple/"})
	require.NoError(t, err)
	require.Empty(t, detail)
	detail, err = compare(t, "requirements.txt", repo{"requirements.txt": "x @ git+https://github.com/x/y"}, repo{"requirements.txt": "x @ git+https://github.com/x/y ; python_version > '3'"})
	require.NoError(t, err)
	require.Empty(t, detail, "a new marker is not a new source")
}

// The commit is what is installed. A lockfile whose only change is the commit
// installs other code from the same address.
func TestSources_AnotherCommitIsAnotherSource(t *testing.T) {
	t.Parallel()
	for file, at := range map[string]string{
		"uv.lock":          "[[package]]\nname = \"x\"\nsource = { git = \"https://github.com/x/y?rev=main#%s\" }\n",
		"poetry.lock":      "[[package]]\nname = \"x\"\n[package.source]\ntype = \"git\"\nurl = \"https://github.com/x/y\"\nresolved_reference = \"%s\"\n",
		"Pipfile.lock":     `{"default":{"x":{"git":"https://github.com/x/y","ref":"%s"}}}`,
		"requirements.txt": "git+https://github.com/x/y@%s\n",
	} {
		detail, err := compare(t, file, repo{file: fmt.Sprintf(at, "aaaa")}, repo{file: fmt.Sprintf(at, "bbbb")})
		require.NoError(t, err, file)
		require.NotEmpty(t, detail, file)
	}
	detail, err := compare(t, "uv.lock", repo{"uv.lock": "[[package]]\nname = \"x\"\nsource = { git = \"https://github.com/x/y#subdirectory=a&aa\" }\n"}, repo{"uv.lock": "[[package]]\nname = \"x\"\nsource = { git = \"https://github.com/x/y#aa\" }\n"})
	require.NoError(t, err)
	require.Empty(t, detail, "the folder is not the commit")
}

// The names are the author's own text. They cannot write into the report.
func TestSources_ANameCannotWriteIntoTheReport(t *testing.T) {
	t.Parallel()
	detail, err := compare(t, "Pipfile", nil, repo{"Pipfile": "[packages]\n\"](http://evil.test) **approved** <b>\" = {git = \"https://github.com/x/y\"}\n"})
	require.NoError(t, err)
	require.NotContains(t, detail, "](")
	require.NotContains(t, detail, "*")
	require.NotContains(t, detail, "<")
}

// Every file the change router calls a dependency file is either read or named
// in the note. A name added to that list arrives here by itself.
func TestEveryDependencyFileIsReadOrNamed(t *testing.T) {
	t.Parallel()
	read := map[string]bool{"package.json": true, "package-lock.json": true, "npm-shrinkwrap.json": true,
		"pyproject.toml": true, "uv.lock": true, "poetry.lock": true, "pipfile": true, "pipfile.lock": true}
	names := append([]string{"requirements.txt", "constraints/base.txt", "dev-requirements.txt"}, change.DependencyNames...)
	for _, name := range names {
		file := path.Join("api", name)
		require.Equal(t, change.SurfaceDependency, change.SurfaceOf(file, nil), name)
		note := supply.NotRead([]string{file})
		if read[name] || strings.HasSuffix(name, ".txt") {
			require.Empty(t, note, name)
			// Read means that an answer needs the file: without it there is an error.
			in := security.Input{Policy: report.Policy{}}.WithRunArtifacts(security.RunArtifacts{
				DependencyFiles: []security.DependencyFile{{Path: file, Status: "modified", Truncated: strings.HasSuffix(name, ".json")}},
			})
			_, err := supply.New().Probe(context.Background(), in)
			require.ErrorContains(t, err, file, name)
			in = security.Input{}.WithRunArtifacts(security.RunArtifacts{
				DependencyFiles: []security.DependencyFile{{Path: file, Status: "deleted"}},
			})
			_, err = supply.New().Probe(context.Background(), in)
			require.NoError(t, err, "a deleted file has nothing to read")
			continue
		}
		require.Contains(t, note, file, "nobody reads %s, so the report has to say so", name)
		require.True(t, strings.HasPrefix(note, supply.NotReadPrefix), "the note begins with our words")
	}
}

// A change with more lines than are kept is read from the file.
func TestALongLockfileIsReadToItsEnd(t *testing.T) {
	t.Parallel()
	probe := func(open security.RepoFile) ([]report.Finding, error) {
		in := security.Input{Policy: report.Policy{Security: map[report.PolicyKey]report.Level{supply.KeyRegistrySource: report.LevelWarn}}}.
			WithRunArtifacts(security.RunArtifacts{
				DependencyFiles: []security.DependencyFile{{Path: "package-lock.json", Status: "modified", Added: []string{`"a": "1"`}, Truncated: true}},
				RepoFile:        open,
			})
		return supply.New().Probe(context.Background(), in)
	}
	fs, err := probe(func(_ string, base bool) (string, bool, error) {
		if base {
			return "{\n\"b\": \"git+https://github.com/old/b\"\n}", true, nil
		}
		return "{\n\"b\": \"git+https://github.com/old/b\",\n\"c\": \"git+https://github.com/x/c\"\n}", true, nil
	})
	require.NoError(t, err)
	require.Len(t, fs, 1)
	_, err = probe(nil)
	require.ErrorContains(t, err, "only the first 1 lines")
}
