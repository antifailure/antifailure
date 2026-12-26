//go:build !windows

package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakePython writes down how it was called. -m venv makes an environment with
// a python in it, and pip puts pytest, uv, poetry or pipenv there, as the real
// ones do. A file named broken makes installing the project fail, and one named
// nopytest makes it install everything but pytest.
const fakePython = `#!/bin/sh
echo "${0##*/} $*" >> 'LOG'
env="${0%/*}"
put() { echo '#!/bin/sh
/bin/cat "BIN/tool" > /dev/null; . "BIN/tool"' > "$1"; /bin/chmod +x "$1"; }
case "$*" in
"-m venv "*) /bin/mkdir -p "$3/bin"; /bin/cp "$0" "$3/bin/python";;
"-m pip install -r "*) [ -e broken ] && exit 1; [ -e nopytest ] || put "$env/pytest";;
"-m pip install "*) put "$env/${4%%==*}";;
esac
`

// fakeTool stands for pytest, uv, poetry and pipenv, by the name it is called.
// pytest fails without the environment a virtual environment sets.
const fakeTool = `echo "${0##*/}${*:+ $*}" >> 'LOG'
case "${0##*/}" in
pytest) echo "secret=$PRODUCTION_DATABASE_URL"; case "$0" in "$VIRTUAL_ENV"/bin/pytest) ;; *) exit 3;; esac
  case "$PATH" in "$VIRTUAL_ENV"/bin:*) ;; *) exit 4;; esac
  [ -e failing ] && exit 1; exit 0;;
uv) case "$*" in *"pip install"*) for last; do :; done; /bin/cp "$0" "${0%/*}/${last%%==*}"; exit 0;; esac;;
esac
case "${0##*/}" in
*) [ -e broken ] && exit 1; [ -z "$PRODUCTION_DATABASE_URL" ] || exit 5
  /bin/mkdir -p "${UV_PROJECT_ENVIRONMENT}/bin"; [ "$VIRTUAL_ENV" = "$UV_PROJECT_ENVIRONMENT" ] || exit 6
  /bin/cp "$0" "$UV_PROJECT_ENVIRONMENT/bin/pytest";;
esac
`

// pythonProject is a project on a machine that has a python3 and the named
// tools, and nothing else.
func pythonProject(t *testing.T, tools []string, files map[string]string) (root, bin string, calls func() []string) {
	t.Helper()
	root, bin = t.TempDir(), t.TempDir()
	temp := t.TempDir()
	log := filepath.Join(bin, "calls")
	fill := strings.NewReplacer("LOG", log, "BIN", bin).Replace
	write := func(p, body string, mode os.FileMode) {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), mode))
	}
	write(filepath.Join(bin, "python3"), fill(fakePython), 0o755)
	write(filepath.Join(bin, "tool"), fill(fakeTool), 0o644)
	for _, tool := range tools {
		write(filepath.Join(bin, tool), "#!/bin/sh\n"+fill(fakeTool), 0o755)
	}
	for name, body := range files {
		write(filepath.Join(root, name), body, 0o644)
	}
	t.Setenv("PATH", bin)
	t.Setenv("TMPDIR", temp)
	t.Setenv("VIRTUAL_ENV", "")
	t.Setenv("PRODUCTION_DATABASE_URL", "postgresql://real")
	t.Cleanup(func() {
		left, err := os.ReadDir(temp)
		require.NoError(t, err)
		require.Empty(t, left, "the environment outlived the run")
	})
	return root, bin, func() []string {
		b, err := os.ReadFile(log)
		if os.IsNotExist(err) {
			return nil
		}
		require.NoError(t, err)
		made := regexp.MustCompile(regexp.QuoteMeta(temp) + `/antifailure-python-\d+`)
		return strings.Split(strings.TrimSpace(made.ReplaceAllString(string(b), "TEMP")), "\n")
	}
}

func pytestSpec(cwd string) Spec {
	return Spec{Name: "pytest", Command: "pytest", Cwd: cwd, Timeout: time.Minute}
}

// Two checks of one project in CI: one environment, made once from every
// requirements file, and pytest runs from it with nothing of the engine's.
func TestPython_InstalledOnceInCI(t *testing.T) {
	root, _, calls := pythonProject(t, nil, map[string]string{"requirements.txt": "Django==5\n", "requirements-dev.txt": "pytest==9\n"})
	r := &Runner{Root: root, InstallPackages: true}
	for _, res := range r.Run(t.Context(), []Spec{pytestSpec(""), pytestSpec("")}) {
		require.Equal(t, VerdictPass, res.Verdict, res.Detail)
		require.Equal(t, "secret=\n", res.Output)
	}
	require.Equal(t, []string{
		"python3 -m venv TEMP/env", "python -m pip install -r requirements.txt -r requirements-dev.txt", "pytest", "pytest",
	}, calls())
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Len(t, entries, 2, "nothing is written into the checkout")
}

