package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/detect"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func newInitCommand(env *Env) *cobra.Command {
	var (
		nonInteractive bool
		force          bool
		answers        []string
	)
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Read your repository and write antifailure.yaml",
		Long: strings.TrimSpace(`
Reads your repository and writes a first antifailure.yaml: your services, their
ports, your migration command, and network rules based on the SDKs you use. It
never runs your code. Each setting names the file it came from.

When it is not sure, it asks. A common question is whether a Dockerfile in a
subfolder builds from that folder or from the repository root.

Use --answer id=value to answer a question ahead of time, or to change a value
it detected, such as a port. An unknown id is refused, with a list of the valid
ones. Services that share one folder are treated as one service, unless a single
file such as a compose file declares them separately.
`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runInit(cmd.Context(), env, initOptions{
				nonInteractive: nonInteractive || env.Out.Format == FormatJSON,
				force:          force,
				answers:        parseAnswers(answers),
			})
		},
	}
	cmd.Flags().BoolVar(&nonInteractive, "non-interactive", false,
		"Do not ask questions. Use every default and report what was assumed")
	cmd.Flags().BoolVar(&force, "force", false,
		"Replace an existing antifailure.yaml. Your edits to it are lost")
	cmd.Flags().StringArrayVar(&answers, "answer", nil,
		"Answer a question, or change a detected value, as id=value. Repeatable")
	return cmd
}

type initOptions struct {
	nonInteractive bool
	force          bool
	answers        map[string]string
	// quiet suppresses the summary; af setup calls the draft for its facts and
	// prints its own screen.
	quiet bool
	// outcome, when set, receives what the draft found and decided.
	outcome *initOutcome
	// forAgent is a set up asked for through af mcp. It never opens the
	// production database, and it takes answers only to the questions that
	// detection asked. An agent changes anything else by editing the file, where
	// a person can see the edit.
	forAgent bool
}

// initOutcome is what a draft found and decided, for a caller that prints its
// own summary.
type initOutcome struct {
	Report  InitReport
	Res     *detect.Result
	Assumed map[string]string
}

func parseAnswers(raw []string) map[string]string {
	out := map[string]string{}
	for _, a := range raw {
		if i := strings.IndexByte(a, '='); i > 0 {
			out[a[:i]] = a[i+1:]
		}
	}
	return out
}

// InitReport is the JSON form of af init.
type InitReport struct {
	ManifestPath     string            `json:"manifest_path"`
	Created          bool              `json:"created"`
	Services         []string          `json:"services"`
	EgressRules      int               `json:"egress_rules"`
	Unapplied        []string          `json:"unapplied,omitempty"`
	Questions        []detect.Question `json:"questions,omitempty"`
	Assumed          map[string]string `json:"assumed,omitempty"`
	Findings         int               `json:"findings"`
	Partial          bool              `json:"partial"`
	UnassignedImages []string          `json:"unassigned_images,omitempty"`
	// Datastores are the stores found beside the primary database. Every one
	// detection found is here, and Declared says which of them reached the
	// manifest, because a store this build has no provider for is one af up
	// would refuse and is therefore reported rather than written.
	Datastores []InitDatastore `json:"datastores,omitempty"`
	// Emulators are the cloud emulators the repository runs in its own
	// compose file, and the rules each one produced.
	Emulators []detect.DetectedEmulator `json:"emulators,omitempty"`
	// Env says what the env block of the first web service was drafted from,
	// one decision per variable the code reads, and why each was set or left unset.
	Env []detect.EnvDecision `json:"env,omitempty"`
	// CloudGaps are the cloud services this application uses that the catalog
	// has no host for. Each one is a request that will be refused in an
	// environment with "no rule matches" rather than by name, and naming it
	// here is the only moment it is cheap to fix.
	CloudGaps []string `json:"cloud_gaps,omitempty"`
	// DeploymentNotes records what the cloud files could not carry over.
	DeploymentNotes []string `json:"deployment_notes,omitempty"`
	// Written is every file the command wrote, the manifest first.
	Written []string `json:"written"`
	// IgnoreChanged says that .gitignore was made or got a line for .antifailure/.
	IgnoreChanged bool `json:"gitignore_changed"`
	// Workflow says what happened to .github/workflows/antifailure.yml:
	// written, unchanged, differs, or none when the checkout has no
	// github.com remote.
	Workflow string `json:"workflow"`
	// MaskingRules says what happened to masking.yaml: written, or the
	// reason it was not.
	MaskingRules string `json:"masking_rules"`
	// NoTerminal reports that questions took their defaults because there
	// was no terminal to ask them on and --non-interactive was not passed.
	NoTerminal bool `json:"no_terminal,omitempty"`
	// Checks are the commands the repository runs to prove itself, and
	// whether the drafted manifest carries each one. A check that is not
	// carried says why.
	Checks []detect.ProposedCheck `json:"checks,omitempty"`
	// PublishedImages are the services whose compose file runs an image this
	// repository publishes, and which are built from the checkout instead.
	PublishedImages []detect.PublishedImage `json:"published_images,omitempty"`
	// Withheld are the services left out because their image holds what looks
	// like a login or a key. It says where, and never what.
	Withheld []InitWithheld `json:"withheld,omitempty"`
	// LeftOut are the programs found and not drafted as services, and why.
	LeftOut []detect.LeftOutService `json:"left_out,omitempty"`
}

// InitDatastore is one store detection found beside the primary database.
type InitDatastore struct {
	Name   string `json:"name"`
	Engine string `json:"engine"`
	Stance string `json:"stance"`
	// From names the store a derived one is rebuilt from, and is empty for
	// every other stance.
	From string `json:"from,omitempty"`
	// Declared says the store reached the manifest. False means this build
	// has no provider for its engine, so declaring it would have produced a
	// manifest af up refuses.
	Declared bool   `json:"declared"`
	Evidence string `json:"evidence,omitempty"`
}

// initDatastores turns the proposals into the report's rows.
func initDatastores(proposed []detect.ProposedDatastore) []InitDatastore {
	if len(proposed) == 0 {
		return nil
	}
	out := make([]InitDatastore, 0, len(proposed))
	for _, p := range proposed {
		out = append(out, InitDatastore{
			Name: p.Name, Engine: p.Engine, Stance: string(p.Stance),
			From: p.From, Declared: p.Provisionable, Evidence: p.Evidence,
		})
	}
	return out
}

// renderInfrastructure says what was found about the infrastructure as code,
// and what was deliberately left blank.
//
// Its own section rather than a row under Assumed, because the stacks are not
// assumed: they were read out of the tree, and the sentence under Assumed says
// the opposite. What IS worth saying is the half that was left out on purpose.
// Which workspace holds production, and which variable file describes it, is
// stated nowhere in a repository, and this is the one section of the manifest
// that describes production rather than the copy, so a guess there could not be
// checked by anything downstream. The reader is told the keys exist and that
// they are theirs to fill, which is the difference between a blank somebody
// chose and a blank nobody noticed.
//
// It also carries the analyzer's own notes, which are the two cases where a
// repository has Terraform and no section is drafted from it. Without this
// they were findings nothing read, which is the shape of a feature that looks
// finished and does nothing.
func renderInfrastructure(env *Env, res *detect.Result) {
	notes := infraNotes(res.Findings)
	in := res.Draft.Infrastructure
	if in == nil && len(notes) == 0 {
		return
	}
	env.Out.Section("Infrastructure as code")
	if in != nil {
		rows := make([][]string, 0, len(in.Stacks))
		for _, st := range in.Stacks {
			rows = append(rows, []string{st.Path, string(st.Source)})
		}
		env.Out.Table([]Column{Flex("STACK"), Col("DECLARED BY")}, rows)
		env.Out.Note(StyleDim,
			"This does not change what the app copy builds. af fidelity compares "+
				"the copy against it. Each stack's workspace and var_files are empty because nothing "+
				"in this repository says which workspace or which variable file describes "+
				"production. Fill them in if production uses either one.")
	}
	for _, n := range notes {
		env.Out.Note(StyleWarn, n)
	}
}

