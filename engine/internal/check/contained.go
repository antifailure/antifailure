package check

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A check that names an image runs in a container of its own. A check on the
// host runs as the engine's user, so whatever it is handed, it can read the
// engine's variables out of /proc, and on a CI machine it can usually become
// root. In the container there is nothing to read: no engine variable, no
// process of the host, no Docker socket and no credential from the checkout.

// The installer prepares one volume with the checkout, home directory and
// installed packages. Each test gets a fresh copy.
const (
	ContainedRoot  = "/work"
	containedSrc   = ContainedRoot + "/src"
	containedTools = ContainedRoot + "/tools"
	containedVenv  = ContainedRoot + "/env"
	// ContainedPath is put before the image's own PATH.
	ContainedPath = containedVenv + "/bin:" + containedTools + "/bin:" + containedTools + "/node_modules/.bin"
)

// Handoff is the first line printed by the launcher, before exec.
const Handoff = "af-check-handoff\n"

// ContainedShell starts the program of a check. The program and its arguments
// are the shell's own arguments, so nothing in them is interpreted.
var ContainedShell = []string{"/bin/sh", "-c",
	`PATH="` + ContainedPath + `:$PATH"; export PATH; command -v "$1" >/dev/null || exit 125; printf '%s' '` + Handoff + `'; exec "$@"`, "af-start"}

// ContainedEnv is what a contained check's environment holds besides the
// address of the environment's database and its proxy.
var ContainedEnv = []string{
	"CI=true",
	"HOME=" + ContainedRoot + "/home",
	"USER=tests",
	"GOPATH=" + ContainedRoot + "/home/go",
	"GOPROXY=https://proxy.golang.org",
	"LANG=C.UTF-8",
	"VIRTUAL_ENV=" + containedVenv,
	"UV_PROJECT_ENVIRONMENT=" + containedVenv,
	"UV_PYTHON_DOWNLOADS=never",
	"PIP_DISABLE_PIP_VERSION_CHECK=1",
	"COREPACK_ENABLE_DOWNLOAD_PROMPT=0",
}

// PackageRegistries are the only hosts an install can reach.
var PackageRegistries = []string{
	"registry.npmjs.org", "registry.yarnpkg.com", "repo.yarnpkg.com",
	"pypi.org", "files.pythonhosted.org", "proxy.golang.org", "sum.golang.org",
}

// Container runs contained checks. The engine supplies it.
type Container interface {
	// Prepare copies the checkout into a new volume and runs script there with a
	// shell, in dir, reaching the package registries and nothing else. The handle
	// names the volume for Exec. A script that fails is reported in the result,
	// and an error is a container that could not run at all.
	Prepare(ctx context.Context, image, script, dir string, timeout time.Duration) (handle string, res ExecResult, err error)
	// Exec runs argv on a prepared volume, on the environment's own network.
	Exec(ctx context.Context, handle, image string, argv []string, dir string, timeout time.Duration) (ExecResult, error)
	// Close removes everything Prepare made.
	Close()
}

// prepared is what preparing one project came to.
type prepared struct {
	handle, why, output, note string
}

// runContained installs the project's packages, once for each image and
// project, and runs the check beside them.
func (r *Runner) runContained(ctx context.Context, s Spec) (result outcome) {
	if r.Container == nil {
		return outcome{blocked: "a check with an image needs a running environment"}
	}
	dir, err := resolveCwd(r.Root, s.Cwd)
	if err != nil {
		return outcome{blocked: err.Error()}
	}
	root, err := filepath.EvalSymlinks(r.Root)
	if err != nil {
		return outcome{blocked: err.Error()}
	}
	in := func(d string) string {
		rel, err := filepath.Rel(root, d)
		if err != nil || rel == "." {
			return containedSrc
		}
		return containedSrc + "/" + filepath.ToSlash(rel)
	}
	at, script, line, why := containedInstall(root, dir, s.Command)
	if why != "" {
		return outcome{blocked: why}
	}
	p := r.prepareContained(ctx, s, in(at), at, script, line)
	defer func() { result.setupNote = p.note }()
	if p.why != "" {
		return outcome{blocked: p.why, output: p.output}
	}
	res, err := r.Container.Exec(ctx, p.handle, s.Image, append([]string{s.Command}, s.Args...), in(dir), s.Timeout)
	switch {
	case ctx.Err() != nil:
		return outcome{blocked: "was not run: " + ctx.Err().Error()}
	case err != nil:
		return outcome{blocked: err.Error()}
	case !res.TimedOut && s.Command == "pytest" && res.ExitCode == 5:
		return outcome{blocked: "pytest collected no tests", output: res.Output}
	// The shell can still fail after command lookup, for example when a
	// script names a missing interpreter. Never accept an ambiguous status
	// as proof of success. A failure inside npm still counts as a failure.
	case !res.TimedOut && res.NotStarted:
		return outcome{blocked: fmt.Sprintf("%s could not be started in %s", s.Command, s.Image), output: res.Output}
	case !res.TimedOut && (res.ExitCode == 126 || res.ExitCode == 127):
		if s.ExpectExit == res.ExitCode || strings.HasPrefix(res.Output, "af-start:") {
			return outcome{blocked: fmt.Sprintf("could not confirm that %s started in %s (exit %d)", s.Command, s.Image, res.ExitCode), output: res.Output}
		}
	}
	return outcome{exitCode: res.ExitCode, timedOut: res.TimedOut, output: res.Output, digest: res.ImageDigest}
}

