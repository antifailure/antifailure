package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/term"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/livekey"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The kinds of missing secret, as env.MissingSecret reports them. They are
// spelled out here because the env package keeps its own constants private; the
// two lists must move together.
const (
	kindDatabase = "database"
	kindSource   = "source"
	kindSandbox  = "sandbox"
	kindService  = "service"
)

// defaultSourceVariable is the name a source connection string is read from
// when the person does not name one.
const defaultSourceVariable = "PRODUCTION_DATABASE_URL"

// defaultMaskReason is the reason written for a masking decision nobody gave one
// for, so the file always says who decided.
const defaultMaskReason = "Decided by the person running af setup."

// setupDeps is everything a run does to the outside world. Production wires
// each field to the real command or package; the tests wire fakes, so the order
// of the calls and the text they produce can be checked without Docker, a
// network, a real database or a browser.
type setupDeps struct {
	// interactive is whether there is a terminal to ask on.
	interactive bool
	// probe observes the machine with the af start rungs, which is all a plan
	// is allowed to do.
	probe func(ctx context.Context) []stage
	// installRunner runs af runner install. A browser that cannot start comes
	// back as a *setupBrowserError carrying the remedy.
	installRunner func(ctx context.Context) error
	// runRemedy runs one library install command, as root only.
	runRemedy func(ctx context.Context, command string) error
	geteuid   func() int
	// draft is af init, quiet, with the answers and the mode decided by the caller.
	draft func(ctx context.Context, d setupDraft) (*initOutcome, error)
	// missing lists the names the chain cannot supply. Nothing here reads a value.
	missing func(ctx context.Context) ([]env.MissingSecret, error)
	// usableCopy is the masked copy af up would use as antifailure.yaml is now, or
	// nil when there is none.
	usableCopy   func(ctx context.Context) (*provider.GoldenVersion, error)
	randomSecret func() (string, error)
	// writeGenerated appends one generated value to the generated file.
	writeGenerated func(root, name, value string) error
	// maskInit is af mask init's work: it writes masking.yaml and returns what it
	// could not decide.
	maskInit   func(ctx context.Context) (*maskingWritten, error)
	maskDecide func(column, transform, why string) error
	// maskPlan returns the columns the plan refuses, with the reason for each.
	maskPlan func(ctx context.Context) ([]maskingUndecided, error)
	golden   func(ctx context.Context) (*goldenSummary, error)
	up       func(ctx context.Context) (*upSummary, error)
	// status is what af status answers about the branch being set up.
	status func(ctx context.Context) (*env.Result, error)
	test   func(ctx context.Context) (*env.TestReport, error)
	down   func(ctx context.Context) error
	// prompt reads one visible line; promptHidden reads one line without echo.
	prompt       func(label string) (string, error)
	promptHidden func(label string) (string, error)
}

// setupDraft is what the draft step asks of af init.
type setupDraft struct {
	nonInteractive bool
	answers        map[string]string
}

// goldenSummary is what a refresh reports.
type goldenSummary struct {
	Version  string
	Rows     int
	Tables   int
	Duration time.Duration
}

// upSummary is what an up reports.
type upSummary struct {
	Untested []string
	EnvID    string
	URL      string
	Services int
	Personas int
}

func summarizeUp(res *env.Result, m *schema.Manifest) *upSummary {
	missing := env.UntestedServices(res.Services)
	return &upSummary{
		Untested: append(untestedProviders(m), missing...), EnvID: res.EnvID, URL: res.URL,
		Services: len(res.Services) - len(missing), Personas: res.Personas,
	}
}

// setupBrowserError is the runner install's refusal when chromium is installed
// but cannot start. Remedy is the probe's own sentence, which may name a command.
type setupBrowserError struct {
	reason string
	remedy string
}

func (e *setupBrowserError) Error() string {
	return "the browser cannot start: " + e.reason
}