// infraNotes returns what the infrastructure analyzer could not draft.
func infraNotes(findings []detect.Finding) []string {
	var out []string
	for _, f := range detect.OfKind(findings, detect.KindNote) {
		if f.Subject == "infrastructure" {
			out = append(out, f.Detail)
		}
	}
	return out
}

// cloudGaps collects the cloud services a dependency names that no catalog
// entry claims.
//
// The finding exists because a missing egress rule is invisible by
// construction: the manifest lists what was recognised and says nothing at all
// about what was not, so the gap only surfaces as a refusal nobody can read,
// in an environment, at the moment the call is made. This is the one place it
// can be read before then.
func cloudGaps(findings []detect.Finding) []string {
	var out []string
	for _, f := range detect.OfKind(findings, detect.KindNote) {
		if strings.HasPrefix(f.Subject, "cloud-service.") {
			out = append(out, f.Detail)
		}
	}
	return out
}

const sqliteNote = "This app uses SQLite. Antifailure can copy and mask Postgres, MySQL and ClickHouse. " +
	"The app starts with any SQLite file its image includes. Antifailure does not mask that file."

func runInit(ctx context.Context, env *Env, opts initOptions) error {
	manifestPath := filepath.Join(env.WorkDir, manifest.FileName)

	// An existing manifest is never silently replaced. A user's edits are the
	// most valuable thing in the file, and detection cannot reproduce them.
	//
	// Its own code rather than AF-MAN-002, whose next step is "fix the
	// reported line, then run af doctor". There is no reported line, the file
	// is usually valid, and af doctor cannot change the one fact that stops
	// this command, which is that the file exists. The remedy is a flag on
	// this command, and the error is the one place a reader who did not open
	// the help will learn its name.
	if _, err := os.Stat(manifestPath); err == nil && !opts.force {
		return aferrors.Coded(aferrors.AFMAN007, "path", manifestPath)
	}
	// Before the first write, so that a refusal leaves the checkout as it was.
	if err := refuseUnplain(env.WorkDir, manifest.FileName, ".gitignore", stateReadme); err != nil {
		return err
	}
	if githubRemote(env.WorkDir) {
		if err := refuseUnplain(gitWorkTree(env.WorkDir), WorkflowPath); err != nil {
			return err
		}
	}
	// Opened as a root, so that a link in the checkout cannot put a file from
	// outside into the draft.
	checkout, err := os.OpenRoot(env.WorkDir)
	if err != nil {
		return err
	}
	defer func() { _ = checkout.Close() }()

	env.Out.Printf("Reading %s\n", env.WorkDir)
	res, err := detect.Run(ctx, checkout.FS(), env.WorkDir, detect.Options{Clock: env.Clock})
	if err != nil {
		return err
	}

	// A repository with checks and no service is still a manifest: its checks
	// run on this machine and no environment is brought up for them.
	if len(res.Draft.Services) == 0 && len(res.Draft.Checks) == 0 {
		err := aferrors.Coded(aferrors.AFDET001, "path", env.WorkDir)
		if notes := res.CloudNotes; len(notes) > 0 {
			err.Entry.Message += " {deployment}"
			err.Fields["deployment"] = strings.Join(notes, " ")
		}
		return err
	}
	// assumed was fed only by resolveQuestions, so a guess that never became a
	// question could not be disclosed at all. That is why the one thing this
	// command admitted to guessing was database.present: personas and workflows
	// are written unconditionally and are never asked about, so the mechanism
	// built to catch exactly this could not see them. Seeded first, then the
	// questions add to it.
	assumed := assumedByConstruction(res.Draft)
	// No terminal means no questions, and no questions means the defaults.
	//
	// This used to refuse with AF-MAN-004 and tell the reader to pass
	// --non-interactive, which in a CI job and in every script was the
	// only thing they could have done anyway. A refusal whose sole remedy is
	// the flag the situation implies is a flag that should not need passing.
	// Every question has a default now, so the defaults are what a run with
	// nobody at the keyboard gets, listed under Assumed like any other.
	noTerminal := false
	if !opts.nonInteractive && !env.Interactive() {
		opts.nonInteractive = true
		noTerminal = true
	}
	if len(res.Questions) > 0 {
		if err := resolveQuestions(env, res, opts, assumed); err != nil {
			return err
		}
	}
	if err := applyRemainingAnswers(res, opts); err != nil {
		return err
	}

	for i := range res.Draft.Services {
		svc := &res.Draft.Services[i]
		svc.DependsOn = slices.DeleteFunc(svc.DependsOn, func(dep string) bool {
			if slices.ContainsFunc(res.Draft.Services, func(s schema.Service) bool { return s.Name == dep }) {
				return false
			}
			res.Unapplied = append(res.Unapplied, "Add "+dep+" to antifailure.yaml before listing it in "+svc.Name+".depends_on.")
			return true
		})
	}
	// The workflow, when the checkout is on GitHub. Decided before the draft
	// is rendered, because the manifest carries the block the workflow reads.
	onGitHub := githubRemote(env.WorkDir)
	if onGitHub {
		res.Draft.GitHub = draftGitHub()
	}

	// Stubs for page groups no workflow reaches yet, after the templated ones.
	// They come from this repository's own routes rather than from its
	// dependencies, so they are added here and not counted under Assumed. Each
	// is tagged draft and has no expect, and a person writes that before relying
	// on it. Existing workflows are never changed: init writes a fresh manifest.
	stubs := draftInitStubs(env.WorkDir, res.Draft)
	if stubs.drafted > 0 || stubs.left > 0 {
		line := fmt.Sprintf("Drafted %s for page groups that no task visits yet (tagged draft).",
			plural(stubs.drafted, "starter task", "starter tasks"))
		if stubs.left > 0 {
			noun := "page groups"
			if stubs.left == 1 {
				noun = "page group"
			}
			line += fmt.Sprintf(" %d more %s can be drafted with af coverage --draft.", stubs.left, noun)
		}
		env.Out.Note(StyleDim, line)
	}

	// The draft is normalized and validated before it is written, so af init
	// can never produce a file that af up then refuses.
	optionalTests(res)
	migrateNotes := append(dropUnrunnableMigrations(checkout.FS(), res.Draft), res.Unapplied...)
	for _, n := range migrateNotes {
		env.Out.Note(StyleWarn, n)
	}
	body, err := renderManifestWithNotes(res.Draft, migrateNotes)
	if err != nil {
		return err
	}
	for _, q := range res.Questions {
		if q.Migration != "" && assumed[q.ID] != "" {
			body = append([]byte("# "+strings.ReplaceAll(assumed[q.ID], "\n", "\n# ")+"\n"), body...)
		}
	}
	if _, err := manifest.Parse(body, manifestPath, env.WorkDir); err != nil {
		// The refusal has to say that nothing was written. Wrapping the
		// validator's own error let AF-MAN-002 reach the user unchanged, and
		// its next step is "fix the reported line", which points at a file
		// that does not exist. Writing the invalid draft instead would be
		// worse: it gets committed, every later command fails on it, and
		// af init then refuses to replace it without --force.
		return aferrors.Coded(aferrors.AFDET005,
			"path", manifestPath,
			"detail", validationDetail(err))
	}

	if err := writePlain(env.WorkDir, manifestPath, body, 0o644, 0o755); err != nil {
		return err
	}
	ignored, err := ensureStateIgnored(env.WorkDir)
	if err != nil {
		return err
	}
	if err := writeStateReadme(env.WorkDir); err != nil {
		return err
	}

	var made []string
	if !opts.forAgent {
		made, err = makeSecrets(env, env.WorkDir, res.Env)
		if err != nil {
			return err
		}
	}
	names := make([]string, 0, len(res.Draft.Services))
	for _, s := range res.Draft.Services {
		names = append(names, s.Name)
	}
	report := InitReport{
		ManifestPath: manifestPath, Created: true, Services: names, Unapplied: migrateNotes,
		EgressRules: len(egressRulesOf(res.Draft)), Questions: res.Questions,
		UnassignedImages: res.UnassignedImages,
		Datastores:       initDatastores(res.Datastores),
		Emulators:        res.Emulators,
		Checks:           res.Checks,
		Env:              res.Env,
		CloudGaps:        cloudGaps(res.Findings),
		DeploymentNotes:  res.CloudNotes,
		PublishedImages:  res.Published,
		Withheld:         withheldServices(res.Findings),
		LeftOut:          res.LeftOut,
		Assumed:          assumed, Findings: len(res.Findings), Partial: res.Partial,
		Written: []string{manifestPath}, Workflow: "none", NoTerminal: noTerminal, IgnoreChanged: ignored,
	}
	var extra []initExtra
	if len(made) > 0 {
		extra = append(extra, initExtra{StyleDim, "Generated in .antifailure/generated.env: " + strings.Join(made, ", ")})
	}
	if onGitHub {
		wfPath, outcome, wErr := writeWorkflow(gitWorkTree(env.WorkDir), false)
		if wErr != nil {
			return wErr
		}
		switch outcome {
		case workflowWritten:
			report.Workflow = "written"
			report.Written = append(report.Written, wfPath)
		case workflowUnchanged:
			report.Workflow = "unchanged"
			extra = append(extra, initExtra{StyleDim,
				short(env.WorkDir, wfPath) + " is already the Actions file af init writes, so it was left as it is."})
		case workflowDiffers:
			report.Workflow = "differs"
			extra = append(extra, initExtra{StyleWarn,
				short(env.WorkDir, wfPath) + " already exists and differs from the Actions file af init writes, " +
					"so it was left alone. 'af github init --force' replaces it."})
		}
	} else {
		extra = append(extra, initExtra{StyleDim,
			"No Actions file was written, because this checkout has no github.com remote. " +
				"'af github init' writes one later."})
	}

	// The masking rules, when production can be reached from here. Detection
	// sets database.source_url_env only when the repository already names
	// its production variable, and the variable has to hold something in
	// this shell, so most first runs land on the second sentence and are
	// told the two things that would change that.
	switch {
	case res.Draft.ChecksOnly():
		report.MaskingRules = "not needed, because antifailure.yaml lists no database"
	case !res.Draft.HasPostgres():
		report.MaskingRules = sqliteNote
		extra = append(extra, initExtra{StylePlain, sqliteNote})
	case opts.forAgent:
		report.MaskingRules = "not written: run af mask init"
	default:
		report.MaskingRules, extra = initMaskingRules(ctx, env, res.Draft, extra)
	}

	if opts.outcome != nil {
		*opts.outcome = initOutcome{Report: report, Res: res, Assumed: assumed}
	}
	if opts.quiet {
		return nil
	}
	if env.Out.Format == FormatJSON {
		return env.Out.JSON(report)
	}
	renderInitSummary(env, res, assumed, report, extra)
	return nil
}