// prepareContained installs the packages of one project in one image, once, however
// many checks ask for them at the same time.
func (r *Runner) prepareContained(ctx context.Context, s Spec, dir, at, script, line string) prepared {
	key := s.Image + "\x00" + at + "\x00" + script
	r.preparing.Lock()
	defer r.preparing.Unlock()
	p, done := r.prepared[key]
	if !done {
		handle, res, err := r.Container.Prepare(ctx, s.Image, script, dir, installTimeout)
		p = prepared{handle: handle, note: res.SetupNote}
		switch {
		case ctx.Err() != nil:
			p.why = "was not run: " + ctx.Err().Error()
		case err != nil:
			p.why = err.Error()
		case res.TimedOut:
			p.why, p.output = fmt.Sprintf("the project's packages could not be installed: %s took longer than %s", line, installTimeout), res.Output
		case res.ExitCode == noPytestExit:
			p.why = "the project's packages were installed, and pytest is not one of them"
		case res.ExitCode != 0:
			p.why, p.output = fmt.Sprintf("the project's packages could not be installed: %s failed (exit status %d)", line, res.ExitCode), res.Output
		}
		if r.prepared == nil {
			r.prepared = map[string]prepared{}
		}
		r.prepared[key] = p
	}
	return p
}

// noPytestExit is how the install script says pytest is missing.
const noPytestExit = 97

// containedInstall is the script that installs a check's packages, the
// directory it runs in, and the line that names it in a report. The script is
// empty when the command needs none. Every word in it is written here: nothing
// from the repository reaches the shell.
func containedInstall(root, dir, command string) (at, script, line, why string) {
	switch {
	case slices.Contains([]string{"npm", "pnpm", "yarn", "bun", "npx", "node"}, command):
		at, argv, needs, _ := findNode(root, dir)
		// A project with no dependencies can still need the manager itself.
		if !needs && (argv == nil || argv[0] == "npm") {
			return dir, "", "", ""
		}
		if argv == nil {
			return "", "", "", noNodeLockfile
		}
		script = strings.Join(argv, " ")
		switch argv[0] {
		case "pnpm", "yarn":
			// Newer Node images have no corepack, and older ones have a yarn that
			// is not the one the project names.
			script = "npm install --silent --prefix " + containedTools + " corepack\n" +
				"mkdir -p " + containedTools + "/bin\n" +
				"corepack enable --install-directory " + containedTools + "/bin pnpm yarn\n" + script
		case "bun":
			script = "command -v bun || npm install --silent --prefix " + containedTools + " bun\n" + script
		}
		return at, script, strings.Join(argv, " "), ""
	case command == "go":
		for d := dir; within(root, d); d = filepath.Dir(d) {
			if exists(filepath.Join(d, "go.mod")) {
				if exists(filepath.Join(d, "go.sum")) && !exists(filepath.Join(d, "vendor", "modules.txt")) {
					const download = "go mod download"
					return d, download, download, ""
				}
				break
			}
			if d == root {
				break
			}
		}
	case slices.Contains([]string{"pytest", "python", "python3"}, command):
		at, files := findPython(root, dir)
		if files == nil {
			if command == "pytest" {
				return "", "", "", noPythonFiles
			}
			return dir, "", "", ""
		}
		argv := pythonInstall(files)
		script = "python3 -m venv " + containedVenv + "\n"
		if tool := argv[0]; tool != "pip" {
			script += "python3 -m venv " + containedTools + "\n" + containedTools + "/bin/pip install " + tool + "\n"
		}
		script += strings.Join(argv, " ")
		if command == "pytest" {
			script += fmt.Sprintf("\n[ -e %s/bin/pytest ] || exit %d", containedVenv, noPytestExit)
		}
		return at, script, strings.Join(argv, " "), ""
	}
	return dir, "", "", ""
}

// closeContained removes the containers and volumes of the run.
func (r *Runner) closeContained() {
	if len(r.prepared) > 0 {
		r.Container.Close()
	}
	r.prepared = nil
}