// realSetupDeps wires every step to the command or package it composes.
func realSetupDeps(e *Env, branch string) setupDeps {
	reader := bufio.NewReader(e.Stdin)
	orch := func() (*env.Orchestrator, error) {
		return orchestrator(e, branch, false)
	}
	return setupDeps{
		interactive: e.Interactive(),
		probe: func(ctx context.Context) []stage {
			return firstRun(ctx, e, systemStartProbe(e))
		},
		installRunner: func(ctx context.Context) error {
			return installRunnerInProcess(ctx, e)
		},
		runRemedy: func(ctx context.Context, command string) error {
			cmd := exec.CommandContext(ctx, "sh", "-c", command)
			cmd.Stdout = e.Out.Err
			cmd.Stderr = e.Out.Err
			return cmd.Run()
		},
		geteuid: os.Geteuid,
		draft: func(ctx context.Context, d setupDraft) (*initOutcome, error) {
			var out initOutcome
			err := runInit(ctx, e, initOptions{
				nonInteractive: d.nonInteractive, answers: d.answers,
				quiet: true, outcome: &out,
			})
			if err != nil {
				return nil, err
			}
			return &out, nil
		},
		missing: func(ctx context.Context) ([]env.MissingSecret, error) {
			o, err := orch()
			if err != nil {
				return nil, err
			}
			return o.MissingSecrets(ctx)
		},
		usableCopy: func(ctx context.Context) (*provider.GoldenVersion, error) {
			o, err := orch()
			if err != nil {
				return nil, err
			}
			want, err := o.GoldenIdentity()
			if err != nil {
				return nil, err
			}
			goldens, err := o.Goldens(ctx)
			if err != nil {
				return nil, err
			}
			found, _ := env.SelectGolden(goldens, want)
			return found, nil
		},
		randomSecret: secrets.RandomSecret,
		writeGenerated: func(root, name, value string) error {
			if e.Redactor != nil {
				e.Redactor.Register(value)
			}
			return warnOfLeftLock(e, secrets.WriteGenerated(root, name, value))
		},
		maskInit: func(ctx context.Context) (*maskingWritten, error) {
			return writeMaskingRules(ctx, e, branch, false)
		},
		maskDecide: func(column, transform, why string) error {
			_, err := decideMasking(e, branch, column, transform, why)
			return err
		},
		maskPlan: func(ctx context.Context) ([]maskingUndecided, error) {
			o, err := orch()
			if err != nil {
				return nil, err
			}
			res, err := o.MaskPlan(ctx)
			if err != nil {
				return nil, err
			}
			var out []maskingUndecided
			for _, a := range res.Plan.Problems {
				out = append(out, maskingUndecided{Table: a.Table.String(), Column: a.Column.Name, Reason: a.Problem})
			}
			return out, nil
		},
		golden: func(ctx context.Context) (*goldenSummary, error) {
			o, err := orch()
			if err != nil {
				return nil, err
			}
			res, err := o.RefreshGolden(ctx)
			if err != nil {
				return nil, err
			}
			return &goldenSummary{Version: res.Version, Rows: int(res.Rows), Tables: res.Tables, Duration: res.Duration}, nil
		},
		up: func(ctx context.Context) (*upSummary, error) {
			o, m, err := orchestratorWithManifest(e, branch)
			if err != nil {
				return nil, err
			}
			res, err := o.Up(ctx)
			if err != nil {
				return nil, err
			}
			return summarizeUp(res, m), nil
		},
		status: func(ctx context.Context) (*env.Result, error) {
			o, err := orch()
			if err != nil {
				return nil, err
			}
			return o.Status(ctx)
		},
		test: func(ctx context.Context) (*env.TestReport, error) {
			o, err := orch()
			if err != nil {
				return nil, err
			}
			return o.Test(ctx, env.TestOptions{Attempts: 1, InterfaceLater: true})
		},
		down: func(ctx context.Context) error {
			o, err := orch()
			if err != nil {
				return err
			}
			_, err = o.Down(ctx)
			return err
		},
		prompt: func(label string) (string, error) {
			e.Out.Raw("  " + label + " ")
			line, err := reader.ReadString('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				return "", err
			}
			return strings.TrimSpace(line), nil
		},
		promptHidden: func(label string) (string, error) {
			e.Out.Raw("  " + label + " ")
			return readHidden(e.Stdin)
		},
	}
}

// installRunnerInProcess runs af runner install on this Env. A browser that
// installs and then cannot start is turned into a setupBrowserError with the
// probe's remedy, so the caller can decide what to do with it.
func installRunnerInProcess(ctx context.Context, e *Env) error {
	cmd := newRunnerInstallCommand(e)
	cmd.SetArgs([]string{})
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	err := cmd.ExecuteContext(ctx)
	if err == nil {
		return nil
	}
	var coded *aferrors.Error
	if !aferrors.As(err, &coded) || coded.Code() != aferrors.AFAGT025 {
		return err
	}
	// The install already probed the browser and put the reason and the remedy
	// in the error, so nothing is probed a second time here.
	return &setupBrowserError{reason: coded.Fields["detail"], remedy: coded.Fields["next_step"]}
}