// egressRulesOf is the draft's egress rules. A checks-only draft has no egress
// block, so reading Rules through the pointer would be a nil dereference; it
// has no rules to report instead.
func egressRulesOf(m *schema.Manifest) []schema.EgressRule {
	if m.Egress == nil {
		return nil
	}
	return m.Egress.Rules
}

// initExtra is one more line under Written, with the style it is said in.
type initExtra struct {
	style Style
	text  string
}

// initMaskingRules writes masking.yaml from the source's schema when the
// manifest names a source and this shell holds it, and says why otherwise.
//
// It returns the one line the summary prints and the JSON field carries,
// rather than an error, because af init has already written the manifest and
// a masking file that could not be written is a next step, not a failure of
// the command that just succeeded.
func initMaskingRules(
	ctx context.Context, env *Env, m *schema.Manifest, extra []initExtra,
) (string, []initExtra) {
	if m.Database == nil || m.Database.SourceURLEnv == "" {
		return "not written, no database source yet: set database.source_url_env, then run af mask init",
			append(extra, initExtra{StyleDim,
				"Masking rules were not written, because there is no database source yet. " +
					"Set database.source_url_env, then run 'af mask init' to write them from the schema."})
	}
	if env.Getenv(m.Database.SourceURLEnv) == "" {
		line := fmt.Sprintf("not written, %s is not set in this shell: set it, then run af mask init",
			m.Database.SourceURLEnv)
		return line, append(extra, initExtra{StyleDim,
			fmt.Sprintf("Masking rules were not written, because %s is not set in this shell. "+
				"Set it, then run 'af mask init' to write them from the schema.", m.Database.SourceURLEnv)})
	}
	written, err := writeMaskingRules(ctx, env, "", false)
	if err != nil {
		return "not written: " + err.Error(), append(extra, initExtra{StyleWarn,
			"Masking rules were not written: " + err.Error() + " Run 'af mask init' once that is fixed."})
	}
	// Render undecided columns in the text output (not JSON).
	if env.Out.Format != FormatJSON {
		renderUndecided(env, written)
		renderAutomatic(env, written)
	}
	return fmt.Sprintf("written from %d tables", written.Tables), append(extra, initExtra{StyleDim,
		fmt.Sprintf("Masking rules written to %s from %d tables, %d columns.",
			short(env.WorkDir, written.Path), written.Tables, written.Columns)})
}

// validationDetail pulls the readable half out of the validator's own error.
//
// The validator returns AF-MAN-002 carrying the failing line and the reason.
// That sentence is worth repeating; its next step is not, because it tells the
// reader to edit a file 'af init' has just decided not to write.
func validationDetail(err error) string {
	var coded *aferrors.Error
	if aferrors.As(err, &coded) {
		if d := coded.Fields["detail"]; d != "" {
			return d
		}
		return coded.Message()
	}
	return err.Error()
}

