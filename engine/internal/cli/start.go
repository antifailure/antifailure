package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	dockerdb "github.com/antifailure/antifailure/engine/internal/db/docker"
	"github.com/antifailure/antifailure/engine/internal/db/managed"
	pgurldb "github.com/antifailure/antifailure/engine/internal/db/pgurl"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/golden"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/model"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// af start answers one question: where am I on the first run, and what is the
// next command.
//
// The first run is eight or nine commands long and every one of them can be
// interrupted: a laptop closes, a download fails, somebody reads the docs for
// twenty minutes and comes back. Before this, coming back meant reconstructing
// the state from memory, and the failure mode was not confusion but repetition,
// because running af init again on a repository that already has a manifest is
// refused, running af up again on a running environment is a no-op nobody
// recognises as one, and neither of those tells you where you actually are.
//
// It derives every answer from the machine rather than from a saved cursor,
// which is the whole reason it is trustworthy. A cursor file records what this
// command last did; the machine records what is true. Somebody who ran af down
// by hand, deleted the manifest, or switched branches has moved, and a cursor
// would keep pointing at the old rung with total confidence.
//
// It runs nothing. No environment is created, no dependency installed, no file
// written. That is not timidity, it is the only way this command can be honest:
// a wizard that runs the steps for you has to report on work it did, and this
// repository has already shipped a green run over a stage that never happened.
// A command that only observes cannot make that mistake, and the observation is
// the part that was missing.
//
// Every rung reports one of five states and never collapses one into another:
//
//	done         observed to be true
//	not yet      observed to be false, and that is where you are
//	warning      observed to be missing, and the next command works without it
//	blocked      observed to be wrong, and it has to be fixed before the next
//	not checked  deliberately not looked at, with the reason and the command
//
// The last is the one that matters. A rung that cannot be answered here without
// side effects says so, and answering it with a guess would be worse than the
// gap. The warning exists because the source rung used to be blocked whenever
// the variable naming production was unset, on a machine holding five verified
// goldens for the project: af up would have run, and the command whose job is
// to say so named a secret instead.

// StageState is what af start observed about one rung of the first run.
type StageState string

const (
	// StageDone means the rung was observed to be finished.
	StageDone StageState = "done"
	// StagePending means the rung was observed not to be finished, which is
	// where the reader is rather than something wrong.
	StagePending StageState = "pending"
	// StageWarn means something is missing that the next command does not
	// need, so it is said, with what would need it, and it never stands
	// between the reader and that command.
	StageWarn StageState = "warning"
	// StageBlocked means something has to be fixed before the next command
	// can work.
	StageBlocked StageState = "blocked"
	// StageUnchecked means this command deliberately did not look, and says
	// why and what to run instead.
	StageUnchecked StageState = "unchecked"
)

// StartStageJSON is one rung.
type StartStageJSON struct {
	Name    string     `json:"name"`
	State   StageState `json:"state"`
	Detail  string     `json:"detail"`
	Command string     `json:"command,omitempty"`
	// Why is filled in only for an unchecked rung: the reason this command did
	// not look. An unchecked rung with no reason would be a skip pretending to
	// be a decision.
	Why string `json:"why,omitempty"`
	// Optional marks a rung that is genuinely fine left undone, so a reader
	// and a script can both tell "not required" from "not yet".
	Optional bool `json:"optional,omitempty"`
	// Downstream marks an unchecked rung that is waiting on an earlier one
	// rather than one this command declined to read.
	Downstream bool `json:"downstream,omitempty"`
}

// StartJSON is the machine readable form.
type StartJSON struct {
	Stages []StartStageJSON `json:"stages"`
	// Next is the one command to run, empty once the path is walked.
	Next string `json:"next,omitempty"`
	// Complete is true when every required rung is done. It is deliberately
	// not "OK": a first run with three rungs left is going exactly as it
	// should, and a field named OK would read as a failure.
	Complete bool `json:"complete"`
	// Blocked is true when any rung needs fixing, which is what the non zero
	// exit means.
	Blocked bool `json:"blocked"`
}

// stage is one rung, before it is rendered.
type stage struct {
	name    string
	state   StageState
	detail  string
	command string // what to run to move past it
	why     string // why an unchecked rung was not checked
	// prose is the paragraph printed under the next command, explaining what
	// the reader is about to spend time on.
	prose    string
	optional bool
	// downstream marks a rung that could not be read because an earlier one is
	// not done yet, as opposed to one this command declined to read. Both are
	// unchecked and only one of them is worth a paragraph: five rungs each
	// explaining that there is no manifest yet, printed under a next step that
	// is "write a manifest", is noise sitting exactly where the reader is
	// looking for the one thing to do.
	downstream bool
}

