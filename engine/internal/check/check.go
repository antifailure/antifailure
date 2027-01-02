// Package check runs the plain commands a manifest declares: a unit suite, a
// type checker, a linter. Each one is judged by its exit status, so a failure
// does not depend on how the command words its output. One thing is read from
// the output: a test runner that exits zero and says it ran no tests has shown
// nothing, and is blocked instead of passed. A command that says it could not
// reach Docker is blocked too, but only when the engine asked Docker itself and
// nothing answered. Its words alone leave it a failure.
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
	"slices"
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
	journeyPrefix bool
	deliverySink  string
	overlapTag    string
	overlapProbe  string
	Name          string
	Command       string
	Args          []string
	// Cwd is relative to the repository root, or relative to the service's
	// working directory when Service is set. Empty is the root or the service's
	// own working directory.
	Cwd     string
	Service string
	// Image is the container image the check runs in, on its own. See contained.go.
	Image   string
	Timeout time.Duration
	// ExpectExit is the status that means the check passed.
	ExpectExit int
	// Inputs are the globs, relative to Root, of the files the result depends on.
	// A check with inputs is cached: see Runner.CacheDir and cacheKey.
	Inputs []string
	// Env names the engine's environment variables a host check may read. It is
	// the only way a check gets one of them: see AllowedEnv.
	Env []string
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
		Image:      c.Image,
		Timeout:    c.EffectiveTimeout(),
		ExpectExit: c.ExpectExit,
		Inputs:     append([]string(nil), c.Inputs...),
		Env:        append([]string(nil), c.Env...),
	}
}

// Result is the outcome of one check.
type Result struct {
	Journey          *JourneyCounts `json:",omitempty"`
	DirectOutbox     bool           `json:",omitempty"`
	DeliveryRequired bool           `json:",omitempty"`
	Timeline         []Step
	Name             string
	Verdict          string
	// Detail says why the check did not pass: the status it exited with for a
	// failure, or the reason it could not start or was stopped. Empty for a pass.
	// It is written by the engine and never contains what the command printed.
	Detail string
	// Command is the display form of argv. It is never run from this string.
	Command string
	Service string
	// Duration is how long the check ran, including the time to start it.
	Duration time.Duration
	// ExitCode is the status the command exited with, when it exited.
	ExitCode int
	// Output is the excerpt of what the command printed: the first and last part
	// of its redacted capture, with a marker for what was dropped between them.
	Output string
	// Failures is the failing tests the output names, each with the start of its
	// message, redacted. Empty when the check did not fail or names none. Like
	// Output it is the command's own text, so it never goes into Detail.
	Failures string
	// Cached reports that the result was reused from an earlier run whose inputs
	// were identical. Always a pass, and Duration is zero because nothing ran.
	Cached    bool
	CachedAt  time.Time
	CachedSHA string
	// CacheNote says what the cache did that a person should know about, such as
	// an entry that failed its integrity check and was ignored. Empty otherwise.
	CacheNote string
	// ImageDigest is the image the service's container was built from, for a
	// service check, so a result says which build of the toolchain ran it.
	ImageDigest string
	// InputsKey is the cache key the check was computed under, in hex, when the
	// cache is on and the key was computed, whether the result was answered from
	// the cache or run. Empty otherwise. It holds no value of the environment.
	InputsKey string
}

