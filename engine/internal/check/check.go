// Package check runs the plain commands a manifest declares: a unit suite, a
// type checker, a linter. Each one is judged by its exit status and nothing
// else, so the verdict does not depend on how the command words its output.
//
// The commands run one after another in the order the manifest declares them.
// That is deliberate and not a missed optimisation: checks share the database
// branch and the service containers, and two of them running together can
// write over each other's rows. Running them in parallel is a separate
// decision, to be made when a check is shown to need it.
package check

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Verdicts a check can reach. They mean what they mean for a workflow: pass is
// the status the check expects, fail is a finding about the change, and blocked
// is a check that could not be run at all, which counts against nothing.
const (
	VerdictPass    = "pass"
	VerdictFail    = "fail"
	VerdictBlocked = "blocked"
)

// Spec is one check, ready to run. It is what the runner executes, built from
// the manifest's schema.Check by FromSchema so the two cannot drift apart in
// the fields they share.
type Spec struct {
	Name    string
	Command string
	Args    []string
	// Cwd is relative to the repository root, or relative to the service's
	// working directory when Service is set. Empty is the root or the service's
	// own working directory.
	Cwd     string
	Service string
	Timeout time.Duration
	// ExpectExit is the status that means the check passed.
	ExpectExit int
	// Inputs are the globs, relative to Root, of the files the result depends on.
	// A check with inputs is cached: see Runner.CacheDir and cacheKey.
	Inputs []string
}

// FromSchema builds the Spec for a manifest check. The timeout is the one the
// check names, or the default, so a Spec always carries a usable duration.
func FromSchema(c schema.Check) Spec {
	return Spec{
		Name:       c.Name,
		Command:    c.Command,
		Args:       append([]string(nil), c.Args...),
		Cwd:        c.Cwd,
		Service:    c.Service,
		Timeout:    c.EffectiveTimeout(),
		ExpectExit: c.ExpectExit,
		Inputs:     append([]string(nil), c.Inputs...),
	}
}

// Result is the outcome of one check.
type Result struct {
	Name    string
	Verdict string
	// Detail says why the check did not pass: the status it exited with and the
	// tail of its output for a failure, or the reason it could not start or was
	// stopped. Empty for a pass.
	Detail string
	// Command is the display form of argv. It is never run from this string.
	Command string
	Service string
	// Duration is how long the check ran, including the time to start it.
	Duration time.Duration
	// ExitCode is the status the command exited with, when it exited.
	ExitCode int
	// Output is the bounded excerpt of what the command printed: the first and
	// last part of it, with a marker for what was dropped between them.
	Output string
	// Cached reports that the result was reused from an earlier run whose inputs
	// were identical. Always a pass, and Duration is zero because nothing ran.
	Cached    bool
	CachedAt  time.Time
	CachedSHA string
	// ImageDigest is the image the service's container was built from, for a
	// service check, so a result says which build of the toolchain ran it.
	ImageDigest string
}

// ExecResult is what a service runs a command in its container and reports.
type ExecResult struct {
	ExitCode int
	// Output is the bounded excerpt of what the command printed.
	Output      string
	ImageDigest string
	// TimedOut reports that the command ran past its timeout and was stopped.
	// Set by the executor rather than returned as an error, because a command
	// that did not finish is a failure of the check and not a gap in the
	// machine, which an error would read as.
	TimedOut bool
}

// ServiceExecer runs argv in a running service's container. The engine supplies
// the implementation; this package only needs the contract, so it can be tested
// with a fake and so the host path never depends on Docker.
type ServiceExecer interface {
	Exec(ctx context.Context, service string, argv []string, cwd string, timeout time.Duration) (ExecResult, error)
	// ImageDigest is the image the named service's container was created from.
	// The cache asks for it before a service check runs, because the digest is
	// part of the key that decides whether the check can be answered from an
	// earlier pass. An error means the digest is unknown, and the check then runs
	// without the cache.
	ImageDigest(ctx context.Context, service string) (string, error)
}

// Runner runs checks against a repository.
type Runner struct {
	// Root is the repository root. Every check's working directory must resolve
	// inside it.
	Root string
	// Clock times the checks. Nil reads the real clock.
	Clock clock.Clock
	// Redact is applied to every output and detail before it is stored. The
	// caller passes the orchestrator's redactor so a secret that reached a
	// check's output is removed from the report the same way it is from logs.
	// Nil stores the text unchanged.
	Redact func(string) string
	// Service runs the checks that name a service. Nil means there is no
	// environment, and every service check is blocked with that reason.
	Service ServiceExecer
	// Env is added to the process environment of host checks.
	Env []string
	// NoCache asks for every check to run again even when its inputs have not
	// changed. It skips the read of the cache only: a check that passes is still
	// recorded, so the run after this one can be answered from it. A check with
	// no inputs is never cached, so NoCache changes nothing for it.
	NoCache bool
	// CacheDir is the directory the result cache keeps its entries in. Empty turns
	// the cache off, so every check runs as it did before the cache existed. The
	// environment passes Root/.antifailure/check-cache. The directory is passed in
	// rather than derived here so this package does not depend on the state layout.
	CacheDir string

	// headOnce and headSHA hold the commit Root is checked out at, read once for
	// the whole Runner so a run of many checks does not start git once per check.
	headOnce sync.Once
	headSHA  string
}