// Each lockfile is installed by the tool that wrote it. A GitHub runner has
// none of the three, so the tool is fetched into an environment of its own.
func TestPython_EachLockfileUsesItsOwnTool(t *testing.T) {
	for lock, want := range map[string]struct{ tool, line string }{
		"uv.lock":      {"uv", "uv sync --locked --all-packages --all-extras --all-groups"},
		"poetry.lock":  {"poetry", "poetry install --all-extras --no-interaction"},
		"Pipfile.lock": {"pipenv", "pipenv sync --dev"},
	} {
		makesEnv := []string{"python3 -m venv TEMP/env"}
		if want.tool == "uv" {
			makesEnv = nil
		}
		t.Run(lock+" with the tool", func(t *testing.T) {
			root, _, calls := pythonProject(t, []string{want.tool}, map[string]string{lock: "", "requirements.txt": ""})
			res := one(t, &Runner{Root: root, InstallPackages: true}, pytestSpec(""))
			require.Equal(t, VerdictPass, res.Verdict, res.Detail)
			require.Equal(t, append(makesEnv, want.line, "pytest"), calls())
		})
		t.Run(lock+" without it", func(t *testing.T) {
			root, _, calls := pythonProject(t, nil, map[string]string{lock: ""})
			res := one(t, &Runner{Root: root, InstallPackages: true}, pytestSpec(""))
			require.Equal(t, VerdictPass, res.Verdict, res.Detail)
			fetch := []string{"python3 -m venv TEMP/tools", "python -m pip install uv==" + pythonTools["uv"]}
			if want.tool != "uv" {
				fetch = append(fetch, "uv --no-config pip install --python TEMP/tools/bin/python --exclude-newer "+pythonToolsDate+" "+want.tool+"=="+pythonTools[want.tool])
			}
			require.Equal(t, append(append(makesEnv, fetch...), want.line, "pytest"), calls())
		})
	}
}

// A failed install is a check that could not run, never a failed change, and
// it is not tried again for the next check.
func TestPython_AFailedInstallIsNotAFailedTest(t *testing.T) {
	root, _, calls := pythonProject(t, nil, map[string]string{"requirements.txt": "pytest\n", "broken": ""})
	r := &Runner{Root: root, InstallPackages: true}
	for _, res := range r.Run(t.Context(), []Spec{pytestSpec(""), pytestSpec("")}) {
		require.Equal(t, VerdictBlocked, res.Verdict)
		require.Contains(t, res.Detail, "could not be installed: pip install -r requirements.txt failed")
	}
	require.Len(t, calls(), 2)
}

// No step of an install names a tool without its exact version.
func TestPython_EveryFetchedToolHasAnExactVersion(t *testing.T) {
	guide, err := os.ReadFile("../../../docs/src/content/docs/guides/cli-or-library.md")
	require.NoError(t, err)
	exact := regexp.MustCompile(`^(uv|poetry|pipenv)==\d+\.\d+\.\d+$`)
	for tool := range pythonTools {
		require.Contains(t, string(guide), tool+" "+pythonTools[tool], "the guide says which version is fetched")
		steps := fetchTool("/tools", tool)
		for _, s := range steps {
			require.Regexp(t, exact, s.argv[len(s.argv)-1])
			require.Contains(t, s.line, s.argv[len(s.argv)-1], "the reason names the version too")
		}
		require.Equal(t, tool+"=="+pythonTools[tool], steps[len(steps)-1].argv[len(steps[len(steps)-1].argv)-1])
	}
}

