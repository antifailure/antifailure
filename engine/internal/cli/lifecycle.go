package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/antifailure/antifailure/engine/internal/codehost"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/hud"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// UpJSON is the machine readable form of af up.
type UpJSON struct {
	Untested []string `json:"untested,omitempty"`
	EnvID    string   `json:"env_id"`
	URL      string   `json:"url,omitempty"`
	Golden   string   `json:"golden,omitempty"`
	// EmptySource says the golden was built from nothing, which the text
	// form says in a sentence during the run.
	EmptySource bool          `json:"empty_source"`
	Proxied     bool          `json:"proxied"`
	Built       int           `json:"built"`
	Cached      int           `json:"cached"`
	Duration    string        `json:"duration"`
	Services    []ServiceJSON `json:"services"`
	// Degraded lists what did not work although the environment came up, such
	// as personas that could not be created. Always present, empty when nothing
	// is known to be wrong.
	Degraded []string `json:"degraded"`
	// Phases is where the time went, one entry per phase in the order they
	// started. Always present, empty when no phase ran, so a script can read it
	// without checking for absence.
	Phases []phasetime.Timing `json:"phases"`
}

// ServiceJSON is one service in the JSON forms of up and status.
type ServiceJSON struct {
	Name   string `json:"name"`
	Kind   string `json:"kind,omitempty"`
	URL    string `json:"url,omitempty"`
	Ready  bool   `json:"ready"`
	State  string `json:"state,omitempty"`
	Detail string `json:"detail,omitempty"`
	// Instances is how many of the service are running. Always present, even
	// at one, because a consumer reading it as "absent means one" and a
	// consumer reading it as "absent means unknown" would both be reasonable
	// and only one of them would be right.
	Instances int `json:"instances"`
	// CPU and Memory are the size the runtime ACTUALLY applied to one
	// instance, in the units the manifest is written in, and absent where the
	// manifest named no size.
	//
	// Omitted rather than zeroed when nothing was asked for, which is the
	// opposite of the choice Instances made above and for the opposite
	// reason: one is what a service with no replicas key is running, and zero
	// is not a size anything is running at. An absent key here means
	// uncapped, and there is no number that says that.
	//
	// Read back off the running object rather than echoed from the manifest.
	// A runtime that accepted a cap and emitted none would otherwise report
	// exactly what a correct one reports.
	CPU    string `json:"cpu,omitempty"`
	Memory string `json:"memory,omitempty"`
}

// StatusJSON is the machine readable form of af status.
type StatusJSON struct {
	EnvID    string        `json:"env_id"`
	Running  bool          `json:"running"`
	URL      string        `json:"url,omitempty"`
	Proxied  bool          `json:"proxied"`
	Services []ServiceJSON `json:"services"`
	// Standing counts resources a run left behind with no service up: the
	// database of an af up that failed while building, most often. Zero is
	// omitted, so a clean branch reads exactly as it always did.
	Standing int `json:"standing,omitempty"`
}

// DownJSON is the machine readable form of af down.
type DownJSON struct {
	EnvID   string        `json:"env_id"`
	Removed int           `json:"removed"`
	Pending []PendingJSON `json:"pending"`
}

// PendingJSON is one resource teardown could not remove.
type PendingJSON struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// lifecycleOptions are the choices a command makes before the orchestrator
// exists. A struct rather than three positional booleans, because the next
// person to add one should not have to read every call site to find out which
// bool is which.
type lifecycleOptions struct {
	verifyOpeningPage bool
	branch            string
	rebuild           bool
	// silent suppresses the prose progress lines. The dashboard owns the
	// screen when it is running, and a Printf into a Bubble Tea frame corrupts
	// it, so the same information travels as events instead.
	silent bool
	// fresh forces a fresh database branch even when an existing one could be reused.
	fresh bool
	// takeOver lets af down remove what no checkout can be found for.
	takeOver bool
	// anyBranch is for a command about every environment on this machine. It does
	// not use its own, so it goes on when the branch cannot be told.
	anyBranch bool
	// manifest, when set, is used instead of one read from disk, and root is
	// the directory it describes. This is how a command that drafted a
	// manifest in memory runs on it without writing a file nobody committed.
	manifest *schema.Manifest
	root     string
}

// orchestrator loads the manifest and prepares the lifecycle for this repo.
func orchestrator(env2 *Env, branch string, rebuild bool) (*env.Orchestrator, error) {
	o, _, err := orchestratorWithManifest2(env2, lifecycleOptions{branch: branch, rebuild: rebuild})
	return o, err
}

// orchestratorWithManifest3 builds an orchestrator from the full set of
// lifecycle choices, for the one command that makes more than two of them.
func orchestratorWithManifest3(env2 *Env, opts lifecycleOptions) (*env.Orchestrator, error) {
	o, _, err := orchestratorWithManifest2(env2, opts)
	return o, err
}

