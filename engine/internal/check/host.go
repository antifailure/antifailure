package check

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const dockerUnavailable = "it needs Docker, and Docker could not be reached"

// killGrace is how long a host check's output may stay open after its process
// has exited before the wait gives up on it. A child that daemonised and kept
// the pipe is the case it exists for; without it the wait would hang on a pipe
// nothing will ever close.
const killGrace = 5 * time.Second

// runOnHost runs argv on the machine the engine is on. The command is never
// handed to a shell: exec.Command takes the program and its arguments as a list,
// so an argument containing a space, a quote or a semicolon arrives as exactly
// one argument and nothing in it is interpreted.
func (r *Runner) runOnHost(ctx context.Context, s Spec) outcome {
	// The environment is judged before anything starts. A check that names a
	// secret, or a name the engine treats as a credential, is not run at all: the
	// manifest is untrusted on a pull request, so the allowlist alone is not the
	// only line.
	if why := r.envRefusal(s); why != "" {
		return outcome{blocked: why}
	}

	dir, err := resolveCwd(r.Root, s.Cwd)
	if err != nil {
		return outcome{blocked: err.Error()}
	}

	if why := r.preparePackages(ctx, s, dir); why != "" {
		return outcome{blocked: why}
	}
	venv, why := r.preparePython(ctx, s, dir)
	if why != "" {
		return outcome{blocked: why}
	}

	// The timeout is the check's own, and it is applied here rather than left to
	// the caller so that a check stopped by its timeout is told apart from one
	// the caller stopped: the first is a failure of the check, the second is a
	// gap in the run.
	cctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()

	var out Output
	argv := throughCorepack(append([]string{s.Command}, s.Args...))
	if venv != "" {
		argv[0] = venvProgram(venv, s.Command)
	}
	cmd := exec.CommandContext(cctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = AllowedEnv(os.Environ(), s.Env, r.Env, r.Refused)
	if s.overlapProbe != "" {
		cmd.Env = append(cmd.Env, "AF_OVERLAP_PROBE="+s.overlapProbe, "AF_OVERLAP_TAG="+s.overlapTag)
	}
	if s.deliverySink != "" {
		cmd.Env = append(cmd.Env, "AF_DELIVERY_SINK="+s.deliverySink)
	}
	if venv != "" {
		cmd.Env = append(cmd.Env, venvEnv(venv)...)
	}
	// Stdin is left nil, which os/exec connects to the null device. A check that
	// waits for input would otherwise hang until its timeout, and a prompt that
	// nobody can answer is a hang, not a finding.
	cmd.Stdin = nil
	cmd.Stdout = &out
	var diagnostic Output
	cmd.Stderr = &diagnostic
	if !s.journeyPrefix {
		cmd.Stderr = &out
	}
	cmd.WaitDelay = killGrace
	if s.journeyPrefix {
		// A helper can inherit stderr after the adapter returns. Bound the drain
		// per invocation because all prefixes share the timeout.
		cmd.WaitDelay = 25 * time.Millisecond
	}
	configureProcessGroup(cmd)

	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return outcome{blocked: fmt.Sprintf("command not found on PATH: %s", s.Command)}
		}
		return outcome{blocked: fmt.Sprintf("could not start %s: %v", s.Command, err)}
	}
	waitErr := cmd.Wait()

	// The caller's context is checked first. When it ended the run, the process
	// was killed by it, and an exit status read from a killed process is not a
	// finding about the change.
	if ctx.Err() != nil {
		return outcome{blocked: "was not run: " + ctx.Err().Error()}
	}
	if cctx.Err() != nil {
		return outcome{timedOut: true, output: out.String(), seam: out.seam()}
	}
	if cmd.ProcessState == nil {
		return outcome{blocked: fmt.Sprintf("could not read the exit status of %s: %v", s.Command, waitErr)}
	}
	o := outcome{exitCode: cmd.ProcessState.ExitCode(), signal: signalOf(cmd.ProcessState), output: out.String(), seam: out.seam()}
	failureText := o.output
	// Separate pipes have no reliable relative order. A diagnostic alone
	// can explain a failure only when the adapter supplied no other output.
	if s.journeyPrefix && strings.TrimSpace(failureText) == "" {
		failureText = diagnostic.String()
	}
	if o.signal == "" && blamesDocker(o.exitCode, failureText) && r.DockerDown != nil && r.DockerDown(ctx) {
		// A fixed sentence, so that ten checks stopped by one missing Docker read as
		// one cause.
		o.blocked = dockerUnavailable
	}
	return o
}

// resolveCwd turns a check's working directory into a real path inside the
// repository, or says why it cannot. Two escapes are refused: a path that
// leaves the root once cleaned (../), and a path that stays inside by its name
// but resolves outside through a symlink. The second is checked after the
// symlinks are followed, because checking the name alone would let a link
// planted in the repository point a check at the rest of the disk.
func resolveCwd(root, cwd string) (string, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("the repository root cannot be read: %w", err)
	}
	if filepath.IsAbs(cwd) {
		return "", errOutsideRoot
	}
	dir := root
	if cwd != "" {
		dir = filepath.Join(root, filepath.FromSlash(cwd))
	}
	if !within(root, dir) {
		return "", errOutsideRoot
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", errNoDirectory
	}
	if !within(realRoot, resolved) {
		return "", errOutsideRoot
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", errNoDirectory
	}
	return resolved, nil
}

// within reports whether p is base or lies beneath it, judged on the cleaned
// paths. A relative path that climbs out of base starts with "..", which is
// what this refuses.
func within(base, p string) bool {
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(p))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