// readHidden reads one line without echo when the input is a terminal, and
// refuses otherwise: a hidden value is never read from a pipe.
func readHidden(in io.Reader) (string, error) {
	f, ok := in.(*os.File)
	if !ok {
		return "", errors.New("setup: a hidden prompt needs a terminal")
	}
	b, err := term.ReadPassword(int(f.Fd()))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// machine stops the run when Docker is not reachable. Setup never installs
// Docker; it says the command that looks at it.
func (r *setupRun) machine(ctx context.Context) (setupOutcome, error) {
	s := r.stage("Docker")
	if s.state == StageDone || s.state == StageWarn {
		return setupOutcome{state: stepDone, detail: s.detail}, nil
	}
	cmd := s.command
	if cmd == "" {
		cmd = "af doctor"
	}
	return setupOutcome{
		state:  stepNeeds,
		detail: "Docker is not reachable",
		needs: []string{fmt.Sprintf("Docker is not reachable here (%s). Setup never installs Docker: %s, then run af setup again",
			strings.TrimSpace(s.detail), cmd)},
	}, nil
}

// runner installs the agent runner when it is not there. A browser that cannot
// start is fixed only when this process runs as root and the probe names a
// command to run; otherwise the remedy is printed and the run stops.
func (r *setupRun) runner(ctx context.Context) (setupOutcome, error) {
	s := r.stage("the agent runner")
	if s.state == StageDone || s.state == StageWarn {
		return setupOutcome{state: stepDone, detail: s.detail}, nil
	}
	err := r.deps.installRunner(ctx)
	if err == nil {
		return setupOutcome{state: stepOK, detail: "installed"}, nil
	}
	var be *setupBrowserError
	if !errors.As(err, &be) {
		return setupOutcome{}, err
	}
	command, runnable := remedyCommand(be.remedy)
	if r.deps.geteuid() != 0 || !runnable {
		return setupOutcome{
			state:  stepNeeds,
			detail: "the browser cannot start",
			notes:  []string{be.remedy},
			needs: []string{fmt.Sprintf("the browser cannot start (%s). %s: run that, then af setup again, it continues here",
				be.reason, be.remedy)},
		}, nil
	}
	// The remedy's own sudo is dropped: this process already runs as root, and
	// sudo may not be installed where it runs.
	if err := r.deps.runRemedy(ctx, strings.ReplaceAll(command, "sudo ", "")); err != nil {
		return setupOutcome{}, err
	}
	if err := r.deps.installRunner(ctx); err != nil {
		return setupOutcome{}, err
	}
	return setupOutcome{state: stepOK, detail: "installed, after the browser's libraries were added"}, nil
}

// remedyCommand pulls the command out of the probe's remedy sentence, when it
// names one. Only the "Install them with:" form is a command; the rest is advice
// that a person has to act on.
func remedyCommand(remedy string) (string, bool) {
	const lead = "Install them with: "
	i := strings.Index(remedy, lead)
	if i < 0 {
		return "", false
	}
	command := strings.TrimSpace(remedy[i+len(lead):])
	return command, command != ""
}

// manifest drafts antifailure.yaml when there is none. An existing one is used
// as it is.
func (r *setupRun) manifest(ctx context.Context) (setupOutcome, error) {
	s := r.stage("a manifest")
	switch s.state {
	case StageDone:
		return setupOutcome{state: stepDone, detail: "antifailure.yaml is used as it is, " + s.detail}, nil
	case StagePending:
	default:
		return setupOutcome{
			state:  stepNeeds,
			detail: s.detail,
			needs:  []string{"antifailure.yaml: " + s.detail + ". Run af explain to see what to fix, then run af setup again"},
		}, nil
	}
	d := setupDraft{
		nonInteractive: r.opts.yes || !r.deps.interactive || r.hasInitAnswers(),
		answers:        r.initAnswers(),
	}
	out, err := r.deps.draft(ctx, d)
	if err != nil {
		if need, ok := questionNeed(err); ok {
			return setupOutcome{state: stepNeeds, detail: "a question has no default", needs: []string{need}}, nil
		}
		return setupOutcome{}, err
	}
	r.initOut = out
	return setupOutcome{state: stepOK, detail: "antifailure.yaml written", notes: draftFacts(out)}, nil
}

// questionNeed turns the refusal for an unanswered question into the --answer
// line that answers it, with the options the question names.
func questionNeed(err error) (string, bool) {
	var coded *aferrors.Error
	if !aferrors.As(err, &coded) || coded.Code() != aferrors.AFDET004 {
		return "", false
	}
	id := coded.Fields["id"]
	q := coded.Fields["question"]
	value := "<value>"
	if i := strings.Index(q, "(one of: "); i >= 0 {
		opts := strings.TrimSuffix(q[i+len("(one of: "):], ")")
		value = "<" + strings.ReplaceAll(opts, ", ", "|") + ">"
	}
	return fmt.Sprintf("--answer %s=%s   (%s)", id, value, strings.TrimSpace(q)), true
}

// draftFacts is one line per fact about the draft: services, egress rules, and
// how the variables were decided.
func draftFacts(out *initOutcome) []string {
	lines := []string{
		"services: " + strings.Join(out.Report.Services, ", "),
	}
	blocked := 0
	if out.Res != nil && out.Res.Draft != nil {
		if !out.Res.Draft.HasPostgres() {
			lines = append(lines, sqliteNote)
		}
		for _, rule := range out.Res.Draft.Egress.Rules {
			if rule.Mode == schema.ModeBlock {
				blocked++
			}
		}
	}
	lines = append(lines, fmt.Sprintf("outside calls: %s, %d blocked",
		plural(out.Report.EgressRules, "rule", "rules"), blocked))
	counts := map[string]int{}
	for _, d := range out.Report.Env {
		counts[d.Class]++
	}
	lines = append(lines, fmt.Sprintf("variables: %d made for you, %d supplied by the app copy, %d left unset",
		counts[detect.EnvClassGenerated], counts[detect.EnvClassProvided],
		counts[detect.EnvClassUnset]+counts[detect.EnvClassUnknown]))
	return lines
}

// database asks whether production is copied, and where its connection string
// is read from. Without production it asks for a command that makes test data. A
// manifest that already names one of the two is only checked.
func (r *setupRun) database(ctx context.Context) (setupOutcome, error) {
	m := r.loadManifest()
	if m == nil {
		return setupOutcome{}, errors.New("setup: antifailure.yaml could not be read after it was written")
	}
	if !m.HasPostgres() {
		return setupOutcome{state: stepSkipped, detail: "no Postgres database to copy"}, nil
	}
	seed, seedGiven := r.answers["database.seed"]
	seed = seedAnswer(seed)
	if name := m.Database.SourceURLEnv; name != "" {
		if seed != "" {
			return setupOutcome{}, fmt.Errorf("setup: database.seed was answered, but antifailure.yaml copies the database named by %s. "+
				"To use the command, remove database.source_url_env first", name)
		}
		return r.sourceValue(ctx, name, stepDone, "source "+name+" is named in antifailure.yaml")
	}
	if have := m.Database.Seed; have != "" {
		if wants, err := r.wantsProduction(); err != nil {
			return setupOutcome{}, err
		} else if wants {
			return setupOutcome{}, errors.New("setup: antifailure.yaml fills every copy with database.seed. " +
				"To copy production, remove database.seed first")
		}
		out := setupOutcome{state: stepDone, detail: "database.seed in antifailure.yaml fills the database copy"}
		if seed != "" && seed != have {
			out.notes = []string{"antifailure.yaml already has a command, so the answer for database.seed was not used"}
		}
		return out, nil
	}
	if seed != "" {
		if wants, err := r.wantsProduction(); err != nil {
			return setupOutcome{}, err
		} else if wants {
			return setupOutcome{}, errors.New("setup: a database copy is made from production or by database.seed, never both. Answer one of them")
		}
		return r.saveSeed(seed)
	}
	copyIt, err := r.askSourceCopy()
	if err != nil {
		return setupOutcome{}, err
	}
	if !copyIt {
		if !seedGiven {
			if seed, err = r.askSeed(); err != nil {
				return setupOutcome{}, err
			}
			if seed != "" {
				return r.saveSeed(seed)
			}
		}
		return setupOutcome{
			state:  stepSkipped,
			detail: "database.source = no, so app copies start from the schema alone",
		}, nil
	}
	name, err := r.askSourceVariable()
	if err != nil {
		return setupOutcome{}, err
	}
	if err := setManifestScalar(r.manifestPath(), []string{"database", "source_url_env"}, name); err != nil {
		return setupOutcome{}, err
	}
	return r.sourceValue(ctx, name, stepOK, "database.source_url_env is "+name)
}

// wantsProduction reports whether the answers ask for a copy of production. An
// answer for the variable name counts as a yes, because it cannot mean anything
// else.
func (r *setupRun) wantsProduction() (bool, error) {
	if v, ok := r.answers["database.source"]; ok {
		return parseYesNo(v)
	}
	_, named := r.answers["database.source_url_env"]
	return named, nil
}

// askSeed asks for the command that makes test data. An empty line means none,
// which is also the answer when nobody can be asked.
func (r *setupRun) askSeed() (string, error) {
	if r.opts.yes || !r.deps.interactive {
		return "", nil
	}
	ans, err := r.deps.prompt("Which command creates your tables and fills them with test data? It gets DATABASE_URL. [none]")
	return seedAnswer(ans), err
}

// seedAnswer is the command somebody gave. The question shows [none], and the one
// before it takes a typed no, so neither word is a command.
func seedAnswer(ans string) string {
	ans = strings.TrimSpace(ans)
	switch strings.ToLower(ans) {
	case "none", "no", "n":
		return ""
	}
	return ans
}

// saveSeed writes database.seed. The caller has seen that there is none yet.
// The file is committed, so a command that holds a password is refused, and the
// refusal does not repeat it.
func (r *setupRun) saveSeed(seed string) (setupOutcome, error) {
	if manifest.CommandHoldsCredential(seed) {
		return setupOutcome{}, errors.New("setup: the command for database.seed holds a password or a key, and antifailure.yaml is committed. " +
			"Nothing was saved. The command gets the address of the new database in DATABASE_URL. " +
			"For anything else, name a variable, such as $SEED_TOKEN, and set it where the command runs")
	}
	if err := setManifestScalar(r.manifestPath(), []string{"database", "seed"}, seed); err != nil {
		return setupOutcome{}, err
	}
	r.seedSaved = true
	return setupOutcome{state: stepOK, detail: "database.seed is " + seed}, nil
}

// askSourceCopy reads database.source, or asks.
func (r *setupRun) askSourceCopy() (bool, error) {
	_, answered := r.answers["database.source"]
	if wants, err := r.wantsProduction(); answered || wants || err != nil {
		return wants, err
	}
	if !r.deps.interactive {
		return false, nil
	}
	ans, err := r.deps.prompt("Copy your real database, with personal details replaced, into every app copy? [no]")
	if err != nil {
		return false, err
	}
	return parseYesNo(ans)
}

// askSourceVariable reads the name of the variable that holds the connection
// string. The default is PRODUCTION_DATABASE_URL, and the choices are the
// variables the repository already reads that look like one.
func (r *setupRun) askSourceVariable() (string, error) {
	if v := strings.TrimSpace(r.answers["database.source_url_env"]); v != "" {
		if !validEnvName(v) {
			return "", fmt.Errorf("setup: database.source_url_env must be a variable name in capitals, such as %s", defaultSourceVariable)
		}
		return v, nil
	}
	if !r.deps.interactive {
		return defaultSourceVariable, nil
	}
	label := "Which variable holds a read only connection string for it? [" + defaultSourceVariable + "]"
	if choices := candidateSourceVariables(r.initOut); len(choices) > 0 {
		label = "Which variable holds a read only connection string for it? Found: " +
			strings.Join(choices, ", ") + ". [" + defaultSourceVariable + "]"
	}
	ans, err := r.deps.prompt(label)
	if err != nil {
		return "", err
	}
	ans = strings.TrimSpace(ans)
	if ans == "" {
		ans = defaultSourceVariable
	}
	if !validEnvName(ans) {
		return "", fmt.Errorf("setup: %q is not a variable name in capitals", ans)
	}
	return ans, nil
}

// sourceValue checks that the chain holds the connection string for a source,
// and reads it from a hidden prompt when there is a terminal. The value stays in
// memory: the overlay is what every later orchestrator reads.
//
// A copy that is already here is enough without the value, as it is for af up: the
// machine that pulls a shared copy never has the login for production.
func (r *setupRun) sourceValue(ctx context.Context, name, state, detail string) (setupOutcome, error) {
	missing, err := r.deps.missing(ctx)
	if err != nil {
		return setupOutcome{}, err
	}
	if !hasMissing(missing, name) {
		return setupOutcome{state: state, detail: detail}, nil
	}
	here, lookErr := r.deps.usableCopy(ctx)
	if here != nil {
		r.copyHere = here
		return setupOutcome{state: state, detail: fmt.Sprintf("%s has no value here, so this run uses the masked copy %s", name, copyMade(here))}, nil
	}
	none := "no masked copy for this project is here"
	if lookErr != nil {
		none = "setup could not look for a masked copy (" + lookErr.Error() + ")"
	}
	need := fmt.Sprintf("%s is not set, and %s. Do one of these three, then run af setup again. "+
		"Set it in this shell or in .env to a read only connection string for production. "+
		"Or run af golden pull, when a machine that can read production publishes its copy. "+
		"Or remove database.source_url_env and set database.seed to a command that creates and fills the tables", name, none)
	if !r.deps.interactive {
		return setupOutcome{state: stepNeeds, detail: detail, needs: []string{need}}, nil
	}
	value, err := r.deps.promptHidden(fmt.Sprintf("Read only connection string for %s (kept in memory for this run only):", name))
	if err != nil {
		return setupOutcome{}, err
	}
	if strings.TrimSpace(value) == "" {
		return setupOutcome{state: stepNeeds, detail: detail, needs: []string{need}}, nil
	}
	r.overlay[name] = strings.TrimSpace(value)
	return setupOutcome{state: state, detail: detail + ". You typed the value, and it is kept in memory only"}, nil
}

// copyMade names a copy and when it was made.
func copyMade(g *provider.GoldenVersion) string {
	return g.ID + ", made " + madeAt(g)
}

// values makes every value the application needs that can be made, and asks
// once for the rest. A name af may not generate is never generated.
func (r *setupRun) values(ctx context.Context) (setupOutcome, error) {
	missing, err := r.deps.missing(ctx)
	if err != nil {
		return setupOutcome{}, err
	}
	var pending []env.MissingSecret
	for _, m := range missing {
		if m.Kind != kindSource {
			pending = append(pending, m)
		}
	}
	if len(pending) == 0 {
		return setupOutcome{state: stepDone, detail: "nothing is missing"}, nil
	}

	var notes, needs []string
	made, given := 0, 0
	root := r.repoRoot()
	for _, m := range pending {
		switch m.Kind {
		case kindService:
			if !secrets.Synthesizable(m.Name) {
				needs = append(needs, fmt.Sprintf("%s is not set, and af does not make values for that name. Set it in this shell or in .env, or with af secret set %s", m.Name, m.Name))
				continue
			}
			value, err := r.deps.randomSecret()
			if err != nil {
				return setupOutcome{}, err
			}
			if err := r.deps.writeGenerated(root, m.Name, value); err != nil {
				return setupOutcome{}, err
			}
			r.generated = append(r.generated, m.Name)
			notes = append(notes, m.Name+" made for you")
			made++
		case kindDatabase:
			docs := aferrors.Lookup(aferrors.AFSEC001).DocsURL()
			need, err := r.askHidden(m.Name, "the database provider's API key", docs, "")
			if err != nil {
				return setupOutcome{}, err
			}
			if need != "" {
				needs = append(needs, need)
			} else {
				given++
			}
		case kindSandbox:
			need, err := r.askHidden(m.Name, "a test mode key for the sandbox", "", "sandbox")
			if err != nil {
				return setupOutcome{}, err
			}
			if need != "" {
				needs = append(needs, need)
			} else {
				given++
			}
		}
	}
	if len(needs) > 0 {
		return setupOutcome{state: stepNeeds, detail: "some values are not set", notes: notes, needs: needs}, nil
	}

	still, err := r.deps.missing(ctx)
	if err != nil {
		return setupOutcome{}, err
	}
	var left []string
	for _, m := range still {
		if m.Kind != kindSource {
			left = append(left, m.Name)
		}
	}
	if len(left) > 0 {
		return setupOutcome{}, fmt.Errorf("setup: the values the application needs are still missing after this step: %s",
			strings.Join(left, ", "))
	}
	return setupOutcome{
		state:  stepOK,
		detail: fmt.Sprintf("%d made for you, %d given at a prompt", made, given),
		notes:  notes,
	}, nil
}

// askHidden asks for one value with a hidden prompt. It returns the sentence
// that says what to do when the value cannot be asked for here, or "" when the
// value is in the overlay. kind "sandbox" applies the test mode check.
func (r *setupRun) askHidden(name, what, docs, kind string) (string, error) {
	need := fmt.Sprintf("%s is not set. Set it in this shell or in .env to %s", name, what)
	if docs != "" {
		need += " (see " + docs + ")"
	}
	need += ", then run af setup again"
	if !r.deps.interactive {
		return need, nil
	}
	value, err := r.deps.promptHidden(fmt.Sprintf("Value for %s, %s (kept in memory for this run only):", name, what))
	if err != nil {
		return "", err
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return need, nil
	}
	if kind == "sandbox" {
		if problem := sandboxProblem(name, value); problem != "" {
			return fmt.Sprintf("%s was refused: %s", name, problem), nil
		}
	}
	r.overlay[name] = value
	return "", nil
}

// sandboxProblem says why a value cannot be used in a sandbox slot, or nothing.
// The live credential decision is the one the resolver makes; the Stripe test
// prefix is checked on top, because a Stripe name with a live key must not pass.
func sandboxProblem(name, value string) string {
	if len(livekey.Scan(value, name)) > 0 {
		return (&secrets.LiveCredentialError{Name: name, Source: "the prompt"}).Error()
	}
	if strings.Contains(name, "STRIPE") && !strings.HasPrefix(value, "sk_test_") && !strings.HasPrefix(value, "rk_test_") {
		return "a Stripe key for sandbox use must be a test key, starting sk_test_ or rk_test_"
	}
	return ""
}

// masking writes masking.yaml when it is not there, then answers every column
// the plan refuses. Nothing is decided for a column by default.
func (r *setupRun) masking(ctx context.Context) (setupOutcome, error) {
	m := r.loadManifest()
	if !m.HasPostgres() || m.Database.SourceURLEnv == "" {
		return setupOutcome{state: stepSkipped, detail: "no source is named, so there is no schema to write rules from"}, nil
	}
	if r.copyHere != nil {
		out := setupOutcome{state: stepSkipped, detail: "the copy that is here is masked already. New rules need the value of " + m.Database.SourceURLEnv}
		for _, key := range sortedAnswerKeys(r.answers) {
			if strings.HasPrefix(key, "mask.") {
				out.notes = append(out.notes, "the answer "+key+" was not used, because the columns could not be read")
			}
		}
		return out, nil
	}
	out := setupOutcome{state: stepOK}
	var open []maskingUndecided
	if r.stage("masking rules").state == StageDone || r.maskingFileExists(m) {
		out.detail = "rules are already written"
	} else {
		written, err := r.deps.maskInit(ctx)
		if err != nil {
			return setupOutcome{}, err
		}
		r.maskWritten = written
		open = append(open, written.Undecided...)
		out.detail = fmt.Sprintf("written from %d tables, %d columns", written.Tables, written.Columns)
		if n := len(written.Automatic); n > 0 {
			out.notes = append(out.notes, fmt.Sprintf("%s decided for you; af mask plan shows each one",
				plural(n, "column", "columns")))
		}
	}

	problems, err := r.deps.maskPlan(ctx)
	if err != nil {
		return setupOutcome{}, err
	}
	open = mergeUndecided(open, problems)
	if err := r.refuseMaskAnswersOutside(open); err != nil {
		return setupOutcome{}, err
	}

	var unanswered []maskingUndecided
	decided := 0
	for _, u := range open {
		answered, err := r.decideColumn(u)
		if err != nil {
			return setupOutcome{}, err
		}
		if answered {
			decided++
		} else {
			unanswered = append(unanswered, u)
		}
	}
	if len(unanswered) > 0 {
		return setupOutcome{state: stepNeeds, detail: "some columns need a decision", notes: out.notes,
			needs: maskNeeds(unanswered)}, nil
	}
	if decided > 0 {
		if problems, err = r.deps.maskPlan(ctx); err != nil {
			return setupOutcome{}, err
		}
	}
	if len(problems) > 0 {
		return setupOutcome{state: stepNeeds, detail: "the plan still refuses some columns", notes: out.notes,
			needs: maskNeeds(problems)}, nil
	}
	out.detail += "; the plan runs clean"
	return out, nil
}

// maskNeeds is one --answer line per column, with the planner's reason beside it.
func maskNeeds(columns []maskingUndecided) []string {
	lines := make([]string, 0, len(columns))
	for _, u := range columns {
		col := u.Table + "." + u.Column
		lines = append(lines, fmt.Sprintf("--answer 'mask.%s=preserve: <why>'   or  --answer 'mask.%s=nullify'   (the planner: %s)",
			col, col, u.Reason))
	}
	return lines
}

// decideColumn records one decision, from the answers when one was given and
// from a menu when there is a terminal. It reports whether the column was
// answered; a column is never answered by default.
func (r *setupRun) decideColumn(u maskingUndecided) (bool, error) {
	col := u.Table + "." + u.Column
	if v, given := r.answers["mask."+col]; given {
		transform, reason, err := parseMaskAnswer(v)
		if err != nil {
			return false, err
		}
		return true, r.recordMask(col, transform, reason)
	}
	if !r.deps.interactive {
		return false, nil
	}
	r.e.Out.Printf("\n  %s\n    %s\n", col, r.e.Out.Wrap(u.Reason, 4))
	choice, err := r.deps.prompt("1 keep real values (preserve)   2 empty it (nullify)   3 stop   [3]")
	if err != nil {
		return false, err
	}
	switch strings.TrimSpace(choice) {
	case "1":
		reason, err := r.deps.prompt("Why can the real values stay? One line, in your own words:")
		if err != nil {
			return false, err
		}
		reason = strings.TrimSpace(reason)
		if reason == "" {
			reason = defaultMaskReason
		}
		return true, r.recordMask(col, masking.PreserveTransform, reason)
	case "2":
		return true, r.recordMask(col, "nullify", defaultMaskReason)
	}
	return false, nil
}

// recordMask writes one decision and remembers a kept column for the summary.
func (r *setupRun) recordMask(col, transform, reason string) error {
	if err := r.deps.maskDecide(col, transform, reason); err != nil {
		return err
	}
	if transform == masking.PreserveTransform {
		r.kept = append(r.kept, col)
	}
	return nil
}

// refuseMaskAnswersOutside refuses a mask answer for a column the plan does not
// ask about. Answering one would overwrite a rule nobody was asked to decide.
func (r *setupRun) refuseMaskAnswersOutside(open []maskingUndecided) error {
	asked := map[string]bool{}
	for _, u := range open {
		asked[u.Table+"."+u.Column] = true
	}
	for _, key := range sortedAnswerKeys(r.answers) {
		if !strings.HasPrefix(key, "mask.") {
			continue
		}
		col := strings.TrimPrefix(key, "mask.")
		if !asked[col] {
			return fmt.Errorf("setup: %s is not a column the plan asks about, so no decision is recorded for it", key)
		}
	}
	return nil
}

// mergeUndecided adds the plan's refusals to the columns already asked about,
// once per column.
func mergeUndecided(open, more []maskingUndecided) []maskingUndecided {
	seen := map[string]bool{}
	var out []maskingUndecided
	for _, u := range append(append([]maskingUndecided{}, open...), more...) {
		key := u.Table + "." + u.Column
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, u)
	}
	return out
}

