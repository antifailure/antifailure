package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// installTimeout bounds installing a project's packages. It is apart from the
// check's own timeout, which is about the tests.
const installTimeout = 10 * time.Minute

// nodeLockfiles maps each lockfile to the command that installs exactly what it
// names. The order decides when a directory holds two, and follows detection's.
var nodeLockfiles = []struct {
	file string
	argv []string
}{
	{"pnpm-lock.yaml", []string{"pnpm", "install", "--frozen-lockfile"}},
	{"yarn.lock", []string{"yarn", "install", "--frozen-lockfile"}},
	{"bun.lockb", []string{"bun", "install", "--frozen-lockfile"}},
	{"bun.lock", []string{"bun", "install", "--frozen-lockfile"}},
	{"package-lock.json", []string{"npm", "ci", "--no-audit", "--no-fund"}},
	{"npm-shrinkwrap.json", []string{"npm", "ci", "--no-audit", "--no-fund"}},
}

// preparePackages makes sure a check run through a Node package manager has its
// packages. Without them the script's program is missing, the manager exits
// non-zero, and the report would blame the change for a machine nobody set up.
//
// It returns why the check cannot run, or nothing. Packages are installed only
// when InstallPackages is set, which is a CI job: on a person's own machine the
// report names the command, and their checkout is left alone.
func (r *Runner) preparePackages(ctx context.Context, s Spec, dir string) string {
	switch s.Command {
	case "npm", "pnpm", "yarn", "bun":
	default:
		return ""
	}
	root, err := filepath.EvalSymlinks(r.Root)
	if err != nil {
		return ""
	}
	at, argv, needs, present := findNode(root, dir)
	if present || !needs {
		return ""
	}
	if argv == nil {
		return noNodeLockfile
	}
	line := displayCommand(argv[0], argv[1:])
	if !r.InstallPackages {
		return fmt.Sprintf("the project's packages are not installed: run %s first", line)
	}
	if why, done := r.installed[at]; done {
		return why
	}
	why := r.install(ctx, at, []installStep{{line, throughCorepack(argv)}}, nil)
	if ctx.Err() != nil {
		return why
	}
	if r.installed == nil {
		r.installed = map[string]string{}
	}
	r.installed[at] = why
	return why
}

const noNodeLockfile = "the project's packages are not installed, and it has no lockfile to install them from"

// findNode looks from dir up to root for a Node project's lockfile: where it
// is, the command that installs what it names, whether any package.json on the
// way names packages at all, and whether they are already there.
func findNode(root, dir string) (at string, argv []string, needs, present bool) {
	for d := dir; within(root, d); d = filepath.Dir(d) {
		if exists(filepath.Join(d, "node_modules")) || exists(filepath.Join(d, ".pnp.cjs")) {
			present = true
		}
		needs = needs || declaresPackages(filepath.Join(d, "package.json"))
		for _, l := range nodeLockfiles {
			if argv == nil && exists(filepath.Join(d, l.file)) {
				at, argv = d, l.argv
			}
		}
		if d == root {
			break
		}
	}
	if argv != nil && argv[0] == "yarn" && exists(filepath.Join(at, ".yarnrc.yml")) {
		// Yarn 2 and later refuse the old flag's name.
		argv = []string{"yarn", "install", "--immutable"}
	}
	return at, argv, needs, present
}

// installStep is one command of an install, and the line that names it.
type installStep struct {
	line string
	argv []string
}

// install runs an install's steps under one timeout, with the environment a
// check gets, so a package's own scripts see no more than the tests would.
// extra is what the engine itself adds to it.
func (r *Runner) install(ctx context.Context, dir string, steps []installStep, extra []string) string {
	cctx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()
	for _, s := range steps {
		var out Output
		cmd := exec.CommandContext(cctx, s.argv[0], s.argv[1:]...)
		cmd.Dir = dir
		cmd.Env = append(AllowedEnv(os.Environ(), nil, r.Env, r.Refused), extra...)
		cmd.Stdout = &out
		cmd.Stderr = &out
		cmd.WaitDelay = killGrace
		configureProcessGroup(cmd)
		err := cmd.Run()
		switch {
		case err == nil:
			continue
		case ctx.Err() != nil:
			return "was not run: " + ctx.Err().Error()
		case cctx.Err() != nil:
			return fmt.Sprintf("the project's packages could not be installed: %s took longer than %s", s.line, installTimeout)
		case errors.Is(err, exec.ErrNotFound):
			return fmt.Sprintf("the project's packages could not be installed: %s is not on PATH", s.argv[0])
		}
		return fmt.Sprintf("the project's packages could not be installed: %s failed (%v). Run it in that directory to see why", s.line, err)
	}
	return ""
}

// throughCorepack runs pnpm or yarn through corepack, which ships with Node,
// when the manager itself is not on the machine. A GitHub runner has no pnpm.
func throughCorepack(argv []string) []string {
	if argv[0] != "pnpm" && argv[0] != "yarn" {
		return argv
	}
	if _, err := exec.LookPath(argv[0]); err == nil {
		return argv
	}
	if _, err := exec.LookPath("corepack"); err != nil {
		return argv
	}
	return append([]string{"corepack"}, argv...)
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// declaresPackages reports whether a package.json names anything to install.
func declaresPackages(p string) bool {
	b, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	var pkg struct {
		Dependencies    map[string]any `json:"dependencies"`
		DevDependencies map[string]any `json:"devDependencies"`
	}
	return json.Unmarshal(b, &pkg) == nil && len(pkg.Dependencies)+len(pkg.DevDependencies) > 0
}

// NodeLockfiles are the names of the lockfiles an install knows. Detection
// drafts a check in a container only when one of them is there.
func NodeLockfiles() []string {
	var out []string
	for _, l := range nodeLockfiles {
		out = append(out, l.file)
	}
	return out
}
