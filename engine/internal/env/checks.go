package env

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/pkg/provider"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/codehost"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// CheckResult is one check's outcome in the shape the JSON report carries. It is
// the env side counterpart of InvariantResult, so the JSON reads the same way for
// every kind of verdict.
type CheckResult struct {
	Name        string `json:"name"`
	Verdict     string `json:"verdict"`
	Detail      string `json:"detail,omitempty"`
	Command     string `json:"command"`
	Service     string `json:"service,omitempty"`
	DurationMs  int64  `json:"durationMs"`
	ExitCode    int    `json:"exitCode"`
	Output      string `json:"output,omitempty"`
	Cached      bool   `json:"cached,omitempty"`
	CachedAt    string `json:"cachedAt,omitempty"`
	CachedSHA   string `json:"cachedSha,omitempty"`
	ImageDigest string `json:"imageDigest,omitempty"`
	CacheNote   string `json:"cacheNote,omitempty"`
	InputsKey   string `json:"inputsKey,omitempty"`
}

// CheckResultsOf converts the runner's results into the JSON shape. It is
// exported because the CLI needs both shapes: the JSON report and the verdict
// rendering that reads the same results.
func CheckResultsOf(results []check.Result) []CheckResult {
	out := make([]CheckResult, 0, len(results))
	for _, r := range results {
		c := CheckResult{
			Name: r.Name, Verdict: r.Verdict, Detail: r.Detail, Command: r.Command,
			Service: r.Service, DurationMs: r.Duration.Milliseconds(), ExitCode: r.ExitCode,
			Output: r.Output, Cached: r.Cached, CachedSHA: r.CachedSHA, ImageDigest: r.ImageDigest,
			CacheNote: r.CacheNote, InputsKey: r.InputsKey,
		}
		if !r.CachedAt.IsZero() {
			c.CachedAt = r.CachedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, c)
	}
	return out
}

// MarkNoCache asks every check this orchestrator runs to execute again, even
// when an earlier run's inputs were identical. Called by af test and af ci when
// --no-cache is given, before RunPlannedChecks. Until the cache lands it only reaches
// the runner, which is what the test for this asserts.
func (o *Orchestrator) MarkNoCache() { o.noCache = true }

// MarkFreshDatabase tells the orchestrator to always reset an existing database
// branch rather than reusing it. Called by af ci, af test --ci, and af up --fresh.
func (o *Orchestrator) MarkFreshDatabase() { o.opts.FreshDatabase, o.opts.goOn = true, &notNew{} }

// RunPlannedChecks registers the selection before running it in plan order. It returns what each
// reported.
//
// only is the --only selection, which names workflows and checks in one list.
// Empty runs every check. A non empty list runs just the checks it names, so a
// list that names only workflows runs no checks at all.
//
// Nothing here brings an environment up. A check that names a service runs in
// that service's container. A check with an image gets its own container.
// A project with only host checks never touches Docker.
func (o *Orchestrator) RunPlannedChecks(ctx context.Context, only []string, plan check.Plan) ([]check.Result, error) {
	if _, err := os.Stat(o.opts.Root); err != nil {
		return nil, fmt.Errorf("checks: the repository root cannot be read: %w", err)
	}
	specs := selectChecks(o.opts.Manifest.Checks, only)
	if len(specs) == 0 {
		return nil, nil
	}
	// The base manifest is read only when a selected check declares env, so a
	// check that asks for nothing never starts git.
	var base map[string]string
	var baseReason string
	if specsDeclareEnv(specs) {
		base, baseReason = o.baseSecretNames(ctx, specs)
	}
	baseNames := slices.Sorted(maps.Keys(base))
	o.registerCheckSecrets(specs, baseNames)
	r := o.checkRunner()
	if db := o.opts.Manifest.Database; db != nil && db.Provider == schema.DBDocker {
		r.ReadOutbox = o.readOutbox
		r.ReadNotification = o.readNotification
	}
	r.Refused = append(r.Refused, baseNames...)
	r.RefusedBy = base
	r.EnvBlocked = baseReason
	return r.RunPlanned(ctx, specs, plan), nil
}

// registerCheckSecrets gives the redactor every credential value the process
// holds before a check runs. A run with workflows has already registered what
// it resolved on this same redactor. A run that only checks has not, and its
// checks would otherwise print a token unscrubbed. Values shorter than the
// redactor's floor are refused by it, which is what it is for.
//
// A name a selected check is allowed to receive is registered too. The check
// may print it, and a value it is given must not reach a report unscrubbed.
//
// base holds the names the base branch's manifest treats as secret. They are
// registered the same way, so a value the engine holds for a name a pull request
// removed from its manifest still does not reach a report.
func (o *Orchestrator) registerCheckSecrets(specs []check.Spec, base []string) {
	names := manifest.SecretEnvNames(o.opts.Manifest)
	names = append(names, base...)
	for _, kv := range os.Environ() {
		if name, _, ok := strings.Cut(kv, "="); ok && check.DeclaredEnvRefused(name) {
			names = append(names, name)
		}
	}
	for _, s := range specs {
		names = append(names, s.Env...)
	}
	for _, name := range names {
		if v, ok := os.LookupEnv(name); ok {
			o.opts.Redactor.Register(v)
		}
	}
}