func newStartCommand(e *Env) *cobra.Command {
	return &cobra.Command{
		Use:   "start",
		Short: "See where you are in the first setup and what to run next",
		Long: strings.TrimSpace(`
Checks each step of the first setup on this machine and gives you the one
command to run next. It runs nothing and writes nothing, so you can use it at
any time.

A step it cannot check without changing something is shown as not checked, with
the command that does check it. A warning does not stop the next command.

Exits 0 when nothing is broken, even if steps are left to do. Exits 3 when a
step is broken and must be fixed first.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			stages := firstRun(cmd.Context(), e, systemStartProbe(e))
			return renderStart(e, stages)
		},
	}
}

// startProbe is everything af start reads outside its own process.
//
// Doctor's Prober covers the machine, and the runtime inventory is the one
// thing it does not carry, so it is added here rather than widened into
// Prober: every existing implementation of that interface would otherwise have
// to grow a method for one command.
type startProbe struct {
	Prober
	// environments is the runtime inventory, which needs a live daemon. A
	// failure here is reported as not checked, never as nothing being held.
	environments func(context.Context, *Env) ([]environment, error)
	// home is where an installed af and the runner live. Read through this
	// rather than through os.UserHomeDir so that a test can put a fixture
	// install somewhere and have every rung agree about where it is.
	home func() (string, error)
	// goldens lists the Docker provider's golden images, which needs a live
	// daemon and nothing else: no lock, no .antifailure directory and no
	// state database. The selection out of the list is production code and
	// is not injectable, so a test can hand this any images it likes and the
	// rung still has to refuse the ones af up would refuse.
	goldens func(context.Context, *Env, *schema.Manifest) ([]provider.GoldenVersion, error)
	// status asks what af status asks about this branch.
	status func(context.Context, *Env) (*env.Result, error)
}

func systemStartProbe(e *Env) startProbe {
	return startProbe{
		Prober:       systemProber{getenv: e.Getenv},
		environments: listEnvironments,
		home:         os.UserHomeDir,
		goldens:      dockerGoldens,
		status: func(ctx context.Context, e *Env) (*env.Result, error) {
			o, err := orchestrator(e, "", false)
			if err != nil {
				return nil, err
			}
			return o.Status(ctx)
		},
	}
}

// dockerGoldens lists the golden images on the daemon, the way the provider
// itself does and without going through the orchestrator.
//
// Orchestrator.Goldens goes through open, which creates .antifailure, takes
// this branch's lock file and migrates the state database, and that is why
// this rung reported "not checked" for a year. The provider's own ListGoldens
// is an ImageList filtered on the golden repository: it needs the daemon and
// nothing else, so a status command can ask it while af up holds the lock.
func dockerGoldens(ctx context.Context, e *Env, m *schema.Manifest) ([]provider.GoldenVersion, error) {
	version := 0
	if m.Database != nil {
		version = m.Database.Version
	}
	p, err := dockerdb.New(dockerdb.Options{Version: version, Clock: e.Clock, Getenv: e.Getenv})
	if err != nil {
		return nil, err
	}
	defer func() { _ = p.Close() }()
	return p.ListGoldens(ctx)
}

// firstRun walks the path in order and reports each rung.
//
// In order, and every rung is evaluated even when an earlier one is blocked,
// because the reader is entitled to the whole picture. Reporting only up to the
// first problem is how somebody fixes Docker, runs this again, and discovers
// their node is too old, twice in a row.
func firstRun(ctx context.Context, e *Env, p startProbe) []stage {
	m, root, manifestStage := manifestState(e)
	// Looked up once and read by two rungs. The source rung comes first in
	// the list and needs the answer, because whether an unset source blocks
	// depends on whether there is already a golden to branch.
	g := findGolden(ctx, e, m, root, p)
	runner := runnerState(ctx, e, p)
	// With no manifest either, one command does both steps, and it is the first
	// step every other page names. Naming af runner install here gave a new
	// reader a second place to begin.
	if manifestStage.state == StagePending && runner.state == StagePending {
		runner.command, runner.prose = manifestStage.command, manifestStage.prose
	}
	return []stage{
		installState(e, p),
		dockerState(ctx, e, p),
		runner,
		manifestStage,
		databaseState(ctx, e, m, g),
		maskingRulesState(m, root, g),
		goldenState(e, m, root, g),
		environmentState(ctx, e, m, root, p),
		workflowState(m),
		modelState(ctx, e),
		evidenceState(e, m, root),
		cleanupState(ctx, e, p),
	}
}

// installState reports whether the shell will find af by name.
//
// The installer writes the PATH line itself now, but the terminal that ran
// curl | sh predates the line it wrote, and a container or a CI job may have
// neither. Somebody in that terminal is running this by its full path, which
// works and which will stop working the moment they open a new one or paste a
// command from the docs, so it is worth saying while they can still act on it.
//
// The remedy names the INSTALLED af rather than the running one. The first
// version printed the directory the running binary sat in, which on a
// development build told the reader to put /tmp on their PATH: correct about
// the fact and useless as advice. A binary run out of a build directory is not
// an install with a PATH problem, and this says so rather than inventing a step
// for it.
func installState(e *Env, p startProbe) stage {
	s := stage{name: "af on your PATH"}
	self, err := os.Executable()
	if err != nil {
		s.state, s.why = StageUnchecked, "this system did not say where the running af is"
		s.detail = "not checked"
		return s
	}
	if found, lookErr := p.LookPath("af"); lookErr == nil {
		if same, cmpErr := sameFile(found, self); cmpErr == nil && same {
			s.state, s.detail = StageDone, short(e.WorkDir, found)
			return s
		}
		// A different af earlier on PATH is worse than none, because every
		// command in the docs would run the other one and nothing would say so.
		s.state = StageBlocked
		s.detail = fmt.Sprintf("%s is first on your PATH, and this is %s",
			short(e.WorkDir, found), short(e.WorkDir, self))
		s.prose = "Two copies of af are installed and the shell picks the other one. So every " +
			"command below would run a different version from this one."
		s.command = shellCommands(runtime.GOOS).listAll
		return s
	}

	installed, ok := installedBinary(e, p)
	if !ok {
		s.state = StageUnchecked
		s.detail = "not checked"
		s.why = fmt.Sprintf("you are running %s, which you built yourself and did not install, "+
			"so there is no install to check", short(e.WorkDir, self))
		return s
	}
	s.state = StagePending
	s.detail = "not on your PATH, although " + short(e.WorkDir, installed) + " is installed"
	s.prose = "Your terminal started before the installer added af to your PATH, so it " +
		"does not know about af yet. Paste this, or open a new terminal."
	s.command = shellCommands(runtime.GOOS).addToPath(filepath.Dir(installed))
	return s
}

// startShell is what the start rungs tell a person to paste, in the shell the
// platform's installer leaves them in. On Windows that is PowerShell, which
// install.ps1 runs in, where export and which do not exist and the binary is
// af.exe; these rungs told a Windows user to paste bash.
type startShell struct {
	binary    string
	listAll   string
	addToPath func(dir string) string
}

func shellCommands(goos string) startShell {
	if goos == "windows" {
		return startShell{
			binary:  "af.exe",
			listAll: "where.exe af",
			addToPath: func(dir string) string {
				// Single quoted, with a quote doubled, because PowerShell
				// expands $ and backticks inside double quotes, and AF_BIN_DIR
				// or AF_PREFIX is a path somebody chose.
				return `$env:Path = '` + strings.ReplaceAll(dir, `'`, `''`) + `;' + $env:Path`
			},
		}
	}
	return startShell{
		binary:  "af",
		listAll: "which -a af",
		addToPath: func(dir string) string {
			return fmt.Sprintf(`export PATH="%s:$PATH"`, dir)
		},
	}
}

// installedBinary is where install.sh and install.ps1 put af, honouring the same
// two variables they read so that a prefix somebody chose is the prefix this
// looks in. Both default to ~/.antifailure/bin; on Windows the file is af.exe,
// and looking for af there found nothing, so the rung reported a build rather
// than an install that only needed PATH.
func installedBinary(e *Env, p startProbe) (string, bool) {
	dir := e.Getenv("AF_BIN_DIR")
	if dir == "" {
		prefix := e.Getenv("AF_PREFIX")
		if prefix == "" {
			home, err := p.home()
			if err != nil {
				return "", false
			}
			prefix = filepath.Join(home, ".antifailure")
		}
		dir = filepath.Join(prefix, "bin")
	}
	path := filepath.Join(dir, shellCommands(runtime.GOOS).binary)
	if _, err := p.Stat(path); err != nil {
		return "", false
	}
	return path, true
}