// golden refreshes the masked copy unless a verified one already exists. No
// source means there is nothing to copy, so af up builds the first golden itself.
func (r *setupRun) golden(ctx context.Context) (setupOutcome, error) {
	m := r.loadManifest()
	if m != nil && !m.HasPostgres() {
		return setupOutcome{state: stepSkipped, detail: "no database to copy"}, nil
	}
	if m != nil && m.Database.Seed != "" {
		return setupOutcome{state: stepSkipped, detail: "no source is named, so af up makes the first database copy with database.seed"}, nil
	}
	if m == nil || m.Database.SourceURLEnv == "" {
		return setupOutcome{state: stepSkipped, detail: "no source is named, so af up makes the first database copy from the schema"}, nil
	}
	if r.copyHere != nil {
		return setupOutcome{state: stepDone, detail: copyMade(r.copyHere)}, nil
	}
	if s := r.stage("a golden"); s.state == StageDone {
		return setupOutcome{state: stepDone, detail: s.detail}, nil
	}
	g, err := r.deps.golden(ctx)
	if err != nil {
		return setupOutcome{}, err
	}
	r.goldenInfo = g
	return setupOutcome{state: stepOK, detail: fmt.Sprintf("%s, %d rows across %d tables, in %s",
		g.Version, g.Rows, g.Tables, g.Duration.Round(time.Second))}, nil
}

