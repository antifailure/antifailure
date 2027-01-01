package env

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/controlplane"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/model"
	reportpkg "github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/urlshape"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Exploration goes through the same runner subprocess a workflow does.
//
// The browser, the sign in, the evidence capture and the JSON boundary are all
// the same; only the planner differs. A second entry point would have meant a
// second place for the boundary to drift, and the first thing to drift would
// have been the evidence, because it is the part nobody exercises by hand.

// ExploreOptions configure an exploratory run.
type ExploreOptions struct {
	// Only runs just the named goals. Empty runs all of them.
	Only []string
	// Seed overrides every goal's seed, which is how a run is replayed from
	// what a report printed without editing the manifest.
	Seed string
	// Headed shows the browser, for somebody watching it wander.
	Headed bool
	// RunnerPath overrides where the runner lives.
	RunnerPath string
	// Steer overrides the goal's persona, start path, budget, and adds a
	// viewport and a focus, for this run only. The manifest is the default
	// and is never written. An unknown persona or a value that is not a
	// path, a viewport or a budget is refused before the environment is
	// asked anything, with a coded error that names what would be accepted.
	Steer explore.Steering
}

// goalDoc is what the runner reads. The field names are the runner's, not the
// manifest's, because this document is written for TypeScript to consume.
type goalDoc struct {
	Name      string `json:"name"`
	Goal      string `json:"goal"`
	Persona   string `json:"persona,omitempty"`
	Seed      string `json:"seed"`
	StartPath string `json:"startPath,omitempty"`
	MaxSteps  int    `json:"maxSteps,omitempty"`
	// MaxMs is a time budget, when the call gave one. Zero means steps alone
	// bound the run.
	MaxMs  int64 `json:"maxMs,omitempty"`
	SlowMs int   `json:"slowMs,omitempty"`
	// Viewport is the window to open, absent for the runner's default.
	Viewport *explore.Viewport `json:"viewport,omitempty"`
	// Focus is the sentence whose words steer which controls are pressed
	// first. It is not the goal and the runner does not judge against it.
	Focus string `json:"focus,omitempty"`
	// Steered is the flags that reproduce this run, for the reproduction
	// lines. Empty when the manifest alone decided everything.
	Steered string `json:"steered,omitempty"`
}

// resultDocument is the half of the runner's output an exploration cares
// about. The workflow half of the same document is decoded into TestReport by
// Test, which is why the counts and the results are not repeated here.
type resultDocument struct {
	Explorations []json.RawMessage `json:"explorations"`
}

// Explore sends agents at the manifest's goals with no declared workflow.
func (o *Orchestrator) Explore(ctx context.Context, opts ExploreOptions) (*explore.Report, error) {
	// Before the environment is asked anything, so a typo in a persona or goal
	// name is answered in a millisecond with the names that would have worked,
	// rather than after a status call and a persona provisioning pass that were
	// about to be wasted.
	goals, err := o.exploreGoals(opts)
	if err != nil {
		return nil, err
	}

	status, err := o.Status(ctx)
	if err != nil {
		return nil, err
	}
	if status.URL == "" {
		return nil, aferrors.Coded(aferrors.AFAGT020,
			"detail", "nothing is running for this branch; bring it up with 'af up' first")
	}
	defer o.Using("af explore")()

	// The personas have to exist before the browser opens, for the same reason
	// a workflow's do: an exploration handed an account nobody created reports
	// a sign in the application refused, which reads as a finding about the
	// application and is a fact about the environment.
	provisioned, err := o.ProvisionPersonas(ctx)
	if err != nil {
		return nil, err
	}

	people := o.personaDocs(provisioned)
	if provisioned.VisitorOnly() {
		people = nil
		for i := range goals {
			goals[i].Persona = ""
		}
	}
	job := jobDocument{
		BaseURL: status.URL,
		// Explorations write into the same directory workflows do, so one run
		// leaves one place to look.
		Artifacts: filepath.Join(o.opts.Root, StateDir, "artifacts", o.envID),
		Goals:     goals,
		Personas:  people,
		WorkDir:   o.opts.Root,
		Headless:  !opts.Headed,
	}
	if self, err := os.Executable(); err == nil {
		job.AF = self
	}

	oldRunner := o.OldRunnerNote(opts.RunnerPath)
	out, err := o.invokeRunner(ctx, opts.RunnerPath, job)
	if err != nil {
		return nil, err
	}
	report, err := o.explored(ctx, out)
	if err == nil && provisioned.VisitorOnly() {
		report.Notes = append(report.Notes, reportpkg.VisitorLimit)
	}
	if err == nil && oldRunner != "" {
		report.Notes = append(report.Notes, oldRunner)
	}
	return report, err
}