func sameFile(a, b string) (bool, error) {
	ai, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(ai, bi), nil
}

// dockerState reuses doctor's own check rather than asking again, so the two
// commands cannot disagree about the same daemon.
func dockerState(ctx context.Context, e *Env, p startProbe) stage {
	r := checkDocker(ctx, e, p)
	s := stage{name: "Docker", detail: r.Detail}
	switch r.Status {
	// A warning is a daemon that answered with something worth reading, such
	// as an API version that could not be read. That is not a machine that
	// cannot run, and blocking the rung on it would send somebody with a
	// working Docker to fix nothing. The detail carries the note either way.
	case CheckPass, CheckWarn:
		s.state = StageDone
	case CheckSkip:
		s.state, s.why = StageUnchecked, r.Detail
	default:
		s.state = StageBlocked
		s.prose = r.Remediation
		s.command = "af doctor"
	}
	return s
}

// runnerState reuses af runner check, for the same reason.
//
// The runner is the step the README omitted entirely and the one the installer
// used to point at a path where nothing could be installed from, so it gets a
// rung of its own rather than being folded into the machine check.
func runnerState(ctx context.Context, e *Env, p startProbe) stage {
	s := stage{name: "the agent runner", command: "af runner install"}
	if _, err := p.home(); err != nil {
		s.state, s.why = StageUnchecked, "this system did not report a home directory"
		s.detail, s.command = "not checked", ""
		return s
	}
	// The runner af test would use from here, not ~/.antifailure/runner
	// unconditionally. This rung reported "installed" while a run in the same
	// directory took a nearer runner with no dependencies and died in node.
	target, passedOver, err := runnerToCheck(e.WorkDir)
	if err != nil {
		s.state, s.why = StageUnchecked, err.Error()
		s.detail, s.command = "not checked", ""
		return s
	}
	results := append(passedOverChecks(passedOver), checkRunner(ctx, target)...)
	var blockers, warnings []string
	for _, r := range results {
		if r.symbol == SymbolOK || r.symbol == SymbolSkip {
			continue
		}
		if r.decides {
			blockers = append(blockers, r.label+": "+r.detail)
			continue
		}
		warnings = append(warnings, r.label+": "+r.detail)
	}
	switch {
	case runnerVerdict(results) == VerdictUndetermined && len(blockers) == 0:
		// A deciding question that could not be answered. This rung used to
		// skip past a `skip` with the other unremarkable answers and report
		// "installed", so a runner whose package.json cannot be parsed made
		// af start say the runner step was done. Every other rung in this
		// command already has StageUnchecked for exactly this; the runner rung
		// was the one that did not use it.
		s.state, s.why = StageUnchecked, strings.Join(unanswered(results), "; ")
		s.detail, s.command = "not checked", ""
	case len(blockers) > 0:
		// Pending rather than blocked. Nothing is wrong with the machine; the
		// runner has simply not been installed yet, and af runner install is
		// the ordinary next command rather than a repair.
		s.state, s.detail = StagePending, strings.Join(blockers, "; ")
		s.prose = "Copies the runner next to af, installs the exact versions in its lockfile, " +
			"and downloads chromium. It needs node 22.6 or newer."
	case len(warnings) > 0:
		s.state, s.detail = StageDone, "installed, with "+strings.Join(warnings, "; ")
		s.command = ""
	default:
		s.state, s.detail = StageDone, "installed at "+short(e.WorkDir, target)
		s.command = ""
	}
	return s
}

// setupProse is what a reader is told about af setup before they run it.
const setupProse = "Does the whole first run: installs the agent runner, writes " +
	"antifailure.yaml from your repository, starts an app copy and tests it. " +
	"Run it again if it stops, and it continues where it left off."

// manifestState loads the manifest once and hands it to every rung below, so a
// run of af start parses it exactly once.
func manifestState(e *Env) (m *schema.Manifest, root string, s stage) {
	s = stage{name: "a manifest", command: "af setup"}
	path, err := manifest.Find(e.WorkDir)
	if err != nil {
		s.state = StagePending
		s.detail = "no antifailure.yaml here or in any parent directory"
		s.prose = setupProse
		return nil, "", s
	}
	root = repoRoot(path)
	m, err = manifest.Load(path)
	if err != nil {
		s.state = StageBlocked
		var problems *manifest.Errors
		if errors.As(err, &problems) {
			s.detail = fmt.Sprintf("%s has %s", short(e.WorkDir, path),
				plural(len(problems.Problems), "problem", "problems"))
			if len(problems.Problems) > 0 {
				p := problems.Problems[0]
				s.detail += fmt.Sprintf(", the first at line %d: %s", p.Line, p.Message)
			}
			s.prose = "Fix antifailure.yaml, or write a new one over it with af init --force. " +
				"Once the file can be read, af explain tells you what it says."
			s.command = "af explain"
			return nil, root, s
		}
		s.detail = err.Error()
		s.prose = "Could not read antifailure.yaml."
		s.command = "af explain"
		return nil, root, s
	}
	s.state = StageDone
	s.detail = fmt.Sprintf("%s, %s", short(e.WorkDir, path),
		plural(len(m.Services), "service", "services"))
	s.command = ""
	return m, root, s
}

// waitingOnManifest is the state every rung below the manifest reports until
// there is one. One sentence rather than five, because they all say the same
// thing and the manifest rung above already says it once.
func waitingOnManifest(name string) stage {
	return stage{
		name: name, state: StageUnchecked, downstream: true,
		detail: "after antifailure.yaml exists",
		why:    "there is no antifailure.yaml to read it from yet",
	}
}