// assumedByConstruction names the parts of the draft that no file decided.
//
// Written from what merge.go actually does rather than from what it ought to:
// defaultPersonas returns the same two accounts for every repository, and
// suggestedWorkflows always emits sign-up whatever the dependencies say. Both
// are useful starting points and neither is a detection result, so both belong
// here, where the command already tells the reader what to check.
func assumedByConstruction(draft *schema.Manifest) map[string]string {
	out := map[string]string{}
	if draft == nil {
		return out
	}
	if n := len(draft.Personas); n > 0 {
		// How they sign in is disclosed beside the fact that they were
		// written, because it is the one thing about them that is read from
		// this repository, and because login: none is deliberately an account
		// nobody can sign in as. A reader who does have a sign in page needs
		// to know that line is there and that it is a guess.
		how := "they sign in with a password"
		if allPersonasAreSession(draft.Personas) {
			how = "the app copy signs them in itself (login: session). Antifailure makes a code, checks it with the branch's own sign-in service, and the runner saves the session. This is because a Supabase branch cannot send the mail with the code the page asks for. To test the page's own code step instead, set login: email_code and give the branch working mail"
		} else if signsInByEmailedCode(draft.Personas) {
			how = "they sign in with an emailed code, read from the app copy's inbox, because this " +
				"repository's sign in asks for one (if it also has a password form, change login to password)"
			// Append caveat if any persona lacks sign_in_path
			for _, p := range draft.Personas {
				if p.Login == schema.LoginEmailCode && p.SignInPath == "" {
					how += " (could not find sign_in_path in the code. Set it if the form is not at the task's start path)"
					break
				}
			}
		}
		if noPersonaSignsIn(draft.Personas) && !draft.HasPostgres() {
			how = "they start signed out because there is no Postgres copy for test accounts"
		} else if noPersonaSignsIn(draft.Personas) {
			how = "they never sign in (login: none), because nothing here declares a users table " +
				"and nothing renders a page to sign in on"
		}
		out["personas"] = fmt.Sprintf("%s written for every project, not read from this one, and %s",
			plural(n, "account", "accounts"), how)
	}
	if n := len(draft.Workflows); n > 0 {
		out["workflows"] = fmt.Sprintf(
			"%s guessed from the dependencies. They describe what an app like this usually does",
			plural(n, "task", "tasks"))
	}
	return out
}

// allPersonasAreSession reports whether every drafted persona uses login: session.
func allPersonasAreSession(list []schema.Persona) bool {
	for _, p := range list {
		if p.Login != schema.LoginSession {
			return false
		}
	}
	return len(list) > 0
}

// signsInByEmailedCode reports whether every drafted persona signs in by a
// mailed code or link, or by a session installed by the environment.
func signsInByEmailedCode(list []schema.Persona) bool {
	for _, p := range list {
		if p.Login != schema.LoginEmailCode && p.Login != schema.LoginMagicLink && p.Login != schema.LoginSession {
			return false
		}
	}
	return len(list) > 0
}

// noPersonaSignsIn reports whether every drafted persona skips signing in.
func noPersonaSignsIn(list []schema.Persona) bool {
	for _, p := range list {
		if p.Login != schema.LoginNone {
			return false
		}
	}
	return len(list) > 0
}

func resolveQuestions(env *Env, res *detect.Result, opts initOptions, assumed map[string]string) error {
	// A question needs somewhere to ask it, and runInit has already turned a
	// run with no terminal into a non interactive one. So by here either
	// there is a terminal or nothing will be asked, and a read that would
	// block forever cannot be reached.
	asked := 0
	for i := range res.Questions {
		q := &res.Questions[i]
		answer, given := opts.answers[q.ID]
		switch {
		case given && answer == "" && q.Default != "":
			// `--answer id=` with nothing after the equals sign is the
			// default, said explicitly. It used to be refused with the
			// error for a question that has no default, which was wrong
			// twice over once every question had one.
			answer = q.Default
			assumed[q.ID] = answer
		case given:
		case opts.nonInteractive || asked >= 3:
			answer = q.Default
			if answer != "" {
				assumed[q.ID] = answer
			}
		case len(q.Options) == 1 && q.Default == q.Options[0]:
			// One possible answer is not a question. Somebody pressed return on sixty
			// of these in a row, one per program, before the command got to
			// the thing that was wrong. It is listed under Assumed, and
			// --answer still changes it.
			answer = q.Default
			assumed[q.ID] = answer
		default:
			var err error
			asked++
			answer, err = ask(env, *q)
			if err != nil {
				return err
			}
		}
		// An explicit empty answer still needs correction. Without an
		// answer, keep the rest of the application usable.
		if answer == "" && q.Default == "" {
			if !given {
				if q.Migration != "" {
					res.Unapplied = append(res.Unapplied, "Add "+detect.ShortCommand(q.Migration)+" to migrate on the service that runs it in antifailure.yaml.")
					continue
				}
				// An unanswered command can leave out a side process. A
				// registry image alone cannot take the checkout's place.
				if name, ok := strings.CutSuffix(strings.TrimPrefix(q.ID, "service."), ".command"); ok && slices.ContainsFunc(res.Draft.Services, func(s schema.Service) bool {
					return s.Kind == schema.ServiceWeb && s.Name != name && (s.Build == nil || s.Build.Strategy != schema.BuildImage)
				}) {
					res.Draft.Services = slices.DeleteFunc(res.Draft.Services, func(s schema.Service) bool { return s.Name == name })
					res.Unapplied = append(res.Unapplied, "Add "+name+" with its start command to antifailure.yaml to include it.")
					continue
				}
			}
			prompt := q.Prompt
			if strings.HasSuffix(q.ID, ".dockerfile") {
				e := aferrors.Coded(aferrors.AFDET004, "question", prompt, "id", q.ID)
				e.Entry.Message = "{question}"
				e.Entry.NextStep = "Choose one of these builds."
				return e
			}
			if len(q.Options) > 0 {
				prompt = q.Prompt + " (one of: " + strings.Join(q.Options, ", ") + ")"
			}
			return aferrors.Coded(aferrors.AFDET004,
				"question", prompt,
				"id", q.ID)
		}
		if q.Migration != "" {
			if answer == "manual:configure" {
				assumed[q.ID] = "Not configured: " + q.Migration + ". Configure migrations before af up."
				continue
			}
			if !applyMigrationAnswer(res.Draft, *q, answer) {
				return aferrors.Coded(aferrors.AFDET006, "id", q.ID+"="+answer, "known", strings.Join(q.Options, ", "))
			}
			continue
		}
		if strings.HasSuffix(q.ID, ".dockerfile") {
			if !q.ApplyDockerfile(res.Draft, answer) {
				return aferrors.Coded(aferrors.AFDET006, "id", q.ID, "known", strings.Join(q.Options, ", "))
			}
			continue
		}
		if q.Image != "" {
			if !useImage(res.Draft, *q, answer) {
				return aferrors.Coded(aferrors.AFDET006, "id", q.ID+"="+answer, "known", strings.Join(q.Options, ", "))
			}
			continue
		}
		_ = applyAnswer(res.Draft, q.ID, answer)
		if q.GuessedPort && assumed[q.ID] != "" {
			for i, s := range res.Draft.Services {
				if q.ID == "service."+s.Name+".port" {
					res.Draft.Services[i].PortGuessed = true
				}
			}
		}
	}
	return nil
}