// ExecResult is what a service runs a command in its container and reports.
type ExecResult struct {
	// NotStarted reports a launcher failure independently of program status.
	NotStarted bool
	SetupNote  string
	ExitCode   int
	// Output is the raw capture of what the command printed, bounded but not yet
	// redacted or cut. The runner turns it into the excerpt a report shows.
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
	ReadOutbox       func(context.Context) (Outbox, error)
	ReadNotification func(context.Context) (Outbox, error)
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
	// Container runs the checks that name an image. Nil means there is no
	// environment, and every such check is blocked with that reason.
	Container Container
	// DockerDown asks the engine's own Docker, and reports true only when nothing
	// answered. It is called after a host check failed and blamed Docker. Nil means
	// that nobody asked, and then the check stays a failure.
	DockerDown func(context.Context) bool
	// Env is what the runner itself injects into every host check, such as the
	// marker the test helpers look for. It is not the engine's environment: a
	// check gets the engine's variables only through its allowlist and its own
	// env list, see AllowedEnv.
	Env []string
	// Refused names the environment variables a check may never be given: the
	// manifest's secret names. The environment fills it. A check that declares one
	// of them in its env list is blocked, and the name is never inherited through
	// the allowlist.
	Refused []string
	// RefusedBy says for a refused name which file of the base branch uses it as a
	// secret. A name that is not in it comes from the manifest under test.
	RefusedBy map[string]string
	// EnvBlocked, when set, blocks every host check that declares env with this
	// reason. It is used when the set of secret names cannot be established, so a
	// check that asks for the environment is never run on a guess.
	EnvBlocked string
	// NoCache asks for every check to run again even when its inputs have not
	// changed. It skips the read of the cache only: a check that passes is still
	// recorded, so the run after this one can be answered from it. A check with
	// no inputs is never cached, so NoCache changes nothing for it.
	NoCache bool
	// ReadCache turns cache READS on. Reads are on by default on a developer's own
	// machine, and off in CI and when the run judges a pull request. The caller
	// decides (see cacheReadsEnabled in the env package). Every entry is
	// authenticated with a key derived for this repository, and the entries are
	// kept outside the repository too, so nothing committed to the checkout can
	// stand in for a result. Writes are unaffected.
	ReadCache bool
	// CacheDir is the directory the result cache keeps its entries in, outside the
	// repository (see CacheLocation). CacheKey is the per-repository key that
	// authenticates every entry, derived from the user's key, and RepoID names the
	// repository the entries belong to. The cache is on only when all three are
	// set. Otherwise every check runs, as it did before the cache existed.
	CacheDir string
	CacheKey []byte
	RepoID   string
	// LookupEnv reads the environment a check's env list is keyed on. Nil reads the
	// engine's environment. Tests set it to control the values.
	LookupEnv func(string) (string, bool)

	// InstallPackages lets the runner install a Node or Python project's locked
	// packages when a check needs them and they are missing. The caller sets it in a CI
	// job, where the checkout is fresh and nobody else will.
	InstallPackages bool

	// installed holds what installing in each directory came to, so that three
	// checks of one project install once and give the same reason.
	installed map[string]string
	// python holds the virtual environment made for each Python project. Run
	// removes them all when it ends.
	python map[string]pythonPackages
	// prepared holds the volume made for each image and project. Run removes
	// them when it ends.
	prepared       map[string]prepared
	recordingLimit int64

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
	return r.RunPlanned(ctx, specs, Plan{})
}

// Plan preserves one batch for credential registration, service access and
// cleanup. Observe runs before dispatching the next command and can require
// fresh evidence for the rest of this batch.
type Plan struct {
	verifyNotifications bool
	Path                *PathSelection
	OfferParts          bool
	Part                *JourneyPart
	// DecisionRun separates unfinished recordings and comparisons from ordinary checks.
	DecisionRun string
	// RebuildFrom fingerprints verified browser evidence and preceding service results.
	RebuildFrom string
	retain      func(*checkpoint)
	// Writes maps a service check to whether the selected tasks made
	// all its feature's expected writes. Absence means unknown.
	Writes   map[string]bool
	Priority []string
	// Fresh bypasses saved command results without discarding unfinished journeys.
	Fresh   map[string]bool
	Observe func(Result) bool
}

// Order keeps declaration order within both groups.
func (p Plan) Order(specs []Spec) []Spec {
	if len(p.Priority) == 0 {
		return specs
	}
	ordered := make([]Spec, 0, len(specs))
	for _, first := range []bool{true, false} {
		for _, s := range specs {
			if slices.Contains(p.Priority, s.Name) == first {
				ordered = append(ordered, s)
			}
		}
	}
	return ordered
}