// explored is how an exploration and an access probe are both read, and it says where
// the egress rules were in the way. The secrets go before the addresses are shortened,
// because a shortened one can hold half of a secret, and once more at the end, because
// taking a part out can join one.
func (o *Orchestrator) explored(ctx context.Context, out []byte) (*explore.Report, error) {
	report, err := decodeExplorationReport(out, func(x explore.Exploration) explore.Exploration { return withoutSecrets(o, x) })
	if err != nil {
		return nil, err
	}
	o.explainExplored(ctx, report)
	report.Explorations = withoutSecrets(o, report.Explorations)
	for _, line := range slices.Concat(o.BrowserNotes(), o.BrowserUnwatched()) {
		o.progress(line)
	}
	return report, nil
}

// Decode one result at a time so a malformed neighbor cannot erase evidence
// from goals that the browser really exercised.
func decodeExplorationReport(out []byte, first ...func(explore.Exploration) explore.Exploration) (*explore.Report, error) {
	var doc resultDocument
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFAGT003,
			"detail", "the runner's output could not be read: "+err.Error())
	}
	result := &explore.Report{}
	for i, raw := range doc.Explorations {
		var x explore.Exploration
		err := json.Unmarshal(raw, &x)
		unknown := x.Outcome.Verdict != "pass" && x.Outcome.Verdict != "blocked"
		if err != nil || x.Name == "" || unknown {
			name := x.Name
			named := name != ""
			if name == "" {
				name = fmt.Sprintf("unreadable-result-%d", i+1)
			}
			x = explore.Exploration{Name: name}
			x.Outcome.Verdict = "blocked"
			x.Outcome.Cause = "runner-failure"
			x.Outcome.Detail = "The runner returned an exploration with no readable name."
			if unknown && named {
				x.Outcome.Detail = "The runner returned an exploration result that is not supported."
			}
			if err != nil {
				x.Outcome.Detail = "The runner returned an unreadable exploration: " + err.Error()
			}
		}
		for _, clean := range first {
			x = clean(x)
		}
		// The same reduction the workflow results get: names only in a query,
		// no fragment, and no value a sign in carried.
		x.Visited = urlshape.ReduceAll(x.Visited)
		x.Requests = reduceExploredRequests(x.Requests)
		scrubExploration(&x)
		result.Explorations = append(result.Explorations, x)
	}
	return result, nil
}

// reduceExploredRequests is reduceObservedRequests for the exploration's own
// request type: the path reduced, an empty path dropped, a repeat dropped, and
// nil kept nil.
func reduceExploredRequests(in []explore.Request) []explore.Request {
	if in == nil {
		return nil
	}
	out := make([]explore.Request, 0, len(in))
	seen := map[string]bool{}
	for _, r := range in {
		path := urlshape.Reduce(r.Path)
		if path == "" {
			continue
		}
		key := r.Method + " " + path
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, explore.Request{Method: r.Method, Path: path})
	}
	return out
}

// Goals is what the manifest declares, for a caller that has to map a result
// back to the goal that produced it.
func (o *Orchestrator) Goals() []schema.Goal {
	if o.opts.Manifest.Explore == nil {
		return nil
	}
	return o.opts.Manifest.Explore.Goals
}

// CanExplore says why this exploration cannot run at all, whatever is running.
func (o *Orchestrator) CanExplore(opts ExploreOptions) error {
	_, err := o.exploreGoals(opts)
	return err
}

func (o *Orchestrator) exploreGoals(opts ExploreOptions) ([]goalDoc, error) {
	cfg := o.opts.Manifest.Explore
	if cfg == nil || !cfg.Enabled || len(cfg.Goals) == 0 {
		return nil, aferrors.Coded(aferrors.AFAGT020,
			"detail", "the manifest declares no goals under explore")
	}
	steer, err := opts.Steer.Resolve(o.personaNames())
	if err != nil {
		return nil, err
	}
	goals := o.goalDocs(opts, steer)
	if len(goals) == 0 {
		return nil, aferrors.Coded(aferrors.AFAGT021, "goal", strings.Join(opts.Only, ", "))
	}
	return goals, nil
}