// applyRemainingAnswers applies every --answer detection did not turn into a
// question, and refuses one that reaches nothing.
//
// Detection only asks about what it is unsure of, so a value it read with
// confidence has no question and used to be unreachable from the command line:
// a port read straight out of an EXPOSE line could not be changed by --answer,
// and the answer was dropped with no word about it.
func applyRemainingAnswers(res *detect.Result, opts initOptions) error {
	answered := map[string]bool{}
	for _, q := range res.Questions {
		answered[q.ID] = true
	}
	ids := make([]string, 0, len(opts.answers))
	for id := range opts.answers {
		if !answered[id] {
			ids = append(ids, id)
		}
	}
	// The map iterates in a random order and this can refuse, so sort it or
	// which id a repository with two bad answers is told about is a coin flip.
	sort.Strings(ids)
	for _, id := range ids {
		if opts.forAgent || !applyAnswer(res.Draft, id, opts.answers[id]) {
			return aferrors.Coded(aferrors.AFDET006,
				"id", id,
				"known", strings.Join(knownAnswers(res, opts), ", "))
		}
	}
	return nil
}

// knownAnswers is the ids this run accepts.
func knownAnswers(res *detect.Result, opts initOptions) []string {
	if !opts.forAgent {
		return answerIDs(res.Draft)
	}
	ids := []string{}
	for _, q := range res.Questions {
		ids = append(ids, q.ID)
	}
	if len(ids) == 0 {
		return []string{"none, because nothing was asked"}
	}
	return ids
}

// ask prompts for one question on the terminal, and asks again until the answer
// is one the question can take.
//
// An answer that was not one of the options used to end the command, and so did
// return on a question with no default, which threw away every answer given
// before it.
func ask(env *Env, q detect.Question) (string, error) {
	env.Out.Println("")
	env.Out.Printf("  %s\n", env.Out.S(StyleBold, q.Prompt))
	if q.Why != "" {
		env.Out.Printf("  %s\n", env.Out.S(StyleDim, env.Out.Wrap(q.Why, 2)))
	}
	for i, option := range q.Options {
		env.Out.Printf("    %d. %s\n", i+1, option)
	}
	prompt := "  > "
	if q.Default != "" {
		prompt = fmt.Sprintf("  [%s] > ", q.Default)
	}
	for {
		env.Out.Raw(prompt)
		line, err := readAnswer(env.Stdin)
		if err != nil && line == "" {
			// The input is closed, so nobody can answer. The default is taken,
			// and a question without one is refused by the caller.
			return q.Default, nil
		}
		if line == "" && q.Default != "" {
			return q.Default, nil
		}
		if answer, ok := chosen(q, line); ok {
			return answer, nil
		}
		env.Out.Printf("  %s\n", env.Out.S(StyleWarn,
			fmt.Sprintf("Type a number from 1 to %d, or the name.", len(q.Options))))
	}
}

// chosen is the option a line names, by its text or by its number. The text
// comes first, because a port is both. A port question also takes a port that
// is not on the list, and a question with no list takes any text.
func chosen(q detect.Question, line string) (string, bool) {
	for _, option := range q.Options {
		if strings.EqualFold(line, option) {
			return option, true
		}
	}
	n, err := strconv.Atoi(line)
	if err == nil && n >= 1 && n <= len(q.Options) {
		return q.Options[n-1], true
	}
	if strings.HasSuffix(q.ID, ".port") {
		return line, err == nil && n > 0 && n < 65536
	}
	return line, len(q.Options) == 0 && line != ""
}

// readAnswer reads one line, a byte at a time so that nothing typed ahead for
// the next question is lost. It replaces a read of one word, which turned
// "npm run dev" into an error and the error into the default.
func readAnswer(in io.Reader) (string, error) {
	var line []byte
	one := make([]byte, 1)
	for {
		n, err := in.Read(one)
		if n > 0 {
			if one[0] == '\n' {
				return strings.TrimSpace(string(line)), nil
			}
			line = append(line, one[0])
		}
		if err != nil {
			return strings.TrimSpace(string(line)), err
		}
	}
}

// renderLeftOut names the programs that were found and not added, one line per
// reason, so that a service left out by mistake can be seen and declared.
func renderLeftOut(env *Env, left []detect.LeftOutService) {
	const shown = 6
	var reasons []string
	byReason := map[string][]string{}
	for _, l := range left {
		if _, ok := byReason[l.Why]; !ok {
			reasons = append(reasons, l.Why)
		}
		where := l.Dir
		if where == "" {
			where = l.Name
		}
		byReason[l.Why] = append(byReason[l.Why], where)
	}
	for _, why := range reasons {
		names := byReason[why]
		list := strings.Join(names[:min(shown, len(names))], ", ")
		if more := len(names) - shown; more > 0 {
			list += fmt.Sprintf(" and %d more", more)
		}
		env.Out.Note(StyleDim, fmt.Sprintf("Not added, %s: %s.", why, list))
	}
	if len(left) > 0 {
		env.Out.Note(StyleDim, "If one of these is part of your application, add it under services.")
	}
}

// applyAnswer writes one answer into the draft.
// It reports whether the answer reached anything. A caller that passed an id
// naming no service has to hear about it: an --answer silently discarded is
// the same dead end as an error naming a remedy that does nothing, one layer
// further in.
func applyAnswer(m *schema.Manifest, id, answer string) bool {
	if answer == "" {
		return false
	}
	switch {
	case strings.HasPrefix(id, "service.") && strings.HasSuffix(id, ".port"):
		name := strings.TrimSuffix(strings.TrimPrefix(id, "service."), ".port")
		port, err := strconv.Atoi(answer)
		if err != nil || port <= 0 || port > 65535 {
			return false
		}
		applied := false
		for i := range m.Services {
			if m.Services[i].Name == name {
				m.Services[i].Port = port
				applied = true
			}
		}
		return applied
	case strings.HasPrefix(id, "service.") && strings.HasSuffix(id, ".command"):
		name := strings.TrimSuffix(strings.TrimPrefix(id, "service."), ".command")
		applied := false
		for i := range m.Services {
			if m.Services[i].Name == name {
				m.Services[i].Command = answer
				m.Services[i].Args = nil
				applied = true
			}
		}
		return applied
	case strings.HasPrefix(id, "service.") && strings.HasSuffix(id, ".context"):
		name := strings.TrimSuffix(strings.TrimPrefix(id, "service."), ".context")
		applied := false
		for i := range m.Services {
			if m.Services[i].Name != name || m.Services[i].Build == nil {
				continue
			}
			// "." is the repository root, which is what an unset context
			// already means. Writing it would put a value in the manifest
			// that changes nothing, and a reader would reasonably expect it
			// to mean something.
			if answer == "." {
				m.Services[i].Build.Context = ""
			} else {
				m.Services[i].Build.Context = answer
			}
			applied = true
		}
		return applied
	case strings.HasPrefix(id, "cron.") && strings.HasSuffix(id, ".target"):
		name := strings.TrimSuffix(strings.TrimPrefix(id, "cron."), ".target")
		isWeb := false
		for _, s := range m.Services {
			if s.Name == answer && s.Kind == schema.ServiceWeb {
				isWeb = true
			}
		}
		if !isWeb {
			return false
		}
		applied := false
		for i := range m.Services {
			if m.Services[i].Name == name && m.Services[i].IsHTTPCron() {
				m.Services[i].DependsOn = []string{answer}
				applied = true
			}
		}
		return applied
	case id == "database.present":
		if strings.EqualFold(answer, "yes") && !m.HasPostgres() {
			m.Database = &schema.Database{Provider: schema.DBDocker, Version: 17}
		}
		return true
	}
	return false
}