// orchestratorWithManifest also returns the manifest, for commands that read
// it directly rather than through the lifecycle.
func orchestratorWithManifest(env2 *Env, branch string) (*env.Orchestrator, *schema.Manifest, error) {
	return orchestratorWithManifest2(env2, lifecycleOptions{branch: branch})
}

// progressEmitter is how a run reports what it is doing.
//
// A named function rather than a closure at the one call site, so that the
// decision it makes can be exercised without a container. The decision is
// whether anything is written AT ALL, and getting it wrong is not a cosmetic
// fault: a command that draws its own screen and also lets this write to the
// same stream has two writers on one terminal.
//
// Note what silence does beyond suppressing a line. progressFor is called from
// in here and nowhere else, so a silent run never builds a Progress, and
// therefore never starts the goroutine that rewrites a status line once a
// second. Returning early is the whole of the fix; there is no second switch
// to remember.
func progressEmitter(env2 *Env, opts lifecycleOptions, r *redact.Redactor) func(string) {
	return func(line string) {
		// Progress is prose, not data, so it is suppressed in JSON mode rather
		// than interleaved into a document a script is parsing, and in
		// dashboard mode, where it would be written over a frame.
		if opts.silent {
			return
		}
		line = r.String(line)
		if sharedLog(env2) {
			line = redact.Log(line)
		}
		progressFor(env2).Step(line)
	}
}

// progressFor returns the status line a run reports through, remembering it on
// the Env so that the command can close it when the run ends.
//
// On the Env rather than returned alongside the orchestrator, because every
// one of the eleven commands that builds an orchestrator would otherwise have
// to thread a second value through, and the one that forgot would leave a
// goroutine rewriting a line under whatever the command printed next.
func progressFor(e *Env) *Progress {
	if e.Progress == nil {
		e.Progress = NewProgress(e.Out, e.Clock)
	}
	return e.Progress
}

func orchestratorWithManifest2(env2 *Env, opts lifecycleOptions) (*env.Orchestrator, *schema.Manifest, error) {
	branch, rebuild, fresh := opts.branch, opts.rebuild, opts.fresh
	m, root := opts.manifest, opts.root
	if m == nil {
		path, err := manifest.Find(env2.WorkDir)
		if err != nil {
			return nil, nil, err
		}
		m, err = manifest.Load(path)
		if err != nil {
			return nil, nil, err
		}
		root = repoRoot(path)
	}
	if branch == "" {
		var err error
		branch, err = environmentBranch(env2, root)
		if err != nil && !opts.anyBranch {
			return nil, nil, err
		}
		if err != nil {
			branch = codehost.NoBranch
		}
	}

	// The command's own redactor, not one more. The orchestrator registers every
	// secret it resolves, and the report, its notes and its errors are written
	// by the command. With one each, the command redacted by shape alone and a
	// password a provider quoted back went out as it was.
	r := env2.Redactor
	if r == nil {
		r = redact.New()
	}
	// What this run reports to, when somebody has signed this terminal in.
	//
	// Read here rather than inside the orchestrator for the reason the field's
	// own comment gives: nothing under env or telemetry may open a credential
	// store. Read on every lifecycle command rather than only on af up, because
	// af test and af down emit events about the same environment and a run that
	// appeared in the console and then stopped reporting is worse than one that
	// never appeared.
	var chain *secrets.Chain
	blockUnconfigured(m, func(name string) bool {
		if chain == nil {
			chain = secrets.LocalChain(root, env2.Getenv, extension.Default, env2.Keyring())
		}
		_, _, found, lookupErr := chain.Lookup(context.Background(), name)
		// Leave a failed lookup to the normal resolution path, which reports it.
		return found || lookupErr != nil
	})
	cpURL, cpToken := signedInControlPlane(env2)
	o, err := env.New(env.Options{
		Root: root, Manifest: m, Branch: branch, Clock: env2.Clock,
		Repository: currentRepository(env2, root), PullRequest: currentPullRequest(env2),
		Rebuild: rebuild, Redactor: r, Verbose: env2.Out.Verbose, Getenv: env2.Getenv,
		ControlPlaneURL: cpURL, ControlPlaneToken: cpToken,
		Progress:      progressEmitter(env2, opts, r),
		FreshDatabase: fresh, TakeOver: opts.takeOver, VerifyOpeningPage: opts.verifyOpeningPage,
	})
	if err != nil {
		return nil, nil, err
	}
	return o, m, err
}

// repoRoot is the directory holding the manifest.
func repoRoot(manifestPath string) string {
	if i := strings.LastIndexAny(manifestPath, "/\\"); i > 0 {
		return manifestPath[:i]
	}
	return "."
}