// databaseState reports whether the manifest's database source can be reached
// for, without reaching for it.
//
// Constructing the provider is what proves it, and constructing it creates a
// client, a lock and a state database, so this checks the inputs that
// construction reads instead: the provider kind, and for a hosted one the
// project and the key it names. Getting those wrong is the failure a first run
// actually hits, and it is decidable from the manifest and the secret chain
// with nothing created.
func databaseState(ctx context.Context, e *Env, m *schema.Manifest, g goldenFinding) stage {
	if m == nil {
		return waitingOnManifest("the database source")
	}
	s := stage{name: "the database source"}
	if !m.HasPostgres() {
		// Not every manifest wants one. A service-only manifest is valid and
		// af up will build it, so this is not pending: there is nothing to do.
		s.state, s.detail = StageDone, "antifailure.yaml specifies no Postgres database"
		return s
	}
	provider := m.Database.Provider
	if provider == "" {
		provider = schema.DBDocker
	}
	// The variable naming production is checked before the provider, because
	// it decides the same thing for every one of them: whether there is
	// anything to copy. This step reported "docker, so it comes from the
	// daemon checked above" for a manifest that named production and a shell
	// that did not hold it, which is a step reported as finished while the
	// thing it names is missing. The refresh that followed used to publish an
	// empty golden from it, and now refuses with AF-DB-016, so the command
	// whose whole job is to say where you are was the last thing still saying
	// this was fine.
	if provider == schema.DBPgURL {
		// Before the source, and only when it BLOCKS. The source rung answers
		// whether there is anything to copy; this one answers whether the
		// place the copy goes exists at all, and for this provider that is a
		// separate variable that af up refuses without.
		//
		// Checked first because the source rung returns for every provider
		// whose manifest names a source, which is nearly all of them, and a
		// rung placed after it would never run on the configuration people
		// actually write. That is the same defect this rung's neighbour was
		// written for: a step reporting the setup as fine while the thing af
		// up needs is missing.
		if ps := pgurlState(ctx, e, m); ps.state != StageDone {
			return ps
		}
	}
	if src := sourceState(ctx, e, m, string(provider), g); src != nil {
		if provider == schema.DBPgURL {
			// Where the copy lands, appended to where it comes from, because
			// for this provider those are two different servers and a reader
			// looking at one line should see both.
			src.detail += ", into " + pgurlHost(ctx, e, m)
		}
		return *src
	}
	if provider == schema.DBDocker {
		s.state = StageDone
		s.detail = "docker, so it uses the Docker checked above"
		return s
	}
	if provider == schema.DBPgURL {
		return pgurlState(ctx, e, m)
	}
	// A hosted provider needs a project and a key, and both are read from
	// the manifest and the same secret chain the orchestrator would use.
	if m.Database.Project == "" {
		s.state = StageBlocked
		s.detail = fmt.Sprintf("%s needs database.project, which antifailure.yaml does not set", provider)
		s.prose = "Add the project to the database block in antifailure.yaml."
		s.command = "af explain"
		return s
	}
	name := env.ProviderKeyName(m.Database)
	if name == "" {
		name = strings.ToUpper(string(provider)) + "_API_KEY"
	}
	chain := modelChain(e)
	if _, _, found, err := chain.Lookup(ctx, name); err != nil {
		s.state, s.why = StageUnchecked, "a source in the chain could not be read: "+err.Error()
		s.detail = "not checked"
		return s
	} else if !found {
		s.state = StageBlocked
		s.detail = fmt.Sprintf("%s is configured and %s was not found", provider, name)
		s.prose = fmt.Sprintf("Set %s in this shell, in .env, or in the encrypted store, "+
			"then run this again. Antifailure never asks you to paste a key on a command line.", name)
		s.command = "af secret set " + name
		return s
	}
	s.state = StageDone
	s.detail = fmt.Sprintf("%s, project %s, %s found", provider, m.Database.Project, name)
	return s
}

// pgurlState reports the server the goldens and branches live on.
//
// pgurl has no project. Everything it needs is in one variable, and checking
// THAT rather than the project is what stops this rung telling somebody to set
// a field their provider does not have. It reports the same thing af up would
// refuse on.
func pgurlState(ctx context.Context, e *Env, m *schema.Manifest) stage {
	s := stage{name: "the database source"}
	name := pgurlVariable(m)
	value, _, found, err := modelChain(e).Lookup(ctx, name)
	switch {
	case err != nil:
		s.state, s.why = StageUnchecked, "a source in the chain could not be read: "+err.Error()
		s.detail = "not checked"
	case !found || value.IsZero():
		s.state = StageBlocked
		s.detail = fmt.Sprintf("pgurl is configured and %s was not found", name)
		s.prose = fmt.Sprintf("Set %s to the connection string of the server that will hold "+
			"the database copies. It is not your production database. On it, Antifailure "+
			"creates one database per database copy and one per app copy.", name)
		s.command = "af secret set " + name
	default:
		// The host and port, never the URL. The value is a connection string
		// with a password in it and this line is printed.
		host := pgurldb.HostPortOf(value)
		s.state = StageDone
		s.detail = fmt.Sprintf("pgurl, on %s, from %s", host, name)

		// The vendor, when the host says which one it is.
		//
		// Two different sentences, and the split is between a vendor whose own
		// documentation says the host server cannot work there and every other
		// answer.
		//
		// What this rung adds over the provider's own refusal is not the
		// ordering, and saying so is worth a line because the obvious claim to
		// make here is the wrong one. pgurl.New probes the role at
		// construction and refuses with AF-DB-037 before RefreshGolden reads
		// anything, so the dump is already safe. What this rung adds is that
		// it answers WITHOUT CONNECTING: af start runs nothing and writes
		// nothing, so it can say "that host is a Tiger Cloud service and a
		// service holds one database" to somebody who has not set the rest of
		// their configuration up yet, which is exactly who is reading it.
		//
		// Blocked on a documented no, and merely NAMED otherwise. A verdict
		// read from a vendor's page can go stale, so the ones this repository
		// could not verify get the vendor's name in the line and nothing else:
		// a rung that blocked on a guess would refuse a setup that works, and
		// the whole point of the three valued verdict behind this is that
		// unverified is not a quiet no.
		if v, ok := managed.Recognize(host); ok {
			s.detail = fmt.Sprintf("pgurl, on %s, which is %s, from %s", host, v.Display, name)
			if v.HostServer.Answer == managed.No {
				s.state = StageBlocked
				s.prose = fmt.Sprintf("%s cannot be the server that holds the database "+
					"copies: %s. Keep it as database.source_url_env, which needs read "+
					"access only, and set %s to a Postgres you manage. We read this on %s at %s.",
					v.Display, v.HostServer.Reason, name,
					v.HostServer.Citation.Retrieved, v.HostServer.Citation.URL)
				s.command = "af secret set " + name
			}
		}
	}
	return s
}