// Run executes the specs in order and returns one result per spec, in the same
// order. A caller that cancels mid-run does not lose the rest: the check that
// was running is blocked as not run, and so is every check after it, so the
// report says what did not happen rather than leaving rows out.
func (r *Runner) Run(ctx context.Context, specs []Spec) []Result {
	results := make([]Result, 0, len(specs))
	for _, s := range specs {
		if err := ctx.Err(); err != nil {
			results = append(results, r.finish(s, outcome{blocked: "was not run: " + err.Error()}, r.now()))
			continue
		}
		results = append(results, r.runSpec(ctx, s))
	}
	return results
}

// outcome is what one attempt produced before it is turned into a Result.
type outcome struct {
	// blocked is set when the check could not be run, and carries the reason.
	blocked  string
	exitCode int
	timedOut bool
	output   string
	digest   string
}

func (r *Runner) runOne(ctx context.Context, s Spec) outcome {
	if s.Service != "" {
		return r.runInService(ctx, s)
	}
	return r.runOnHost(ctx, s)
}

// finish turns an outcome into the Result the report reads. The verdict is
// decided here, in one place, from exit status and timeout, so host and service
// checks cannot be judged by different rules.
func (r *Runner) finish(s Spec, o outcome, start time.Time) Result {
	res := Result{
		Name:        s.Name,
		Command:     displayCommand(s.Command, s.Args),
		Service:     s.Service,
		Duration:    r.now().Sub(start),
		ExitCode:    o.exitCode,
		ImageDigest: o.digest,
	}
	switch {
	case o.blocked != "":
		res.Verdict = VerdictBlocked
		res.Detail = o.blocked
	case o.timedOut:
		res.Verdict = VerdictFail
		res.Detail = fmt.Sprintf("timed out after %s; the command and everything it started were stopped", s.Timeout)
		res.Output = o.output
	case o.exitCode == s.ExpectExit:
		res.Verdict = VerdictPass
		res.Output = o.output
	default:
		res.Verdict = VerdictFail
		res.Detail = fmt.Sprintf("exited %d, expected %d", o.exitCode, s.ExpectExit)
		if tail := outputTail(o.output, outputTailLines); tail != "" {
			res.Detail += ":\n" + tail
		}
		res.Output = o.output
	}
	res.Detail = r.redact(res.Detail)
	res.Output = r.redact(res.Output)
	return res
}

func (r *Runner) redact(s string) string {
	if r.Redact == nil {
		return s
	}
	return r.Redact(s)
}

func (r *Runner) now() time.Time {
	if r.Clock == nil {
		return time.Now()
	}
	return r.Clock.Now()
}

// runInService sends the check to the service's container. A nil executor is a
// blocked check, not a failed one: a service check was declared but there is no
// environment to run it in, which says nothing about the change.
func (r *Runner) runInService(ctx context.Context, s Spec) outcome {
	if r.Service == nil {
		return outcome{blocked: "service checks need a running environment"}
	}
	argv := append([]string{s.Command}, s.Args...)
	res, err := r.Service.Exec(ctx, s.Service, argv, s.Cwd, s.Timeout)
	if ctx.Err() != nil {
		return outcome{blocked: "was not run: " + ctx.Err().Error()}
	}
	if err != nil {
		return outcome{blocked: err.Error()}
	}
	return outcome{exitCode: res.ExitCode, timedOut: res.TimedOut, output: res.Output, digest: res.ImageDigest}
}

// The errors below are reasons a check could not start, kept as values so a
// test can name each one rather than matching on message text.
var (
	errOutsideRoot = errors.New("the working directory is outside the repository")
	errNoDirectory = errors.New("the working directory does not exist or is not a directory")
)

// outputTailLines is how many lines of a failing check's output go into its
// detail, the part a reader reads first. The whole bounded excerpt is kept in
// Output for anyone who wants more.
const outputTailLines = 20

// outputTail is the last n lines of s, joined back with newlines, with trailing
// blank lines removed so a command that ends with a newline does not show an
// empty row.
func outputTail(s string, n int) string {
	s = strings.TrimRight(s, "\r\n")
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// displayCommand is argv written for a person to read. Arguments with spaces or
// quotes are quoted so the line shows where one argument ends and the next
// begins; the text is never executed.
func displayCommand(command string, args []string) string {
	parts := []string{command}
	for _, a := range args {
		if a == "" || strings.ContainsAny(a, " \t\"'") {
			parts = append(parts, strconv.Quote(a))
			continue
		}
		parts = append(parts, a)
	}
	return strings.Join(parts, " ")
}

// environ is the process environment a host check runs with: the engine's own,
// plus whatever the runner was given. The engine's environment is inherited on
// purpose, so a check finds the toolchain on PATH the way a developer's shell
// does.
func (r *Runner) environ() []string {
	return append(os.Environ(), r.Env...)
}