// environment brings the environment up unless every service already runs.
//
// It asks what af status asks, about the branch being set up. The observation
// made before the first step is about the checked out branch and is minutes old
// by now. When there is no answer it brings the environment up, which is safe to
// repeat.
func (r *setupRun) environment(ctx context.Context) (setupOutcome, error) {
	if m := r.loadManifest(); m != nil {
		if res, err := r.deps.status(ctx); err == nil {
			if detail, up := servicesUp(m, res); up {
				r.alreadyUp = detail
				out := setupOutcome{state: stepDone, detail: detail}
				if r.seedSaved {
					out.notes = []string{"It keeps the database it has. For the test data, run af down, then af setup again"}
				}
				return out, nil
			}
		}
	}
	up, err := r.deps.up(ctx)
	if err != nil {
		return setupOutcome{}, err
	}
	r.upInfo = up
	detail := fmt.Sprintf("%s, %s", up.EnvID, plural(up.Services, "service", "services"))
	if up.URL != "" {
		detail += ", reachable at " + up.URL
	}
	return setupOutcome{state: stepOK, detail: detail}, nil
}

// workflows runs every workflow. It runs on every run, including a rerun, because
// the workflows are cheap and they are the proof the environment works.
func (r *setupRun) workflows(ctx context.Context) (setupOutcome, error) {
	if r.opts.skipTest {
		return setupOutcome{state: stepSkipped, detail: "--skip-test"}, nil
	}
	report, err := r.deps.test(ctx)
	if err != nil {
		return setupOutcome{}, err
	}
	r.report = report
	r.printWorkflows(report)
	counts := fmt.Sprintf("%d passed, %d failed, %d flaky, %d blocked, %d unverified",
		report.Passed, report.Failed, report.Flaky, report.Blocked, report.Unverified)
	switch {
	case report.AnyFailed():
		r.exit = aferrors.ExitCodeOf(failure(report))
		return setupOutcome{state: stepFailed, detail: counts}, nil
	case report.NothingVerified():
		r.exit = aferrors.ExitCodeOf(nothingVerified(report))
		return setupOutcome{state: stepFailed, detail: counts + ". Nothing was verified"}, nil
	}
	return setupOutcome{state: stepOK, detail: counts}, nil
}