func (r *Runner) RunPlanned(ctx context.Context, specs []Spec, p Plan) []Result {
	// Serialize the read, all updates and the final checkpoint cleanup.
	if p.DecisionRun != "" && r.cacheOn() && r.ReadCache && !r.NoCache && slices.ContainsFunc(specs, func(s Spec) bool {
		return s.Service == "" && IsJourney(s.Args) && len(s.Inputs) > 0
	}) {
		guard, err := r.lockRecording(p.DecisionRun)
		if err != nil {
			const reason = "Cannot lock this recording. Check the cache or retry after the other command finishes."
			blocked := make([]Result, 0, len(specs))
			for _, s := range p.Order(specs) {
				result := r.finish(s, outcome{blocked: reason}, r.now())
				if IsJourney(s.Args) {
					result.Journey = &JourneyCounts{Pending: 1, Generated: 1, Next: reason}
				}
				blocked = append(blocked, result)
			}
			return blocked
		}
		defer func() { _ = guard.Release() }()
	}
	var clearCheckpoints []func()
	waiting := false
	if p.DecisionRun != "" && p.Part == nil {
		p.retain = func(c *checkpoint) {
			if p.Path != nil && p.Path.Collect {
				p.Path.progress = c
				return
			}
			dir, name := c.dir, c.entry.Name
			clearCheckpoints = append(clearCheckpoints, func() { forgetEntry(dir, name) })
		}
	}
	previous := r.NoCache
	// A failure invalidates saved passes. Independent journeys still need
	// their unfinished frontier. An explicit no-cache applies to both.
	fresh := previous
	defer func() { r.NoCache = previous }()
	defer r.removePython()
	defer r.closeContained()
	results := make([]Result, 0, len(specs))
	ordered := p.Order(specs)
	for i, s := range ordered {
		var result Result
		switch {
		case waiting:
			result = r.finish(s, outcome{blocked: "an earlier service journey is unfinished"}, r.now())
		case ctx.Err() != nil:
			result = r.finish(s, outcome{blocked: "was not run: " + ctx.Err().Error()}, r.now())
			if IsJourney(s.Args) && !FollowsOutbox(s.Args) {
				result.Journey = &JourneyCounts{Generated: 1, Pending: 1}
			}
		case FollowsOutbox(s.Args):
			result = r.followOutbox(ctx, s)
		case IsJourney(s.Args):
			r.NoCache = previous
			p.verifyNotifications = s.Service != "" && slices.ContainsFunc(ordered[i+1:], func(next Spec) bool {
				return next.Service == s.Service && FollowsOutbox(next.Args) && next.Args[len(next.Args)-2] == notificationFlag
			})
			result = r.journey(ctx, s, p)
			if p.Path != nil && p.Path.Expected != nil && (!p.Path.Matched || p.Path.Difference != "") {
				waiting = true
			}
		default:
			r.NoCache = fresh || p.Fresh[s.Name]
			result = r.runSpec(ctx, s)
		}
		if p.RebuildFrom != "" && !waiting {
			waiting = result.Journey != nil && result.Journey.Pending > 0
			p.RebuildFrom = afterService(p.RebuildFrom, result)
		}
		results = append(results, result)
		if p.Observe != nil && p.Observe(result) {
			fresh = true
		}
	}
	// Keep the shorter journeys until the longest one finishes. Each
	// still reruns at least its last path to verify the copy.
	if len(clearCheckpoints) > 0 && ctx.Err() == nil && !slices.ContainsFunc(results, func(r Result) bool {
		return r.Journey != nil && r.Journey.Pending > 0
	}) {
		for _, remove := range clearCheckpoints {
			remove()
		}
	}
	return results
}

// outcome is what one attempt produced before it is turned into a Result.
type outcome struct {
	setupNote string
	// blocked is set when the check could not be run, and carries the reason.
	blocked  string
	exitCode int
	timedOut bool
	// signal names what killed the command, such as "killed" when the machine
	// ran out of memory. Empty when the command exited by itself.
	signal string
	// output is the raw capture, not yet redacted or cut. The runner does both.
	output string
	// seam is the bytes at the dropped middle of a capture that exceeded its
	// bound. Empty when nothing was dropped or the output came from a service.
	seam   string
	digest string
}