// pgurlHost is the host and port the goldens go to, for a line about something
// else. Never the URL: it carries a password and this is printed.
//
// The vendor clause is HERE as well as in pgurlState, and the duplication is
// the point rather than an oversight. pgurlState's own line is only ever
// printed when the manifest names no source, because the rung returns the
// SOURCE line for every manifest that does, with this function's answer
// appended to it. So a vendor clause written only in pgurlState is a clause
// nobody with a configured source ever sees, which is most people, and this
// lane's own test found it that way rather than a reader finding it later.
func pgurlHost(ctx context.Context, e *Env, m *schema.Manifest) string {
	name := pgurlVariable(m)
	value, _, found, err := modelChain(e).Lookup(ctx, name)
	if err != nil || !found {
		return "the server named by " + name
	}
	host := pgurldb.HostPortOf(value)
	if host == "" {
		return "the server named by " + name
	}
	if v, ok := managed.Recognize(host); ok {
		return host + ", which is " + v.Display
	}
	return host
}

func pgurlVariable(m *schema.Manifest) string {
	if m != nil && m.Database != nil && m.Database.APIKeyEnv != "" {
		return m.Database.APIKeyEnv
	}
	return pgurldb.DefaultVariable
}

// maskingRulesState reports whether masking.yaml has been written.
//
// Done when the file the manifest names exists. Pending, with the command
// that writes it, when the manifest names a production source and the file
// is not there, because that is the state af init leaves a project in and
// the next command is the one thing the reader needs. Waiting otherwise: with
// no source there is no schema to write rules from, so the rung is answered
// by the source rung above it and says so rather than pretending to a
// decision of its own.
//
// A warning, not pending, when a usable golden already exists: af up branches
// that golden whatever the file says, and the file is read by the next
// refresh. Left pending, this rung made af mask init the next command on a
// machine that could run af up, which is the same defect the source rung had.
func maskingRulesState(m *schema.Manifest, root string, g goldenFinding) stage {
	if m == nil {
		return waitingOnManifest("masking rules")
	}
	if !m.HasPostgres() {
		return stage{name: "masking rules", state: StageDone,
			detail: "no Postgres copy to mask"}
	}
	rules := m.Database.MaskingRules
	if rules == "" {
		rules = manifest.DefaultMaskingRules
	}
	path := rules
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, rules)
	}
	if _, err := os.Stat(path); err == nil {
		return stage{name: "masking rules", state: StageDone, detail: rules}
	}
	if m.Database.SourceURLEnv == "" {
		return stage{
			name: "masking rules", state: StageUnchecked, downstream: true,
			detail: "after the database source",
			why:    "database.source_url_env names nothing, so there is no schema to write rules from yet",
		}
	}
	if g.usable != nil {
		return stage{
			name: "masking rules", state: StageWarn, command: "af mask init",
			detail: rules + " is not there. af up uses the database copy made " + madeAt(g.usable) +
				" as it is, and the built in rules decide every column at the next refresh",
			prose: "Reads the schema of the database named by " + m.Database.SourceURLEnv +
				" and writes one rule per column, before the next af golden refresh. " +
				"It does not change the database copy you already have.",
		}
	}
	return stage{
		name: "masking rules", state: StagePending, command: "af mask init",
		detail: rules + " is not there, so the built in rules decide every column",
		prose: "Reads the schema of the database named by " + m.Database.SourceURLEnv +
			" and writes one rule per column, so the plan has nothing left to ask.",
	}
}

// goldenFinding is what af start learned about the golden pool, once, for the
// two rungs that read it.
type goldenFinding struct {
	// checked is false when the listing was declined or failed, and why says
	// which.
	checked bool
	why     string
	// usable is the golden af up would branch: the newest one that is verified
	// and records this project's identity. Nil when there is none.
	usable *provider.GoldenVersion
	// refused counts verified goldens on this machine made for something else,
	// and unverified counts the ones no run may branch. Both are said so that
	// "none for this project" beside a listing of five is not a contradiction.
	refused    int
	unverified int
	// old is a copy an older af made for this project, which is not used any more.
	old string
}

// findGolden lists the pool and selects from it the way af up does.
//
// Only for the Docker provider. Listing a hosted provider's goldens needs its
// credentials and goes through the same open that takes the lock, and that
// refusal keeps its honest reason. Docker's listing is an ImageList, so the
// reason never applied to it, and for a year this command refused to look at
// the one pool it could have read for free.
func findGolden(ctx context.Context, e *Env, m *schema.Manifest, root string, p startProbe) goldenFinding {
	if !m.HasPostgres() {
		return goldenFinding{}
	}
	kind := m.Database.Provider
	if kind == "" {
		kind = schema.DBDocker
	}
	if kind != schema.DBDocker {
		return goldenFinding{why: fmt.Sprintf("listing %s database copies needs its credentials and this "+
			"branch's lock. This command must be safe to run during af up, so it does not ask", kind)}
	}
	if p.goldens == nil {
		return goldenFinding{why: "this version of af cannot list Docker's images"}
	}
	// The identity af up compares against, from the same code that computes
	// it for the run. env.New takes no lock and writes nothing; it is open
	// that does both, and nothing here opens.
	o, err := env.New(env.Options{Root: root, Manifest: m, Clock: e.Clock, Getenv: e.Getenv})
	if err != nil {
		return goldenFinding{why: "could not work out which database copies belong to this project: " + err.Error()}
	}
	want, err := o.GoldenIdentity()
	if err != nil {
		return goldenFinding{why: "could not work out which database copies belong to this project: " + err.Error()}
	}
	goldens, err := p.goldens(ctx, e, m)
	if err != nil {
		return goldenFinding{why: "Docker did not list its images: " + err.Error()}
	}
	f := goldenFinding{checked: true}
	f.usable, f.refused = env.SelectGolden(goldens, want)
	if f.usable == nil {
		// A copy an older af made for this project is not another project's.
		o.MarkOldGoldens(goldens)
		for _, g := range goldens {
			if g.FromOlderAF && g.Verified {
				f.refused--
				if f.old == "" {
					f.old = g.ID
				}
			}
		}
	}
	for _, g := range goldens {
		if !g.Verified {
			f.unverified++
		}
	}
	return f
}

// madeAt is when a golden was made, in the form af golden list prints.
func madeAt(g *provider.GoldenVersion) string {
	return g.CreatedAt.Local().Format("2006-01-02 15:04")
}