// printWorkflows prints one line per workflow, the way af test does.
func (r *setupRun) printWorkflows(report *env.TestReport) {
	for _, res := range report.Results {
		symbol, verdict := verdictStyle(r.e, res.Outcome.Verdict)
		label := res.Workflow
		if res.Personality != "" {
			label = fmt.Sprintf("%s [%s]", res.Workflow, res.Personality)
		}
		r.e.Out.Status(symbol, label, fmt.Sprintf("%s in %s", verdict,
			(time.Duration(res.DurationMs)*time.Millisecond).Round(time.Millisecond)))
	}
}

// loadManifest reads antifailure.yaml as it is now, so a step sees what the
// step before it wrote. It returns nil when there is no readable manifest.
func (r *setupRun) loadManifest() *schema.Manifest {
	path, err := manifest.Find(r.e.WorkDir)
	if err != nil {
		return nil
	}
	m, err := manifest.Load(path)
	if err != nil {
		return nil
	}
	return m
}

// manifestPath is where antifailure.yaml is, or where it will be written.
func (r *setupRun) manifestPath() string {
	if path, err := manifest.Find(r.e.WorkDir); err == nil {
		return path
	}
	return filepath.Join(r.e.WorkDir, manifest.FileName)
}

// repoRoot is the directory the manifest sits in.
func (r *setupRun) repoRoot() string {
	return repoRoot(r.manifestPath())
}