// environmentBranch is the name the environment of this checkout is keyed on: the
// pull request in a CI job, and the branch that is checked out anywhere else.
//
// Everything that looks an environment up asks this and not git, or af start in a
// CI job would look for an environment that af up gave another name.
func environmentBranch(e *Env, root string) (string, error) {
	branch, err := currentBranch(root)
	if err != nil {
		return "", err
	}
	return codehost.ReadIn(e.Getenv, root).EnvironmentBranch(branch), nil
}

// currentBranch is the branch that is checked out, or default without one. The
// error is a *projectgit.BranchError and says what to do about it.
func currentBranch(root string) (string, error) {
	branch, err := projectgit.Branch(root)
	if unknown := (*projectgit.BranchError)(nil); errors.As(err, &unknown) {
		return "", fmt.Errorf("%w. Name the branch with --branch if the command takes it. To need no flag: %s", err, unknown.Do)
	}
	return branch, err
}

// currentRepository is owner/name for whatever this checkout is.
//
// The control plane keys environments on it, and a repository it has never
// heard of is created from this name, so getting it wrong invents a row rather
// than failing loudly. Both sources here are therefore exact rather than
// guessed: GITHUB_REPOSITORY is literally the string GitHub uses, and the
// origin remote's last two path segments are what every forge puts there.
//
// The remote comes before what another CI system calls the repository. A GitLab
// project in a subgroup has three parts there and two in the remote, and a second
// name would cut a project off from the history of its earlier runs.
//
// Empty when there is neither, which is a real state and not an error. Somebody
// trying the tool in a directory with no remote gets an environment that runs;
// what they do not get is a row in a hosted console they are not using.
func currentRepository(e *Env, root string) string {
	if r := strings.TrimSpace(e.Getenv("GITHUB_REPOSITORY")); r != "" {
		return r
	}
	out, err := projectgit.Output(context.Background(), root, "remote", "get-url", "origin")
	if err != nil {
		return codehost.Read(e.Getenv).Repository
	}
	return repoFromRemote(strings.TrimSpace(string(out)))
}

// repoFromRemote pulls owner/name out of a git remote URL.
//
// The last two path segments and nothing else, which is what makes this safe
// on the form CI actually produces. A GitHub Actions checkout rewrites origin
// to https://x-access-token:<token>@github.com/owner/name, and any parser that
// kept more of the URL than this would put a live credential on the event
// stream. Taking the tail can only ever yield two path segments.
func repoFromRemote(url string) string {
	url = strings.TrimSuffix(url, ".git")
	url = strings.TrimSuffix(url, "/")
	// Colons become separators so that the scp form git@host:owner/name and
	// the URL forms all reduce to the same list of segments, ports and
	// credentials included, and all of them are then thrown away.
	parts := strings.Split(strings.ReplaceAll(url, ":", "/"), "/")
	if len(parts) < 2 {
		return ""
	}
	owner, name := parts[len(parts)-2], parts[len(parts)-1]
	if owner == "" || name == "" || strings.Contains(owner, "@") {
		return ""
	}
	return owner + "/" + name
}

// currentPullRequest is the pull request number this run is for, or zero, which
// means a branch build, and that is most of them.
func currentPullRequest(e *Env) int { return codehost.Read(e.Getenv).Number }

// dashboard is the live view attached to a run, or nothing.
//
// One of program and plain is set when it is in use, never both: a terminal
// gets the full frame, and anything else gets the line per event fallback,
// because drawing a Bubble Tea frame into a CI log produces a file of cursor
// escapes and no information.
type dashboard struct {
	program *hud.Program
	plain   *hud.Plain
}

// attachDashboard wires the HUD to an orchestrator and reports what it built.
//
// The choice is made from the output stream rather than from a flag, because
// the person who typed --hud in a pipeline wants the events, and refusing them
// a display for want of a terminal would be a worse answer than the fallback
// that was written for exactly this.
func attachDashboard(e *Env, o *env.Orchestrator) *dashboard {
	if width, height, ok := terminalSize(e.Out.Out); ok {
		p := hud.NewProgram(hud.New(o.EnvID(), width, height), e.Stdin, e.Out.Out)
		o.AddSink(hud.Sink(p))
		return &dashboard{program: p}
	}
	pl := hud.NewPlain(e.Out.Out, o.EnvID())
	o.AddSink(hud.PlainSink(pl))
	return &dashboard{plain: pl}
}

// run performs the lifecycle with the display attached, and returns once both
// the work and the display have finished.
func (d *dashboard) run(ctx context.Context, work func() error) error {
	if d == nil || d.program == nil {
		return work()
	}
	done := make(chan error, 1)
	go func() {
		err := work()
		// Unconditional, and safe because Close is idempotent. The bus closes
		// the sink at the end of a successful run, but a failure before the
		// bus exists closes nothing, and without this the dashboard would
		// draw an empty frame forever on exactly the runs that failed worst.
		d.program.Close()
		done <- err
	}()
	// Bubble Tea holds the terminal, so it runs here rather than in the
	// goroutine: it restores the screen on the way out, and a program that
	// exits while its restore is still queued leaves the terminal in the
	// alternate screen with no cursor.
	runErr := d.program.Run(ctx)
	workErr := <-done
	if workErr != nil {
		return workErr
	}
	return runErr
}