func (r *Runner) runOne(ctx context.Context, s Spec) outcome {
	if s.Service != "" {
		return r.runInService(ctx, s)
	}
	if s.Image != "" {
		return r.runContained(ctx, s)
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
	// The excerpt is made once, from the redacted capture, and every verdict
	// that shows output shows this one.
	shown := r.excerpt(o)
	switch {
	case o.blocked != "":
		res.Verdict = VerdictBlocked
		res.Detail = o.blocked
		// An install that failed says why in its own output.
		res.Output = shown
	case o.timedOut:
		res.Verdict = VerdictFail
		res.Detail = fmt.Sprintf("timed out after %s; the command and everything it started were stopped", s.Timeout)
		res.Output = shown
		res.Failures = r.failures(o)
	case o.signal == "" && o.exitCode == s.ExpectExit && ranNoTests(o.output):
		res.Verdict = VerdictBlocked
		res.Detail = "it exited as expected, but its own summary says that no test ran"
		res.Output = shown
	case o.signal == "" && o.exitCode == s.ExpectExit:
		res.Verdict = VerdictPass
		res.Output = shown
	default:
		res.Verdict = VerdictFail
		// Detail is the engine's reason only. What the command printed is never
		// part of it: a result is read by MCP clients too, and their text is
		// untrusted. The excerpt is in Output, and a person at the terminal sees
		// its tail there.
		res.Detail = fmt.Sprintf("exited %d, expected %d", o.exitCode, s.ExpectExit)
		if o.signal != "" {
			res.Detail = fmt.Sprintf("exited on a signal (%s) before it finished", o.signal)
		}
		res.Output = shown
		res.Failures = r.failures(o)
		if res.Failures == "" && looksLikeTests(s) && !r.splitsSecret(o) {
			res.Detail += ", and its output names no failing test"
		}
	}
	if o.setupNote != "" {
		res.Detail = strings.TrimSpace(res.Detail + " " + o.setupNote)
	}
	res.Detail = r.scrub(res.Detail)
	return res
}

// excerpt is what the report may show of a check's output. The whole capture is
// scrubbed first and cut second. The seam is scrubbed on its own: if it changes,
// it held a secret that the capture had split, and the excerpt is withheld
// rather than shown with a part of that secret in it.
func (r *Runner) excerpt(o outcome) string {
	if r.splitsSecret(o) {
		return "[output withheld: a secret straddled the part of the output that was not kept]"
	}
	return excerptOf(r.clean(o.output))
}

// failures is the failing tests the output names, read from the whole redacted
// capture, because a suite can name one long before its last lines.
func (r *Runner) failures(o outcome) string {
	if r.splitsSecret(o) {
		return ""
	}
	// Once more at the end: undoing the escapes of a test name can put a value
	// together that was not whole in the output.
	return r.scrub(failuresIn(r.clean(o.output)))
}

// splitsSecret reports that the dropped middle of the capture cut a secret in
// two, so nothing of the output may be shown.
func (r *Runner) splitsSecret(o outcome) bool {
	seam := plain(o.seam)
	return seam != "" && r.scrub(seam) != seam
}

// clean takes the colours out of a command's output and then redacts it. In the
// other order a value with a colour code inside is not recognised, and is whole
// again once the code is gone.
func (r *Runner) clean(s string) string { return r.scrub(plain(s)) }

// scrub removes private key blocks, then whatever the injected redactor
// recognises. The key pass goes first because a key's body is many lines long
// and does not match a registered secret as a whole.
func (r *Runner) scrub(s string) string {
	s = scrubPrivateKeys(s)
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

func (s Spec) needsServiceEvidence() bool {
	return s.Service != "" && s.ExpectExit == 0 && len(s.Args) > 0 && s.Args[len(s.Args)-1] == "--af-evidence-v1"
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
	if !res.TimedOut && res.ExitCode == 2 && s.needsServiceEvidence() {
		return outcome{blocked: "the service check could not read the required evidence", exitCode: res.ExitCode, output: res.Output, digest: res.ImageDigest}
	}
	return outcome{exitCode: res.ExitCode, timedOut: res.TimedOut, output: res.Output, digest: res.ImageDigest}
}

// The errors below are reasons a check could not start, kept as values so a
// test can name each one rather than matching on message text.
var (
	errOutsideRoot = errors.New("the working directory is outside the repository")
	errNoDirectory = errors.New("the working directory does not exist or is not a directory")
)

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