// personaNames is every persona the manifest declares, for the steering check.
func (o *Orchestrator) personaNames() []string {
	if o.opts.Manifest == nil {
		return nil
	}
	var names []string
	for _, p := range o.opts.Manifest.Personas {
		names = append(names, p.Name)
	}
	return names
}

// goalDocs turns the manifest's goals into what the runner reads.
//
// The manifest's goal is the default and the call's steering is the override,
// field by field: a call that names a persona and nothing else runs the
// goal's own start path, budget and seed as that persona. Every override is
// applied here rather than to the manifest, for the same reason the seed
// always was: a replay must change nothing on disk.
func (o *Orchestrator) goalDocs(opts ExploreOptions, steer explore.Resolved) []goalDoc {
	wanted := map[string]bool{}
	for _, n := range opts.Only {
		wanted[n] = true
	}
	var out []goalDoc
	for _, g := range o.opts.Manifest.Explore.Goals {
		if len(wanted) > 0 && !wanted[g.Name] {
			continue
		}
		doc := goalDoc{
			Name: g.Name, Goal: g.Goal, Persona: g.Persona,
			Seed: g.Seed, StartPath: g.StartPath, SlowMs: g.SlowMs,
		}
		if g.Budget != nil {
			doc.MaxSteps = g.Budget.Steps
			// The goal's own time budget. It is normalised to ten minutes and
			// validated as a duration, and until the runner could read a time
			// budget it was sent nowhere, so a goal declaring two minutes ran
			// for as long as its steps took.
			if d, err := manifest.ParseDuration(g.Budget.Duration); err == nil && d > 0 {
				doc.MaxMs = d.Milliseconds()
			}
		}
		// The seed override is applied here rather than in the manifest so
		// that a replay changes nothing on disk: somebody pastes the command a
		// report printed and gets the same path, with the file untouched.
		if opts.Seed != "" {
			doc.Seed = opts.Seed
		}
		if steer.Persona != "" {
			doc.Persona = steer.Persona
		}
		if steer.StartPath != "" {
			doc.StartPath = steer.StartPath
		}
		if steer.Viewport.Width > 0 {
			v := steer.Viewport
			doc.Viewport = &v
		}
		// A step budget from the call replaces the goal's steps, and a time
		// budget replaces the goal's time. Each leaves the other alone,
		// because a call asking for five minutes of a ten step goal has asked
		// for ten steps or five minutes, whichever ends first.
		if steer.Budget.Steps > 0 {
			doc.MaxSteps = steer.Budget.Steps
		}
		if steer.Budget.Duration > 0 {
			doc.MaxMs = steer.Budget.Duration.Milliseconds()
		}
		doc.Focus = steer.Focus
		doc.Steered = steer.Flags()
		out = append(out, doc)
	}
	return out
}

// runnerEnvironment is what the runner subprocess receives.
//
// This process's environment, plus the model key if one resolved from anywhere
// the engine can see. Appended rather than substituted, so a key that was
// already exported is passed through untouched and the two agree by
// construction: the process environment is the first source the chain asks, so
// a resolved key from a lower source is only ever added where there was none.
//
// Unlike the environment a service receives, this is a pass-through. The runner
// is af's own subprocess running on this machine, not a container in the
// preview environment, and it needs node's own configuration, a home directory
// and a browser cache. The rule that a service gets only what the manifest
// declares is about isolating the application under test and does not apply to
// the tool driving it.
func (o *Orchestrator) runnerEnvironment(ctx context.Context, workflow bool) []string {
	env := os.Environ()

	cfg, err := model.Resolve(ctx, o.secretChain())
	if err != nil {
		return env
	}
	if cfg == nil {
		if !workflow {
			return env
		}
		if origin, token := o.workflowAccount(ctx); origin != "" && token != "" {
			o.opts.Redactor.Register(token)
			return append(env, "AF_WORKFLOW_ORIGIN="+origin, "AF_WORKFLOW_TOKEN="+token)
		}
		return env
	}
	// Registered before it is handed over, so that nothing the runner prints
	// on the way to AF-AGT-003 can carry it into an error message.
	o.opts.Redactor.Register(cfg.Key.Reveal())
	return append(env, cfg.Environment()...)
}