// When an install fails for a reason the engine knows, the report says it: the
// project wants another version of the tool, or an index that needs a token.
func TestPython_AFailedInstallSaysWhatItKnows(t *testing.T) {
	for name, tc := range map[string]struct {
		tools    []string
		files    map[string]string
		has, not string
	}{
		"uv in pyproject":   {nil, map[string]string{"uv.lock": "", "pyproject.toml": "[tool.uv]\nrequired-version = \">=0.5,<0.6\"\n"}, "asks for uv >=0.5,<0.6, and " + pythonTools["uv"] + " was used", "private index"},
		"uv.toml":           {nil, map[string]string{"uv.lock": "", "uv.toml": "required-version = '==0.5.1'\n"}, "asks for uv ==0.5.1", ""},
		"poetry":            {nil, map[string]string{"poetry.lock": "", "pyproject.toml": "[tool.poetry]\nrequires-poetry = \"<2\"\n"}, "asks for poetry <2, and " + pythonTools["poetry"], ""},
		"the machine's own": {[]string{"uv"}, map[string]string{"uv.lock": "", "pyproject.toml": "[tool.uv]\nrequired-version = \"<0.6\"\n"}, "could not be installed", "asks for"},
		"requirements":      {nil, map[string]string{"requirements.txt": "--extra-index-url https://bob:hunter2@pkgs.example.test/simple\npytest\n"}, "come from pkgs.example.test. A check is not given a token", "hunter2"},
		"uv registry":       {nil, map[string]string{"uv.lock": "source = { registry = \"https://pypi.org/simple\" }\nsource = { registry = \"https://pkgs.example.test/x\" }\n"}, "come from pkgs.example.test", ""},
		"poetry source":     {nil, map[string]string{"poetry.lock": "[package.source]\ntype = \"legacy\"\nurl = \"https://pkgs.example.test/x\"\n"}, "come from pkgs.example.test", ""},
		"Pipfile source":    {nil, map[string]string{"Pipfile.lock": "{\n  \"url\": \"https://pkgs.example.test/x\",\n"}, "come from pkgs.example.test", ""},
		"a poetry range":    {nil, map[string]string{"poetry.lock": "", "pyproject.toml": "requires-poetry = \">=1.8,<3.0 || ^4\"\n"}, "asks for poetry >=1.8,<3.0 || ^4, and", ""},
		"not a version":     {nil, map[string]string{"uv.lock": "", "pyproject.toml": "required-version = \">=1 @team [x](http://e) <img src=x>\"\n"}, "could not be installed", "team"},
		"a tag for one":     {nil, map[string]string{"uv.lock": "", "pyproject.toml": "required-version = \"<b>1\"\n"}, "could not be installed", "asks for"},
		"not a host":        {nil, map[string]string{"requirements.txt": "--index-url https://a*b_c~d/x\npytest\n"}, "could not be installed", "come from"},
		"only PyPI":         {nil, map[string]string{"Pipfile.lock": "{\n  \"url\": \"https://pypi.org/simple\",\n"}, "could not be installed", "come from"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.files["broken"] = ""
			root, _, _ := pythonProject(t, tc.tools, tc.files)
			res := one(t, &Runner{Root: root, InstallPackages: true}, pytestSpec(""))
			require.Equal(t, VerdictBlocked, res.Verdict)
			require.Contains(t, res.Detail, tc.has)
			if tc.not != "" {
				require.NotContains(t, res.Detail, tc.not)
			}
		})
	}
}

func TestPython_ATestThatFailsStillFails(t *testing.T) {
	root, _, _ := pythonProject(t, nil, map[string]string{"requirements.txt": "pytest\n", "failing": ""})
	res := one(t, &Runner{Root: root, InstallPackages: true}, pytestSpec(""))
	require.Equal(t, VerdictFail, res.Verdict)
	require.Equal(t, 1, res.ExitCode)
}

func TestPython_PytestNotAmongThePackagesIsBlocked(t *testing.T) {
	root, _, _ := pythonProject(t, nil, map[string]string{"requirements.txt": "Django\n", "nopytest": ""})
	res := one(t, &Runner{Root: root, InstallPackages: true}, pytestSpec(""))
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Contains(t, res.Detail, "installed from requirements.txt, and pytest is not one of them")
}

func TestPython_NothingToInstallFromSaysSo(t *testing.T) {
	root, _, calls := pythonProject(t, nil, map[string]string{"pytest.ini": ""})
	res := one(t, &Runner{Root: root, InstallPackages: true}, pytestSpec(""))
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Contains(t, res.Detail, "no lockfile or requirements file")
	require.Empty(t, calls())
}

func TestPython_NoPythonIsBlocked(t *testing.T) {
	root, bin, _ := pythonProject(t, nil, map[string]string{"requirements.txt": "pytest\n"})
	require.NoError(t, os.Remove(filepath.Join(bin, "python3")))
	res := one(t, &Runner{Root: root, InstallPackages: true}, pytestSpec(""))
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Contains(t, res.Detail, "python3 is not on PATH")
}

// A Debian without python3-venv: the reason is a line a person can run.
func TestPython_NoVenvModuleIsBlocked(t *testing.T) {
	root, bin, _ := pythonProject(t, nil, map[string]string{"requirements.txt": "pytest\n"})
	require.NoError(t, os.WriteFile(filepath.Join(bin, "python3"), []byte("#!/bin/sh\nexit 1\n"), 0o755))
	res := one(t, &Runner{Root: root, InstallPackages: true}, pytestSpec(""))
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Contains(t, res.Detail, "python3 -m venv .venv failed (exit status 1)")
}