// selectChecks turns the manifest's checks into the specs to run, keeping their
// declared order. With no selection every check is kept; with one, only the
// checks whose names it lists are.
func selectChecks(checks []schema.Check, only []string) []check.Spec {
	want := map[string]bool{}
	for _, n := range only {
		want[n] = true
	}
	var specs []check.Spec
	for _, c := range checks {
		if len(only) > 0 && !want[c.Name] {
			continue
		}
		specs = append(specs, check.FromSchema(c))
	}
	return specs
}

// checkRunner is the runner for this orchestrator's repository and environment.
// Redaction is the orchestrator's own, so a check's output is scrubbed by the
// same rules as every log and artifact the run writes.
//
// The cache lives outside the repository, see check.CacheLocation. Reads are on
// on a developer's machine and off in CI and on pull requests, see
// cacheReadsEnabled. Every entry is authenticated with a key the user keeps
// outside the repository, and the manifest cannot change whether reads are on.
// When CacheLocation refuses, the runner has no cache and every check runs.
func (o *Orchestrator) checkRunner() *check.Runner {
	r := &check.Runner{
		Root:            o.opts.Root,
		Clock:           o.opts.Clock,
		Redact:          o.opts.Redactor.Blob,
		Service:         serviceExecer{o: o},
		Container:       &containedExecer{o: o},
		Env:             o.checkEnv(),
		Refused:         manifest.SecretEnvNames(o.opts.Manifest),
		NoCache:         o.noCache,
		InstallPackages: InCI(os.Getenv),
		ReadCache:       cacheReadsEnabled(os.Getenv),
		DockerDown:      dockerDown,
	}
	if dir, repoID, key, err := check.CacheLocation(o.opts.Root); err == nil {
		r.CacheDir, r.RepoID, r.CacheKey = dir, repoID, key
	}
	return r
}

// checkEnv is the name of the environment, for a check that runs af. A check is
// started without the CI system's variables, so where those gave the environment
// its name, an af inside would look for another one.
//
// Where git gives the name, which is on GitHub Actions and on a workstation, there is
// nothing to say. The name goes with the checkout it is for, because an af can also
// work in a repository of its own there. The base branch is not given: nothing ties
// it to a checkout, and such an af would look for it in its own repository.
func (o *Orchestrator) checkEnv() []string {
	git, err := projectgit.Branch(o.opts.Root)
	if err != nil {
		return nil
	}
	name := codehost.ReadIn(o.getenv, o.opts.Root).EnvironmentBranch(git)
	if name == git || name != o.opts.Branch {
		return nil
	}
	return []string{codehost.BranchEnv + "=" + name, codehost.BranchCheckoutEnv + "=" + codehost.Checkout(o.opts.Root)}
}

// ciMarkers are the variables that say a run is a continuous integration job. Any
// non-empty value counts, except CI set to false or 0.
var ciMarkers = []string{
	"CI", "GITHUB_ACTIONS", "GITLAB_CI", "BUILDKITE", "CIRCLECI", "TF_BUILD",
	"JENKINS_URL", "TEAMCITY_VERSION", "BITBUCKET_BUILD_NUMBER", "APPVEYOR", "DRONE",
	"CODEBUILD_BUILD_ID",
}

// cacheReadsEnabled reports whether the check cache answers checks from its
// records. The order is fixed. AF_CHECK_CACHE=0 is always off and AF_CHECK_CACHE=1
// is always on. Otherwise reads are off in CI and when the run judges a pull
// request, and on everywhere else, which is a developer's own machine. Writes are
// not affected by any of this.
func cacheReadsEnabled(getenv func(string) string) bool {
	switch getenv("AF_CHECK_CACHE") {
	case "0":
		return false
	case "1":
		return true
	}
	if InCI(getenv) {
		return false
	}
	if getenv("GITHUB_BASE_REF") != "" || codehost.Read(getenv).Base != "" {
		return false
	}
	switch getenv("GITHUB_EVENT_NAME") {
	case "pull_request", "pull_request_target":
		return false
	}
	return true
}

// InCI reports whether any CI marker is set. CI=false and CI=0 are not markers,
// so a shell that exports them for its own reasons does not turn reads off.
func InCI(getenv func(string) string) bool {
	for _, name := range ciMarkers {
		v := getenv(name)
		if v == "" {
			continue
		}
		if name == "CI" && (v == "false" || v == "0") {
			continue
		}
		return true
	}
	return false
}

// serviceExecer runs a service check in the service's container. It is the
// environment's half of the contract the check package defines, and it is the
// only place a check touches Docker.
type serviceExecer struct{ o *Orchestrator }