// goldenState reports whether there is a golden af up would branch.
//
// For the Docker provider it is answered from the daemon, selected by the
// rule the run uses, so this rung can never claim a golden the run would
// refuse: another project's, or one that was never verified. For a hosted
// provider it is declined, with the reason, because the listing needs
// credentials and takes this branch's lock.
//
// The masking rules a branch would be masked by are still said. An absent
// masking file is not a defect: env/golden.go treats os.IsNotExist on that
// path as "use the built in rules", and the first version of this rung called
// every freshly initialised repository broken for it.
func goldenState(e *Env, m *schema.Manifest, root string, g goldenFinding) stage {
	s := stage{name: "a golden"}
	if m == nil {
		return waitingOnManifest("a golden")
	}
	if !m.HasPostgres() {
		s.state, s.detail = StageDone, "no database, so no database copy is needed"
		return s
	}
	rules := m.Database.MaskingRules
	path := rules
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, rules)
	}
	masked := "personal details replaced by the rules in " + rules
	if _, err := os.Stat(path); err != nil {
		masked = "personal details replaced by the built in rules, since " + rules + " is not there"
	}

	if !g.checked {
		s.state, s.why, s.command = StageUnchecked, g.why, "af golden list"
		s.detail = masked + ". Did not check whether a database copy exists"
		return s
	}
	if g.usable != nil {
		s.state = StageDone
		s.detail = fmt.Sprintf("%s, verified and made for this project, %s, %s",
			g.usable.ID, madeAt(g.usable), masked)
		if att, ok := verify.ParseAttestation(g.usable.Attestation); ok {
			if why := att.Report.NothingToScan(); why != "" {
				s.detail = fmt.Sprintf("%s, made for this project, %s. %s", g.usable.ID, madeAt(g.usable), why)
			}
		}
		return s
	}

	s.state = StagePending
	s.detail = "none for this project"
	if g.old != "" {
		s.detail = g.old + " was made by an older version of af and is not used any more"
	}
	var others []string
	if g.refused > 0 {
		others = append(others, plural(g.refused, "belongs", "belong")+" to other projects")
	}
	if g.unverified > 0 {
		others = append(others, plural(g.unverified, "is", "are")+" unverified")
	}
	if len(others) > 0 {
		s.detail += ", and of the database copies on this machine " + strings.Join(others, " and ")
	}
	if m.Database.SourceURLEnv == "" {
		// No production to copy, so af up makes the first golden itself, from
		// the seed command or empty, and this rung must not send the reader
		// to a refresh the run would do for them.
		s.command = "af up"
		s.detail += ". af up makes one on its first run, " + masked
		s.prose = "No source database is named, so the first af up makes the database copy itself. " +
			"It has the schema your migrations create, filled by database.seed if antifailure.yaml " +
			"sets it and empty if not. Every app copy database after that is made from it."
		return s
	}
	s.command = "af golden refresh"
	s.detail += ". A refresh makes one, " + masked
	s.prose = "Copies the database named by " + m.Database.SourceURLEnv + ", " + masked +
		", and scans the copy for personal data. If the scan passes, every app copy database " +
		"is made from it. Reads production once and writes nothing back."
	return s
}

// servicesUp says how many of the project's services are up, and whether nothing
// is missing. res is the answer af status prints.
//
// It asks env.StartedServices, so a service that af up starts nothing for is not
// waited for. Two more are in order without running: one on a schedule, which has
// ended between two runs, and an optional one that did not start. Counting any of
// them as missing would ask for af up again after every af up.
func servicesUp(m *schema.Manifest, res *env.Result) (string, bool) {
	found := map[string]provider.RunningService{}
	for _, s := range res.Services {
		found[s.Name] = s
	}
	up, wanted := 0, 0
	for _, s := range env.StartedServices(m) {
		is, there := found[s.Name]
		if s.Optional && is.State == provider.NotStarted {
			continue
		}
		wanted++
		if there && (s.Kind == schema.ServiceCron || strings.EqualFold(is.State, "running")) {
			up++
		}
	}
	if up == wanted {
		return fmt.Sprintf("%s, %s running", res.EnvID, plural(up, "service", "services")), true
	}
	return fmt.Sprintf("%s, %d of %s running", res.EnvID, up, plural(wanted, "service", "services")), false
}

// environmentState asks the runtime what is standing, which needs no lock.
func environmentState(ctx context.Context, e *Env, m *schema.Manifest, root string, p startProbe) stage {
	if m == nil {
		return waitingOnManifest("an environment")
	}
	s := stage{name: "an environment", command: "af up"}
	branch, err := environmentBranch(e, e.WorkDir)
	if err != nil {
		s.state, s.command = StageBlocked, "af up --branch <name>"
		s.detail = "af cannot tell which branch this is"
		s.prose = err.Error() + ", as af up does."
		return s
	}
	envs, err := p.environments(ctx, e)
	if err != nil {
		s.state, s.why = StageUnchecked, "the runtime did not answer: "+err.Error()
		s.detail, s.command = "not checked", ""
		return s
	}
	want := (env.Options{Root: root, Manifest: m, Branch: branch, Getenv: e.Getenv}).EnvironmentID()
	for _, found := range envs {
		if found.ID != want {
			continue
		}
		// The inventory counts every container of the environment, and the
		// network proxy is one. An af up that stopped before its first service
		// leaves the proxy running, and this said "1 service running" while af
		// status said that none was. So it asks what af status asks.
		if found.Running > 0 {
			res, statusErr := p.status(ctx, e)
			if statusErr != nil {
				s.state, s.why = StageUnchecked, "the runtime did not answer: "+statusErr.Error()
				s.detail, s.command = "not checked", ""
				return s
			}
			detail, up := servicesUp(m, res)
			s.detail = detail
			if up {
				s.state, s.command = StageDone, ""
				return s
			}
			s.state = StagePending
			s.prose = "Part of this app copy is not running. af up starts what is missing."
			return s
		}
		// Held and not running is its own state, and the two have different
		// remedies. Reporting it as absent would send somebody to af up, which
		// is right, without telling them there is already a half built
		// environment underneath that af up will reuse.
		s.state = StagePending
		s.detail = fmt.Sprintf("%s exists with %s and nothing running",
			found.ID, plural(found.Resources, "resource", "resources"))
		s.prose = "An app copy for this branch is half built, from a run that did not " +
			"finish. af up carries on from where it stopped. af down removes it."
		return s
	}
	s.state = StagePending
	s.detail = "none for branch " + branch
	if !m.HasPostgres() {
		s.prose = "Builds and starts your services on a closed network."
		return s
	}
	s.prose = "Builds the app copy for this branch: its own database made from the database " +
		"copy, your services built and started, and a closed network. The first one " +
		"takes a few minutes because the images are built."
	return s
}