// answerIDs lists every id --answer accepts for this repository, so a refusal
// can name them rather than referring the reader to the manual.
func answerIDs(m *schema.Manifest) []string {
	ids := []string{"database.present"}
	for _, s := range m.Services {
		ids = append(ids, "service."+s.Name+".port", "service."+s.Name+".command")
		if s.Build != nil && s.Build.Strategy == schema.BuildDockerfile {
			ids = append(ids, "service."+s.Name+".context")
		}
		if s.IsHTTPCron() {
			ids = append(ids, "cron."+s.Name+".target")
		}
	}
	return ids
}

func renderInitSummary(env *Env, res *detect.Result, assumed map[string]string, report InitReport, extra []initExtra) {
	if len(res.Draft.Services) > 0 {
		env.Out.Section("Detected")
		rows := make([][]string, 0, len(res.Draft.Services))
		for _, s := range res.Draft.Services {
			port := ""
			if s.Port != 0 {
				port = strconv.Itoa(s.Port)
			}
			where := s.Path
			if where == "" {
				where = "."
			}
			command := s.Command
			if len(s.Args) > 0 {
				command = fmt.Sprintf("args %q", s.Args)
			}
			// A prebuilt image runs what it was built to run, so an empty command
			// is not a missing one, and the image is what the reader needs to see.
			if command == "" && s.Build != nil && s.Build.Strategy == schema.BuildImage {
				command = "image " + s.Build.Image
			}
			rows = append(rows, []string{s.Name, string(s.Kind), port, where, command})
		}
		env.Out.Table([]Column{
			Col("SERVICE"), Col("KIND"), Num("PORT"), Col("PATH"), Flex("COMMAND"),
		}, rows)
	}
	renderLeftOut(env, res.LeftOut)
	for _, line := range imageSources(res) {
		env.Out.Note(line.style, line.text)
	}
	if len(report.DeploymentNotes) > 0 {
		env.Out.Section("Not added")
		for _, note := range report.DeploymentNotes {
			env.Out.Note(StyleWarn, strings.Replace(note, ": Not added: ", ": ", 1))
		}
	}
	if len(res.Checks) > 0 {
		env.Out.Section("Checks")
		rows := make([][]string, 0, len(res.Checks))
		for _, c := range res.Checks {
			where := c.Cwd
			if where == "" {
				where = "."
			}
			rows = append(rows, []string{c.Name, c.CommandLine(), where, c.Reason})
		}
		env.Out.Table([]Column{
			Col("CHECK"), Flex("COMMAND"), Col("DIR"),
		}, rows)
		// The reason is a sentence, so it is printed whole under the table rather
		// than cut to fit a column.
		for _, c := range res.Checks {
			env.Out.Note(StyleDim, c.Name+": "+c.Reason)
			if !c.Drafted {
				env.Out.Note(StyleWarn, c.Name+" is "+c.Note+".")
			}
		}
	}
	if len(res.UnassignedImages) > 0 {
		env.Out.Section("Images without a detected service")
		for _, dockerfile := range res.UnassignedImages {
			env.Out.Printf("  %s\n", dockerfile)
		}
		env.Out.Note(StyleWarn, "If one of these images runs part of your app, add the service and its start command to Compose or antifailure.yaml before af up.")
	}

	// What confines the environment to its own project of a shared platform,
	// which is not a rule and so is not in the table. Said here, where the
	// caution about the platform's wildcard used to be printed, because a
	// reader who knows the application calls Supabase and sees no rule for it
	// will otherwise add one, and the one they add is the wildcard.
	scopes := policy.ManifestScopes(res.Draft)
	if len(egressRulesOf(res.Draft)) == 0 && len(scopes) > 0 {
		env.Out.Section("Network policy")
		for _, sc := range scopes {
			env.Out.Note(StyleDim, scopeNote(sc))
		}
	}
	if len(egressRulesOf(res.Draft)) > 0 {
		env.Out.Section("Network policy")
		ruleRows := make([][]string, 0, len(egressRulesOf(res.Draft)))
		for _, r := range egressRulesOf(res.Draft) {
			ruleRows = append(ruleRows, []string{r.Host, string(r.Mode), r.Note})
		}
		env.Out.Table([]Column{Col("HOST"), Col("MODE"), Prose("WHY")}, ruleRows)
		// "Nothing reaches the internet by accident" was printed under every
		// table, including one whose own catalogue entry is *.supabase.co in
		// allow, which reaches every Supabase customer's project and not only
		// this one. The sentence is kept where it is true and replaced by the
		// rule's own caution where it is not.
		var cautions []string
		for _, r := range egressRulesOf(res.Draft) {
			if c := manifest.EgressCaution(r.Host, r.Mode); c != "" {
				cautions = append(cautions, c)
			}
		}
		if len(cautions) == 0 {
			env.Out.Note(StyleDim,
				"Everything not listed is blocked. Nothing reaches the internet by accident.")
		} else {
			env.Out.Note(StyleDim, "Everything not listed is blocked.")
			for _, c := range cautions {
				env.Out.Note(StyleWarn, c)
			}
		}
		for _, sc := range scopes {
			env.Out.Note(StyleDim, scopeNote(sc))
		}
	}

	renderEnvDecisions(env, res.Env)

	if len(res.Datastores) > 0 {
		env.Out.Section("Datastores")
		dsRows := make([][]string, 0, len(res.Datastores))
		for _, d := range res.Datastores {
			stance := string(d.Stance)
			if d.From != "" {
				stance += " from " + d.From
			}
			where := "manifest"
			if !d.Provisionable {
				where = "not declared"
			}
			dsRows = append(dsRows, []string{d.Name, d.Engine, stance, where, d.Because})
		}
		env.Out.Table([]Column{
			Col("STORE"), Col("ENGINE"), Col("STANCE"), Col("WHERE"), Prose("WHY"),
		}, dsRows)
		// The unprovisionable ones get a sentence each rather than a shared
		// one. A store this build has no provider for is running in the
		// developer's compose file and works there, so the missing piece is
		// this engine's ability to hold a copy of it, and saying that badly
		// reads as "your store is unsupported".
		for _, d := range res.Datastores {
			if !d.Provisionable {
				env.Out.Note(StyleWarn, d.UnprovisionableNote())
			}
		}
	}

	if len(res.Emulators) > 0 {
		env.Out.Section("Cloud emulators")
		for _, e := range res.Emulators {
			env.Out.Note(StyleDim, e.Note())
		}
		env.Out.Note(StyleDim,
			"App copies reach these clouds through the rules above, not through a local "+
				"stand-in. So you do not need to change any address, and the code you test is the "+
				"code you ship.")
	}

	if gaps := cloudGaps(res.Findings); len(gaps) > 0 {
		env.Out.Section("Cloud services with no rule")
		for _, gap := range gaps {
			env.Out.Note(StyleWarn, gap)
		}
	}

	renderInfrastructure(env, res)

	if len(assumed) > 0 {
		env.Out.Section("Assumed")
		block := env.Out.Block()
		for _, id := range SortedKeys(assumed) {
			block.Add(id, assumed[id])
		}
		block.Flush()
		if report.NoTerminal {
			env.Out.Note(StyleDim,
				"There was no terminal to ask on, so every question took its default. "+
					"These were not detected with confidence. Check them before you commit.")
		} else {
			env.Out.Note(StyleDim,
				"These were not detected with confidence. Check them before you commit.")
		}
	}
	if res.Partial {
		env.Out.Note(StyleWarn,
			"Detection did not finish within its budget, so the draft may be incomplete.")
	}

	env.Out.Section("Written")
	for _, path := range report.Written {
		env.Out.Printf("  %s\n", short(env.WorkDir, path))
	}
	for _, e := range extra {
		env.Out.Note(e.style, e.text)
	}
	env.Out.Println("")
	// The next command depends on the manifest just written. With a source
	// named, af up refuses until a golden exists, so sending the reader to it
	// first is sending them to be told about the refresh by the second
	// command instead of the first. af start knows about a golden that is
	// already there; this is a freshly written manifest and it does not.
	if db := res.Draft.Database; db != nil && db.SourceURLEnv != "" {
		env.Out.Hint(fmt.Sprintf("Read it, edit anything that looks wrong, set %s, then run",
			db.SourceURLEnv), "af golden refresh")
		env.Out.Hint("Then start an app copy with", "af up")
		return
	}
	// A checks-only manifest has nothing to bring up, so the next command is the
	// one that runs its checks.
	if res.Draft.ChecksOnly() {
		env.Out.Note(StyleWarn, "No app to start was found, so the file only runs the checks. If this is an app, add it under services.")
		env.Out.Hint("Read it, edit anything that looks wrong, then run", "af test")
		return
	}
	env.Out.Hint("Read it, edit anything that looks wrong, then run", "af up")
}