// Match the event sink's identity order. Replay never exchanges a GitHub identity.
func (o *Orchestrator) workflowAccount(ctx context.Context) (string, string) {
	getenv := o.opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if getenv("AF_MODEL_CASSETTE") != "" && getenv("AF_MODEL_CASSETTE_MODE") != "record" {
		return "", ""
	}
	lookup := func(name string) (string, bool) {
		value := getenv(name)
		return value, value != ""
	}
	origin := strings.TrimSpace(getenv("AF_CONTROL_PLANE_URL"))
	if token := controlplane.TokenFromEnvironment(lookup); token != "" {
		if origin == "" {
			origin = controlplane.DefaultBaseURL
		}
		return origin, token
	}
	if saved, token := o.ControlPlane(); token != "" {
		return saved, token
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return "", ""
	}
	token, err := controlplane.TokenFromWorkflowIdentity(ctx, controlplane.WorkflowIdentityOptions{
		Lookup: lookup, BaseURL: origin,
	})
	if err != nil {
		return "", ""
	}
	return origin, token
}

// invokeRunner runs the runner over the document boundary and returns what it
// wrote.
//
// Extracted so that Test and Explore cannot disagree about how the subprocess
// is started, what happens when it writes nothing, or whether its output is
// redacted. Two copies would have drifted first at the error path, which is
// the one nobody exercises by hand.
// runnerDocument marshals the job the runner reads.
//
// A nil slice marshals as null and an empty one as [], and the difference is
// fatal in the TypeScript that reads them. Every af explore run sent
// "workflows": null, because the exploration path never sets that field, and
// main.ts read doc.workflows.length before it looked at the goals. The command
// exited AF-AGT-003 with a TypeError every time, on every machine.
//
// Nothing caught it because nothing anywhere drove main.ts. The runner's own
// suite tests explore() directly, and the one Go test that reached a real
// subprocess replaced node with a shell script. Both halves worked and the
// document between them was never sent by a test.
//
// Fixed on both sides on purpose. Here, so the shape the engine promises is
// the shape it sends, and in the runner, which is tolerant on a boundary it
// does not control.
func (o *Orchestrator) runnerDocument(job jobDocument) ([]byte, error) {
	if job.Workflows == nil {
		job.Workflows = []workflowDoc{}
	}
	if job.Personas == nil {
		job.Personas = []personaDoc{}
	}
	if job.Goals == nil {
		job.Goals = []goalDoc{}
	}
	// Here rather than where each job is built, because there are five places
	// that build one and the one that forgot would be a baseline again: the
	// environment whose sign ins nobody watches. Every job reaches the runner
	// through this function, and the security check's baseline sends its own
	// through its own orchestrator, so the branch is the baseline's.
	//
	// The rolling deploy check is the one caller this does not help. It drives
	// the previous release from the candidate's orchestrator, against an
	// environment that has an identifier and no branch of its own, so its job
	// names the candidate, which is what the runner read before.
	job.Branch = o.opts.Branch
	// A model may read what a workflow shows, in a browser or in a terminal.
	if len(job.Workflows) > 0 || len(job.Terminal) > 0 {
		job.Secrets = o.opts.Redactor.Registered()
		job.ShortSecrets = o.shortSecrets()
	}
	return json.Marshal(job)
}

// invokeRunner runs one job. One that inspects the interface has a limit of its
// own, because it is the one that can stop what it is looking at.
func (o *Orchestrator) invokeRunner(
	ctx context.Context, runnerPath string, job jobDocument,
) ([]byte, error) {
	if job.UI == nil {
		return o.runRunner(ctx, runnerPath, job)
	}
	given := time.Duration(job.UI.MaxMs) * time.Millisecond
	return withinInspectionLimit(ctx, given, func(ctx context.Context) ([]byte, error) {
		return o.runRunner(ctx, runnerPath, job)
	})
}

