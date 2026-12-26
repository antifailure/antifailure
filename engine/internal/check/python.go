package check

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

// PythonLockfiles are the files that pin a Python project's packages, in the
// order that decides when a directory holds two.
var PythonLockfiles = []string{"uv.lock", "poetry.lock", "Pipfile.lock"}

// PythonRequirements are the requirements files read when there is no lockfile.
// All that exist are installed together, because the one for tests often names
// only what the tests add. Detection looks for pytest in the same files.
var PythonRequirements = []string{
	"requirements.txt", "requirements-dev.txt", "requirements-test.txt",
	"dev-requirements.txt", "test-requirements.txt",
	"requirements/dev.txt", "requirements/test.txt",
}

// pythonTools are the versions fetched when the machine has none of its own.
// They are exact, so that a release made this morning, bad by accident or on
// purpose, does not run in a customer's CI. They change here and nowhere else.
var pythonTools = map[string]string{
	"uv":     "0.13.17",
	"poetry": "2.5.3",
	"pipenv": "2026.13.1",
}

// pythonToolsDate holds back what poetry and pipenv depend on in the same way:
// nothing that was uploaded after it is installed with them.
const pythonToolsDate = "2026-12-17T00:00:00Z"

// probeTimeout bounds asking an interpreter which packages it has.
const probeTimeout = 20 * time.Second

// pythonPackages is what one project's install came to: the directory that
// holds everything it made, the environment inside it, or why there is none.
type pythonPackages struct {
	temp, venv, why string
}

// preparePython finds the pytest that has the project's packages, and in a CI
// job makes one when there is none. It returns the virtual environment to run
// from, which is empty when the pytest on PATH is the one, or why the check
// cannot run.
//
// The environment is a temporary directory outside the checkout, removed when
// the run ends. It is never kept for the next run: a check can write to it, so
// one pull request could otherwise decide what the next one runs.
func (r *Runner) preparePython(ctx context.Context, s Spec, dir string) (venv, why string) {
	if s.Command != "pytest" {
		return "", ""
	}
	if v := os.Getenv("VIRTUAL_ENV"); v != "" && hasPytest(v) {
		return v, ""
	}
	root, err := filepath.EvalSymlinks(r.Root)
	if err != nil {
		return "", ""
	}
	for d := dir; within(root, d); d = filepath.Dir(d) {
		for _, name := range []string{".venv", "venv"} {
			if v := filepath.Join(d, name); hasPytest(v) {
				return v, ""
			}
		}
		if d == root {
			break
		}
	}
	at, files := findPython(root, dir)
	onPath, err := exec.LookPath("pytest")
	if err == nil && !r.standalonePytest(ctx, onPath, at, files) {
		return "", ""
	}
	if files == nil {
		return "", noPythonFiles
	}
	if !r.InstallPackages {
		return "", "the project's Python packages are not installed: " + pythonAdvice(files)
	}
	if done, ok := r.python[at]; ok {
		return done.venv, done.why
	}
	p := r.installPython(ctx, at, files)
	if ctx.Err() != nil && p.why != "" {
		// The run was stopped, which says nothing about the project.
		return "", p.why
	}
	if r.python == nil {
		r.python = map[string]pythonPackages{}
	}
	r.python[at] = p
	return p.venv, p.why
}

// removePython deletes every environment the run made.
func (r *Runner) removePython() {
	for _, p := range r.python {
		if p.temp != "" {
			_ = os.RemoveAll(p.temp)
		}
	}
	r.python = nil
}

const noPythonFiles = "pytest is not installed, and the project has no lockfile or requirements file to install it from"

// findPython is the nearest directory, from dir up to root, that says which
// packages the project has, and the files that say it.
func findPython(root, dir string) (at string, files []string) {
	for d := dir; within(root, d); d = filepath.Dir(d) {
		if files = pythonFiles(d); files != nil {
			return d, files
		}
		if d == root {
			break
		}
	}
	return "", nil
}

// pythonFiles is what a directory's packages are installed from: one lockfile,
// or every requirements file, or nothing.
func pythonFiles(dir string) []string {
	for _, f := range PythonLockfiles {
		if exists(filepath.Join(dir, f)) {
			return []string{f}
		}
	}
	var out []string
	for _, f := range PythonRequirements {
		if exists(filepath.Join(dir, filepath.FromSlash(f))) {
			out = append(out, f)
		}
	}
	return out
}

