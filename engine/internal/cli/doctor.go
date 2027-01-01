package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	dockerclient "github.com/moby/moby/client"
	"github.com/moby/moby/client/pkg/versions"
	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/hostshell"
	"github.com/antifailure/antifailure/engine/internal/model"
	"github.com/antifailure/antifailure/engine/internal/privatefs"
	"github.com/antifailure/antifailure/engine/internal/runnerpath"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/state"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// CheckStatus is the outcome of one doctor check.
type CheckStatus string

const (
	// CheckPass means the check succeeded.
	CheckPass CheckStatus = "pass"
	// CheckFail means Antifailure cannot run until this is fixed.
	CheckFail CheckStatus = "fail"
	// CheckWarn means it will run, with a limitation the user should know.
	CheckWarn CheckStatus = "warn"
	// CheckSkip means the check does not apply here.
	CheckSkip CheckStatus = "skip"
)

// CheckResult is one check's outcome.
//
// Every result carries a remediation, including the passing ones, so that the
// catalog can generate the troubleshooting page from the same source the
// command uses. A check with no remediation is a check that tells a user their
// machine is broken and leaves them there, which is worse than not checking.
type CheckResult struct {
	Name        string      `json:"name"`
	Status      CheckStatus `json:"status"`
	Detail      string      `json:"detail"`
	Remediation string      `json:"remediation,omitempty"`
}

// DoctorReport is the JSON form of af doctor.
type DoctorReport struct {
	OK       bool          `json:"ok"`
	Platform string        `json:"platform"`
	Checks   []CheckResult `json:"checks"`
}

// Prober abstracts the system so that every check is testable without the
// system being in the state the check is about. Simulating a missing Docker
// daemon by uninstalling Docker is not a test anyone runs twice.
type Prober interface {
	// LookPath reports whether a binary is on the path, and where.
	LookPath(name string) (string, error)
	// DockerInfo returns the daemon's version and platform, or an error.
	DockerInfo(ctx context.Context) (version, osType string, err error)
	// DockerAPIVersion returns the API version the daemon speaks, or an error.
	DockerAPIVersion(ctx context.Context) (string, error)
	// DockerEnginePing asks the endpoint the engine itself dials, which is
	// DOCKER_HOST or the platform default and never a docker context. It
	// returns that endpoint, and an error when nothing answered there.
	DockerEnginePing(ctx context.Context) (endpoint string, err error)
	// DockerContextHost returns the endpoint the docker command's current
	// context names, or an error when it could not be read.
	DockerContextHost(ctx context.Context) (string, error)
	// DockerBuildx is nil when the docker command has the Buildx plugin.
	DockerBuildx(ctx context.Context) error
	// DialTimeout attempts a TCP connection.
	DialTimeout(network, address string, timeout time.Duration) error
	// LookupHost resolves a name.
	LookupHost(host string) ([]string, error)
	// FreeDiskBytes reports free bytes on the volume holding a path.
	FreeDiskBytes(path string) (uint64, error)
	// ListenTCP reports whether a port can be bound on loopback.
	ListenTCP(port int) error
	// Getenv reads the environment.
	Getenv(key string) string
	// Stat reports whether a path exists.
	Stat(path string) (os.FileInfo, error)
	// Private reports whether only the current user can read a path,
	// wrapping privatefs.ErrExposed when somebody else can. A mode on Unix,
	// an access list on Windows, where every mode reads as 0777.
	Private(path string) error
	// HostShell returns the sh a manifest's seed commands run in.
	HostShell() (string, error)
}

type systemProber struct{ getenv func(string) string }

func (p systemProber) LookPath(name string) (string, error) { return exec.LookPath(name) }

func (p systemProber) DockerInfo(ctx context.Context) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// The Docker CLI is used rather than the SDK so that the check reports the
	// same thing the user would see typing the command themselves. It is one
	// of two questions: DockerEnginePing asks the endpoint the engine dials,
	// which the command does not when a context is in use.
	out, err := exec.CommandContext(ctx, "docker", "info",
		"--format", "{{.ServerVersion}} {{.OSType}}").Output()
	if err != nil {
		return "", "", fmt.Errorf("docker info: %w", err)
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) < 2 {
		return "", "", fmt.Errorf("docker info returned %q", strings.TrimSpace(string(out)))
	}
	return fields[0], fields[1], nil
}

func (p systemProber) DockerAPIVersion(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// The CLI again, for the reason DockerInfo gives. `docker info` has no API
	// version in it, which is why this is a second command rather than a third
	// field on the first.
	out, err := exec.CommandContext(ctx, "docker", "version",
		"--format", "{{.Server.APIVersion}}").Output()
	if err != nil {
		return "", fmt.Errorf("docker version: %w", err)
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return "", fmt.Errorf("docker version returned no API version")
	}
	return v, nil
}

// DockerEnginePing dials the way every command that creates something dials.
//
// The two probes above go through the docker command, which follows the
// current context. The engine does not: it reads DOCKER_HOST and falls back to
// the platform's default socket. On a machine whose daemon is only reachable
// through a context, which is how Colima arrives and how any install arrives
// that never linked the default socket, the command answers and the engine
// cannot connect. This check then said the daemon was fine and af up failed
// on its first call.
func (p systemProber) DockerEnginePing(ctx context.Context) (string, error) {
	cli, err := dockerutil.Client()
	if err != nil {
		return dockerutil.Host(), err
	}
	defer func() { _ = cli.Close() }()
	return cli.DaemonHost(), dockerutil.Alive(ctx, cli, 10*time.Second)
}

// DockerBuildx asks the command that a build runs.
func (p systemProber) DockerBuildx(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "docker", "buildx", "version").Run()
}