// workflowState is the rung that stops a green run over nothing.
//
// A manifest with no workflows makes af test refuse, which is right, but it
// refuses at the end of a build that took several minutes. Saying it here costs
// nothing and is the difference between finding out now and finding out after
// af up.
func workflowState(m *schema.Manifest) stage {
	if m == nil {
		return waitingOnManifest("workflows to run")
	}
	s := stage{name: "workflows to run", command: "af test"}
	if len(m.Workflows) == 0 {
		s.state = StageBlocked
		s.detail = "antifailure.yaml lists none, so af test would have nothing to run"
		s.prose = "Add a workflows block to antifailure.yaml. Each task is a sentence that names " +
			"a test user and what they do. af test refuses to run with no tasks, so it never " +
			"reports a run that tested nothing."
		s.command = "af explain"
		return s
	}
	// A workflow naming a persona the manifest does not declare is caught by
	// validation, so reaching here means every name resolves.
	s.state = StageDone
	s.detail = fmt.Sprintf("%s, %s",
		plural(len(m.Workflows), "task", "tasks"),
		plural(len(m.Personas), "test user", "test users"))
	return s
}

// modelState reports the key without ever reading it, and without asking for
// one.
//
// Optional on purpose and marked so. Everything on this path works with no key:
// the workflows run, the agents plan deterministically, and the verdicts are
// real. Presenting it as a missing step would be false, and asking for the key
// would be worse, so this says what is set, what it changes, and the one
// command that sets it, which reads the key without putting it on a command
// line.
func modelState(ctx context.Context, e *Env) stage {
	s := stage{name: "a model key", optional: true, command: "af model set anthropic"}
	cfg, err := model.Resolve(ctx, modelChain(e))
	if err != nil {
		s.state, s.why = StageUnchecked, "a source in the chain could not be read: "+err.Error()
		s.detail, s.command = "not checked", ""
		return s
	}
	if cfg == nil {
		// Done rather than pending. There is nothing outstanding here: the
		// deterministic planner is a supported mode, not a degraded one, and a
		// rung that reads as unfinished forever is a rung people learn to
		// ignore.
		s.state = StageDone
		s.detail = "none set, so agents use the built-in planner, with no model"
		s.prose = "Optional. Tasks run and give real results without one. A key lets " +
			"the agents read a page they have not seen before. af model set takes the key " +
			"without putting it on a command line or in a file."
		return s
	}
	s.state, s.command = StageDone, ""
	s.detail = fmt.Sprintf("%s %s, from %s", cfg.Provider.Name, cfg.Model, cfg.Source)
	if rec := model.ReadRecord(e.WorkDir, cfg.Fingerprint); rec == nil {
		s.detail += ", never verified"
		s.command = "af model test"
	}
	return s
}

// evidenceState looks for what a run leaves behind.
//
// The artifacts directory rather than a report, because af test writes no
// report file: the videos, traces and screenshots are the durable evidence, and
// af ci writes markdown only where somebody names a path. Saying "no run has
// left any yet" is therefore an honest reading of the disk rather than a claim
// that no run happened.
func evidenceState(e *Env, m *schema.Manifest, root string) stage {
	if m == nil {
		return waitingOnManifest("evidence on disk")
	}
	s := stage{name: "evidence on disk", command: "af test"}
	dir := filepath.Join(root, ".antifailure", "artifacts")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		s.state = StagePending
		s.detail = "none yet, under " + short(e.WorkDir, dir)
		s.prose = "Agents use your app and report pass, fail, flaky, blocked or " +
			"unverified, each with a video, a trace and steps to repeat it. Only a real " +
			"failure exits non zero."
		return s
	}
	s.state = StageDone
	s.detail = fmt.Sprintf("artifacts from %s, under %s",
		plural(len(entries), "run", "runs"), short(e.WorkDir, dir))
	s.command = ""
	return s
}

// cleanupState is last because it is the one rung that is done at the start and
// becomes undone by using the product.
func cleanupState(ctx context.Context, e *Env, p startProbe) stage {
	s := stage{name: "nothing left behind", command: "af env prune"}
	envs, err := p.environments(ctx, e)
	if err != nil {
		s.state, s.why = StageUnchecked, "the runtime did not answer: "+err.Error()
		s.detail, s.command = "not checked", ""
		return s
	}
	status, detail := leftoverVerdict(envs, e.Clock.Now())
	s.detail = detail
	if status == CheckWarn {
		s.state = StagePending
		s.prose = "App copies from runs that did not clean up still hold a database " +
			"and a network each. af env prune takes anything older than a day."
		return s
	}
	s.state, s.command = StageDone, ""
	return s
}

// renderStart prints the ladder, then the one command that moves the reader
// forward, then every rung this command declined to answer.
//
// The declined rungs are printed last and in full rather than left as a symbol
// in the list, because a reader who scans the symbols and stops has been told
// nothing about them, and this repository's most expensive defects have all
// been a check that looked like it passed while examining nothing.
func renderStart(e *Env, stages []stage) error {
	next, blocked := nextStep(stages)

	if e.Out.Format == FormatJSON {
		doc := StartJSON{Blocked: blocked, Complete: next == nil}
		for _, s := range stages {
			doc.Stages = append(doc.Stages, StartStageJSON{
				Name: s.name, State: s.state, Detail: s.detail,
				Command: s.command, Why: s.why, Optional: s.optional,
				Downstream: s.downstream,
			})
		}
		if next != nil {
			doc.Next = next.command
		}
		if err := e.Out.JSON(doc); err != nil {
			return err
		}
		if blocked {
			return &silentError{code: aferrors.ExitConfiguration}
		}
		return nil
	}

	e.Out.Section("Your first run")
	for _, s := range stages {
		e.Out.Status(symbolForStage(s.state), s.name, s.detail)
	}

	if next != nil {
		e.Out.Section("Next")
		e.Out.Printf("\n    %s\n\n", e.Out.S(StyleBold, next.command))
		if next.prose != "" {
			e.Out.Printf("  %s\n", e.Out.Wrap(next.prose, 2))
		}
	} else {
		e.Out.Section("Next")
		e.Out.Printf("\n  %s\n\n",
			e.Out.S(StyleGood, "You have finished the whole first run on this machine."))
		e.Out.Printf("  %s\n", e.Out.Wrap(
			"Everything above was checked just now, not remembered, so it can change. "+
				"When you are finished with the app copy, af down removes "+
				"everything it created.", 2))
	}

	// A warning is printed under its own heading, with the command that
	// clears it, because the ladder line carries the sentence and not the
	// remedy, and a warning whose remedy is nowhere on the page is one the
	// reader meets again as a blocker on the day the refresh is due.
	var warnings []stage
	for _, s := range stages {
		if s.state == StageWarn {
			warnings = append(warnings, s)
		}
	}
	if len(warnings) > 0 {
		e.Out.Section("Worth doing, but nothing is stopped")
		for _, s := range warnings {
			e.Out.Printf("  %s\n", e.Out.S(StyleBold, s.name))
			e.Out.Printf("  %s\n", e.Out.Wrap(s.prose, 2))
			if s.command != "" {
				e.Out.Hint("  Fix with", s.command)
			}
			e.Out.Println("")
		}
	}

	var unchecked []stage
	for _, s := range stages {
		if s.state == StageUnchecked && !s.downstream {
			unchecked = append(unchecked, s)
		}
	}
	if len(unchecked) > 0 {
		e.Out.Section("Not checked here")
		for _, s := range unchecked {
			e.Out.Printf("  %s\n", e.Out.S(StyleBold, s.name))
			e.Out.Printf("  %s\n", e.Out.Wrap(s.why, 2))
			if s.command != "" {
				e.Out.Hint("  Ask with", s.command)
			}
			e.Out.Println("")
		}
	}

	if blocked {
		return &silentError{code: aferrors.ExitConfiguration}
	}
	return nil
}