// pythonInstall is the command that installs what the files name, as a person
// would type it. Extras and groups are included, because that is where a
// project keeps what its tests need.
func pythonInstall(files []string) []string {
	switch files[0] {
	case "uv.lock":
		return []string{"uv", "sync", "--locked", "--all-packages", "--all-extras", "--all-groups"}
	case "poetry.lock":
		return []string{"poetry", "install", "--all-extras", "--no-interaction"}
	case "Pipfile.lock":
		return []string{"pipenv", "sync", "--dev"}
	}
	argv := []string{"pip", "install"}
	for _, f := range files {
		argv = append(argv, "-r", f)
	}
	return argv
}

// pythonAdvice says what to run on a person's own machine. uv makes a .venv in
// the project, which is found there. The others need one to be active.
func pythonAdvice(files []string) string {
	line := strings.Join(pythonInstall(files), " ")
	if files[0] == "uv.lock" {
		return "run " + line + " first"
	}
	return "make a virtual environment, activate it and run " + line + " first"
}

// installPython installs what files name into a new environment. uv, poetry and
// pipenv come from the machine, or from PyPI into an environment of their own
// when it has none: a GitHub runner has Python and none of the three.
func (r *Runner) installPython(ctx context.Context, dir string, files []string) pythonPackages {
	temp, err := os.MkdirTemp("", "antifailure-python-")
	if err != nil {
		return pythonPackages{why: fmt.Sprintf("the project's packages could not be installed: no temporary directory: %v", err)}
	}
	venv, tools := filepath.Join(temp, "env"), filepath.Join(temp, "tools")
	argv := pythonInstall(files)
	tool, line, fetched := argv[0], displayCommand(argv[0], argv[1:]), false
	// Named with .venv and not with the temporary directory, so that a person can
	// run the line and see what it says.
	makeVenv := pythonCommand() + " -m venv .venv"

	var steps []installStep
	if tool != "uv" {
		// uv makes the environment itself, with the Python the project asks for.
		steps = append(steps, installStep{makeVenv, []string{pythonCommand(), "-m", "venv", venv}})
	}
	if tool == "pip" {
		argv = append([]string{venvProgram(venv, "python"), "-m"}, argv...)
	} else if _, err := exec.LookPath(tool); err != nil {
		argv = append([]string{venvProgram(tools, tool)}, argv[1:]...)
		steps = append(steps, installStep{makeVenv, []string{pythonCommand(), "-m", "venv", tools}})
		steps = append(steps, fetchTool(tools, tool)...)
		fetched = true
	}
	steps = append(steps, installStep{line, argv})

	why := r.install(ctx, dir, steps, append(venvEnv(venv), "UV_PROJECT_ENVIRONMENT="+venv))
	if why != "" && ctx.Err() == nil {
		if fetched {
			why += toolVersionHint(dir, tool)
		}
		why += privateIndexHint(dir, files)
	}
	if why == "" && !hasPytest(venv) {
		why = fmt.Sprintf("the project's packages were installed from %s, and pytest is not one of them", strings.Join(files, " and "))
	}
	if why != "" {
		_ = os.RemoveAll(temp)
		return pythonPackages{why: why}
	}
	return pythonPackages{temp: temp, venv: venv}
}

// fetchTool installs one tool at its exact version. uv depends on nothing. The
// other two depend on many packages, so uv installs them, because it can leave
// out whatever is newer than a date. The project's own uv settings are not read.
func fetchTool(tools, tool string) []installStep {
	pin := func(name string) string { return name + "==" + pythonTools[name] }
	steps := []installStep{{"pip install " + pin("uv"), []string{venvProgram(tools, "python"), "-m", "pip", "install", pin("uv")}}}
	if tool != "uv" {
		steps = append(steps, installStep{"uv pip install " + pin(tool), []string{
			venvProgram(tools, "uv"), "--no-config", "pip", "install",
			"--python", venvProgram(tools, "python"), "--exclude-newer", pythonToolsDate, pin(tool),
		}})
	}
	return steps
}

// wantedToolVersion finds the version of uv or poetry that a project asks for.
var wantedToolVersion = map[string]*regexp.Regexp{
	"uv":     regexp.MustCompile(`(?m)^\s*required-version\s*=\s*["']([^"'\n]{1,60})["']`),
	"poetry": regexp.MustCompile(`(?m)^\s*requires-poetry\s*=\s*["']([^"'\n]{1,60})["']`),
}

