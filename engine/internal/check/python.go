package check

import (
	"context"
	"fmt"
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
	at, files := "", []string(nil)
	for d := dir; within(root, d); d = filepath.Dir(d) {
		for _, name := range []string{".venv", "venv"} {
			if v := filepath.Join(d, name); hasPytest(v) {
				return v, ""
			}
		}
		if files == nil {
			at, files = d, pythonFiles(d)
		}
		if d == root {
			break
		}
	}
	onPath, err := exec.LookPath("pytest")
	if err == nil && !r.standalonePytest(ctx, onPath, at, files) {
		return "", ""
	}
	if files == nil {
		return "", "pytest is not installed, and the project has no lockfile or requirements file to install it from"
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
	tool, line := argv[0], displayCommand(argv[0], argv[1:])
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
		steps = append(steps,
			installStep{makeVenv, []string{pythonCommand(), "-m", "venv", tools}},
			installStep{"pip install " + tool, []string{venvProgram(tools, "python"), "-m", "pip", "install", tool}})
	}
	steps = append(steps, installStep{line, argv})

	why := r.install(ctx, dir, steps, append(venvEnv(venv), "UV_PROJECT_ENVIRONMENT="+venv))
	if why == "" && !hasPytest(venv) {
		why = fmt.Sprintf("the project's packages were installed from %s, and pytest is not one of them", strings.Join(files, " and "))
	}
	if why != "" {
		_ = os.RemoveAll(temp)
		return pythonPackages{why: why}
	}
	return pythonPackages{temp: temp, venv: venv}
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