// nextStep picks the one command to print.
//
// The first blocked rung wins over the first pending one wherever both exist,
// because a blocked rung is what would make the pending one fail. An optional
// rung is never the next step: it is offered in the list and never stands
// between somebody and their first verdict. Neither is a warning, by
// definition: it names something the next command does not need.
func nextStep(stages []stage) (next *stage, blocked bool) {
	var pending *stage
	for i := range stages {
		s := &stages[i]
		if s.optional {
			continue
		}
		switch s.state {
		case StageBlocked:
			blocked = true
			if next == nil {
				next = s
			}
		case StagePending:
			if pending == nil {
				pending = s
			}
		}
	}
	if next != nil {
		return next, blocked
	}
	return pending, blocked
}

// short abbreviates a path for the ladder.
//
// The details column is what is left of eighty after a label, and a full
// artifacts path under a temp directory wrapped onto three lines, which pushed
// the useful half of every other row out of the reader's eye. Home becomes ~,
// and a path under the working directory becomes relative to it, which is how
// the reader thinks of it anyway.
func short(workDir, path string) string {
	if rel, err := filepath.Rel(workDir, path); err == nil && !strings.HasPrefix(rel, "..") {
		if rel == "." {
			return "."
		}
		return rel
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, relErr := filepath.Rel(home, path); relErr == nil && !strings.HasPrefix(rel, "..") {
			return filepath.Join("~", rel)
		}
	}
	return path
}

func symbolForStage(s StageState) string {
	switch s {
	case StageDone:
		return SymbolOK
	case StageBlocked:
		return SymbolFail
	case StagePending:
		return SymbolPending
	case StageWarn:
		return SymbolWarn
	default:
		return SymbolSkip
	}
}

// sourceState reports the variable naming production, or nil when the manifest
// names none and the provider's own check should answer instead.
//
// It reads the same chain the refresh reads, through the same constructor, so
// the two cannot describe different places. A step that said the value was in
// .env while the refresh looked only at the shell would be the same defect
// pointing the other way.
func sourceState(ctx context.Context, e *Env, m *schema.Manifest, provider string, g goldenFinding) *stage {
	name := m.Database.SourceURLEnv
	if name == "" {
		return nil
	}
	s := stage{name: "the database source"}
	value, res, found, err := modelChain(e).Lookup(ctx, name)
	switch {
	case err != nil:
		s.state, s.why = StageUnchecked, "a source in the chain could not be read: "+err.Error()
		s.detail = "not checked"
	case (!found || strings.TrimSpace(value.Reveal()) == "") && g.usable != nil:
		// Unset, and af up does not need it today. The run branches the
		// golden that is already there and the scheduled refresh is skipped
		// while the source holds nothing, so this is a warning about the
		// NEXT refresh rather than a blocker in front of the next command.
		// Before this it was blocked, and the machine it was blocked on held
		// five verified goldens for the project.
		s.state = StageWarn
		s.detail = fmt.Sprintf("%s is not set. af up uses the database copy made %s, but the next "+
			"refresh needs it%s", name, madeAt(g.usable), scheduleClause(m, g.usable))
		s.prose = fmt.Sprintf(
			"Put production's read only connection string in %s, in this shell, in .env, "+
				"or in the encrypted store, before the next af golden refresh. Until then "+
				"every app copy uses the database copy you already have.", name)
		s.command = "af secret set " + name
	case !found || strings.TrimSpace(value.Reveal()) == "":
		s.state = StageBlocked
		s.detail = fmt.Sprintf(
			"%s copies the database named by %s, and none of the places af looks has it",
			provider, name)
		s.prose = fmt.Sprintf(
			"Put production's read only connection string in %s, in this shell, "+
				"in .env, or in the encrypted store. Without it a refresh has "+
				"nothing to copy, so it stops and does not make an empty database copy.", name)
		s.command = "af secret set " + name
	default:
		// The fingerprint rather than the value, for the same reason the model
		// key is reported that way: it is enough to tell two credentials apart
		// and it is not the credential.
		s.state = StageDone
		s.detail = fmt.Sprintf("%s, copying the database named by %s, found in %s",
			provider, name, res.Source)
	}
	return &s
}

// scheduleClause says when the manifest's refresh schedule next comes due
// after the golden that exists, or nothing when there is no schedule.
//
// It is the same arithmetic af golden list prints as "Next scheduled refresh",
// and it is worth a clause here because the schedule is exactly what the unset
// source affects: RefreshDue skips a due schedule while the source holds
// nothing, so a reader who set a nightly refresh and never set the variable
// would otherwise learn that from a golden that quietly stopped moving.
func scheduleClause(m *schema.Manifest, g *provider.GoldenVersion) string {
	if m.Database == nil || m.Database.Golden == nil || m.Database.Golden.Schedule == "" {
		return ""
	}
	sched, err := golden.ParseSchedule(m.Database.Golden.Schedule)
	if err != nil || sched.Zero() {
		return ""
	}
	next := sched.Next(g.CreatedAt)
	if next.IsZero() {
		return ""
	}
	return fmt.Sprintf(". The schedule %s is next due at %s, and is skipped until you set it",
		sched, next.In(sched.Location()).Format("2006-01-02 15:04 MST"))
}