// renderManifest writes the draft as YAML with a header that explains what the
// file is.
//
// The header matters more than it looks. This file gets committed and read by
// people who did not run the command, and the first thing they need to know is
// that everything not listed under egress is blocked.
// initStubLimit is how many workflow stubs af init drafts beside the templated
// ones. Five keeps the file something a person reads through; af coverage
// --draft drafts the rest.
const initStubLimit = 5

// initStubs is what draftInitStubs added to the draft manifest.
type initStubs struct {
	drafted int // stubs appended to the manifest's workflows
	left    int // page groups that had a stub to draft but were past the limit
}

// draftInitStubs appends up to initStubLimit stubs for the page routes this
// repository has and no run has reached. Nothing has run yet, so every route is
// untouched, and the routes come from the source alone. A repository that is not
// a framework the coverage detectors know gets no stubs, and no error.
func draftInitStubs(root string, m *schema.Manifest) initStubs {
	inv := coverage.Enumerate(root, m, coverage.DefaultDetectors()...)
	rep := coverage.Compute(inv, nil, coverage.Options{})
	prefixes, _ := coverage.ProtectedPrefixes(root)
	result := coverage.DraftWorkflows(rep.Routes, m.Workflows, prefixes, draftPersonaName(m.Personas), initStubLimit)
	for _, d := range result.Drafts {
		m.Workflows = append(m.Workflows, d.Workflow)
	}
	return initStubs{drafted: len(result.Drafts), left: result.Skipped}
}

func renderManifest(m *schema.Manifest) ([]byte, error) {
	return renderManifestWithNotes(m, nil)
}

// Mark only the Make override written by the webpack detector.
func markWebpackCommand(doc *yaml.Node) {
	for i := 0; i+1 < len(doc.Content); i += 2 {
		if doc.Content[i].Value != "services" {
			continue
		}
		for _, service := range doc.Content[i+1].Content {
			for j := 0; j+1 < len(service.Content); j += 2 {
				key, command := service.Content[j], service.Content[j+1].Value
				if key.Value == "command" && strings.HasPrefix(command, `npm run start -- "`) &&
					strings.Contains(command, "webpack serve ") && strings.HasSuffix(command, ` --host 0.0.0.0 --port $PORT"`) {
					key.HeadComment = "Make still builds the assets. Webpack listens beyond localhost so the app copy can reach it over HTTP."
				}
			}
		}
	}
}