func (o *Orchestrator) runRunner(
	ctx context.Context, runnerPath string, job jobDocument,
) ([]byte, error) {
	runner, err := o.findRunner(runnerPath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(job.Artifacts, 0o755); err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFAGT001, "detail", err.Error())
	}

	// A nil slice marshals as null and an empty one as [], and the runner reads
	// this document in TypeScript where the difference is fatal rather than
	// cosmetic. Every af explore run sent "workflows": null, because the
	// exploration path never sets that field, and main.ts reads
	// doc.workflows.length before it looks at the goals. So af explore could
	// not produce a report on any machine: it exited AF-AGT-003 with a
	// TypeError every time.
	//
	// Nothing caught it because nothing anywhere drives main.ts. The runner's
	// own suite tests explore() directly, and the one Go test that reaches a
	// subprocess replaces node with a shell script. Both halves work and the
	// document between them was never sent by a test.
	//
	// Fixed on both sides. Here, so the shape the engine promises is the shape
	// it sends, and in the runner, which is tolerant on a boundary it does not
	// control.
	gate, closeGate, err := o.openBrowserGate(ctx, job)
	if err != nil {
		return nil, err
	}
	defer closeGate()
	job.Gate = gate
	// Here, because every job goes through here, and before the document is
	// written, because the document carries what is known.
	o.learnSecrets(ctx, job.Personas)

	cmd := exec.CommandContext(ctx, "node", "--experimental-strip-types", runner)
	defer pagePipe(ctx, cmd, job, o.seen)()
	body, err := o.runnerDocument(job)
	if err != nil {
		return nil, err
	}

	var stdout, stderr bytes.Buffer
	endWithItsBrowser(cmd)
	cmd.Stdin = bytes.NewReader(body)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Dir = o.opts.Root
	// The runner inherited this process's environment and nothing else, which
	// meant a model key was only ever reachable by exporting a variable. A key
	// in the keyring or the encrypted store resolved correctly everywhere the
	// engine looked and then never reached the one process that needed it, so
	// 'af model set' would have been a command that stored a key and changed
	// nothing about a run.
	needsModel := len(job.Workflows) > 0 && (job.Surface == "" || job.Surface == "web" || job.Surface == "desktop")
	cmd.Env = o.runnerEnvironment(ctx, needsModel)

	// A non zero exit with a readable document is a result the caller decides
	// about, so the error is deliberately dropped. Only silence is fatal.
	_ = cmd.Run()
	if stdout.Len() == 0 {
		// The runner produced nothing, which is the runner's own failure and
		// not the application's. Its output is the only thing that explains it.
		return nil, aferrors.Coded(aferrors.AFAGT003,
			"detail", strings.TrimSpace(o.hide(stderr.String())))
	}
	o.browser.answered(job.Surface, gate != nil, stdout.Bytes())
	return stdout.Bytes(), nil
}

// scrubExploration reduces every address an exploration reports and scrubs
// every free text field it carries, so an address a sign in left in a journey,
// a finding, a step or a missing note never reaches a stored report. The
// addresses are reduced, and the text is scrubbed with the same rules the
// runner applies, so the one shape a report may keep is the same on both sides.
func scrubExploration(x *explore.Exploration) {
	x.Focus = urlshape.ScrubText(x.Focus)
	x.Outcome.Detail = urlshape.ScrubText(x.Outcome.Detail)
	x.Outcome.Reproduction = urlshape.ScrubAll(x.Outcome.Reproduction)
	x.Steps = urlshape.ScrubAll(x.Steps)
	x.Missing = urlshape.ScrubAll(x.Missing)
	x.Evidence.Failed = urlshape.ScrubAll(x.Evidence.Failed)
	x.Evidence.Console = urlshape.ScrubAll(x.Evidence.Console)
	for i := range x.Journey {
		// A control's name and a typed value are page and persona text. A move
		// is replayed from them, so they are scrubbed like the rest of the text.
		x.Journey[i].URL = urlshape.Reduce(x.Journey[i].URL)
		x.Journey[i].Field = urlshape.ScrubText(x.Journey[i].Field)
		x.Journey[i].Value = urlshape.ScrubText(x.Journey[i].Value)
		x.Journey[i].Control = urlshape.ScrubText(x.Journey[i].Control)
	}
	for i := range x.Observations {
		// A route is a template the runner reduced, so it is reduced structurally
		// rather than as a URL: Reduce would escape the {id} braces. The rest of
		// an observation is identity, a label or a flag, not page text.
		x.Observations[i].Route = urlshape.ReduceRoute(x.Observations[i].Route)
	}
	for i := range x.Findings {
		x.Findings[i].URL = urlshape.Reduce(x.Findings[i].URL)
		x.Findings[i].Control = urlshape.ScrubText(x.Findings[i].Control)
		x.Findings[i].Detail = urlshape.ScrubText(x.Findings[i].Detail)
		x.Findings[i].Fix = urlshape.ScrubText(x.Findings[i].Fix)
	}
}