// terminalSize reports the size of a writer that is a terminal.
//
// The boolean is the whole point: a writer that is a file, a pipe, or a test
// buffer has no size, and guessing one produces a frame laid out for a screen
// that does not exist.
func terminalSize(w io.Writer) (int, int, bool) {
	f, ok := w.(*os.File)
	if !ok {
		return 0, 0, false
	}
	width, height, err := term.GetSize(int(f.Fd()))
	if err != nil || width <= 0 || height <= 0 {
		return 0, 0, false
	}
	return width, height, true
}

func newUpCommand(e *Env) *cobra.Command {
	var branch string
	var rebuild bool
	var live bool
	var fresh bool
	var only []string
	cmd := &cobra.Command{
		Use:   "up",
		Short: "Start an app copy for the current branch",
		Long: strings.TrimSpace(`
Starts a temporary copy of your app. It builds your services, makes a database
from the safe database copy (the 'af golden' commands manage it), closes the
network and starts everything. If it is interrupted, 'af down' cleans up what it
made.

An app copy can start with a problem, such as a test user that could not be
created. The command still exits 0. The text output prints a Degraded line for
each problem and the JSON output lists them under degraded, so check there too.

It ends with a table of how long each phase took.
`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if live && e.Out.Format == FormatJSON {
				return fmt.Errorf(
					"up: --hud draws a dashboard and --format json writes a document, " +
						"and one output cannot be both. Use only one of them")
			}
			// The same gate af ci applies, at the other door. `af up` is
			// what a dispatch runs and what somebody writing their own
			// workflow reaches for, and a gate on only the command in the
			// template is a gate around the front of the building.
			if fork := forkGate(e); fork.Refused {
				return refuseFork(fork)
			}
			opts := lifecycleOptions{branch: branch, rebuild: rebuild, silent: live, fresh: fresh, verifyOpeningPage: true}
			if len(only) > 0 {
				path, err := manifest.Find(e.WorkDir)
				if err != nil {
					return err
				}
				m, err := manifest.Load(path)
				if err != nil {
					return err
				}
				narrowed, kept, err := onlyServices(m, only)
				if err != nil {
					return err
				}
				opts.manifest, opts.root = narrowed, repoRoot(path)
				if e.Out.Format != FormatJSON && !live {
					e.Out.Printf("  Only %s, of %d services.\n", strings.Join(kept, ", "), len(m.Services))
				}
			}
			o, m, err := orchestratorWithManifest2(e, opts)
			if err != nil {
				return err
			}

			if m.ChecksOnly() {
				return fmt.Errorf("antifailure.yaml has checks but no app service to start. Run af test to run the checks")
			}
			var view *dashboard
			if live {
				view = attachDashboard(e, o)
			} else {
				e.Out.Subject("Starting "+o.EnvID(), "branch "+o.Branch())
			}

			var res *env.Result
			var upErr error
			runErr := view.run(cmd.Context(), func() error {
				res, upErr = o.Up(cmd.Context())
				// The lifecycle error is carried out in upErr rather than
				// returned, because it is the command's answer and not a
				// reason to treat the display as broken.
				return nil
			})
			if runErr != nil {
				return runErr
			}
			if upErr != nil {
				rendered := renderUpFailure(e, res, upErr)
				// Another checkout's environment is not what this run left behind.
				var coded *aferrors.Error
				if !aferrors.As(upErr, &coded) || coded.Code() != aferrors.AFRUN057 && coded.Code() != aferrors.AFRUN058 {
					reportStanding(cmd.Context(), e, o)
				}
				return rendered
			}

			if e.Out.Format == FormatJSON {
				return e.Out.JSON(UpJSON{
					Untested: append(env.UntestedServices(res.Services), untestedProviders(m)...),
					EnvID:    res.EnvID, URL: res.URL, Golden: res.Golden, Proxied: res.Proxied,
					EmptySource: res.EmptySource,
					Built:       res.Built, Cached: res.Cached,
					Duration: res.Duration.Round(1e9).String(),
					Services: servicesJSON(res.Services),
					Degraded: degradedOrEmpty(e, res.Degraded),
					Phases:   phasesOrEmpty(res.Phases),
				})
			}

			e.Out.Println("")
			renderUpServices(e, res.Services, true)
			for _, note := range startNetworkNotes(m, res.RefusedHosts) {
				e.Out.Note(StyleWarn, note)
			}
			renderDegraded(e, res.Degraded)
			e.Out.Println("")
			if res.URL != "" {
				e.Out.Printf("  %s  %s\n", e.Out.S(StyleBold, "Open"), e.Out.S(StyleAccent, res.URL))
			}
			if res.Proxied {
				e.Out.Printf("  %s\n", e.Out.Wrap(
					"All outside calls go through the gateway. It refuses anything your settings "+
						"do not allow and records why. To ask about one, run "+
						"'af net explain'.", 2))
			}
			renderPhases(e, res.Phases)
			e.Out.Printf("  Remove it with %s\n", e.Out.S(StyleBold, "af down"))
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch to start an app copy for (default: the current branch)")
	cmd.Flags().BoolVar(&rebuild, "rebuild", false, "Build every image again, even when an identical one exists")
	cmd.Flags().BoolVar(&fresh, "fresh", false, "Start with a new database and delete the one this app copy has now")
	cmd.Flags().BoolVar(&live, "hud", false,
		"Show a live dashboard, or one line per event when there is no terminal")
	cmd.Flags().StringSliceVar(&only, "only", nil,
		"Start only these services and what they depend on. Separate names with commas or repeat the flag")
	return cmd
}

// onlyServices narrows a manifest to the named services and everything they
// need.
//
// What they need is their depends_on, followed all the way down, and the
// service whose image rebuilds a derived datastore, because af up runs that
// rebuild and would otherwise fail on a service it was told to leave out. The
// order of the manifest is kept, because the first service is the one whose
// address the environment reports.
//
// Without this the only way to bring up part of a manifest was to delete the
// rest of it. A design partner's 23 service monorepo had eleven agent images
// and a library package in it that could never pass a health check, and every
// one of them built before the two services anybody wanted were tried.
func onlyServices(m *schema.Manifest, names []string) (*schema.Manifest, []string, error) {
	byName := make(map[string]schema.Service, len(m.Services))
	all := make([]string, 0, len(m.Services))
	for _, svc := range m.Services {
		byName[svc.Name] = svc
		all = append(all, svc.Name)
	}
	want := map[string]bool{}
	var visit func(string)
	visit = func(name string) {
		if want[name] {
			return
		}
		want[name] = true
		for _, v := range byName[name].Env {
			if host := schema.AddressHost(v.Value); host != "" {
				if _, ok := byName[host]; ok {
					visit(host)
				}
			}
		}
		for _, dep := range byName[name].DependsOn {
			visit(dep)
		}
	}
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if _, ok := byName[name]; !ok {
			return nil, nil, fmt.Errorf("up: --only names %q, and antifailure.yaml has no service by that name. "+
				"It has %s", name, strings.Join(all, ", "))
		}
		visit(name)
	}
	if len(want) == 0 {
		return nil, nil, fmt.Errorf("up: --only was given no service names. antifailure.yaml has %s", strings.Join(all, ", "))
	}
	for _, ds := range m.Datastores {
		if ds.Rebuild != nil && ds.Rebuild.Service != "" {
			if _, ok := byName[ds.Rebuild.Service]; ok {
				visit(ds.Rebuild.Service)
			}
		}
	}
	// A scheduled route that calls a service being kept stays with it. It starts
	// nothing (the platform's scheduler is what it stands for), so it costs no
	// build, and dropping it made the environment forget it had a cron: the
	// service was brought up with the developer's own CRON_SECRET instead of the
	// environment's, and af cron run, which derives the environment's, got 401
	// from a correct route.
	for _, svc := range m.Services {
		if !svc.IsHTTPCron() {
			continue
		}
		if t, ok := m.CronTarget(svc); ok && want[t.Name] {
			want[svc.Name] = true
		}
	}
	narrowed := *m
	narrowed.Services = make([]schema.Service, 0, len(want))
	kept := make([]string, 0, len(want))
	for _, svc := range m.Services {
		if want[svc.Name] {
			narrowed.Services = append(narrowed.Services, svc)
			kept = append(kept, svc.Name)
		}
	}
	return &narrowed, kept, nil
}

// reportStanding says what a failed run left behind and how to remove it.
//
// A failed af up does not tear down, and that is deliberate: every resource is
// journaled before it is created, so a failure leaves the environment standing
// to be looked at rather than destroying the evidence, and af logs and af net
// log read from it. The af up help text has always said so. What nothing said
// is that it had happened. The next step on each of the forty eight codes af
// up can exit with points at the failure, so somebody whose build failed is
// told to read a log while four containers and a database branch sit there,
// and on a first run they do not yet know af down exists.
//
// Read from the inventory rather than written into those codes. Most of them
// fire before anything is created, where a fixed sentence would be a lie, and
// a forty ninth would not know to carry it. Asking what is actually standing
// is the only form that cannot go stale or overstate.
//
// Silent on every failure of its own. This runs while a command is already
// failing, and a second error about the reporter would bury the first.
func reportStanding(ctx context.Context, e *Env, o *env.Orchestrator) {
	total, running := standing(ctx, o)
	if total == 0 {
		return
	}

	e.Out.Println("")
	noun := "resources are"
	if total == 1 {
		noun = "resource is"
	}
	if running > 0 {
		e.Out.Printf("  %d %s still up, %d of them running.\n", total, noun, running)
	} else {
		e.Out.Printf("  %d %s still up.\n", total, noun)
	}
	e.Out.Printf("  %s\n", e.Out.Wrap(
		"That is on purpose. A failed run leaves the app copy up so you can look "+
			"at it, and 'af logs' reads from it. Remove it with 'af down'.", 2))
}

// standing counts what this environment still holds, and how much of it is
// running. Zero on any failure to ask, for the same reason reportStanding is
// silent: it runs beside an answer that matters more.
//
// The total is the journal's, through Status, which is what af down removes
// and the only account that includes a database branch. The runtime's
// inventory holds containers and networks only; it is the fallback when the
// journal cannot be read, and where the running count comes from.
func standing(ctx context.Context, o *env.Orchestrator) (total, running int) {
	inventory := 0
	if rt, err := o.Runtime(ctx); err == nil {
		if items, err := rt.Inventory(ctx); err == nil {
			for _, item := range items {
				if item.EnvID != o.EnvID() {
					continue
				}
				inventory++
				if item.Labels["state"] == "running" {
					running++
				}
			}
		}
		_ = rt.Close()
	}
	journaled := 0
	if res, err := o.Status(ctx); err == nil {
		journaled = res.Standing
	}
	return max(journaled, inventory), running
}

func servicesJSON(services []provider.RunningService) []ServiceJSON {
	out := make([]ServiceJSON, 0, len(services))
	for _, s := range services {
		instances := s.Instances
		if instances < 1 && s.State != provider.NotStarted {
			// A runtime that predates instance counts reports none, and none
			// is not what it is running.
			instances = 1
		}
		row := ServiceJSON{
			Name: s.Name, Kind: s.Kind, URL: s.URL,
			Ready: s.Ready, State: s.State, Detail: s.Detail,
			Instances: instances,
		}
		if s.CPUMillis > 0 {
			row.CPU = schema.FormatMilliCPU(s.CPUMillis)
		}
		if s.MemoryBytes > 0 {
			row.Memory = schema.FormatMemoryBytes(s.MemoryBytes)
		}
		out = append(out, row)
	}
	return out
}

// appliedSize is what the runtime is holding for one instance, as one phrase,
// and empty where it applied nothing.
//
// In the manifest's units rather than in thousandths and bytes, because the
// reader's next move after seeing it is to compare it against the key they
// wrote, and a number they have to convert first is one they will not check.
func appliedSize(s provider.RunningService) string {
	switch {
	case s.CPUMillis > 0 && s.MemoryBytes > 0:
		return fmt.Sprintf("%s CPU, %s", schema.FormatMilliCPU(s.CPUMillis),
			schema.FormatMemoryBytes(s.MemoryBytes))
	case s.CPUMillis > 0:
		return schema.FormatMilliCPU(s.CPUMillis) + " CPU"
	case s.MemoryBytes > 0:
		return schema.FormatMemoryBytes(s.MemoryBytes)
	}
	return ""
}

// A page failure or a refused download is the first line of the
// result. Execute still owns the single JSON error document.
func renderUpFailure(e *Env, res *env.Result, err error) error {
	var failure *aferrors.Error
	first := e.Out.Format != FormatJSON && aferrors.As(err, &failure) &&
		(failure.Fields["opening"] != "" || failure.Fields["blocked_host"] != "" ||
			failure.Code() == aferrors.AFRUN004 && failure.Fields["health"] == "/")
	if first {
		printError(e, err)
	}
	// Up can fail before it has any services to report.
	if res != nil {
		renderUpServices(e, res.Services, first && failure.Fields["opening"] != "")
		err = withDegraded(e, res.Degraded, err)
		renderPhases(e, res.Phases)
	}
	if first {
		return &silentError{code: failure.ExitCode()}
	}
	return err
}

// On success, lead with what is missing. On failure, show the cause first.
func renderUpServices(e *Env, services []provider.RunningService, started bool) {
	if e.Out.Format == FormatJSON {
		return
	}
	for _, skipped := range []bool{started, !started} {
		for _, svc := range services {
			if (svc.State == provider.NotStarted) != skipped {
				continue
			}
			if skipped && started {
				e.Out.Printf("  Started without %s: %s\n", svc.Name, svc.Detail)
			} else {
				renderServices(e, []provider.RunningService{svc})
			}
		}
	}
}

func renderServices(e *Env, services []provider.RunningService) {
	if e.Out.Format == FormatJSON || len(services) == 0 {
		return
	}
	for _, s := range services {
		symbol := SymbolFail
		if s.State == provider.NotStarted {
			symbol = SymbolSkip
		}
		if s.Ready {
			symbol = SymbolOK
		}
		detail := s.URL
		if detail == "" {
			detail = s.State
		}
		// The instance count only appears when there is more than one of
		// something, because a count of one on every line is noise on every
		// environment anybody has ever run and would train the eye to skip
		// the place the interesting number appears.
		if s.Instances > 1 {
			detail = fmt.Sprintf("%s  %d instances", detail, s.Instances)
		}
		// The applied size, for the same reason and on the same terms as the
		// count above: only where there is one, because every service that
		// named no size runs uncapped and a line saying so on all of them
		// would train the eye past the one that says 2Gi.
		//
		// This is the place somebody who wrote resources.memory looks to find
		// out whether anything happened, and it is the runtime's answer
		// rather than the manifest's: the two agreed even when nothing was
		// applied, which is the whole reason the field is read back.
		if size := appliedSize(s); size != "" {
			detail = fmt.Sprintf("%s  %s", detail, size)
		}
		e.Out.Status(symbol, s.Name, detail)
		if !s.Ready && s.Detail != "" {
			for _, line := range lastLines(s.Detail, 12) {
				e.Out.Printf("      %s\n", e.Out.S(StyleDim, line))
			}
		}
	}
}

// lastLines returns the tail of a block of output, which is where the reason
// for a failure is.
func lastLines(s string, n int) []string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// newDownCommand builds `af down`.
//
// The Long text says what teardown does rather than listing what it removes,
// because a list written here drifts from the code. The one this comment used
// to carry had drifted: it said the journal records fourteen kinds and that
// every one of them, golden versions and images included, is torn down because
// teardown replays whatever the journal holds. A replay can only remove what
// something wrote into the journal and a deleter was registered for, and
// nothing had ever written a golden version or an image.
//
// What `af down` removes, as of 2026-09-13, in the order teardown takes it
// (env.go, teardown):
//
//   - the runtime's own resources, by its label sweep: on the local runtime its
//     containers and networks, which it also journals, and on Kubernetes the
//     namespace and the deployments in it;
//   - the database branch, then every datastore branch, each journaled before
//     it is made;
//   - the rolling deploy check's environments, which the sweep cannot see;
//   - then the journal replay, which retries only what has a registered
//     deleter: containers, networks and volumes for the local runtime, the
//     database branch and the datastore branches. The Kubernetes kinds have no
//     replay deleter, so a Kubernetes record the replay reaches is reported as
//     pending rather than retried (reconcile.go). A volume deleter exists and
//     nothing journals a volume today.
//
// And what it never removes. A golden is not the environment's: a refresh
// makes one so the next `af up` can branch it, and `af golden gc` collects
// them. The service images a build produces and the egress proxy image are
// journaled by nothing, so nothing removes them either.
//
// Three kinds are declared and written by nothing, and they are kept on
// purpose, because code does create each of those things: storage.object for
// the golden stores' uploads (internal/golden/store_*.go), sandbox.object for
// the persona accounts provisioned in a provider's sandbox tenant
// (internal/personas/api.go), and runner.process for the processes the
// exploration and runner commands start (internal/env/explore.go,
// cli/runner.go). Deleting a kind that has a creator and no journal entry
// would hide exactly the resource af down cannot reclaim. Five kinds that had
// no creator anywhere, golden.version, image, zfs.dataset, dns.record and
// webhook.registration, were deleted.
func newDownCommand(e *Env) *cobra.Command {
	var branch string
	var takeOver bool
	cmd := &cobra.Command{
		Use:   "down",
		Short: "Delete the app copy and everything it created",
		Long: strings.TrimSpace(`
Deletes the containers, networks and database this app copy created. Each one
was written to a cleanup log before it was made, so nothing is missed after a
crash. To see what is running first, use 'af status'.

If one thing cannot be deleted, it still tries the rest. It then lists what is
left and exits 10. Run it again to retry.

Another checkout with the same project name and branch has the same app copy
name. This command leaves that checkout's app copy alone.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, err := orchestratorWithManifest3(e, lifecycleOptions{branch: branch, takeOver: takeOver})
			if err != nil {
				return err
			}
			e.Out.Subject("Removing "+o.EnvID(), "branch "+o.Branch())
			td, downErr := o.Down(cmd.Context())
			if downErr != nil {
				return downErr
			}

			if e.Out.Format == FormatJSON {
				pending := make([]PendingJSON, 0, len(td.Pending))
				for _, p := range td.Pending {
					pending = append(pending, PendingJSON{Kind: p.Kind, ID: p.ID, Reason: p.Reason})
				}
				if err := e.Out.JSON(DownJSON{
					EnvID: td.EnvID, Removed: td.Removed, Pending: pending,
				}); err != nil {
					return err
				}
			} else {
				e.Out.Println("")
				e.Out.Printf("  %d resources removed.\n", td.Removed)
				// The reason is wrapped because it carries a provider's own
				// error text, which is the longest string on this page and the
				// only one a person has to read carefully: this is the list of
				// what teardown could not remove.
				for _, p := range td.Pending {
					head := fmt.Sprintf("  %s %s/%s: ",
						e.Out.S(StyleBad, SymbolFail), p.Kind, p.ID)
					e.Out.Printf("%s%s\n", head, e.Out.Wrap(p.Reason, cells(head)))
				}
			}
			if len(td.Pending) > 0 {
				return aferrors.Coded(aferrors.AFRUN030, "count", fmt.Sprint(len(td.Pending)))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to delete (default: the current branch)")
	cmd.Flags().BoolVar(&takeOver, "take-over", false,
		"Also delete an app copy whose checkout af cannot find, such as one from an older af")
	return cmd
}

func newStatusCommand(e *Env) *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show what is running for this branch",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, err := orchestrator(e, branch, false)
			if err != nil {
				return err
			}
			res, err := o.Status(cmd.Context())
			if err != nil {
				return err
			}

			// Nothing running is not the same as nothing there. An af up
			// that fails while building leaves its database standing on
			// purpose, and this used to answer "Nothing is running" over a
			// container the user could see in docker ps, which is how a
			// design partner came to report it as a leak.
			left := 0
			if len(res.Services) == 0 {
				left = res.Standing
			}
			if e.Out.Format == FormatJSON {
				return e.Out.JSON(StatusJSON{
					EnvID: res.EnvID, Running: len(res.Services) > 0, URL: res.URL,
					Proxied: res.Proxied, Services: servicesJSON(res.Services),
					Standing: left,
				})
			}
			// The branch, not only the environment identifier. The identifier
			// is the branch with the punctuation taken out and a hash on the
			// end, which nobody can check against the branch they think they
			// are on, and running on the wrong branch is the most common way
			// to be confused by this tool. The directory is deliberately not
			// here: it is in the reader's own shell prompt, and an absolute
			// path is a single unbreakable word that no wrapping can rescue.
			e.Out.Subject(res.EnvID, "branch "+o.Branch())
			if len(res.Services) == 0 && left > 0 {
				noun := "resources are"
				if left == 1 {
					noun = "resource is"
				}
				e.Out.Printf("  No service is running, but %d %s still up from a run that did not finish.\n", left, noun)
				e.Out.Printf("  %s\n", e.Out.Wrap(
					"A failed af up leaves what it made so you can look at it. "+
						"Remove it with 'af down', or start the rest with 'af up'.", 2))
				return nil
			}
			if len(res.Services) == 0 {
				e.Out.Empty("Nothing is running for this branch.", "Start it with", "af up")
				return nil
			}
			renderServices(e, res.Services)
			if res.URL != "" {
				e.Out.Printf("\n  %s  %s\n", e.Out.S(StyleBold, "Open"), e.Out.S(StyleAccent, res.URL))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to show (default: the current branch)")
	return cmd
}

// renderPhases prints the phase table under a bold label, each line indented
// to sit with the rest of the af up output. Nothing is printed when no phase
// ran, and Printf drops everything in JSON and quiet mode, so the caller does
// not need to check either.
func renderPhases(e *Env, phases []phasetime.Timing) {
	if len(phases) == 0 {
		return
	}
	e.Out.Println("")
	e.Out.Printf("  %s\n", e.Out.S(StyleBold, "Where the time went"))
	for _, line := range strings.Split(strings.TrimRight(phasetime.Table(phases), "\n"), "\n") {
		e.Out.Printf("  %s\n", line)
	}
}

// phasesOrEmpty keeps the JSON field an array, never null.
func phasesOrEmpty(p []phasetime.Timing) []phasetime.Timing {
	if p == nil {
		return []phasetime.Timing{}
	}
	return p
}

func renderDegraded(e *Env, degraded []string) {
	clean := reasonCleaner(e)
	for _, d := range degraded {
		e.Out.Printf("  %s %s\n", e.Out.S(StyleBold, "Degraded"), e.Out.Wrap(clean(d), 11))
	}
}

// degradedError is a failed af up that left something else wrong as well.
type degradedError struct {
	error
	degraded []string
}

func (e *degradedError) Unwrap() error { return e.error }

// withDegraded says what is wrong besides err: here in the text form, and in the
// error itself for the JSON form.
func withDegraded(e *Env, degraded []string, err error) error {
	if len(degraded) == 0 {
		return err
	}
	renderDegraded(e, degraded)
	return &degradedError{err, degraded}
}

// degradedOrEmpty cleans the lines for the JSON field and keeps it an array, never null.
func degradedOrEmpty(e *Env, d []string) []string {
	if d == nil {
		return []string{}
	}
	return redact.Copy(d, reasonCleaner(e), nil)
}