// renderManifestWithNotes is renderManifest with paragraphs of explanation
// written as a comment block above the services key. The notes say why
// something detection found is absent from the file, which is the one thing a
// reader of the committed manifest cannot otherwise learn.
func renderManifestWithNotes(m *schema.Manifest, notes []string) ([]byte, error) {
	var b strings.Builder
	b.WriteString("# Antifailure manifest. https://antifailure.dev/docs/reference/manifest\n")
	b.WriteString("#\n")
	// The old sentence read "Every value here came from a file: a package
	// manifest, a Dockerfile, a compose file, or a dependency list."
	//
	// That was false, and falsest exactly where it mattered. personas and
	// workflows are written unconditionally and are derived from nothing:
	// two accounts at example.test and a sign-up workflow describing a form,
	// handed to a JSON API that has neither. So a reader was told the file
	// described their repository, ran the two commands the tool printed, and
	// the second one failed on a table their application does not have.
	//
	// For a product whose whole claim is evidence rather than assertion, its
	// first command writing a file that misstates where its own values came
	// from is the worst defect available. The sentence is a claim, and this
	// project gates claims. It says what is true now, and everything it does
	// not cover is marked where it appears.
	b.WriteString("# Generated by 'af init'. The services, ports, build settings and network\n")
	b.WriteString("# policy below were read out of files in this repository: a package\n")
	b.WriteString("# manifest, a Dockerfile, a compose file, or a dependency list. Anything\n")
	b.WriteString("# marked as a starting point was not, and is a guess for you to correct.\n")
	b.WriteString("# Edit it freely; nothing regenerates it behind your back.\n")
	b.WriteString("#\n")
	b.WriteString("# The rule worth knowing before you read further: an environment can reach\n")
	b.WriteString("# nothing on the network except the hosts listed under egress, and each of\n")
	b.WriteString("# those in the mode named. Everything else is refused with a decision you\n")
	b.WriteString("# can read.\n\n")

	// A two space indent, written through an Encoder rather than Marshal,
	// because Marshal's four space default does not match a single hand
	// written YAML file in this ecosystem and the result reads as generated.
	var buf strings.Builder
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	var doc yaml.Node
	if err := doc.Encode(m); err != nil {
		return nil, fmt.Errorf("init: render the manifest: %w", err)
	}
	manifest.MarkPortGuesses(&doc, m.Services)
	markWebpackCommand(&doc)
	if err := enc.Encode(&doc); err != nil {
		return nil, fmt.Errorf("init: render the manifest: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("init: render the manifest: %w", err)
	}
	body := buf.String()
	body = strings.Replace(body, "\n    optional: true\n",
		"\n    # If this service cannot start, af keeps going.\n    optional: true\n", 1)

	// Marked where they appear, not only in the summary the command prints
	// once. The manifest is committed and read later by people who never ran
	// af init, and for them the printed summary does not exist.
	// Said above the checks block for the reader who never ran the command: what
	// a command is in this file, why it is argv and not a line, and what the
	// optional fields do. Each drafted check is read from a file in the repository.
	checkNote := []string{
		"Read out of this repository's own files: a package.json script, a go.mod with",
		"tests, a pytest configuration. Each check is one command, given as argv: the",
		"program in 'command' and its arguments in 'args', one per entry, passed exactly",
		"as written. Nothing runs through a shell, so pipes and && are not available.",
		"A check passes when it exits with expect_exit (zero unless set) and fails with",
		"any other status. Without 'service' a check runs on the machine that runs it,",
		"not in a container. 'cwd' is the directory it runs in, relative to this file.",
		"In CI, a Node or Python project's packages are installed first if they are missing.",
		"'inputs' is optional: globs of the files a result depends on. Declare them only",
		"for a check that depends on nothing else, and a later run whose inputs are",
		"unchanged can reuse the recorded result.",
	}
	personaNote := []string{
		"Starting points, not detected. Nothing in a repository says who its users are,",
		"so these two are written for every project: an admin and an ordinary member.",
		"Change the addresses and roles to ones your application would accept.",
		"A persona that never signs in wants 'login: none', and then no account is",
		"created and no users table has to exist.",
	}
	workflowNote := []string{
		"Starting points, not detected. These are guessed from the dependencies above,",
		"so they describe what an application like this usually does rather than what",
		"yours does. Read each one as a sentence and rewrite it to match a real task,",
		"or delete it. af test refuses a manifest with none rather than reporting a run",
		"that examined nothing.",
	}
	if allPersonasAreSession(m.Personas) {
		personaNote = []string{
			"Starting points, not detected. Nothing in a repository says who its users are,",
			"so these two are written for every project: an admin and an ordinary member.",
			"Change the addresses and roles to ones your application would accept.",
			"They use 'login: session' because this is a Supabase project where the",
			"branch's mailer cannot send the code the sign in page asks for. The engine",
			"mints a code, verifies it against the branch's own auth, and the runner",
			"installs the session. To use the page's own code flow instead, change to",
			"'login: email_code' and give the branch a working mailer.",
		}
	} else if signsInByEmailedCode(m.Personas) {
		personaNote = []string{
			"Starting points, not detected. Nothing in a repository says who its users are,",
			"so these two are written for every project: an admin and an ordinary member.",
			"Change the addresses and roles to ones your application would accept.",
			"They use 'login: email_code' because this repository's sign in asks for a",
			"code mailed by Supabase Auth. The code is read from the environment's inbox.",
			"If the application also has a password form, change to 'login: password'.",
		}
	}
	if noPersonaSignsIn(m.Personas) {
		// Why they are written this way, in the file, for the reader who never
		// ran the command. A password persona here cannot be created at all:
		// there is nowhere to write the account, which af up refuses with
		// AF-DB-022, and no form to type the password into.
		personaNote = []string{
			"Starting points, not detected. Nothing in a repository says who its users are,",
			"so these two are written for every project: an admin and an ordinary member.",
			"They sign in with 'none' because nothing here declares a users table and",
			"nothing here renders a page to sign in on, so an account could neither be",
			"created nor used. If your application does have a sign in, change these to",
			"'login: password' and say where the accounts live under 'auth'.",
		}
		workflowNote = append(workflowNote,
			"",
			"These describe filling in forms. A service with no pages has no form to fill,",
			"so rewrite each one as a read and a judgement, with a 'start_path' and",
			"expectations naming words the response actually contains. Left as they are,",
			"they will not pass here, and a run that verified nothing is reported as such",
			"rather than as a pass.")
	}
	if len(notes) > 0 {
		var lines []string
		for i, n := range notes {
			if i > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, wrapNote(coverage.Flatten(n), 76)...)
		}
		body = noteBefore(body, "services", lines)
	}
	body = noteBefore(body, "personas", personaNote)
	body = noteBefore(body, "workflows", workflowNote)
	if len(m.Checks) > 0 {
		body = noteBefore(body, "checks", checkNote)
	}
	b.WriteString(body)

	if m.HasPostgres() && m.Database != nil && m.Database.SourceURLEnv == "" {
		b.WriteString("\n")
		b.WriteString(strings.TrimSpace(`
# Detection found no production database to build a golden from, so branches
# start from an empty database this project makes for itself. A golden another
# project on this machine made is never branched into an environment here,
# whatever the two have in common. To copy production instead, add the name of
# the variable holding its read only connection string:
#
#   database:
#     source_url_env: PRODUCTION_DATABASE_URL
#
# The value is read once, during a golden refresh, on your machine or your CI
# runner. It is never stored, and no environment ever receives it.
`))
		b.WriteString("\n")
	}
	return []byte(b.String()), nil
}

// noteBefore puts a comment block above a top level key.
//
// A string operation on encoded YAML rather than a comment carried on the
// struct, because the encoder in use has no way to attach one and threading a
// comment field through schema.Manifest would put a presentation concern in the
// type the engine validates. It is anchored on a key at column zero, which is
// what a top level key is, and a key that is not there leaves the document
// untouched: a manifest with no personas gets no note about personas.
//
// The guarantee that matters is not the anchor, it is that runInit parses the
// rendered bytes back before writing them, so a note that broke the document
// fails the command rather than reaching a file.
func noteBefore(body, key string, lines []string) string {
	anchor := "\n" + key + ":\n"
	i := strings.Index(body, anchor)
	if i < 0 {
		if !strings.HasPrefix(body, key+":\n") {
			return body
		}
		i = -1
	}
	// Two newlines: one closes the previous block and one leaves a blank line,
	// so the note reads as its own paragraph rather than as a trailing comment
	// on whatever happened to be encoded above it.
	var note strings.Builder
	note.WriteString("\n\n")
	for _, l := range lines {
		note.WriteString("# " + l + "\n")
	}
	if i < 0 {
		return strings.TrimPrefix(note.String(), "\n") + body
	}
	return body[:i] + note.String() + body[i+1:]
}

// ensureStateIgnored adds the state directory to .gitignore.
//
// The directory holds the journal and local handles. Committing it would put
// one developer's environment identifiers into everyone else's checkout, and
// the journal would then describe resources that do not exist on their machine.
//
// It returns whether it changed the file.
func ensureStateIgnored(root string) (bool, error) {
	path := filepath.Join(root, ".gitignore")
	entry := state.DirName + "/"

	existing, err := readPlain(root, path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("init: read %s: %w", path, err)
	}
	for _, l := range strings.Split(string(existing), "\n") {
		if strings.TrimSpace(l) == entry || strings.TrimSpace(l) == state.DirName {
			return false, nil
		}
	}
	var b strings.Builder
	b.Write(existing)
	if len(existing) > 0 && !strings.HasSuffix(string(existing), "\n") {
		b.WriteString("\n")
	}
	b.WriteString("\n# Antifailure local state: the journal and local handles. Never commit it.\n")
	b.WriteString(entry + "\n")
	if err := writePlain(root, path, []byte(b.String()), 0o644, 0o755); err != nil {
		return false, fmt.Errorf("init: %w", err)
	}
	return true, nil
}

// stateReadme is the note in the state directory, relative to the checkout.
const stateReadme = state.DirName + "/README.md"

func writeStateReadme(root string) error {
	readme := strings.TrimSpace(`
This directory is local state, and it is not committed.

It holds the journal, which records every external resource an environment
created before it was created, so that a crash at any point leaves something
'af down' can clean up. It also holds environment records and the event log.

The file generated.env holds keys that were made for your application, so
keep this directory private. It never holds customer data.

Deleting it is safe but not free: the journal is how teardown knows what to
remove. If you delete it while an environment is running, run
'af env prune --older-than 0' afterwards: it inventories the provider rather
than reading the journal, so it can still find what the journal no longer
names.
`) + "\n"
	return writePlain(root, filepath.Join(root, state.DirName, "README.md"), []byte(readme), 0o600, 0o700)
}

var _ = sort.Strings

// scopeNote is the one sentence af init prints about a platform scope.
func scopeNote(sc policy.Scope) string {
	return fmt.Sprintf(
		"Each app copy's own %s project is allowed automatically and no other %s project "+
			"is reachable, so no rule for %s is written.", sc.Platform, sc.Platform, sc.Platform)
}