func (p systemProber) DockerContextHost(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// With no name, inspect reads the context in use.
	out, err := exec.CommandContext(ctx, "docker", "context", "inspect",
		"--format", "{{.Endpoints.docker.Host}}").Output()
	if err != nil {
		return "", fmt.Errorf("docker context inspect: %w", err)
	}
	host := strings.TrimSpace(string(out))
	if host == "" {
		return "", fmt.Errorf("docker context inspect returned no endpoint")
	}
	return host, nil
}

func (p systemProber) DialTimeout(network, address string, timeout time.Duration) error {
	c, err := airgap.Dial(airgap.SiteDoctor, network, address, timeout)
	if err != nil {
		return err
	}
	return c.Close()
}

func (p systemProber) LookupHost(host string) ([]string, error) {
	return airgap.LookupHost(airgap.SiteDoctor, host)
}

func (p systemProber) ListenTCP(port int) error {
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return err
	}
	return l.Close()
}

func (p systemProber) Getenv(key string) string { return p.getenv(key) }

func (p systemProber) Stat(path string) (os.FileInfo, error) { return os.Stat(path) }

func (p systemProber) Private(path string) error { return privatefs.Check(path) }

func (p systemProber) HostShell() (string, error) { return hostshell.Find() }

func newDoctorCommand(env *Env) *cobra.Command {
	var probeCheckout bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check that this machine can run Antifailure",
		Long: strings.TrimSpace(`
Checks this machine and tells you how to fix each problem it finds. Exits 1
when a check fails. Warnings do not change the exit code.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if probeCheckout {
				ctx = withCheckoutProbe(ctx)
			}
			prober := systemProber{getenv: env.Getenv}
			if env.Out.Format == FormatJSON {
				return renderDoctor(env, RunDoctor(ctx, env, prober))
			}
			return runDoctorText(ctx, env, prober, doctorChecks)
		},
	}
	cmd.Flags().BoolVar(&probeCheckout, "probe-checkout-runner", false,
		"Also open the browser from a runner inside this checkout. This runs code from the checkout, so only use it on code you trust")
	return cmd
}

// runDoctorText is the terminal form: each line is printed the moment its
// check answers, in the order they answer, and the summary follows the last.
//
// On 2026-09-06 this command printed nothing for over two minutes and then
// all fifteen checks at once, because a Docker daemon that was slow to
// respond held back the thirteen checks that had already finished. A
// diagnostic that withholds fourteen answers behind the one it does not have
// is the diagnostic the command's own Long text warns against. The JSON form
// is unchanged: one document, at the end, in catalog order.
func runDoctorText(ctx context.Context, env *Env, p Prober, checks []doctorCheck) error {
	renderDoctorHeader(env, doctorPlatform())
	report := runDoctor(ctx, env, p, checks, func(c CheckResult) {
		env.Out.Status(symbolFor(c.Status), c.Name, c.Detail)
	})
	return renderDoctorSummary(env, report)
}

// renderDoctor prints a finished report in one go.
//
// It is what the JSON form uses, which is one document at the end, and what
// a caller with a report already in hand uses. The command's own text form
// streams instead; see newDoctorCommand.
func renderDoctor(env *Env, report DoctorReport) error {
	if env.Out.Format == FormatJSON {
		if err := env.Out.JSON(report); err != nil {
			return err
		}
		if !report.OK {
			return errDoctorFailed
		}
		return nil
	}

	renderDoctorHeader(env, report.Platform)
	for _, c := range report.Checks {
		env.Out.Status(symbolFor(c.Status), c.Name, c.Detail)
	}
	return renderDoctorSummary(env, report)
}

func renderDoctorHeader(env *Env, platform string) {
	env.Out.Section("Antifailure doctor")
	env.Out.Printf("  %s\n", env.Out.S(StyleDim, platform))
	env.Out.Println("")
}

// renderDoctorSummary prints what to do and the verdict, after every line.
//
// The problems are listed in the catalog's order whatever order the lines
// above arrived in, so the section reads the same on a fast machine and a
// slow one.
func renderDoctorSummary(env *Env, report DoctorReport) error {
	var problems []CheckResult
	for _, c := range report.Checks {
		if c.Status == CheckFail || c.Status == CheckWarn {
			problems = append(problems, c)
		}
	}
	if len(problems) > 0 {
		env.Out.Section("What to do")
		for _, c := range problems {
			// The remediation is the reason the section exists, and it was the
			// one thing on the page that ran off the right of the terminal: a
			// hundred and one characters against an eighty column screen, hard
			// wrapped mid word by the terminal at the moment somebody's machine
			// is already not working.
			env.Out.Printf("  %s\n    %s\n",
				env.Out.S(StyleBold, c.Name), env.Out.Wrap(c.Remediation, 4))
		}
	}
	env.Out.Println("")
	if report.OK {
		if len(problems) > 0 {
			env.Out.Printf("  %s\n", env.Out.S(StyleWarn, "The checks finished with warnings. Read them above."))
			return nil
		}
		env.Out.Printf("  %s\n", env.Out.S(StyleGood, "This machine can run Antifailure."))
		return nil
	}
	return errDoctorFailed
}

func symbolFor(s CheckStatus) string {
	switch s {
	case CheckPass:
		return SymbolOK
	case CheckFail:
		return SymbolFail
	case CheckWarn:
		return SymbolWarn
	default:
		return SymbolSkip
	}
}

// errDoctorFailed makes a failed doctor run a non zero exit without printing a
// second error message; the report itself already said what is wrong.
var errDoctorFailed = &silentError{}

// silentError exits non zero without printing anything more.
//
// It exists for commands whose own output already said what is wrong. Printing
// a second message would either duplicate the report or, in JSON mode, emit a
// second document into a stream a script is parsing.
type silentError struct {
	// code is the exit code to use. Zero means a plain failure.
	code aferrors.ExitCode
}

func (*silentError) Error() string { return "one or more checks failed" }

// ExitCode lets a silent failure still say which kind it was, so a script can
// tell a verification failure from a configuration one.
func (e *silentError) ExitCode() aferrors.ExitCode {
	if e.code == 0 {
		return aferrors.ExitFailure
	}
	return e.code
}

// silent wraps a coded error so its exit code survives but its message is not
// printed again.
func silent(err error) error {
	var coded *aferrors.Error
	if aferrors.As(err, &coded) {
		return &silentError{code: coded.ExitCode()}
	}
	return &silentError{}
}

// doctorCheck is one question about the machine.
type doctorCheck func(context.Context, *Env, Prober) CheckResult

// doctorChecks is the catalog, in the order the report lists them.
var doctorChecks = []doctorCheck{
	checkCLIRelease,
	checkProjectManifest,
	checkDatabaseSource,
	checkDocker,
	checkDockerBuilder,
	checkDockerPlatform,
	checkDiskSpace,
	checkStateDirectory,
	checkPortRange,
	checkDNS,
	checkOutbound,
	checkKernelIsolation,
	checkProxyEnvironment,
	checkGit,
	checkHostShell,
	checkAgentRunner,
	checkPostgresClient,
	checkModelKey,
	checkWebhookDelivery,
	checkAuthMail,
	checkLeftoverEnvironments,
}

func doctorPlatform() string {
	return fmt.Sprintf("%s/%s, Go %s", runtime.GOOS, runtime.GOARCH, runtime.Version())
}

// RunDoctor executes every check and returns them in the catalog's order. It
// is exported so that af up can run the subset it depends on before doing any
// work, rather than failing halfway through with a confusing message.
func RunDoctor(ctx context.Context, env *Env, p Prober) DoctorReport {
	return runDoctor(ctx, env, p, doctorChecks, nil)
}

// runDoctor runs every check at once and hands each result to observe the
// moment it lands, in the order they land. The report is in catalog order
// regardless, so the JSON form and the summary do not depend on which probe
// answered first.
//
// At once rather than in turn, because the checks are independent questions
// and two of them wait on something outside this process: the daemon and the
// network. A daemon that takes two minutes to answer used to make every check
// after it in the list wait two minutes too, and the person running this saw
// nothing at all until it did. Each check has its own probe and reads the
// environment without writing to it, which is what makes running them
// together safe.
func runDoctor(
	ctx context.Context, env *Env, p Prober, checks []doctorCheck, observe func(CheckResult),
) DoctorReport {
	type landed struct {
		index  int
		result CheckResult
	}
	// Buffered to the number of checks, so a check that finishes while the
	// consumer is printing never blocks and no goroutine outlives the call.
	results := make(chan landed, len(checks))
	for i, fn := range checks {
		go func(i int, fn doctorCheck) {
			results <- landed{index: i, result: fn(ctx, env, p)}
		}(i, fn)
	}
	report := DoctorReport{
		OK:       true,
		Platform: doctorPlatform(),
		Checks:   make([]CheckResult, len(checks)),
	}
	for range checks {
		l := <-results
		report.Checks[l.index] = l.result
		if l.result.Status == CheckFail {
			report.OK = false
		}
		if observe != nil {
			observe(l.result)
		}
	}
	return report
}

// pruneCutoff is the age af env prune treats as stale by default, so that this
// check and that command cannot disagree about which environments are old.
const pruneCutoff = 24 * time.Hour

// checkLeftoverEnvironments counts what this machine is still holding.
//
// af env prune exists for exactly this, and until now the only thing that named
// it was af env list, which is itself a command nobody is ever pointed at. So
// the way to learn that leftovers accumulate was to read the whole command
// reference, which means for practical purposes nobody learned it. Doctor is
// where it belongs: it is the command the quickstart says to run first, it is
// the one people run when something is wrong, and it already reports disk.
//
// Measured rather than assumed to be rare. The machine this was written on was
// holding five environments from failed runs, the oldest forty one hours, none
// of them running and all of them holding a database branch and a network.
//
// A failure to look is a skip, not a warning. The daemon being unreachable is
// already reported by the Docker check above, and saying it twice trains
// somebody to read past both.
func checkLeftoverEnvironments(ctx context.Context, env *Env, _ Prober) CheckResult {
	r := CheckResult{Name: "Leftover app copies"}
	r.Remediation = "Run 'af env prune' to list app copies older than a day. It removes nothing. " +
		"Run 'af env prune --yes' to remove what it listed. 'af env prune --orphaned' lists only the ones " +
		"that hold a network with nothing attached. Those networks use up Docker's address ranges. " +
		"To remove one, run 'af down --branch <branch>'. 'af env list' shows all that exist."

	envs, err := listEnvironments(ctx, env)
	if err != nil {
		r.Status = CheckSkip
		r.Detail = "could not count them, because the runtime did not answer"
		return r
	}
	status, detail := leftoverVerdict(envs, env.Clock.Now())
	r.Status, r.Detail = status, detail
	return r
}

// leftoverVerdict decides what the count means, separately from reading it.
//
// Split out because the interesting cases are about ages, and reaching them
// through the runtime would mean leaving real environments lying around on the
// machine running the tests for a day, which is both slow and the exact fault
// this check reports.
func leftoverVerdict(envs []environment, now time.Time) (CheckStatus, string) {
	if len(envs) == 0 {
		return CheckPass, "there are none"
	}
	stale, orphans := 0, 0
	oldest := time.Duration(0)
	for _, e := range envs {
		age := now.Sub(e.Oldest)
		if age > oldest {
			oldest = age
		}
		if age > pruneCutoff {
			stale++
		}
		// The same predicate af env prune --orphaned plans with, so the count
		// here is the list that command prints.
		if pruneSelects(now, e, pruneOptions{orphaned: true, olderThan: orphanCutoff}) {
			orphans++
		}
	}
	if orphans > 0 {
		// Ahead of the age check, because it is the more urgent of the two.
		// An old environment costs disk; a network nothing is attached to
		// holds one of the thirty or so address ranges Docker can hand out,
		// and when the last one goes no environment can be created at all.
		// On 2026-09-22 fourteen such networks were half of a full daemon and
		// this check said only how old things were.
		verb := "hold"
		if orphans == 1 {
			verb = "holds"
		}
		return CheckWarn, fmt.Sprintf(
			"%s %s a network with nothing attached, out of %d in total. "+
				"Run 'af env prune --orphaned' to list them",
			plural(orphans, "app copy", "app copies"), verb, len(envs))
	}
	if stale == 0 {
		// Held is not the same as leaked. An environment somebody is working in
		// right now is the normal state, and warning about it would make this
		// check noise on the machine of anybody actually using the product.
		return CheckPass, fmt.Sprintf("%s running or stopped, the oldest %s old",
			plural(len(envs), "app copy", "app copies"), humanAge(oldest))
	}
	return CheckWarn, fmt.Sprintf(
		"%s older than a day, out of %d in total. The oldest is %s old",
		plural(stale, "app copy", "app copies"), len(envs), humanAge(oldest))
}

func checkDocker(ctx context.Context, _ *Env, p Prober) CheckResult {
	r := CheckResult{Name: "Docker daemon"}
	if _, err := p.LookPath("docker"); err != nil {
		r.Status = CheckFail
		r.Detail = "the docker command is not on your PATH"
		r.Remediation = dockerInstallHint()
		return r
	}
	version, osType, err := p.DockerInfo(ctx)
	if err != nil {
		r.Status = CheckFail
		r.Detail = "Docker did not answer"
		r.Remediation = dockerStartHint()
		return r
	}
	// The docker command answered. That is not yet the question, because the
	// engine does not ask through the docker command. Without this a machine
	// whose daemon sits behind a context passed here and failed in af up.
	if endpoint, err := p.DockerEnginePing(ctx); err != nil {
		r.Status = CheckFail
		// The engine's own words for what went wrong, because "nothing
		// answered" is one cause of several: a certificate path that does not
		// exist never dials at all, and a daemon that is slow answers late.
		r.Detail = fmt.Sprintf("the docker command reaches a daemon, version %s, and af cannot: af dials %s and got %q",
			version, endpoint, engineReason(err))
		r.Remediation = dockerEndpointHint(ctx, p, endpoint, runtime.GOOS)
		return r
	}
	// The floor is the Docker client library's, not a policy of ours. Below it
	// the client refuses to negotiate a version and sends every request
	// unversioned, so the daemon answers in whatever shape it has and the
	// failure surfaces halfway through an environment as something that reads
	// like a bug in the engine. Said here instead, before anything is created.
	api, apiErr := p.DockerAPIVersion(ctx)
	switch {
	case apiErr != nil:
		r.Status = CheckWarn
		r.Detail = fmt.Sprintf("version %s, %s containers. Could not read its API version, so did not check that this release works with it", version, osType)
		r.Remediation = "Run 'docker version' and confirm the server's API version is " + dockerclient.MinAPIVersion + " or later."
		return r
	case versions.LessThan(api, dockerclient.MinAPIVersion):
		r.Status = CheckFail
		r.Detail = fmt.Sprintf("version %s uses API %s. This release needs API %s or later", version, api, dockerclient.MinAPIVersion)
		r.Remediation = "Upgrade Docker to a release whose API version is " + dockerclient.MinAPIVersion + " or later, then run 'af doctor' again."
		return r
	}
	r.Status = CheckPass
	r.Detail = fmt.Sprintf("version %s, %s containers", version, osType)
	r.Remediation = dockerStartHint()
	return r
}

// checkDockerBuilder says when builds will use Docker's old builder.
//
// Ubuntu's docker.io package comes without the Buildx plugin. On a plain Linux
// daemon a build then falls back to the old builder, and nothing on the machine
// said so before the build failed.
func checkDockerBuilder(ctx context.Context, _ *Env, p Prober) CheckResult {
	r := CheckResult{Name: "Docker builder"}
	if _, err := p.LookPath("docker"); err != nil {
		r.Status = CheckSkip
		r.Detail = "not checked, because the docker command is not on the path"
		return r
	}
	if err := p.DockerBuildx(ctx); err != nil {
		r.Status = CheckWarn
		r.Detail = "the Docker Buildx plugin is not installed, so a build can end up on Docker's old builder, which is slower and cannot run some Dockerfiles"
		r.Remediation = "Install the Docker Buildx plugin. On Ubuntu with the docker.io package, run 'sudo apt-get install docker-buildx'."
		return r
	}
	r.Status = CheckPass
	r.Detail = "Docker Buildx is installed"
	r.Remediation = "No action needed."
	return r
}

// dockerEndpointHint is the next step when the docker command reaches a daemon
// the engine cannot.
//
// The endpoint the command is using is the one to hand to the engine, so it is
// read and printed whole. A reader told only to "set DOCKER_HOST" has to know
// what a context is to find the value, and that is the reader this failure
// reaches: somebody whose install chose a context for them.
//
// It is printed as a line to paste only where pasting it works. The engine
// connects with the Docker client library, which has no ssh transport, so an
// ssh:// context handed over in DOCKER_HOST fails again and then reads as the
// same endpoint on both sides. And a name with a space or a quote in it is not
// one to put inside a command somebody will copy.
func dockerEndpointHint(ctx context.Context, p Prober, dialed, goos string) string {
	const why = "af does not read docker contexts. It dials DOCKER_HOST, and the default socket when that is unset."
	const again = ", then run 'af doctor' again."
	host, err := p.DockerContextHost(ctx)
	switch {
	case err != nil || host == "":
		return why + " Run 'docker context inspect' to find the endpoint the docker command is using, set DOCKER_HOST to it" + again
	case host == dialed:
		// Not a context, then, and sending the reader to DOCKER_HOST would
		// send them to the value they already have.
		return "The docker command and af are both using " + host + ", so a context is not the cause. " +
			"af connects with the Docker client library and not through the docker command: it cannot use an ssh:// endpoint, " +
			"and it reads DOCKER_TLS_VERIFY and DOCKER_CERT_PATH for itself. Fix what af reported above" + again
	case !dialable(host):
		return why + " The docker command is using " + host + ", which af cannot dial: it connects to unix://, npipe:// and tcp:// endpoints only. " +
			"Set DOCKER_HOST to one of those that reaches the same daemon" + again
	case !pasteable(host):
		return why + " The docker command is using " + host + ". Set DOCKER_HOST to that endpoint" + again
	}
	hint := why + " Run " + setVariable(goos, "DOCKER_HOST", host) + ", which is the endpoint the docker command is using" + again
	if strings.HasPrefix(host, "tcp://") {
		hint += " If that daemon asks for TLS, set DOCKER_TLS_VERIFY and DOCKER_CERT_PATH as well."
	}
	return hint
}

// engineReason is why the engine could not reach its endpoint, short enough
// for a row of a table.
//
// The connection's own error where there is one. The Docker client wraps it
// in a sentence that names the endpoint a second time and suggests checking
// that the daemon is running, which is the one thing this row has just
// established, and cut to fit a row that sentence loses the cause at its end.
func engineReason(err error) string {
	var dial *net.OpError
	if errors.As(err, &dial) {
		return truncate(dial.Error(), 240)
	}
	return truncate(oneLine(err), 240)
}

// dialable reports whether the engine's Docker client can connect to an
// endpoint of this kind.
func dialable(host string) bool {
	for _, scheme := range []string{"unix://", "npipe://", "tcp://"} {
		if strings.HasPrefix(host, scheme) {
			return true
		}
	}
	return false
}

// pasteable reports whether an endpoint can sit unquoted in a command.
func pasteable(host string) bool {
	for _, r := range host {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("_./:@%+,=~-", r):
		default:
			return false
		}
	}
	return host != ""
}

// setVariable is the line that sets a variable in the shell the platform's
// installer leaves a person in, quoted the way the surrounding sentence can
// carry it. The value is one pasteable has passed.
func setVariable(goos, name, value string) string {
	if goos == "windows" {
		return `"$env:` + name + ` = '` + value + `'"`
	}
	return "'export " + name + "=" + value + "'"
}

func dockerInstallHint() string {
	switch runtime.GOOS {
	case "darwin":
		return "Install Docker Desktop from https://docker.com/products/docker-desktop, or run 'brew install --cask docker'."
	case "linux":
		return "Install Docker Engine following https://docs.docker.com/engine/install, then add yourself to the docker group and log in again."
	case "windows":
		return "Install Docker Desktop with 'winget install --id Docker.DockerDesktop -e' or from https://docker.com/products/docker-desktop, and keep it on Linux containers."
	default:
		return "Install Docker for your platform from https://docs.docker.com/get-docker."
	}
}

func dockerStartHint() string {
	switch runtime.GOOS {
	case "darwin":
		return "Start Docker Desktop and wait for its status to read Running, then run 'af doctor' again."
	case "linux":
		return "Run 'sudo systemctl start docker'. If 'docker info' works with sudo but not without, add yourself to the docker group with 'sudo usermod -aG docker $USER' and log in again."
	case "windows":
		return "Start Docker Desktop and wait for it to say the engine is running, then run 'af doctor' again."
	default:
		return "Start the Docker daemon, then run 'af doctor' again."
	}
}

// checkDockerPlatform reports the consequences of the host platform rather
// than pretending every host behaves the same.
func checkDockerPlatform(ctx context.Context, _ *Env, p Prober) CheckResult {
	r := CheckResult{Name: "Runtime isolation"}
	_, osType, err := p.DockerInfo(ctx)
	if err != nil {
		r.Status = CheckSkip
		r.Detail = "not checked because Docker cannot be reached"
		r.Remediation = dockerStartHint()
		return r
	}
	if osType != "linux" {
		r.Status = CheckWarn
		r.Detail = osType + " containers"
		r.Remediation = "Antifailure needs Linux containers to close off the network. Switch Docker to Linux containers."
		return r
	}
	switch runtime.GOOS {
	case "darwin", "windows":
		// Everything runs inside Docker's virtual machine, which is where the
		// network namespace lives. Isolation works; the note is that a
		// container's view of the network is the machine's, not the host's.
		r.Status = CheckPass
		r.Detail = "Linux containers inside the Docker virtual machine"
		r.Remediation = "No action needed. App copies are closed off inside the Docker virtual machine, away from your machine's network."
	default:
		r.Status = CheckPass
		r.Detail = "Linux containers on the host kernel"
		r.Remediation = "No action needed."
	}
	return r
}

func checkDiskSpace(_ context.Context, env *Env, p Prober) CheckResult {
	r := CheckResult{Name: "Disk space"}
	const needed = 20 << 30 // 20 GiB: images, a golden, and a branch or two
	free, err := p.FreeDiskBytes(env.WorkDir)
	if err != nil {
		r.Status = CheckSkip
		r.Detail = "could not be determined"
		r.Remediation = "Check free space yourself. An app copy needs about 20 GiB for images, a database copy and its own database."
		return r
	}
	r.Detail = fmt.Sprintf("%s free", humanBytes(free))
	r.Remediation = "Free up space, or run 'docker system prune' to remove unused images and build cache."
	if free < needed {
		r.Status = CheckWarn
		return r
	}
	r.Status = CheckPass
	return r
}

func checkStateDirectory(_ context.Context, env *Env, p Prober) CheckResult {
	r := CheckResult{Name: "State directory"}
	dir := filepath.Join(env.WorkDir, state.DirName)
	r.Remediation = fmt.Sprintf("Make sure %s is writable. It holds the journal, the record that lets cleanup remove everything.", dir)

	info, err := p.Stat(dir)
	if err != nil {
		// Absent is normal before the first run. Writability of the parent is
		// what actually matters.
		if _, perr := p.Stat(env.WorkDir); perr != nil {
			r.Status = CheckFail
			r.Detail = "the working directory is not readable"
			return r
		}
		r.Status = CheckPass
		r.Detail = "will be created on first use"
		return r
	}
	if !info.IsDir() {
		r.Status = CheckFail
		r.Detail = dir + " exists and is not a directory"
		return r
	}
	// Asked of the operating system's own notion of who can read it rather
	// than of the mode bits. On Windows every directory reports 0777, so the
	// mode check warned on every Windows machine and told the person to run
	// chmod, which Windows does not have.
	if err := p.Private(dir); err != nil {
		r.Status = CheckWarn
		if errors.Is(err, privatefs.ErrExposed) {
			r.Detail = err.Error()
		} else {
			r.Detail = "who can read it could not be determined: " + err.Error()
		}
		r.Remediation = fmt.Sprintf("Run %s. The directory holds the record of what was created.",
			privatefs.RestrictCommand(dir, true))
		return r
	}
	r.Status = CheckPass
	r.Detail = "present and private"
	return r
}

// portsProbedPerRange is how many ports of each range the check tries.
//
// Both ranges are probed, because they are different numbers and a machine can
// be out of one and not the other. Checking only the base reported on the
// databases and said nothing at all about the addresses `af up` publishes,
// which are the ports a person actually notices are missing.
const portsProbedPerRange = 20

func checkPortRange(_ context.Context, _ *Env, p Prober) CheckResult {
	r := CheckResult{Name: "Local ports"}
	base, err := dockerutil.PortRangeFrom(p.Getenv)
	if err != nil {
		r.Status = CheckFail
		r.Detail = err.Error()
		r.Remediation = fmt.Sprintf(
			"Set %s to the first port of a free range, or unset it to use the default.",
			dockerutil.PortRangeStartVar)
		return r
	}
	published := base + local.PublishedPortOffset
	r.Remediation = fmt.Sprintf(
		"Free some ports from %d or %d upwards, or set %s to the first port of a range that is free.",
		base, published, dockerutil.PortRangeStartVar)

	free := func(from int) int {
		n := 0
		for i := 0; i < portsProbedPerRange; i++ {
			if err := p.ListenTCP(from + i); err == nil {
				n++
			}
		}
		return n
	}
	freeBase, freePublished := free(base), free(published)
	r.Detail = fmt.Sprintf(
		"%d of %d checked ports are free from %d for databases, and %d of %d from %d for published services",
		freeBase, portsProbedPerRange, base,
		freePublished, portsProbedPerRange, published)
	worst := freeBase
	if freePublished < worst {
		worst = freePublished
	}
	switch {
	case worst == 0:
		r.Status = CheckFail
	case worst < 5:
		r.Status = CheckWarn
	default:
		r.Status = CheckPass
	}
	return r
}

func checkDNS(_ context.Context, _ *Env, p Prober) CheckResult {
	r := CheckResult{Name: "DNS resolution"}
	r.Remediation = "Check your DNS settings. Builds need to reach package registries by name."
	if _, err := p.LookupHost("registry.npmjs.org"); err != nil {
		r.Status = CheckFail
		r.Detail = "registry.npmjs.org did not resolve"
		return r
	}
	r.Status = CheckPass
	r.Detail = "public names resolve"
	return r
}

func checkOutbound(_ context.Context, _ *Env, p Prober) CheckResult {
	r := CheckResult{Name: "Outbound access"}
	r.Remediation = "Antifailure needs outbound HTTPS to pull images and packages. If you are behind a proxy, set HTTPS_PROXY."
	if err := p.DialTimeout("tcp", "registry-1.docker.io:443", 5*time.Second); err != nil {
		r.Status = CheckWarn
		r.Detail = "the container registry was not reachable"
		return r
	}
	r.Status = CheckPass
	r.Detail = "the container registry is reachable"
	return r
}

// checkKernelIsolation reports whether the host can enforce the environment's
// default deny egress directly, which only matters on Linux. Everywhere else
// the enforcement happens inside Docker's virtual machine.
func checkKernelIsolation(_ context.Context, _ *Env, p Prober) CheckResult {
	r := CheckResult{Name: "Packet filtering"}
	if runtime.GOOS != "linux" {
		r.Status = CheckSkip
		r.Detail = "Docker's virtual machine handles this on your system"
		r.Remediation = "No action needed. The network rules are applied inside the app copy's own network."
		return r
	}
	if _, err := p.LookPath("nft"); err == nil {
		r.Status = CheckPass
		r.Detail = "nftables is available"
		r.Remediation = "No action needed."
		return r
	}
	if _, err := p.LookPath("iptables"); err == nil {
		r.Status = CheckPass
		r.Detail = "iptables is available as a fallback"
		r.Remediation = "No action needed. Installing nftables would be slightly faster."
		return r
	}
	r.Status = CheckWarn
	r.Detail = "found neither nftables nor iptables on your PATH"
	r.Remediation = "Install nftables. The gateway applies the rules inside the app copy's network, so your machine's tools are only needed as a backup."
	return r
}

func checkProxyEnvironment(_ context.Context, _ *Env, p Prober) CheckResult {
	r := CheckResult{Name: "Corporate proxy"}
	var set []string
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy"} {
		if p.Getenv(k) != "" {
			set = append(set, k)
		}
	}
	sort.Strings(set)
	if len(set) == 0 {
		r.Status = CheckSkip
		r.Detail = "no proxy variables are set"
		r.Remediation = "No action needed."
		return r
	}
	r.Status = CheckPass
	r.Detail = strings.Join(set, ", ") + " are set and builds will use them"
	r.Remediation = "No action needed. The proxy is used for builds and image downloads. It is never used from inside an app copy. All outside calls from there go through the gateway."
	return r
}

// checkModelKey reports what the agents will plan with.
//
// Doctor is what somebody runs first and it said nothing at all about the
// model, which left the single most confusing thing about this product
// undiscoverable: whether a run will read pages with a model or fall back to
// the deterministic planner. Somebody with a typo in a variable name got a
// green doctor and a run that quietly planned deterministically.
//
// No key is a PASS and not a warning. Running without one is a supported mode:
// workflows still run, still drive a real browser and still produce a verdict.
// A warning would say the opposite, and the whole reason this product works
// with no credential at all is worth stating rather than flagging.
//
// It does not make a call. Doctor is run constantly, often on a laptop with no
// network, and a check that spent money every time would be a check people
// turn off. 'af model test' is the one that proves the key, and this names it.
func checkModelKey(ctx context.Context, env *Env, _ Prober) CheckResult {
	r := CheckResult{Name: "Model key"}

	cfg, err := model.Resolve(ctx, modelChain(env))
	if err != nil {
		// A source that failed, which is almost always a locked keyring or a
		// wrong passphrase. Reported rather than read as "no key", because
		// those look identical from here and only one of them is a problem.
		r.Status = CheckWarn
		r.Detail = "a configured source could not be read: " + err.Error()
		r.Remediation = "Run 'af model show' to see which source failed. Until you fix it, a key stored there cannot be found and runs use the built-in planner, with no model."
		return r
	}

	if cfg == nil {
		r.Status = CheckPass
		r.Detail = "none set, so agents use the built-in planner, with no model"
		r.Remediation = "No action needed. You can run without a model key. Tasks still use a real browser and still give a result. To have agents read pages and decide what a person would do next, store your own key with 'af model set anthropic'."
		return r
	}

	detail := fmt.Sprintf("%s/%s from %s", cfg.Provider.Name, cfg.Model, cfg.Source)
	switch {
	case cfg.ThroughControlPlane():
		detail += ", through your control plane"
	case cfg.Custom():
		detail += ", at " + cfg.BaseURL
	}
	r.Detail = detail

	// Said before anything about verification, because it is the more expensive
	// mistake of the two. A key that is never tested costs a run; a cap somebody
	// believes in and that is not applied costs whatever the month costs.
	if origin := uncappedControlPlane(env, cfg); origin != "" {
		r.Status = CheckWarn
		r.Detail = detail + ", not capped"
		r.Remediation = fmt.Sprintf(
			"This key goes straight to the provider, so a monthly cap set with "+
				"'af provider budget' on %s does not apply. Run 'af model show' to see how to "+
				"go through the control plane, or keep this key and know it has "+
				"no spending limit.", origin)
		return r
	}

	if rec := model.ReadRecord(env.WorkDir, cfg.Fingerprint); rec != nil {
		r.Status = CheckPass
		r.Detail = detail + ", verified " + rec.VerifiedAt.Format("2006-01-02")
		r.Remediation = "No action needed. Run 'af model test' again to re-check the key."
		return r
	}
	// Present and never proven. A warning rather than a pass, because a key
	// that is set and revoked is indistinguishable from a working one here and
	// the difference costs somebody a whole run to discover.
	r.Status = CheckWarn
	r.Detail = detail + ", never verified"
	r.Remediation = "Run 'af model test'. It makes one cheap call and says exactly what is wrong when the key is revoked, out of credit, or pointed at a model the key cannot use."
	return r
}

// checkPostgresClient reports the pg_dump this machine would copy a source with.
//
// Doctor's promise is that every problem it names is one you would otherwise
// meet halfway through a run, and this was the clearest example of one it did
// not look at. Copying production shells out to pg_dump and pg_restore. A
// machine with neither, or with a client older than the server, fails at the
// step that comes after everything else: the repository read, the manifest
// written, the images built, and only then does the copy stop. pg_dump refuses
// a server newer than itself and there is no flag for it, so the ceiling is
// worth knowing before the twenty minutes rather than after.
//
// A warning rather than a failure, both ways. A project with database.seed and
// no source never runs either binary, so a machine without them can still do
// everything else, and this check has no manifest to tell the two apart: it
// answers about the machine, which is what this command is.
func checkPostgresClient(_ context.Context, _ *Env, _ Prober) CheckResult {
	r := CheckResult{Name: "Postgres client"}
	r.Remediation = "Install the Postgres tools if this machine copies a production database: " +
		"on macOS 'brew install libpq' or 'brew install postgresql@18', on Debian or Ubuntu " +
		"'apt-get install postgresql-client-18', on Windows " +
		"'winget install --id PostgreSQL.PostgreSQL.18 -e'. A project that fills its database copy with " +
		"database.seed, and copies no database, needs neither."

	path, major, err := pgcopy.ClientTools()
	if err != nil {
		r.Status = CheckWarn
		r.Detail = "could not find pg_dump and pg_restore on your PATH or anywhere else, " +
			"so your database cannot be copied"
		return r
	}
	r.Status = CheckPass
	// The ceiling rather than the version alone. "17.6" is a fact about the
	// binary; "up to Postgres 17" is the thing that decides whether a refresh
	// will work, and it is the sentence somebody on 18 needs to read.
	r.Detail = fmt.Sprintf("pg_dump %d at %s, so it can copy a database up to Postgres %d",
		major, path, major)
	return r
}

func checkGit(_ context.Context, env *Env, p Prober) CheckResult {
	r := CheckResult{Name: "Git repository"}
	r.Remediation = "Run Antifailure from inside a Git repository. Each app copy is named after your branch."
	if _, err := p.LookPath("git"); err != nil {
		r.Status = CheckWarn
		r.Detail = "the git command is not on your PATH"
		return r
	}
	dir := env.WorkDir
	for {
		if _, err := p.Stat(filepath.Join(dir, ".git")); err == nil {
			r.Status = CheckPass
			r.Detail = "found at " + dir
			return r
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	r.Status = CheckWarn
	r.Detail = "found no Git repository in this folder or above it"
	return r
}

// checkHostShell reports the sh that database.seed and persona seed commands run
// in. On Unix that is never in doubt. On Windows it is Git for Windows' sh,
// found through git, and a machine without it would otherwise learn so at the
// seed step, after the images are built.
func checkHostShell(_ context.Context, _ *Env, p Prober) CheckResult {
	r := CheckResult{Name: "Shell for antifailure.yaml commands"}
	sh, err := p.HostShell()
	if err != nil {
		// A warning: a project with no seed command never needs it.
		r.Status = CheckWarn
		r.Detail = "found no sh, so database.seed and test user seed commands cannot run"
		r.Remediation = shellInstallHint(err)
		return r
	}
	r.Status = CheckPass
	r.Detail = "seed commands run in " + sh
	r.Remediation = "No action needed."
	return r
}

// checkAgentRunner asks whether af test has a runner to drive.
//
// The docs said doctor checked it and it did not, so a fresh machine learned of
// the gap at af test, four steps in, with AF-AGT-004 telling it to run `af
// runner install`, which fails the same way on a binary built from source
// (fifth Posthouse proof). A warning and not a failure: only af test and af ci
// need it, and af up does not.
func checkAgentRunner(ctx context.Context, env *Env, _ Prober) CheckResult {
	r := CheckResult{Name: "Agent runner"}
	choice := runnerpath.Choose(env.WorkDir)
	if choice.Runner.Exists() {
		if old := choice.Runner.Old(); old != "" {
			r.Status = CheckWarn
			r.Detail = "af test does not run with the runner that came with this af. " + old
			r.Remediation = "Run 'af runner install'."
			return r
		}
		// Prove the browser can actually launch.
		proof := probeBrowser(ctx, choice.Runner.Dir)
		switch proof.State {
		case "launched":
			r.Status = CheckPass
			r.Detail = "af test runs tasks with the runner at " + choice.Runner.Dir
			r.Remediation = "No action needed."
		case "failed":
			r.Status = CheckWarn
			missing := ""
			if len(proof.Missing) > 0 {
				missing = "; missing: " + strings.Join(proof.Missing, ", ")
			}
			r.Detail = "af test cannot start the browser: " + proof.Reason + missing
			r.Remediation = proof.Remedy
		case "unknown":
			// Unchanged behavior when we cannot prove anything.
			r.Status = CheckPass
			r.Detail = "af test runs tasks with the runner at " + choice.Runner.Dir
			r.Remediation = "No action needed."
		}
		return r
	}
	r.Status = CheckWarn
	for _, p := range choice.PassedOver {
		r.Detail = "the runner at " + p.Dir + " " + p.Why() + ", and no other runner was found"
		break
	}
	if r.Detail == "" {
		r.Detail = "found no runner, so af test and af ci cannot run a task in the browser"
	}
	r.Remediation = runnerInstallRemedy(env.WorkDir)
	return r
}

// runnerInstallRemedy says how to get a runner on this machine in a way that
// works for this binary. A release carries the runner's source beside it and
// `af runner install` copies that. A binary built from source has none beside
// it, so the same command fails with the same error; there the source is the
// runner directory of the antifailure checkout it was built from.
func runnerInstallRemedy(dir string) string {
	for _, c := range runnerpath.ToInstallFrom(dir) {
		if _, err := os.Stat(filepath.Join(c, "src", "main.ts")); err == nil {
			return "Run 'af runner install'; it copies the runner source at " + c + "."
		}
	}
	return "This af has no runner source next to it, as happens when you build from source. " +
		"Run 'af runner install --from <your antifailure checkout>/runner', or pass --runner <that directory> to af test."
}

func shellInstallHint(err error) string {
	if runtime.GOOS == "windows" {
		return "Install Git for Windows with 'winget install --id Git.Git -e' or from " +
			"https://git-scm.com/download/win, then open a new terminal. Seed commands run in the sh it ships."
	}
	return "Install a POSIX sh and put it on the path (" + err.Error() + ")."
}

func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTP"[exp])
}