// maskingFileExists reads the masking file's path from the manifest, because
// af init may have written it earlier in this same run.
func (r *setupRun) maskingFileExists(m *schema.Manifest) bool {
	rules := manifest.DefaultMaskingRules
	if m.Database != nil && m.Database.MaskingRules != "" {
		rules = m.Database.MaskingRules
	}
	path := rules
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.repoRoot(), rules)
	}
	_, err := os.Stat(path)
	return err == nil
}

// initAnswers is the part of the answers that af init itself reads.
func (r *setupRun) initAnswers() map[string]string {
	out := map[string]string{}
	for k, v := range r.answers {
		if isInitAnswerKey(k) {
			out[k] = v
		}
	}
	return out
}

func (r *setupRun) hasInitAnswers() bool {
	return len(r.initAnswers()) > 0
}

// hasMissing reports whether the chain lacks the named value.
func hasMissing(missing []env.MissingSecret, name string) bool {
	for _, m := range missing {
		if m.Name == name {
			return true
		}
	}
	return false
}

// candidateSourceVariables lists the variables the repository reads that look
// like a production connection string, so the question can offer them.
func candidateSourceVariables(out *initOutcome) []string {
	if out == nil {
		return nil
	}
	seen := map[string]bool{}
	var names []string
	for _, d := range out.Report.Env {
		n := d.Name
		looksLikeDB := strings.Contains(n, "DATABASE_URL") ||
			(strings.HasSuffix(n, "_URL") && strings.Contains(n, "PROD"))
		if looksLikeDB && !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

var envNamePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

func validEnvName(name string) bool {
	return envNamePattern.MatchString(name)
}

// setManifestScalar sets one scalar at a path of keys in antifailure.yaml. The
// edit keeps comments and key order, the file must parse before and after, and
// the new bytes replace the old atomically; a file that does not parse is left
// alone.
func setManifestScalar(path string, keys []string, value string) error {
	body, err := readPlain(filepath.Dir(path), path)
	if err != nil {
		return fmt.Errorf("setup: read %s: %w", path, err)
	}
	root := filepath.Dir(path)
	if _, err := manifest.Parse(body, path, root); err != nil {
		return fmt.Errorf("setup: %s does not parse, so it was not edited: %w", filepath.Base(path), err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(body, &doc); err != nil {
		return fmt.Errorf("setup: read %s as YAML: %w", filepath.Base(path), err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("setup: %s is not a mapping at the top level", filepath.Base(path))
	}
	node := doc.Content[0]
	for i, key := range keys {
		last := i == len(keys)-1
		child := mappingChild(node, key)
		switch {
		case last:
			if child == nil {
				node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str"})
				child = node.Content[len(node.Content)-1]
			}
			child.Kind, child.Tag, child.Value, child.Style = yaml.ScalarNode, "!!str", value, 0
		case child == nil:
			mapping := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, mapping)
			node = mapping
		case child.Kind != yaml.MappingNode:
			return fmt.Errorf("setup: %s is not a mapping, so %s cannot be set under it", key, strings.Join(keys, "."))
		default:
			node = child
		}
	}

	var buf strings.Builder
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return fmt.Errorf("setup: render %s: %w", filepath.Base(path), err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("setup: render %s: %w", filepath.Base(path), err)
	}
	if _, err := manifest.Parse([]byte(buf.String()), path, root); err != nil {
		return fmt.Errorf("setup: the edited %s does not parse, so it was not written: %w", filepath.Base(path), err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("setup: stat %s: %w", path, err)
	}
	return writePlain(root, path, []byte(buf.String()), info.Mode().Perm(), 0o755)
}

// mappingChild returns the value node under key in a mapping node, or nil.
func mappingChild(node *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}