// Both texts below go into a report, so only one that is a version or a host and
// nothing else is quoted.
var (
	versionSpecifier = regexp.MustCompile(`^\s*[<>=!~^]{0,3}\s*\d[A-Za-z0-9.*+-]*(?:\s*(?:,|\|\|?)?\s*[<>=!~^]{1,3}\s*\d[A-Za-z0-9.*+-]*)*\s*$`)
	hostName         = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}$`)
)

// toolVersionHint says which version the project asks for and which one was
// fetched, so that a pin that does not fit reads as that.
func toolVersionHint(dir, tool string) string {
	want := wantedToolVersion[tool]
	if want == nil {
		return ""
	}
	for _, name := range []string{"uv.toml", "pyproject.toml"} {
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		if m := want.FindSubmatch(body); m != nil && versionSpecifier.Match(m[1]) {
			return fmt.Sprintf(". The project asks for %s %s, and %s was used. If that does not fit, install the version it needs before af ci", tool, m[1], pythonTools[tool])
		}
	}
	return ""
}

// indexURL finds the package indexes that a lockfile or requirements file names.
var indexURL = regexp.MustCompile(`(?m)(?:^\s*(?:--index-url|--extra-index-url|-i)[ =]\s*|\bregistry = "|^\s*"?url"?\s*[=:]\s*")(https?://[^\s"]+)`)

// privateIndexHint names the first index that is not PyPI. Only its host is
// shown, because an address can hold a password.
func privateIndexHint(dir string, files []string) string {
	for _, f := range files {
		body, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil {
			continue
		}
		for _, m := range indexURL.FindAllSubmatch(body, -1) {
			u, err := url.Parse(string(m[1]))
			if err != nil || !hostName.MatchString(u.Hostname()) || u.Hostname() == "pypi.org" || u.Hostname() == "files.pythonhosted.org" {
				continue
			}
			return fmt.Sprintf(". Some packages come from %s. A check is not given a token for a private index, so install the packages before af ci if it needs one", u.Hostname())
		}
	}
	return ""
}

// packageName finds the packages a lockfile or a requirements file names. It
// also takes a few keys of a lockfile for names, which no Python has installed.
var packageName = regexp.MustCompile(`(?m)^(?:name = "([\w.-]+)"|\s+"([\w.-]+)": \{|([A-Za-z0-9][\w.-]*))`)

// testOnly are the packages a pytest installed on its own has.
var testOnly = []string{"pytest", "iniconfig", "packaging", "pluggy", "pygments", "colorama", "exceptiongroup", "tomli", "pip", "setuptools", "wheel"}

// standalonePytest reports that the pytest on PATH belongs to the machine and
// not to this project: its Python has none of the packages the project names.
// Every import would fail in it, and the report would blame the change. When it
// cannot tell, it says no, and the pytest a workflow set up is used.
func (r *Runner) standalonePytest(ctx context.Context, pytest, dir string, files []string) bool {
	script, err := os.ReadFile(pytest)
	if err != nil || !strings.HasPrefix(string(script), "#!") {
		return false
	}
	first, _, _ := strings.Cut(string(script[2:]), "\n")
	python := strings.TrimSpace(first)
	if !filepath.IsAbs(python) || !strings.Contains(filepath.Base(python), "python") {
		return false
	}
	var names []string
	for _, f := range files {
		body, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil {
			return false
		}
		for _, m := range packageName.FindAllStringSubmatch(string(body), -1) {
			name := strings.ToLower(m[1] + m[2] + m[3])
			if !slices.Contains(testOnly, name) && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		return false
	}
	const ask = `import sys
from importlib.metadata import distribution
for name in sys.stdin.read().split():
    try:
        distribution(name)
    except Exception:
        continue
    print("present")
    break
else:
    print("none")`
	cctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, python, "-c", ask)
	cmd.Dir = dir
	cmd.Env = AllowedEnv(os.Environ(), nil, r.Env, r.Refused)
	cmd.Stdin = strings.NewReader(strings.Join(names, "\n"))
	cmd.WaitDelay = killGrace
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) == "none"
}

func hasPytest(venv string) bool { return exists(venvProgram(venv, "pytest")) }

// venvProgram is where a virtual environment keeps a program.
func venvProgram(venv, name string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(venv, "Scripts", name+".exe")
	}
	return filepath.Join(venv, "bin", name)
}

// venvEnv is what activating a virtual environment sets, so a test that starts
// python gets the same one.
func venvEnv(venv string) []string {
	return []string{
		"VIRTUAL_ENV=" + venv,
		"PATH=" + filepath.Dir(venvProgram(venv, "python")) + string(os.PathListSeparator) + os.Getenv("PATH"),
	}
}

func pythonCommand() string {
	if runtime.GOOS == "windows" {
		return "python"
	}
	return "python3"
}