// Exec finds the service's running container and runs argv in it. Only the
// local runtime can do this today; any other runtime is a blocked check that
// says which runtime the environment is on.
func (s serviceExecer) Exec(
	ctx context.Context, service string, argv []string, cwd string, timeout time.Duration,
) (check.ExecResult, error) {
	lr, containerID, done, err := s.container(ctx, service)
	if err != nil {
		return check.ExecResult{}, err
	}
	defer done()

	var out check.Output
	oc, err := lr.ExecInContainer(ctx, containerID, argv, cwd, timeout, &out)
	if errors.Is(err, local.ErrProgramNotStarted) {
		return check.ExecResult{}, check.ErrWorkerNotStarted
	}
	if err != nil {
		return check.ExecResult{}, err
	}
	return s.o.execResult(oc, out.String()), nil
}

// execResult is what a check in a container gave. It can read the copy of the data.
func (o *Orchestrator) execResult(oc local.ExecOutcome, output string) check.ExecResult {
	return check.ExecResult{ExitCode: oc.ExitCode, Output: o.shareLog(output), ImageDigest: oc.ImageID, TimedOut: oc.TimedOut}
}

// ImageDigest is the image the service's container was created from. The check
// cache asks for it before the command runs, so it can be part of the key. It is
// the same value Exec reports as the image of the run, which is what makes a
// digest read before a run comparable with the one the run reports.
func (s serviceExecer) ImageDigest(ctx context.Context, service string) (string, error) {
	lr, containerID, done, err := s.container(ctx, service)
	if err != nil {
		return "", err
	}
	defer done()
	return lr.ContainerImageID(ctx, containerID)
}

// container finds the running container of a service and the local runtime that
// reaches it. done releases the runtime and must be called once the caller is
// finished with the container. Anything other than the local runtime, or a
// service with no running container, is an error that blocks the check.
func (s serviceExecer) container(
	ctx context.Context, service string,
) (lr *local.Runtime, containerID string, done func(), err error) {
	var expected *url.URL
	if db := s.o.opts.Manifest.Database; db != nil && db.Provider == schema.DBPgURL {
		p, e := s.o.newDatabaseProvider(ctx)
		if e != nil {
			return nil, "", nil, fmt.Errorf("cannot verify the pgurl login: %w", e)
		}
		defer func() { _ = p.Close() }()
		conn, e := p.ConnString(ctx, provider.Branch{EnvID: s.o.envID}, provider.ConnDirect)
		if e != nil {
			return nil, "", nil, fmt.Errorf("cannot verify the pgurl login: %w", e)
		}
		expected, e = url.Parse(conn.ServiceDatabaseURL().Reveal())
		if e != nil || expected.User == nil {
			return nil, "", nil, fmt.Errorf("cannot verify the pgurl login")
		}
	}
	rt, err := s.o.newRuntime(ctx)
	if err != nil {
		return nil, "", nil, err
	}
	release := func() { _ = rt.Close() }

	lr, ok := rt.(*local.Runtime)
	if !ok {
		release()
		return nil, "", nil, fmt.Errorf(
			"service checks run in the local runtime; this environment uses %s", s.o.runtimeKind())
	}
	running, err := rt.Status(ctx, s.o.envID)
	if err != nil {
		release()
		return nil, "", nil, err
	}
	for _, svc := range running.Services {
		if svc.Name == service {
			containerID = svc.ContainerID
			break
		}
	}
	if containerID == "" {
		release()
		return nil, "", nil, fmt.Errorf("service %q is not running in this environment", service)
	}
	if expected != nil && !matchesCopy(ctx, containerID, expected) {
		release()
		return nil, "", nil, fmt.Errorf("cannot verify the pgurl login in the running service. Run af down and af up")
	}
	return lr, containerID, release, nil
}

// The relay rewrites the host and port. The login and database must still
// match, even for an older service that was already running.
func matchesCopy(ctx context.Context, id string, expected *url.URL) bool {
	cli, err := dockerutil.Client()
	if err != nil {
		return false
	}
	defer func() { _ = cli.Close() }()
	info, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil || info.Container.Config == nil {
		return false
	}
	return sameCopyLogin(info.Container.Config.Env, expected)
}
func sameCopyLogin(vars []string, expected *url.URL) bool {
	matched := false
	for _, v := range vars {
		if raw, ok := strings.CutPrefix(v, "DATABASE_URL="); ok {
			u, err := url.Parse(raw)
			if matched || err != nil || u.User == nil || u.User.String() != expected.User.String() || u.Path != expected.Path || u.RawQuery != expected.RawQuery || u.Scheme != expected.Scheme {
				return false
			}
			matched = true
		}
	}
	return matched
}

// runtimeKind names the runtime this environment runs on, the way newRuntime
// chooses it, for the message a blocked service check shows.
func (o *Orchestrator) runtimeKind() string {
	if m := o.opts.Manifest; m != nil && m.Runtime != nil && m.Runtime.Provider != "" {
		return string(m.Runtime.Provider)
	}
	return string(schema.RuntimeLocal)
}