// On a person's own machine nothing is installed: the report names the command.
func TestPython_OutsideCINothingIsInstalled(t *testing.T) {
	for file, want := range map[string]string{
		"requirements.txt": "activate it and run pip install -r requirements.txt first",
		"uv.lock":          "run uv sync --locked --all-packages --all-extras --all-groups first",
	} {
		root, _, calls := pythonProject(t, nil, map[string]string{file: ""})
		res := one(t, &Runner{Root: root}, pytestSpec(""))
		require.Equal(t, VerdictBlocked, res.Verdict)
		require.Contains(t, res.Detail, want)
		require.Empty(t, calls())
	}
}

// An environment that is there is used as it is, in CI and on a person's own
// machine: the project's .venv, also one at the root of a workspace, or the
// one that is active.
func TestPython_AnEnvironmentThatIsThereIsUsed(t *testing.T) {
	for _, where := range []string{"api/.venv", ".venv", "venv", "active"} {
		t.Run(where, func(t *testing.T) {
			root, bin, calls := pythonProject(t, nil, map[string]string{"api/requirements.txt": "pytest\n"})
			env := filepath.Join(root, where)
			if where == "active" {
				env = t.TempDir()
				t.Setenv("VIRTUAL_ENV", env)
			}
			require.NoError(t, os.MkdirAll(filepath.Join(env, "bin"), 0o755))
			tool, err := os.ReadFile(filepath.Join(bin, "tool"))
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(env, "bin", "pytest"), append([]byte("#!/bin/sh\n"), tool...), 0o755))
			for _, ci := range []bool{true, false} {
				res := one(t, &Runner{Root: root, InstallPackages: ci}, pytestSpec("api"))
				require.Equal(t, VerdictPass, res.Verdict, res.Detail)
			}
			require.Equal(t, []string{"pytest", "pytest"}, calls())
		})
	}
}

// realPytest is a pytest on PATH whose first line names this machine's own
// Python, and a project directory that Python finds the package af-present in.
func realPytest(t *testing.T, root, bin, says string) string {
	t.Helper()
	python, err := exec.LookPath("/usr/bin/python3")
	if err != nil {
		t.Skip("no /usr/bin/python3 on this machine")
	}
	pytest := filepath.Join(bin, "pytest")
	require.NoError(t, os.WriteFile(pytest, []byte("#!"+python+"\n"+says), 0o755))
	info := filepath.Join(root, "af_present-1.0.dist-info")
	require.NoError(t, os.MkdirAll(info, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(info, "METADATA"), []byte("Metadata-Version: 2.1\nName: af-present\nVersion: 1.0\n"), 0o644))
	return pytest
}

// A pytest a workflow installed beside the project's packages is used. One
// that has none of them belongs to the machine, and every import would fail in
// it, so the project's own packages are installed instead.
func TestPython_ThePytestOnPathIsUsedOnlyWhenItHasTheProjectsPackages(t *testing.T) {
	for _, tc := range []struct {
		name, needs string
		ci          bool
		verdict     string
		calls       []string
	}{
		{"has them", "af-present", true, VerdictPass, []string{"on PATH"}},
		{"has them, outside CI", "af-present", false, VerdictPass, []string{"on PATH"}},
		{"has none", "af-absent", true, VerdictPass, []string{"python3 -m venv TEMP/env", "python -m pip install -r requirements.txt", "pytest"}},
		{"has none, outside CI", "af-absent", false, VerdictBlocked, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, bin, calls := pythonProject(t, nil, map[string]string{"requirements.txt": tc.needs + "==1\npytest==9\n"})
			realPytest(t, root, bin, "print('on PATH', file=open('"+filepath.Join(bin, "calls")+"', 'a'))\n")
			res := one(t, &Runner{Root: root, InstallPackages: tc.ci}, pytestSpec(""))
			require.Equal(t, tc.verdict, res.Verdict, res.Detail)
			require.Equal(t, tc.calls, calls())
		})
	}
}

// Every kind of file is read for its packages. One package present is enough,
// and a file that names none but pytest cannot tell.
func TestPython_StandalonePytestReadsEveryFile(t *testing.T) {
	root := t.TempDir()
	pytest := realPytest(t, root, t.TempDir(), "")
	r := &Runner{Root: root}
	for body, standalone := range map[string]bool{
		"af-absent==1\npytest==9\n":        true,
		"af-absent==1\nAF_present[x]>=1\n": false,
		"pytest==9\n":                      false,
		"[[package]]\nname = \"af-absent\"\n\n[[package]]\nname = \"af-present\"\n":            false,
		"[[package]]\nname = \"af-absent\"\n":                                                  true,
		"{\n    \"default\": {\n        \"af-present\": {\n            \"version\": \"==1\"\n": false,
		"{\n    \"default\": {\n        \"af-absent\": {\n            \"version\": \"==1\"\n":  true,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(root, "lock"), []byte(body), 0o644))
		require.Equal(t, standalone, r.standalonePytest(t.Context(), pytest, root, []string{"lock"}), body)
	}
}
